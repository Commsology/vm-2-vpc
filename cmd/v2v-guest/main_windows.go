//go:build windows

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sys/windows/svc"

	"github.com/neil1taylor/vm-2-vpc/internal/guestagent"
	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
	"github.com/neil1taylor/vm-2-vpc/internal/guestcutover"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/guestwin"
)

func install(exclusion bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	s, file, err := readOwnFile(self)
	if err != nil {
		return err
	}
	o := guestwin.SystemOptions(file)
	o.DefenderExclusion = exclusion
	o.Say = func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	l, err := guestwin.Install(o)
	if err != nil {
		return err
	}
	fmt.Printf("installed for %s:\n", s)
	for _, o := range l.Objects {
		fmt.Printf("  %s %s\n", o.Kind, o.Path)
	}
	return nil
}

func uninstall() error {
	if err := guestwin.SystemRequester().Cleanup(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "v2v-guest: shadow copies this agent made could not be deleted:", err)
	}
	o := guestwin.SystemOptions(nil)
	o.Say = func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	removed, err := guestwin.Uninstall(o)
	waits := false
	for _, o := range removed {
		if o.AfterExit {
			waits = true
			fmt.Printf("removed %s %s (Windows deletes it at the next restart)\n", o.Kind, o.Path)
			continue
		}
		fmt.Printf("removed %s %s\n", o.Kind, o.Path)
	}
	if waits {
		fmt.Println("restart the server before the agent is installed on it again: an install before then is refused")
	}
	return err
}

// serve runs as the Windows service when the service manager started it, and in the console otherwise.
func serve() error {
	inService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !inService {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return serveTracked(ctx)
	}
	if log, err := guestwin.OpenLog(); err == nil {
		defer log.Close()
		os.Stderr = log
	}
	return svc.Run(guestwin.ServiceName, service{})
}

type service struct{}

func (service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveTracked(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		case err := <-done:
			if err != nil {
				fmt.Fprintln(os.Stderr, "v2v-guest:", err)
				return true, 1
			}
			return false, 0
		}
	}
}

// serveTracked starts the disk write tracker, then serves the worker until ctx ends. The tracker's session belongs to
// the system, so it keeps recording if this process dies. At a stop the agent saves its stamps and the USN journal
// positions.
func serveTracked(ctx context.Context) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	s, _, err := readOwnFile(self)
	if err != nil {
		return err
	}
	cert, err := tls.X509KeyPair([]byte(s.ClientCertPEM), []byte(s.ClientKeyPEM))
	if err != nil {
		return errors.New("the move's agent certificate is unusable: " + err.Error())
	}
	logf := func(format string, a ...any) { fmt.Fprintf(os.Stderr, "v2v-guest: "+format+"\n", a...) }
	tr, err := openTracker()
	if err != nil {
		return err
	}
	// the firewall rules of a stop that was never ended are persistent: a restart or a fall-back must not leave the server blocked
	guestwin.ClearFence(guestcutover.NetshFence{Run: guestcutover.RunNetsh}, logf)
	// shadow copies an earlier run made and did not delete (a crash, an abandoned stop) hold space on the volumes
	if err := guestwin.SystemRequester().Cleanup(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "v2v-guest: shadow copies of an earlier run could not be deleted:", err)
	}
	go maintain(ctx, tr)
	shadows := guestwin.SystemShadows(func(line string) { logf("%s", line) })
	link(ctx, s, cert, func(s guestlink.Settings, cert tls.Certificate) guestagent.Config {
		return guestwin.AgentConfig(guestwin.AgentDeps{Settings: s, Cert: cert, Tracker: tr,
			Disks:   func() ([]guestcopy.Disk, error) { return guestwin.ListDisks(func(n string) { logf("%s", n) }) },
			Shadows: shadows, BitLocker: guestwin.SystemBitLocker(), VolumeSpace: guestwin.SystemVolumeSpace(), Logf: logf})
	})
	cps, err := guestwin.Checkpoints()
	if err != nil {
		fmt.Fprintln(os.Stderr, "v2v-guest: the USN journal positions were not saved, so the next start compares whole volumes:", err)
		cps = nil
	}
	return tr.Close(cps)
}

// maintain keeps the tracker's files small and its stamps current between passes, until ctx ends.
func maintain(ctx context.Context, tr *guestwin.Tracker) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := tr.Maintain(); err != nil {
				fmt.Fprintln(os.Stderr, "v2v-guest: the disk write tracker could not be maintained, will retry:", err)
			}
		}
	}
}

func openTracker() (*guestwin.Tracker, error) {
	if err := guestwin.EnsureJournals(guestwin.SystemOptions(nil)); err != nil {
		return nil, err
	}
	cfg, err := guestwin.SystemConfig()
	if err != nil {
		return nil, err
	}
	tr, err := guestwin.Open(cfg)
	if err != nil {
		return nil, err
	}
	if tr.Restarted() {
		looks, err := guestwin.FirstLooks(tr.Checkpoints())
		if err != nil {
			fmt.Fprintln(os.Stderr, "v2v-guest: no USN first look, the whole disk will be compared:", err)
		}
		for _, f := range looks {
			if f.Whole {
				fmt.Fprintf(os.Stderr, "v2v-guest: %s: %s (the whole disk is compared)\n", f.Volume, f.Reason)
				continue
			}
			fmt.Fprintf(os.Stderr, "v2v-guest: %s: the USN journal names %d files changed while the agent was away (a first look only; the whole disk is compared)\n", f.Volume, len(f.Files))
		}
	}
	return tr, nil
}

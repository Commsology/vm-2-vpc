// Command v2v-guest is the agent that runs inside a guest being moved warm (spec docs/specs/2026-12-04-warm-agent.md).
// It is one static file per move: the tool appends the move's settings (worker address and pinned certificate, the
// agent's own key) to the binary, so no secret is ever typed or passed on a command line.
//
//	sudo ./v2v-guest install     install the service and start it; no reboot, no package
//	sudo ./v2v-guest uninstall   stop the service and remove everything install made
//	v2v-guest run                what the service runs: dial the worker and run its commands (copy, pass, compare, stop, release)
//
// On Windows the same three commands apply to v2v-guest.exe, run from an administrator prompt; the service runs as
// LocalSystem and `run` also starts the disk write tracker (internal/guestwin).
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"

	"github.com/neil1taylor/vm-2-vpc/internal/guestagent"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "v2v-guest:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd, exclusion, err := parseArgs(args)
	if err != nil {
		return err
	}
	switch cmd {
	case "install":
		return install(exclusion)
	case "uninstall":
		return uninstall()
	case "run":
		return serve()
	}
	return fmt.Errorf("unknown command %q (usage: v2v-guest install | uninstall | run)", cmd)
}

// parseArgs splits the command line. The one option, --defender-exclusion, belongs to install on Windows and is off unless given.
func parseArgs(args []string) (cmd string, exclusion bool, err error) {
	const usage = "usage: v2v-guest install [--defender-exclusion] | uninstall | run"
	if len(args) == 0 {
		return "", false, errors.New(usage)
	}
	switch {
	case len(args) == 1:
		return args[0], false, nil
	case len(args) == 2 && args[0] == "install" && args[1] == "--defender-exclusion":
		return "install", true, nil
	}
	return "", false, errors.New(usage)
}

func readOwnFile(path string) (guestlink.Settings, []byte, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return guestlink.Settings{}, nil, err
	}
	s, _, err := guestlink.Extract(file)
	if err != nil {
		return s, nil, errors.New("this is not a per-move file: download the agent for this move from the tool (" + err.Error() + ")")
	}
	return s, file, nil
}

// link runs the agent's command loop until ctx ends: it dials the worker, serves its commands and dials again when the link ends.
// config makes the agent's view of the system from the move's settings and the agent's certificate.
func link(ctx context.Context, s guestlink.Settings, cert tls.Certificate, config func(guestlink.Settings, tls.Certificate) guestagent.Config) {
	a, err := guestagent.New(config(s, cert))
	if err != nil {
		fmt.Fprintln(os.Stderr, "v2v-guest:", err)
		<-ctx.Done()
		return
	}
	a.Run(ctx)
}

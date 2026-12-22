package moves

import (
	"context"
	"io"
	"log"
	"strings"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/kvm"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

// KVMHost is a login to a KVM or Proxmox host: it runs read commands, and stops a guest when the request allows.
type KVMHost interface {
	kvm.Runner
	io.Closer
}

// kvmStopWait is how long a guest has to shut down before the tool gives up (or, with --allow-turn-off, turns it off).
const kvmStopWait = 5 * time.Minute

func (d Deps) dialKVM(ctx context.Context, target string) (KVMHost, error) {
	if d.NewKVM != nil {
		return d.NewKVM(ctx, target)
	}
	return kvm.Dial(ctx, kvm.ConfigFromEnv(d.getenv(), target))
}

// proposeKVM proposes the plan of a guest of a libvirt, proxmox, virtualbox, xen or xenserver host. The guest is a disk image move: the guest's description
// (firmware, CPUs, memory, disk format and size) fills in what an image does not hold, and the rest is the image's
// proposal. The host is only read before the proposal is made. It is asked to stop the guest, when the request allows it,
// only after the whole proposal has passed (D385).
func (d Deps) proposeKVM(ctx context.Context, req ProposeRequest) (plan.Plan, []help.Message, error) {
	refuse := func(code string, a ...any) (plan.Plan, []help.Message, error) {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf(code, a...))}
	}
	kind := req.Source
	if (req.KVMHost == "") == (req.KVMConfig == "") {
		return refuse("plan-kvm-needs-host-or-config")
	}
	physical := kind == kvm.Physical
	for opt, set := range map[string]bool{"--firmware": req.Firmware != "", "--guest-family": req.GuestFamily != "", "--boot-disk": req.BootDisk != "" && !physical} {
		if set {
			return refuse(optionRefusal(physical), opt)
		}
	}
	if physical {
		// a machine booted from the boot image has no guest name and no running system to stop
		for opt, set := range map[string]bool{"--vm": req.VM != "", "--stop-source": req.StopSource, "--allow-turn-off": req.AllowTurnOff} {
			if set {
				return refuse("plan-physical-takes-no-option", opt)
			}
		}
	}
	if req.KVMHost != "" && req.VM == "" && !physical {
		return refuse("plan-kvm-needs-vm")
	}
	if req.KVMHost == "" && (req.StopSource || req.AllowTurnOff) {
		return refuse("plan-kvm-stop-needs-host")
	}
	if req.KVMHost != "" && !kvmHostAllowed(d.getenv()("KVM_HOSTS"), req.KVMHost) {
		return refuse("kvm-host-not-allowed")
	}
	var (
		g    kvm.Guest
		err  error
		host KVMHost
	)
	if req.KVMHost != "" {
		if host, err = d.dialKVM(ctx, req.KVMHost); err != nil {
			if help.CodeOf(err) == "" {
				// what the network said stays in the log: the caller learns nothing about what listens at the address
				log.Printf("kvm: login to %s failed: %v", req.KVMHost, err)
				err = help.Errorf("kvm-host-unreachable")
			}
			return plan.Plan{}, nil, wrapRefusal(err)
		}
		defer host.Close()
		if physical {
			g, err = kvm.ReadPhysical(ctx, host, req.BootDisk)
		} else {
			g, err = kvm.Read(ctx, host, kind, req.VM)
		}
	} else if physical {
		g, err = kvm.ParsePhysical(req.KVMConfig, req.BootDisk)
	} else {
		g, err = kvm.ParseDescription(kind, req.KVMConfig)
	}
	if err != nil {
		if help.CodeOf(err) == "kvm-host-failed" {
			// the command and what the host printed (a path, an address) stay in the log, as a failed login does
			log.Printf("kvm: read of %s failed: %v", req.KVMHost, err)
			err = help.Errorf("kvm-host-command-failed")
		}
		return plan.Plan{}, nil, wrapRefusal(err)
	}
	if g.Running && !req.StopSource {
		return refuse("kvm-guest-running", g.Name)
	}
	// the description gives the disk's format when it can (libvirt, Proxmox, Xen); for VirtualBox and XenServer the request may say it
	if req.ImageFormat != "" && g.DiskFormat != "" && req.ImageFormat != g.DiskFormat {
		return refuse("plan-kvm-takes-no-option", "--image-format")
	}
	if g.DiskFormat != "" {
		req.ImageFormat = g.DiskFormat
	}
	if physical && g.SHA256 != "" {
		if req.SHA256 != "" && req.SHA256 != g.SHA256 {
			return refuse("p2v-checksum-differs")
		}
		req.SHA256 = g.SHA256
	}
	req.Source, req.Firmware, req.BootDisk = plan.SourceImage, g.Firmware, ""
	if req.Name == "" && g.Name != "" {
		req.Name = serverName(g.Name)
	}
	stop, force := g.Running && req.StopSource, req.AllowTurnOff
	// the image proposal takes none of the options the host's own settings have already answered
	req.kvmGuest, req.KVMHost, req.KVMConfig, req.StopSource, req.AllowTurnOff = &g, "", "", false, false
	p, warns, err := d.Propose(ctx, req)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	if stop {
		if err := kvm.Stop(ctx, host, kind, reqVM(req, g), force, kvmStopWait, 5*time.Second); err != nil {
			return plan.Plan{}, nil, wrapRefusal(err)
		}
	}
	if physical {
		return p, append(warns, physicalWarnings(g)...), nil
	}
	warns = append(warns, help.New("plan-kvm-export-unchecked", g.Name))
	if !g.StateKnown {
		warns = append(warns, help.New("plan-kvm-state-unknown"))
	}
	return p, warns, nil
}

// optionRefusal is the refusal for an option the description answers: the physical one says the machine is booted from the image.
func optionRefusal(physical bool) string {
	if physical {
		return "plan-physical-takes-no-option"
	}
	return "plan-kvm-takes-no-option"
}

// physicalWarnings are the warnings of a plan made from a boot image's description. The machine's own system is not running (the
// image is), so the warnings about a running guest do not apply.
func physicalWarnings(g kvm.Guest) []help.Message {
	w := []help.Message{help.New("plan-p2v-system", g.System), help.New("plan-p2v-export-unchecked"), help.New("plan-p2v-network-changes")}
	if len(g.OtherDisks) > 0 {
		w = append(w, help.New("plan-p2v-other-disks-left", strings.Join(g.OtherDisks, ", ")))
	}
	if g.TPM {
		w = append(w, help.New("plan-p2v-tpm"))
	}
	return w
}

func (d Deps) getenv() func(string) string {
	if d.Getenv != nil {
		return d.Getenv
	}
	return func(string) string { return "" }
}

// reqVM is the name the host knows the guest by: the VM the request named.
func reqVM(req ProposeRequest, g kvm.Guest) string {
	if req.VM != "" {
		return req.VM
	}
	return g.Name
}

// wrapRefusal makes a refusal of an error that carries a refusal's code, so the caller shows it as one; any other error
// is returned as it is.
func wrapRefusal(err error) error {
	if e, ok := help.Lookup(help.CodeOf(err)); ok && e.Kind == help.Refusal {
		return help.Refusals{help.FromError(err)}
	}
	return err
}

// kvmHostAllowed says whether target is one of the hosts the operator listed in KVM_HOSTS, a comma-separated list of
// user@host or user@host:port. A request names the host only to pick from that list: it cannot make v2vd connect to an
// address nobody listed.
func kvmHostAllowed(list, target string) bool {
	for _, h := range strings.Split(list, ",") {
		if h = strings.TrimSpace(h); h != "" && h == target {
			return true
		}
	}
	return false
}

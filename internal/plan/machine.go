package plan

import (
	"net/netip"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// Machine names the machine a machine plan moves: a Linux machine that is not a Classic server and not on a hypervisor the tool
// reads, reachable only through the agent the customer installs on it (spec docs/specs/2026-12-04-warm-agent.md, 8.4, D369).
// The plan holds no password and no key: the tool never logs in to the machine.
type Machine struct {
	// Address is the address the machine's agent connects to the worker from, as the VPC sees it (behind a NAT, the NAT's
	// address). The worker's security group admits this address and no other to the receiver's port. It is an IP address.
	Address string `yaml:"address" json:"address"`
}

// IsMachine says whether a plan moves a machine through the agent the customer installed.
func (p Plan) IsMachine() bool { return p.SourceKind() == SourceMachine }

// checkMachine is the part of Check that only a machine plan is held to. The agent checks (warm, a virtual server target, not
// Windows, the settings) are checkSourceMode's; this holds the plan to its own block and to naming no other source.
func (p Plan) checkMachine() []error {
	var errs []error
	if !p.IsAgent() {
		errs = append(errs, help.Errorf("plan-machine-needs-agent"))
	}
	if p.IsAgent() && p.Warm != nil {
		errs = append(errs, p.Warm.check()...)
	}
	if p.VM.MoRef != "" || p.Classic != nil || p.Backup != nil || p.OVA != nil || p.Image != nil || p.HyperV != nil || p.OCPV != nil {
		errs = append(errs, help.Errorf("plan-machine-names-other-source"))
	}
	switch {
	case p.Machine == nil || p.Machine.Address == "":
		errs = append(errs, help.Errorf("plan-no-machine"))
	default:
		if _, err := netip.ParseAddr(p.Machine.Address); err != nil {
			errs = append(errs, help.Errorf("plan-machine-address"))
		}
	}
	errs = append(errs, p.checkBareMetalFirmware()...)
	return append(errs, p.checkFileSourceGuest()...)
}

// machineWarnings are the notes every machine plan carries.
func (p Plan) machineWarnings() []help.Message {
	return append([]help.Message{help.New("plan-machine-customer-install", p.VM.Name)}, p.agentLimitWarnings()...)
}

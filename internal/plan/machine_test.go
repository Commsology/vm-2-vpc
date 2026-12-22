package plan

import (
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func goodMachinePlan() Plan {
	p := goodAgentPlan(SourceClassicVSI)
	p.Kind = SourceMachine
	p.Classic = nil
	p.VM = Source{Name: "db01"}
	p.Machine = &Machine{Address: "192.168.10.20"}
	return p
}

func TestAMachinePlanIsAnAgentPlanAndIsAccepted(t *testing.T) {
	p := goodMachinePlan()
	if errs := p.Check("10.250.0.0/24"); len(errs) != 0 {
		t.Fatalf("a good machine plan was refused: %v", errs)
	}
	if !p.IsMachine() || !p.IsAgent() || p.IsClassic() {
		t.Fatalf("IsMachine %v IsAgent %v IsClassic %v", p.IsMachine(), p.IsAgent(), p.IsClassic())
	}
}

func TestAMachinePlanRefusesWhatItCannotMove(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Plan)
		code string
	}{
		"no block":       {func(p *Plan) { p.Machine = nil }, "plan-no-machine"},
		"no address":     {func(p *Plan) { p.Machine.Address = "" }, "plan-no-machine"},
		"not an address": {func(p *Plan) { p.Machine.Address = "db01.example.test" }, "plan-machine-address"},
		"cold":           {func(p *Plan) { p.Mode = ModeCold }, "plan-agent-needs-warm"},
		"no agent mode":  {func(p *Plan) { p.SourceMode = "" }, "plan-machine-needs-agent"},
		"names a vm":     {func(p *Plan) { p.VM.MoRef = "vm-9" }, "plan-machine-names-other-source"},
		"names classic":  {func(p *Plan) { p.Classic = &Classic{ID: 4} }, "plan-machine-names-other-source"},
		"names an ova":   {func(p *Plan) { p.OVA = &OVA{URL: "https://x/a.ova"} }, "plan-machine-names-other-source"},
		"windows":        {func(p *Plan) { p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"} }, "plan-agent-windows-not-built"},
		"no boot":        {func(p *Plan) { p.Disks[0].Role = RoleData }, "boot-disk-count"},
	} {
		p := goodMachinePlan()
		tc.edit(&p)
		found := false
		for _, e := range p.Check("10.250.0.0/24") {
			found = found || help.CodeOf(e) == tc.code
		}
		if !found {
			t.Errorf("%s: want %s, got %v", name, tc.code, codes(p.Check("10.250.0.0/24")))
		}
	}
}

func TestOtherKindsRefuseAMachineBlock(t *testing.T) {
	p := goodAgentPlan(SourceClassicVSI)
	p.Machine = &Machine{Address: "192.168.10.20"}
	found := false
	for _, e := range p.Check("10.250.0.0/24") {
		found = found || help.CodeOf(e) == "plan-classic-names-other-source"
	}
	if !found {
		t.Fatalf("got %v", codes(p.Check("10.250.0.0/24")))
	}
}

func TestAMachinePlanWarnsThatTheCustomerInstallsTheAgentAndPowersTheMachineOn(t *testing.T) {
	found := map[string]bool{}
	for _, w := range goodMachinePlan().Warnings() {
		found[w.Code] = true
	}
	for _, c := range []string{"plan-machine-customer-install", "plan-confirm-reach", "plan-mac-changes"} {
		if !found[c] {
			t.Errorf("no warning %s in %v", c, found)
		}
	}
}

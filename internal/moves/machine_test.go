package moves

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/engine"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

func machineRequest() ProposeRequest {
	return ProposeRequest{Source: plan.SourceMachine, VM: "db01", Subnet: "sn-1", MachineAddress: "192.168.10.20",
		MachineOS: "Ubuntu 22.04", MachineCores: 4, MachineMemoryMB: 8192, MachineDisksGB: []int{25, 100},
		StockImage: "ibm-ubuntu-22-04-5-minimal-amd64-1"}
}

func TestProposeMachineBuildsAnAgentPlanFromTheRequestAndCallsNoClassicAccount(t *testing.T) {
	f, d := clDeps(clServer())
	p, warns, err := d.Propose(context.Background(), machineRequest())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 0 {
		t.Fatalf("Classic was asked: %v", f.asked)
	}
	if p.SourceKind() != plan.SourceMachine || !p.IsAgent() || p.Mode != plan.ModeWarm || p.Machine == nil || p.Machine.Address != "192.168.10.20" || p.Classic != nil {
		t.Fatalf("plan %+v", p)
	}
	if p.VM.Name != "db01" || p.Target.Name != "db01" || p.Guest.Family != "linux" || p.Guest.OSSystem != "ubuntu" || p.Guest.OSVersion != "22.04" || p.Guest.Firmware != "bios" {
		t.Fatalf("plan %+v", p)
	}
	if len(p.Disks) != 2 || p.Disks[0].Role != plan.RoleBoot || p.Disks[0].SizeBytes != 25*gib || p.Disks[1].Role != plan.RoleData || p.Disks[1].CapacityGB != 100 {
		t.Fatalf("disks %+v", p.Disks)
	}
	found := false
	for _, w := range warns {
		found = found || w.Code == "plan-machine-customer-install"
	}
	if !found {
		t.Fatalf("warnings %v", warns)
	}
}

func TestProposeMachineRefusesWhatItCannotMove(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*ProposeRequest)
		code string
	}{
		"no address": {func(r *ProposeRequest) { r.MachineAddress = "" }, "plan-no-machine"},
		"no disks":   {func(r *ProposeRequest) { r.MachineDisksGB = nil }, "plan-machine-no-disks"},
		"no os":      {func(r *ProposeRequest) { r.MachineOS = ""; r.StockImage = "" }, "plan-machine-no-os"},
		"no size":    {func(r *ProposeRequest) { r.MachineCores, r.MachineMemoryMB = 0, 0 }, "plan-machine-no-size"},
		"windows to bare metal": {func(r *ProposeRequest) {
			r.MachineOS, r.StockImage, r.TargetKind = "Windows Server 2022", "", plan.TargetBareMetal
		}, "plan-agent-windows-not-built"},
		"windows": {func(r *ProposeRequest) { r.MachineOS = "Windows Server 2022"; r.StockImage = "" }, "plan-agent-windows-not-built"},
	} {
		_, d := clDeps(clServer())
		req := machineRequest()
		tc.edit(&req)
		_, _, err := d.Propose(context.Background(), req)
		r, ok := err.(help.Refusals)
		if !ok {
			t.Errorf("%s: got %v", name, err)
			continue
		}
		found := false
		for _, m := range r {
			found = found || m.Code == tc.code
		}
		if !found {
			t.Errorf("%s: want %s, got %v", name, tc.code, r)
		}
	}
}

func TestProposeMachineOntoBareMetalIsNotRefusedForItsSourceKind(t *testing.T) {
	_, d := clDeps(clServer())
	req := machineRequest()
	req.TargetKind = plan.TargetBareMetal
	_, _, err := d.Propose(context.Background(), req)
	var r help.Refusals
	errors.As(err, &r)
	for _, m := range r {
		if m.Code == "bm-source-not-vsphere" || m.Code == "plan-agent-bare-metal-target" {
			t.Fatalf("a Linux machine onto bare metal is refused for its source kind: %v", r)
		}
	}
}

func TestMachineOptionsBelongToAMachinePlan(t *testing.T) {
	_, d := clDeps(clServer())
	req := clRequest(plan.SourceClassicVSI)
	req.MachineAddress = "192.168.10.20"
	if _, _, err := d.Propose(context.Background(), req); help.CodeOf(err) != "plan-machine-option-needs-machine" {
		t.Fatalf("%v", err)
	}
}

func TestPrepareOfAMachineMoveBuildsTheAgentEngineWithNoClassicAccount(t *testing.T) {
	_, d := clDeps(clServer())
	d.NewClassic = func(classic.Config) (Classic, error) {
		t.Error("a machine move reads no Classic account")
		return nil, nil
	}
	built := false
	var got *engine.ClassicSource
	d.NewClassicEngine = func(src *engine.ClassicSource, _ vpc.Client, _ *store.FileStore) Mover {
		built, got = true, src
		return nil
	}
	if _, err := d.Prepare(context.Background(), kindPlan(plan.SourceMachine), nil); err != nil {
		t.Fatal(err)
	}
	if !built || got != nil {
		t.Fatalf("built %v source %+v", built, got)
	}
}

func TestSameMachineIsTheSameAddress(t *testing.T) {
	a := plan.Plan{Kind: plan.SourceMachine, Machine: &plan.Machine{Address: "192.168.10.20"}}
	b := plan.Plan{Kind: plan.SourceMachine, Machine: &plan.Machine{Address: "192.168.10.20"}}
	if !SameVM(a, b) || SameVM(a, plan.Plan{Kind: plan.SourceMachine, Machine: &plan.Machine{Address: "192.168.10.21"}}) || SameVM(a, plan.Plan{}) {
		t.Fatal("the same machine is the same address")
	}
	if usesNFC(a) {
		t.Fatal("a machine move holds no NFC connection")
	}
}

// the tool never logs in to a machine, so no host the operator allows is ever dialled for one, and a refusal shows the caller no
// host and no network text
func TestMachineNamesNoHostToDialAndRefusalsShowNoAddress(t *testing.T) {
	_, d := clDeps(clServer())
	dialed := false
	d.NewKVM = func(context.Context, string) (KVMHost, error) { dialed = true; return nil, nil }
	allowKVM(&d, "v2v@boot.example")
	req := machineRequest()
	req.KVMHost = "v2v@boot.example"
	_, _, err := d.Propose(context.Background(), req)
	if err == nil || dialed || strings.Contains(err.Error(), "boot.example") {
		t.Fatalf("a machine request that names a host: got %v dialed %v", err, dialed)
	}
	req = machineRequest()
	req.MachineAddress = "db01.internal.example"
	_, _, err = d.Propose(context.Background(), req)
	if help.CodeOf(err) != "plan-machine-address" || strings.Contains(err.Error(), "db01.internal.example") {
		t.Fatalf("a refused address must not be repeated back: got %v", err)
	}
}

// no key, secret or signed link that the tool holds reaches a machine plan, its record or its warnings
func TestMachinePlansCarryNoSecret(t *testing.T) {
	_, d := clDeps(clServer())
	inner := d.Getenv
	d.Getenv = func(k string) string {
		secretName := strings.Contains(k, "KEY") || strings.Contains(k, "PASSWORD") || strings.Contains(k, "TOKEN") || strings.Contains(k, "SECRET")
		if v := inner(k); v != "" || !secretName {
			return v
		}
		return "SECRET-OF-" + k + "?X-Amz-Signature=SIGSECRET"
	}
	p, warns, err := d.Propose(context.Background(), machineRequest())
	if err != nil {
		t.Fatal(err)
	}
	red, _ := json.Marshal(p.Redacted())
	all := string(red) + fmt.Sprintf("%+v", warns)
	for _, s := range []string{"SECRET-OF-", "SIGSECRET", "X-Amz-Signature", clKey} {
		if strings.Contains(all, s) {
			t.Errorf("%s is in the plan or its warnings", s)
		}
	}
}

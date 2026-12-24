package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/guestpush"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

// machineWorld is an agent world with no Classic account: a machine is moved through the agent the customer installs, and
// the tool calls no Classic API for it (spec docs/specs/2026-12-04-warm-agent.md 8.4, D369).
func newMachineWorld(t *testing.T) *agentWorld {
	t.Helper()
	a := newAgentWorld(t)
	a.e.d.Classic = nil
	return a
}

func machinePlan() plan.Plan {
	p := agentPlan()
	p.Kind = plan.SourceMachine
	p.Classic = nil
	p.VM.Name = "db01"
	p.Machine = &plan.Machine{Address: "192.168.10.20"}
	return p
}

func TestMachineMoveRunsTheAgentStepsWithNoClassicAccountNoPushAndNoPowerOffCall(t *testing.T) {
	a := newMachineWorld(t)
	a.switchoverAfter(t, 1)
	rec, err := a.run(t, machinePlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, a.calls)
	}
	if got := strings.Join(stepNames(rec), " "); got != strings.Join(agentSteps14, " ") {
		t.Fatalf("steps %s", got)
	}
	for _, call := range []string{"PushAgent", "UninstallAgent", "Describe", "ClassicPowerOff", "ClassicPowerOn", "RescueLogin", "PowerOn"} {
		if a.count(call) != 0 {
			t.Errorf("%s was called: %v", call, a.calls)
		}
	}
	mustBefore(t, a.world, "AllowAgent", "WaitAgent")
	mustBefore(t, a.world, "CutoverStop", "StopAgentReceiver")
	if rec.Agent != nil && rec.Agent.Installed {
		t.Fatalf("the tool did not install it: %+v", rec.Agent)
	}
	if rec.ClassicStop != nil {
		t.Fatalf("a machine has no Classic stop: %+v", rec.ClassicStop)
	}
	if w := rec.Warm; w == nil || w.Stop == nil || w.Stop.Method != "agent" || w.Switchover != "completed" {
		t.Fatalf("warm %+v", w)
	}
	a.agentFileGone(t)
	if left := a.vpc.leftovers(); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if !noteHas(rec, "sudo v2v-guest uninstall") {
		t.Fatalf("notes %v", rec.Notes)
	}
}

func TestMachineMoveOffersTheMoveFileToTheCustomerWhileItRuns(t *testing.T) {
	a := newMachineWorld(t)
	a.aw.onCommand = func(cmd guestlink.Command, n int) {
		if cmd.Op == guestlink.OpFirstCopy {
			d, err := a.files.AgentFile("c1")
			if err != nil || d.Install != guestpush.CustomerInstallLinux || len(d.Data) == 0 {
				t.Errorf("no file for the customer during the move: %v", err)
			}
		}
		if cmd.Op == guestlink.OpPass {
			a.request(t, "switchover")
		}
	}
	if rec, err := a.run(t, machinePlan()); err != nil {
		t.Fatalf("move: %v %+v", err, rec.Outcome)
	}
	a.agentFileGone(t)
}

func TestMachineMoveAdmitsTheMachineAddressToTheReceiverPort(t *testing.T) {
	a := newMachineWorld(t)
	a.switchoverAfter(t, 1)
	if _, err := a.run(t, machinePlan()); err != nil {
		t.Fatal(err)
	}
	if len(a.vpc.ports) != 1 || a.vpc.ports[0].from != "192.168.10.20" || a.vpc.ports[0].port != 9443 || a.vpc.ports[0].open {
		t.Fatalf("rules %+v", a.vpc.ports)
	}
}

func TestMachineMoveThatFallsBackAfterTheStopTellsTheCustomerToPowerTheMachineOn(t *testing.T) {
	a := newMachineWorld(t)
	a.switchoverAfter(t, 1)
	a.world.fail["StartInPlace"] = errors.New("virt-v2v failed")
	rec, err := a.run(t, machinePlan())
	if err == nil || rec.Outcome.Status != store.StatusFellBack {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if !hasWarningText(rec, "power it on") || !hasWarningText(rec, "db01") {
		t.Fatalf("warnings %v", rec.Warnings)
	}
	if a.count("ClassicPowerOn") != 0 || a.count("PowerOn") != 0 {
		t.Fatalf("calls %v", a.calls)
	}
}

func TestMachineMoveIsRefusedAtStepOneWithoutAMachineBlock(t *testing.T) {
	a := newMachineWorld(t)
	p := machinePlan()
	p.Machine = nil
	rec, err := a.run(t, p)
	if err == nil || rec.Outcome.FailedStep != "1-plan-check" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.count("CreateWorker") != 0 {
		t.Fatalf("calls %v", a.calls)
	}
}

func noteHas(rec store.Record, part string) bool {
	for _, n := range rec.Notes {
		if strings.Contains(n, part) {
			return true
		}
	}
	return false
}

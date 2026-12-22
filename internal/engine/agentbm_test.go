package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

// agentBMWorker is the agent move's worker with the drive, check and fetch calls of the bare metal worker: the receiver writes
// onto the devices of the server's drives.
type agentBMWorker struct {
	*fakeAgentWorker
	bm *fakeBMWorker
}

func (f *agentBMWorker) StartServer(ctx context.Context, srv worker.BMServer, key, agent []byte, disks []plan.BareMetalDisk) (worker.BMStart, error) {
	return f.bm.StartServer(ctx, srv, key, agent, disks)
}

func (f *agentBMWorker) AttachDrives(ctx context.Context, srv worker.BMServer, disks []plan.Disk, bm []plan.BareMetalDisk) (map[string]worker.Device, error) {
	return f.bm.AttachDrives(ctx, srv, disks, bm)
}

func (f *agentBMWorker) CheckDrives(ctx context.Context, srv worker.BMServer) error {
	return f.bm.CheckDrives(ctx, srv)
}

func (f *agentBMWorker) WriteHead(ctx context.Context, srv worker.BMServer) error {
	return f.bm.WriteHead(ctx, srv)
}

func (f *agentBMWorker) WriteHeadConvertingToUEFI(ctx context.Context, srv worker.BMServer) error {
	return f.bm.WriteHeadConvertingToUEFI(ctx, srv)
}

func (f *agentBMWorker) FetchUEFIPackages(ctx context.Context, devs []string, root string, facts worker.BareMetalFacts, pkgs []string, src worker.PackageSources) ([]worker.DriverPackage, error) {
	return f.bm.FetchUEFIPackages(ctx, devs, root, facts, pkgs, src)
}

func (f *agentBMWorker) DiscardPast(ctx context.Context, srv worker.BMServer, disks []plan.Disk, bm []plan.BareMetalDisk) error {
	return f.bm.DiscardPast(ctx, srv, disks, bm)
}

func (f *agentBMWorker) StopReaders(ctx context.Context, devs []string) error {
	return f.bm.StopReaders(ctx, devs)
}

func (f *agentBMWorker) DetachDrives(ctx context.Context) error { return f.bm.DetachDrives(ctx) }

func (f *agentBMWorker) StopAgent(ctx context.Context, srv worker.BMServer) error {
	return f.bm.StopAgent(ctx, srv)
}

func (f *agentBMWorker) BareMetalCheck(ctx context.Context, devs []string, root string, pkgs []string, src worker.PackageSources) (worker.BareMetalFacts, error) {
	return f.bm.BareMetalCheck(ctx, devs, root, pkgs, src)
}

func (f *agentBMWorker) FetchDriverPackages(ctx context.Context, devs []string, root string, facts worker.BareMetalFacts, pkgs []string, mode string, src worker.PackageSources) ([]worker.DriverPackage, error) {
	return f.bm.FetchDriverPackages(ctx, devs, root, facts, pkgs, mode, src)
}

func (f *agentBMWorker) FixGuest(ctx context.Context, dev string, fix worker.GuestFix) ([]help.Message, error) {
	return f.bm.FixGuest(ctx, dev, fix)
}

// agentBMWorld is an agent world whose engine can also move onto a bare metal server.
type agentBMWorld struct {
	*agentWorld
	bm *fakeBareMetal
	bw *fakeBMWorker
}

func newAgentBMWorld(t *testing.T) *agentBMWorld {
	t.Helper()
	a := newAgentWorld(t)
	bw := newFakeBMWorker(a.world)
	bm := newFakeBareMetal(a.world)
	// the server has the two disks of the plan: the fake bare metal server has two drives
	a.api.server.Disks = []classic.Disk{{Device: "0", SizeBytes: 30 * gib}, {Device: "1", SizeBytes: 2 * gib}, {Device: "3", SizeBytes: 64 << 20, Metadata: true}}
	d := &a.e.d
	d.BareMetal = bm
	d.Agent = []byte("agent-binary")
	d.NewRSAKey = func() (worker.KeyPair, error) { return bmWarmKey() }
	wk := &agentBMWorker{fakeAgentWorker: a.aw, bm: bw}
	d.Dial = func(string, worker.KeyPair) Worker { return wk }
	d.HostKey = func(ctx context.Context, addr string) (string, error) {
		if a.count("RestartBareMetal") == 0 {
			return "SHA256:stock-image", nil
		}
		return "SHA256:the-guest", nil
	}
	d.BareMetalConsole = func(ctx context.Context, id string) (BMConsole, error) {
		if err := a.log("ConsoleOpen"); err != nil {
			return nil, err
		}
		return &fakeConsole{w: a.world, out: "ionic 0000:41:00.0 eth0\nweb01 login: "}, nil
	}
	return &agentBMWorld{agentWorld: a, bm: bm, bw: bw}
}

// agentBMPlan is a Classic virtual server moved by its agent onto a bare metal server: its boot disk on the boot drive and its first
// data disk on a second drive.
func agentBMPlan() plan.Plan {
	p := agentPlan()
	p.Disks = p.Disks[:2]
	p.Guest = plan.Guest{Family: "linux", OS: "Ubuntu", OSSystem: "ubuntu", OSVersion: "24.04", Firmware: "efi"}
	p.Target.Kind = plan.TargetBareMetal
	p.Target.Profile = "mx3d-metal-24x192"
	p.Target.StockImage = bmStockImage
	p.Target.BareMetal = &plan.BareMetalTarget{Disks: []plan.BareMetalDisk{{Disk: "device-0", Drive: 0, DriveGB: 480}, {Disk: "device-1", Drive: 1, DriveGB: 7680}}}
	return p
}

var agentBMSteps12 = []string{"1-plan-check", "2-bm-order", "3-bm-ram", "5-install-agent", "6-agent-first-copy", "7-agent-stream", "8-agent-catch-up",
	"9-final-pass-requested", "10-convert", "12-bm-restart", "13-confirm", "14-finish"}

func TestAnAgentMoveOntoABareMetalServerRunsTheJoinedSteps(t *testing.T) {
	a := newAgentBMWorld(t)
	a.switchoverAfter(t, 1)
	rec, err := a.run(t, agentBMPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, a.calls)
	}
	if got := strings.Join(stepNames(rec), " "); got != strings.Join(agentBMSteps12, " ") {
		t.Fatalf("steps %s", got)
	}
	for _, order := range [][2]string{
		{"CreateBareMetal", "StartServer"}, {"StartServer", "AttachDrives"}, {"AttachDrives", "StartAgentReceiver"},
		{"StartAgentReceiver", "AllowAgent"}, {"AllowAgent", "PushAgent"}, {"PushAgent", "WaitAgent"},
		{"WaitAgent", "DiscardPast"}, {"DiscardPast", "AgentStart:first-copy"},
		{"AgentStart:first-copy", "BareMetalCheck"}, {"BareMetalCheck", "AgentStart:pass"},
		{"AgentStart:pass", "CutoverStop"}, {"CutoverStop", "StopAgentReceiver"}, {"StopAgentReceiver", "WriteHead"},
		{"WriteHead", "RestartBareMetal"},
	} {
		if a.count(order[0]) == 0 || a.count(order[1]) == 0 {
			t.Fatalf("%s or %s never happened: %v", order[0], order[1], a.calls)
		}
		mustBefore(t, a.world, order[0], order[1])
	}
	for _, call := range []string{"CreateWorkerVolume", "CreateVolume", "AttachVolume", "CreateTarget", "ClassicStartRescue", "UninstallAgent"} {
		if a.count(call) != 0 {
			t.Errorf("%s was called: %v", call, a.calls)
		}
	}
	if len(a.aw.jobs) != 1 {
		t.Fatalf("receivers %+v", a.aw.jobs)
	}
	job := a.aw.jobs[0]
	if !job.KeepTails || len(job.Disks) != 2 || job.Disks[0].Device != "bmd0" || job.Disks[1].Device != "bmd1" {
		t.Fatalf("receiver %+v", job)
	}
	for _, d := range job.Disks {
		if d.SkipZeros {
			t.Errorf("%s skips zeros: a drive holds the stock image or an earlier guest, so every zero range is written", d.Device)
		}
	}
	if a.api.state() != classic.PowerOff {
		t.Errorf("the source was left %v", a.api.state())
	}
	if rec.BareMetal == nil || rec.BareMetal.ServerID == "" {
		t.Errorf("no bare metal record: %+v", rec.BareMetal)
	}
	if left := a.vpc.leftovers(); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestTheAgentBareMetalStepSetHasUniqueNumbersAndItsOwnRegistrations(t *testing.T) {
	seen := map[string]string{}
	for _, step := range agentBMSteps.order {
		number, _, _ := strings.Cut(step, "-")
		if _, err := strconv.Atoi(number); err != nil {
			t.Errorf("%s has no number", step)
		}
		if other, dup := seen[number]; dup {
			t.Errorf("%s and %s share the number %s", other, step, number)
		}
		seen[number] = step
	}
	if strings.Join(agentBMSteps.order, " ") != strings.Join(agentBMSteps12, " ") {
		t.Errorf("steps %v", agentBMSteps.order)
	}
	for step := range agentBMSteps.fallback {
		if agentBMSteps.index(step) < 0 {
			t.Errorf("%s falls back but is not a step of the set", step)
		}
	}
	if agentBMSteps.index(agentBMSteps.finish) < 0 || agentBMSteps.index(agentBMSteps.confirm) < 0 {
		t.Error("the finish and confirm steps are in the set")
	}
}

func TestAnAgentRecordOntoBareMetalUsesTheAgentBareMetalStepSetAndTidiesWithTheAgent(t *testing.T) {
	rec := store.Record{Plan: agentBMPlan(), Warm: &store.Warm{}}
	if stepSetOf(rec) != agentBMSteps {
		t.Fatal("an agent record onto bare metal has the joined steps")
	}
	a := newAgentBMWorld(t)
	r := a.e.restore(context.Background(), rec, Options{})
	if r.sd != agentBMSteps || !r.agent() || !r.bareMetal() || r.warm() {
		t.Fatalf("restored as %v: agent %v bare metal %v", r.sd.order, r.agent(), r.bareMetal())
	}
}

func TestAnAgentMoveOntoBareMetalThatFailsItsFirstCopyDeletesTheServerAndLeavesTheSourceRunning(t *testing.T) {
	a := newAgentBMWorld(t)
	a.aw.failOp[guestlink.OpFirstCopy] = "the disk cannot be read"
	rec, err := a.run(t, agentBMPlan())
	if err == nil || rec.Outcome.FailedStep != "6-agent-first-copy" || rec.Outcome.Status == store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.api.state() != classic.PowerOn || a.count("ClassicPowerOff") != 0 || a.count("ClassicPowerOn") != 0 {
		t.Fatalf("the source was touched: %v %v", a.api.state(), a.calls)
	}
	if a.count("DeleteBareMetal") == 0 || a.count("StopBareMetal") != 0 {
		t.Fatalf("the server a move never started the guest on is deleted at once: %v", a.calls)
	}
	if a.aw.stops != 1 {
		t.Errorf("the receiver was stopped %d times", a.aw.stops)
	}
	a.agentFileGone(t)
}

func TestAnAgentMoveOntoBareMetalThatFailsItsRestartStopsAndKeepsTheServerAndPowersTheSourceOn(t *testing.T) {
	a := newAgentBMWorld(t)
	a.switchoverAfter(t, 1)
	a.bw.drivesErr = nil
	a.world.fail["RestartBareMetal"] = fmt.Errorf("the controller refused")
	rec, err := a.run(t, agentBMPlan())
	if err == nil || rec.Outcome.FailedStep != "12-bm-restart" || rec.Outcome.Status != store.StatusFellBack {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	mustBefore(t, a.world, "StopBareMetal", "ClassicPowerOn")
	if a.count("DeleteBareMetal") != 0 {
		t.Errorf("a server that could have run the guest is kept for diagnosis: %v", a.calls)
	}
	if a.api.state() != classic.PowerOn {
		t.Errorf("the source is %v", a.api.state())
	}
	if len(a.uninstalls) != 1 || a.uninstalls[0].power != "on" {
		t.Errorf("the agent did not come off the source that runs again: %+v", a.uninstalls)
	}
	a.agentFileGone(t)
}

func TestAnAgentMoveOntoBareMetalDoesNotReplaceALostWorker(t *testing.T) {
	a := newAgentBMWorld(t)
	a.loseWorker(t, 1)
	rec, err := a.run(t, agentBMPlan())
	if err == nil || rec.Outcome.Status == store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.count("CreateWorker") != 1 {
		t.Fatalf("a worker was replaced on a bare metal move: %d made", a.count("CreateWorker"))
	}
}

func TestAnAgentMoveOntoBareMetalFetchesTheDriverAgainWhenTheKernelChangedBeforeTheStop(t *testing.T) {
	a := newAgentBMWorld(t)
	a.bw.facts = bmNoIonic("6.8.0-40-generic")
	a.bw.pkgs = []worker.DriverPackage{{Name: "linux-modules-extra", Version: "1", File: "a.deb"}}
	a.bw.onFix = func() { a.bw.facts.HasIonic = true }
	a.aw.onCommand = func(cmd guestlink.Command, k int) {
		if cmd.Op == guestlink.OpPass && k == 1 {
			a.request(t, "switchover")
			a.bw.mu.Lock()
			a.bw.facts = bmNoIonic("6.8.0-45-generic")
			a.bw.mu.Unlock()
		}
	}
	rec, err := a.run(t, agentBMPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v", err, rec.Outcome)
	}
	if a.count("FetchDriverPackages") != 2 {
		t.Fatalf("want a fetch for each kernel: %v", a.calls)
	}
	if lastCall(a.world, "FetchDriverPackages") > a.index("CutoverStop") {
		t.Fatalf("the fetch for the new kernel must come before the stop: %v", a.calls)
	}
	if rec.BareMetal == nil || rec.BareMetal.Kernel != "6.8.0-45-generic" {
		t.Fatalf("record %+v", rec.BareMetal)
	}
}

func TestAnAgentMoveOntoBareMetalOfAWindowsGuestIsStillRefused(t *testing.T) {
	a := newAgentBMWorld(t)
	p := agentBMPlan()
	p.Guest = plan.Guest{Family: "windows", OSSystem: "windows-server", Firmware: "efi"}
	_, err := a.run(t, p)
	if !refusedWith(err, "plan-agent-bare-metal-target") || a.count("CreateBareMetal") != 0 {
		t.Fatalf("%v", err)
	}
}

// lastCall is the index of the last call with exactly this name, or -1.
func lastCall(w *world, call string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := len(w.calls) - 1; i >= 0; i-- {
		if w.calls[i] == call {
			return i
		}
	}
	return -1
}

func TestAnAgentMoveOntoBareMetalWhoseServerRestartedEndsTheMoveWithTheSourceRunning(t *testing.T) {
	a := newAgentBMWorld(t)
	a.aw.onCommand = func(cmd guestlink.Command, k int) {
		if cmd.Op == guestlink.OpPass && k == 1 {
			// the server restarted: the worker's connections to its drives are gone, and the pass fails
			a.bw.mu.Lock()
			a.bw.drivesErr = worker.ErrServerUnreachable
			a.bw.mu.Unlock()
			a.aw.amu.Lock()
			a.aw.failOp[guestlink.OpPass] = "write /dev/bmd0: input/output error"
			a.aw.amu.Unlock()
		}
	}
	rec, err := a.run(t, agentBMPlan())
	if help.CodeOf(err) != "bm-server-lost-copying" || rec.Outcome.FailedStep != "7-agent-stream" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.api.state() != classic.PowerOn || a.count("ClassicPowerOff") != 0 || a.count("CutoverStop") != 0 {
		t.Fatalf("the source was touched: %v", a.calls)
	}
	if a.count("DeleteBareMetal") == 0 {
		t.Errorf("the server was not deleted: %v", a.calls)
	}
}

func TestAMachineMovesOntoABareMetalServerWithNoClassicCallAndTheCustomersInstall(t *testing.T) {
	a := newAgentBMWorld(t)
	a.e.d.Classic = nil
	a.switchoverAfter(t, 1)
	p := agentBMPlan()
	p.Kind, p.Classic, p.VM.Name = plan.SourceMachine, nil, "db01"
	p.Machine = &plan.Machine{Address: "192.168.10.20"}
	rec, err := a.run(t, p)
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, a.calls)
	}
	for _, call := range []string{"PushAgent", "UninstallAgent", "ClassicPowerOff", "ClassicPowerOn", "CreateVolume", "AttachVolume"} {
		if a.count(call) != 0 {
			t.Errorf("%s was called: %v", call, a.calls)
		}
	}
	mustBefore(t, a.world, "CutoverStop", "StopAgentReceiver")
	mustBefore(t, a.world, "StopAgentReceiver", "WriteHead")
	if !noteHas(rec, "sudo v2v-guest uninstall") {
		t.Fatalf("notes %v", rec.Notes)
	}
}

func TestAClassicBareMetalServerMovesOntoABareMetalServerThroughItsAgent(t *testing.T) {
	a := newAgentBMWorld(t)
	a.api.server.Kind = classic.BareMetal
	a.switchoverAfter(t, 1)
	p := agentBMPlan()
	p.Kind = plan.SourceClassicBM
	rec, err := a.run(t, p)
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, a.calls)
	}
	if a.api.state() != classic.PowerOff {
		t.Errorf("the source was left %v", a.api.state())
	}
}

// reusedAgentBMWorld is an agent world with a stopped server that the plan reuses, as the standing server of the lab is.
func reusedAgentBMWorld(t *testing.T) (*agentBMWorld, plan.Plan) {
	t.Helper()
	a := newAgentBMWorld(t)
	a.bm.seed(reusedName, "10.250.0.50", "stopped")
	p := agentBMPlan()
	p.Target.BareMetal.ReuseServer = reusedName
	return a, p
}

func agentReusedStillThere(t *testing.T, a *agentBMWorld, status string) {
	t.Helper()
	if a.count("DeleteBareMetal") != 0 {
		t.Fatalf("the tool deleted a server it did not order: %v", a.calls)
	}
	s, err := a.bm.server(reusedID)
	if err != nil || s.status != status {
		t.Fatalf("the reused server is %+v (%v), want %s", s, err, status)
	}
}

func TestAnAgentMoveOntoAReusedServerReinitializesItOnceAndKeepsIt(t *testing.T) {
	a, p := reusedAgentBMWorld(t)
	a.switchoverAfter(t, 1)
	rec, err := a.run(t, p)
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, a.calls)
	}
	if a.count("CreateBareMetal") != 0 || a.count("ReinitializeBareMetal") != 1 {
		t.Fatalf("calls %v", a.calls)
	}
	agentReusedStillThere(t, a, "running")
}

func TestAnAgentMoveOntoAReusedServerThatFailsItsFirstCopyNeverDeletesTheServer(t *testing.T) {
	a, p := reusedAgentBMWorld(t)
	a.aw.failOp[guestlink.OpFirstCopy] = "the disk cannot be read"
	rec, err := a.run(t, p)
	if err == nil || rec.Outcome.FailedStep != "6-agent-first-copy" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.api.state() != classic.PowerOn {
		t.Errorf("the source is %v", a.api.state())
	}
	agentReusedStillThere(t, a, "stopped")
}

func TestAnAgentMoveOntoAReusedServerThatStopsAnsweringStopsAndLeavesItAndKeepsTheSourceRunning(t *testing.T) {
	a, p := reusedAgentBMWorld(t)
	a.aw.onCommand = func(cmd guestlink.Command, k int) {
		if cmd.Op == guestlink.OpPass && k == 1 {
			a.bw.mu.Lock()
			a.bw.drivesErr = worker.ErrServerUnreachable
			a.bw.mu.Unlock()
			a.aw.amu.Lock()
			a.aw.failOp[guestlink.OpPass] = "write /dev/bmd0: input/output error"
			a.aw.amu.Unlock()
		}
	}
	rec, err := a.run(t, p)
	if help.CodeOf(err) != "bm-server-lost-copying" || rec.Outcome.FailedStep != "7-agent-stream" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if a.api.state() != classic.PowerOn || a.count("ClassicPowerOff") != 0 {
		t.Fatalf("the source was touched: %v", a.calls)
	}
	agentReusedStillThere(t, a, "stopped")
}

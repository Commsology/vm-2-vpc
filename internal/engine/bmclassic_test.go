package engine

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/rescue"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

// bmClassicWorker is a worker that reaches a bare metal server's drives and reads a Classic server's disks from its rescue
// system, as the real session does.
type bmClassicWorker struct {
	*fakeBMWorker
	cw *fakeClassicWorker
}

func (b *bmClassicWorker) DialThrough(ctx context.Context, addr string) (net.Conn, error) {
	return b.cw.DialThrough(ctx, addr)
}
func (b *bmClassicWorker) ClassicPrepare(ctx context.Context, key []byte, hostKey string) error {
	return b.cw.ClassicPrepare(ctx, key, hostKey)
}
func (b *bmClassicWorker) ClassicAttach(ctx context.Context, srv worker.ClassicServer, drives []worker.ClassicDrive) ([]string, error) {
	return b.cw.ClassicAttach(ctx, srv, drives)
}
func (b *bmClassicWorker) ClassicDetach(ctx context.Context, srv worker.ClassicServer) error {
	return b.cw.ClassicDetach(ctx, srv)
}
func (b *bmClassicWorker) StartClassicFetch(ctx context.Context, f worker.ClassicFetch) error {
	return b.cw.StartClassicFetch(ctx, f)
}
func (b *bmClassicWorker) ClassicStatus(ctx context.Context) (worker.ClassicStatus, error) {
	return b.cw.ClassicStatus(ctx)
}
func (b *bmClassicWorker) BootLayout(ctx context.Context, dev string) (string, error) {
	return b.cw.BootLayout(ctx, dev)
}

func (b *bmClassicWorker) EFIOnlyBoot(ctx context.Context, dev string) (bool, error) {
	return b.cw.EFIOnlyBoot(ctx, dev)
}

func (b *bmClassicWorker) StopClassicFetch(ctx context.Context) error {
	return b.cw.StopClassicFetch(ctx)
}

// bmClassicPlan is a Classic server of the given kind moved onto a bare metal server: its BIOS guest converted to UEFI, the
// boot disk on the boot drive and the data disk on a second drive, mapped by disk name.
func bmClassicPlan(kind string) plan.Plan {
	p := clTestPlan()
	p.Kind = kind
	p.Disks = p.Disks[:2]
	p.Guest = plan.Guest{Family: "linux", OS: "Ubuntu", OSSystem: "ubuntu", OSVersion: "24.04", Firmware: "bios"}
	p.Target.Kind = plan.TargetBareMetal
	p.Target.Profile = "mx3d-metal-24x192"
	p.Target.StockImage = bmStockImage
	p.Target.IP = "10.250.0.50"
	p.Target.BareMetal = &plan.BareMetalTarget{BiosToUEFI: plan.BiosConvert, Disks: []plan.BareMetalDisk{{Disk: "device-0", Drive: 0, DriveGB: 480}, {Disk: "device-1", Drive: 1, DriveGB: 7680}}}
	return p
}

type bmClassicWorld struct {
	*bmWorld
	cw     *fakeClassicWorker
	api    *fakeClassicAPI
	logins []rescue.Config
}

// newBMClassicWorld is a bare metal world whose engine has no vCenter, so any call to a source would panic, a Classic account
// whose server runs, and a worker that can also read the server's disks from its rescue system.
func newBMClassicWorld(t *testing.T) (*bmClassicWorld, *Engine) {
	t.Helper()
	w, e := newBMWorld(t)
	cw := &fakeClassicWorker{fakeWorker: w.bw.fakeWorker}
	srv := clServer()
	srv.Disks = []classic.Disk{srv.Disks[0], srv.Disks[1], srv.Disks[3]}
	api := &fakeClassicAPI{w: w.world, server: srv, offAfter: 1, errs: map[string]error{}, password: clTestPassword}
	c := &bmClassicWorld{bmWorld: w, cw: cw, api: api}
	bw := &bmClassicWorker{fakeBMWorker: w.bw, cw: cw}
	e.d.Source = nil
	// the new server's subnet is outside the address blocks Classic keeps, which the plan check refuses
	w.vpc.subnet.CIDR = "10.250.0.0/24"
	e.d.Dial = func(ip string, kp worker.KeyPair) Worker { return bw }
	e.d.Classic = &ClassicSource{API: api, AllowRescue: true, Login: func(ctx context.Context, cfg rescue.Config) (rescue.Result, error) {
		w.log("RescueLogin")
		c.logins = append(c.logins, cfg)
		return rescue.Result{HostKey: "10.118.0.10 ssh-ed25519 AAAAhostkey", Disks: []rescue.Disk{{Path: "/dev/xvda", SizeBytes: 30 * gib}, {Path: "/dev/xvdb", SizeBytes: 2 * gib}, {Path: "/dev/xvdi", SizeBytes: 64 << 20}}}, nil
	}}
	e.d.Timeouts.SourceStop = 40 * time.Millisecond
	e.d.Timeouts.Rescue = time.Second
	// the booted server reads as UEFI once the fixes ran, as a BIOS guest does after its conversion
	w.bw.facts = biosFacts()
	w.bw.uefiPkgs = uefiDebs
	booted := w.bw.facts
	booted.EFI = "fallback"
	w.bw.onFix = func() { w.bw.facts = booted }
	return c, e
}

const bmClassicStepNames = "1-plan-check 2-bm-order 3-bm-ram 4-stop-source 5-rescue-login 6-fetch 7-bm-check 8-bm-convert 9-bm-restart 10-bm-confirm 11-bm-finish"

func TestAClassicServerMovesOntoBareMetalOrderingTheServerThenReadingFromRescueOntoTheDrives(t *testing.T) {
	for _, kind := range []string{plan.SourceClassicVSI, plan.SourceClassicBM} {
		c, e := newBMClassicWorld(t)
		p := bmClassicPlan(kind)
		if kind == plan.SourceClassicBM {
			c.api.server.Kind = classic.BareMetal
		}
		rec, err := e.Move(context.Background(), p, Options{})
		if err != nil || rec.Outcome.Status != store.StatusSucceeded {
			t.Fatalf("%s: %v %+v\ncalls: %v", kind, err, rec.Outcome, c.calls)
		}
		if got := strings.Join(stepNames(rec), " "); got != bmClassicStepNames {
			t.Fatalf("%s: steps %q, want %q", kind, got, bmClassicStepNames)
		}
		// no vCenter, no volume and no virtual server; the worker holds the reader the fetch runs
		for _, call := range []string{"Describe", "Prepare", "CreateStockInstance", "CreateTarget", "AttachVolume", "StartReader"} {
			if c.count(call) != 0 {
				t.Errorf("%s: a Classic move onto bare metal called %s: %v", kind, call, c.calls)
			}
		}
		// the Classic server runs until the bare metal server is up and its drives are attached: it bills from its order
		mustBefore(t, c.world, "CreateBareMetal", "ClassicStartRescue")
		mustBefore(t, c.world, "AttachDrives", "ClassicStartRescue")
		mustBefore(t, c.world, "ClassicStartRescue", "RescueLogin")
		mustBefore(t, c.world, "RescueLogin", "ClassicAttach")
		mustBefore(t, c.world, "ClassicAttach", "StartClassicFetch")
		mustBefore(t, c.world, "StartClassicFetch", "ClassicDetach")
		mustBefore(t, c.world, "ClassicDetach", "BareMetalCheck")
		mustBefore(t, c.world, "BareMetalCheck", "UEFIHead")
		mustBefore(t, c.world, "UEFIHead", "RestartBareMetal")
		// the fetch writes every gap of each disk onto its drive, the data disk too
		f := c.cw.fetched()
		if len(f) != 1 || len(f[0].Pairs) != 2 || f[0].Pairs[0].Target != "bmd0" || f[0].Pairs[1].Target != "bmd1" {
			t.Fatalf("%s: fetches %+v", kind, f)
		}
		for _, pair := range f[0].Pairs {
			if !pair.WholeDrive {
				t.Errorf("%s: the pair %+v does not write the whole drive", kind, pair)
			}
		}
		// only the boot disk may be made smaller, and the BIOS guest that is converted keeps room for the EFI partition
		if p := f[0].Pairs; !p[0].ShrinkToDrive || !p[0].EFIRoom || p[1].ShrinkToDrive || p[1].EFIRoom {
			t.Errorf("%s: shrink flags %+v", kind, p)
		}
		if len(c.logins) != 1 {
			t.Errorf("%s: %d rescue logins", kind, len(c.logins))
		}
		// the moved server's answer ends the move, then the Classic server is powered off so two copies never run (5 December)
		lastOff, probed := -1, c.index("Probe:10.250.0.50:22")
		for i, call := range c.calls {
			if call == "ClassicPowerOff" {
				lastOff = i
			}
		}
		if probed < 0 || lastOff < probed {
			t.Errorf("%s: the Classic server was not powered off after the new server answered: %v", kind, c.calls)
		}
		if c.api.state() != classic.PowerOff {
			t.Errorf("%s: the Classic server is %v after the move", kind, c.api.state())
		}
		if got := c.bm.serverNames(); len(got) != 1 || got[0] != bmServerName {
			t.Errorf("%s: servers left %v", kind, got)
		}
		if left := c.vpc.leftovers(); len(left) != 0 {
			t.Errorf("%s: left behind: %v", kind, left)
		}
	}
}

// The Classic server is read from rescue and stopped only after the bare metal server is ready, so a failure before the
// stop leaves it alone.
func TestAClassicMoveOntoBareMetalThatFailsBeforeTheStopNeverTouchesTheClassicServer(t *testing.T) {
	c, e := newBMClassicWorld(t)
	c.fail["StartServer"] = errors.New("the server did not start")
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err == nil || rec.Outcome.Status != store.StatusFailed {
		t.Fatalf("err %v, outcome %+v", err, rec.Outcome)
	}
	for _, call := range []string{"ClassicStartRescue", "ClassicPowerOff", "ClassicEndRescue", "ClassicPowerOn"} {
		if c.count(call) != 0 {
			t.Fatalf("the Classic server was touched (%s): %v", call, c.calls)
		}
	}
	if got := c.bm.serverNames(); len(got) != 0 {
		t.Fatalf("servers left %v", got)
	}
}

// A failure of the fetch: the drives and the agent come off the worker while the server is still in rescue, the new server is
// deleted (it never ran the guest), and only then does rescue end and the Classic server boot its own system.
func TestAClassicMoveOntoBareMetalThatFailsItsFetchDeletesTheServerAndEndsRescue(t *testing.T) {
	c, e := newBMClassicWorld(t)
	c.cw.statuses = []worker.ClassicStatus{{OVAStatus: worker.OVAStatus{Done: true, ExitCode: 6, Tail: "could not write"}}}
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err == nil || rec.Outcome.FailedStep != "6-fetch" || rec.Outcome.Status != store.StatusFellBack {
		t.Fatalf("err %v, outcome %+v", err, rec.Outcome)
	}
	if c.count("DeleteBareMetal") != 1 || c.count("RestartBareMetal") != 0 || len(c.bm.serverNames()) != 0 {
		t.Fatalf("calls %v", c.calls)
	}
	mustBefore(t, c.world, "ClassicDetach", "ClassicEndRescue")
	mustBefore(t, c.world, "DeleteBareMetal", "ClassicEndRescue")
	if c.api.rescuing() || c.api.state() != classic.PowerOn || c.count("ClassicPowerOn") != 0 {
		t.Fatalf("the Classic server did not boot its own system: %v", c.calls)
	}
	if c.count("WriteHead") != 0 || c.count("UEFIHead") != 0 || c.count("StartInPlace") != 0 {
		t.Fatalf("the drives were converted after a failed fetch: %v", c.calls)
	}
}

// A failure at the confirm step: the guest has run on the server, so it is stopped and kept, and it is stopped before rescue
// ends, so two copies never run.
func TestAClassicMoveOntoBareMetalThatFailsItsConfirmStopsTheServerBeforeRescueEnds(t *testing.T) {
	c, e := newBMClassicWorld(t)
	c.probeErr = errors.New("no answer")
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err == nil || rec.Outcome.FailedStep != "10-bm-confirm" || rec.Outcome.Status != store.StatusFellBack {
		t.Fatalf("err %v, outcome %+v", err, rec.Outcome)
	}
	mustBefore(t, c.world, "StopBareMetal", "ClassicEndRescue")
	if c.api.rescuing() || c.api.state() != classic.PowerOn || c.count("ClassicPowerOff") != 0 {
		t.Fatalf("the Classic server did not boot its own system: %v", c.calls)
	}
	if got := c.bm.serverNames(); len(got) != 1 {
		t.Fatalf("the failed server was not kept: %v", got)
	}
}

// A Classic server that was off is left off by a fall-back.
func TestAClassicServerThatWasOffIsLeftOffWhenAMoveOntoBareMetalFallsBack(t *testing.T) {
	c, e := newBMClassicWorld(t)
	c.api.server.PowerState = classic.PowerOff
	c.cw.statuses = []worker.ClassicStatus{{OVAStatus: worker.OVAStatus{Done: true, ExitCode: 6, Tail: "x"}}}
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err == nil || rec.Outcome.Status != store.StatusFellBack {
		t.Fatalf("err %v, outcome %+v", err, rec.Outcome)
	}
	if c.api.state() != classic.PowerOff || c.api.rescuing() {
		t.Fatalf("state %v rescuing %v", c.api.state(), c.api.rescuing())
	}
}

// The BM server restarts while the fetch runs (the stock image restarts it): the fetch runs again onto the reattached drives
// from the same attached Classic disks, which were not detached between the two tries.
func TestAClassicFetchRunsAgainOnTheNewDrivesAfterTheServerRestartedWithoutDetachingTheClassicDisks(t *testing.T) {
	c, e := newBMClassicWorld(t)
	tries := 0
	c.cw.onStart = func() {
		tries++
		if tries == 1 {
			c.cw.statuses = []worker.ClassicStatus{{OVAStatus: worker.OVAStatus{Done: true, ExitCode: 6, Tail: "the target cannot be written"}}}
			c.bw.drivesErr = worker.ErrServerUnreachable
		} else {
			c.cw.statuses = nil
		}
	}
	c.bw.onCheckDrives = func() { c.bw.drivesErr = nil }
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v\n%v", err, rec.Outcome, c.calls)
	}
	if len(c.cw.fetched()) != 2 || c.count("ClassicAttach") != 1 {
		t.Fatalf("fetches %d, attaches %d: %v", len(c.cw.fetched()), c.count("ClassicAttach"), c.calls)
	}
}

// A record of this move has a step set of its own, and a move interrupted at the fetch is ended by the bare metal rules: the
// new server is deleted and the Classic server is put back.
func TestTheStepSetOfAClassicBareMetalRecordIsItsOwn(t *testing.T) {
	for _, kind := range []string{plan.SourceClassicVSI, plan.SourceClassicBM} {
		got := stepSetOf(store.Record{Plan: bmClassicPlan(kind)})
		if got == bmColdSteps || got == classicSteps || got.index(stepBMStop) < 0 || got.index(stepClassicLogin) < got.index(stepBMStop) || got.index(stepBMFetch) < got.index(stepClassicLogin) {
			t.Fatalf("%s: step set %v", kind, got.order)
		}
		if !got.fallback[stepBMStop] || !got.fallback[stepClassicLogin] || !got.fallback[stepBMFetch] || !got.fallback[stepBMRestart] || got.fallback[stepBMOrder] || got.fallback[stepBMRAM] {
			t.Fatalf("%s: fall-back steps %v", kind, got.fallback)
		}
	}
}

// A control process that stops while the Classic disks are read leaves a record only: the next process deletes the new server
// and ends rescue, as the bare metal rules end any cold move (the Classic rules would not delete the server).
func TestAClassicBareMetalMoveStoppedDuringTheFetchIsTidiedOnResumeAndRescueEnded(t *testing.T) {
	c, e := newBMClassicWorld(t)
	rec, err := e.Move(context.Background(), bmClassicPlan(plan.SourceClassicVSI), Options{})
	if err != nil {
		t.Fatal(err)
	}
	const steps = 6 // stopped in the fetch
	rec.Outcome = store.Outcome{Status: store.StatusRunning}
	rec.Steps = rec.Steps[:steps]
	rec.Step = rec.Steps[steps-1].Name
	rec.Steps[steps-1].End = time.Time{}
	for i := range rec.Ledger.Entries {
		rec.Ledger.Entries[i].State = store.EntryCreated
	}
	c.vpc.mu.Lock()
	c.vpc.insts["inst-worker"] = &finst{id: "inst-worker", name: "v2v-t-r1-worker", kind: "worker"}
	c.vpc.mu.Unlock()
	for i, en := range rec.Ledger.Entries {
		if en.Type == "instance" {
			rec.Ledger.Entries[i].ID = "inst-worker"
		}
	}
	if err := c.st.SaveRecord(rec); err != nil {
		t.Fatal(err)
	}
	endsBefore := c.count("ClassicEndRescue")
	got, err := e.Resume(context.Background(), rec.ID, Options{})
	if got.Outcome.ErrorCode != "bm-move-interrupted" || got.Outcome.Status != store.StatusFellBack {
		t.Fatalf("err %v, outcome %+v", err, got.Outcome)
	}
	if servers := c.bm.serverNames(); len(servers) != 0 {
		t.Fatalf("servers left %v", servers)
	}
	if c.count("ClassicEndRescue") != endsBefore+1 {
		t.Fatalf("rescue was not ended: %v", c.calls)
	}
	if left := c.vpc.leftovers(); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// An EFI guest, or a BIOS guest that is not converted, adds no EFI partition, so the drive keeps no room for one.
func TestAClassicFetchKeepsEFIRoomOnlyWhenTheConversionAddsAPartition(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*plan.Plan)
		want bool
	}{
		"bios guest, converted": {func(p *plan.Plan) {}, true},
		"efi guest":             {func(p *plan.Plan) { p.Guest.Firmware = "efi" }, false},
		"bios guest, refused":   {func(p *plan.Plan) { p.Target.BareMetal.BiosToUEFI = plan.BiosRefuse }, false},
	} {
		p := bmClassicPlan(plan.SourceClassicVSI)
		tc.edit(&p)
		r := &run{sd: bmClassicSteps, targets: map[string]worker.Device{"device-0": {Name: "bmd0"}, "device-1": {Name: "bmd1"}}}
		f, _ := r.classicFetch(p)
		if got := f.Pairs[0]; !got.ShrinkToDrive || got.EFIRoom != tc.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

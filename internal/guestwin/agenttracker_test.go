package guestwin

import (
	"reflect"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestagent"
	"github.com/neil1taylor/vm-2-vpc/internal/guesttrack"
)

var _ guestagent.Tracker = (*AgentTracker)(nil)

// planDisks are the agent's disks in plan order: physical drive 2 first, then drive 0.
func planDisks() []guesttrack.Disk {
	return []guesttrack.Disk{{Name: DiskName(2), Size: 10 * blk}, {Name: DiskName(0), Size: 10 * blk}}
}

func twoDiskRig(t *testing.T) *rig {
	r := newRig(t)
	r.cfg.Disks = []DiskInfo{{Number: 0, Size: 10 * blk}, {Number: 2, Size: 10 * blk}}
	return r
}

func TestTheAgentTrackerNumbersDisksInPlanOrderNotDriveOrder(t *testing.T) {
	r := twoDiskRig(t)
	at, err := NewAgentTracker(r.open(), planDisks())
	if err != nil {
		t.Fatal(err)
	}
	r.emit(write(500, 2, 3*blk, blk)) // a write to drive 2, which is plan disk 0
	p, err := at.Pass(0)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := at.Changed(p, 0); !reflect.DeepEqual(got, []guesttrack.Range{{Block: 3, Count: 1}}) {
		t.Fatalf("plan disk 0 is drive 2: %v", got)
	}
	if got, _ := at.Changed(p, 1); len(got) != 0 {
		t.Fatalf("plan disk 1 is drive 0, which was not written: %v", got)
	}
}

func TestTheAgentTrackerRefusesADiskItDoesNotTrack(t *testing.T) {
	r := newRig(t) // tracks drive 0 only
	if _, err := NewAgentTracker(r.open(), planDisks()); err == nil {
		t.Fatal("a plan disk that is not tracked (a disk added since the agent started) was accepted")
	}
	if _, err := NewAgentTracker(newRig(t).open(), []guesttrack.Disk{{Name: "sda", Size: 10 * blk}}); err == nil {
		t.Fatal("a disk that is not a physical drive was accepted")
	}
	if _, err := NewAgentTracker(newRig(t).open(), []guesttrack.Disk{{Name: DiskName(0), Size: 9 * blk}}); err == nil {
		t.Fatal("a disk of another size than the one tracked was accepted")
	}
}

func TestTheAgentTrackerSaysHowMuchIsMarkedForTheNextPass(t *testing.T) {
	r := twoDiskRig(t)
	at, _ := NewAgentTracker(r.open(), planDisks())
	r.emit(write(500, 0, 0, 2*blk))
	r.emit(write(501, 0, 5*blk, 1))
	if _, err := at.Pass(0); err != nil { // the pass raises the generation, so what it sent is no longer "next"
		t.Fatal(err)
	}
	if n, err := at.Dirty(1); err != nil || n != 0 {
		t.Fatalf("dirty after the pass: %d %v", n, err)
	}
	// a write stamped after the pass's cut belongs to the next pass; a flush delivers it
	r.emit(write(r.clock+10, 0, 7*blk, blk))
	if err := r.sess.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := at.t.drain(); err != nil {
		t.Fatal(err)
	}
	if n, err := at.Dirty(1); err != nil || n != blk {
		t.Fatalf("one block was written since the pass: %d %v", n, err)
	}
	if n, _ := at.Dirty(0); n != 0 {
		t.Fatalf("plan disk 0 is drive 2, which was not written: %d", n)
	}
}

func TestTheAgentTrackerAnswersMarkedForABlockWrittenSinceTheConfirmedPass(t *testing.T) {
	r := twoDiskRig(t)
	at, _ := NewAgentTracker(r.open(), planDisks())
	r.emit(write(500, 2, 4*blk, blk))
	if _, err := at.Pass(0); err != nil {
		t.Fatal(err)
	}
	if ok, err := at.Marked(0, 4, 0); err != nil || !ok {
		t.Fatalf("a written block, nothing confirmed: %v %v", ok, err)
	}
	if ok, _ := at.Marked(0, 5, 0); ok {
		t.Fatal("a block never written is marked")
	}
	if _, err := at.Marked(5, 0, 0); err == nil {
		t.Fatal("a disk that is not in the plan was answered")
	}
}

func TestTheConfirmedPassSurvivesARestartOfTheAgent(t *testing.T) {
	r := newRig(t)
	tr := r.open()
	at, _ := NewAgentTracker(tr, []guesttrack.Disk{{Name: DiskName(0), Size: 10 * blk}})
	if g, err := at.Confirmed(); err != nil || g != 0 {
		t.Fatalf("a new move has confirmed nothing: %d %v", g, err)
	}
	if err := at.SetConfirmed(7); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(nil); err != nil {
		t.Fatal(err)
	}
	again := r.open()
	at2, _ := NewAgentTracker(again, []guesttrack.Disk{{Name: DiskName(0), Size: 10 * blk}})
	if g, _ := at2.Confirmed(); g != 7 {
		t.Fatalf("a restarted agent must carry on from pass 7, not send every block ever marked (#644): got %d", g)
	}
}

func TestClosingTheAgentTrackerLeavesTheServiceTrackerRunning(t *testing.T) {
	r := newRig(t)
	tr := r.open()
	at, _ := NewAgentTracker(tr, []guesttrack.Disk{{Name: DiskName(0), Size: 10 * blk}})
	if err := at.Close(); err != nil {
		t.Fatal(err)
	}
	r.emit(write(500, 0, 0, blk))
	if _, err := tr.Pass(0); err != nil {
		t.Fatalf("the service's tracker is still the service's: %v", err)
	}
}

func TestACompareForcedByLostEventsReachesTheAgentPass(t *testing.T) {
	r := newRig(t)
	tr := r.open()
	at, _ := NewAgentTracker(tr, []guesttrack.Disk{{Name: DiskName(0), Size: 10 * blk}})
	r.sess.losses.Events = 3
	p, err := at.Pass(0)
	if err != nil || !p.ForceCompare {
		t.Fatalf("lost events must make the pass a compare: %+v %v", p, err)
	}
}

func TestACatchUpMarksAWriteWhoseEventSatInTheSessionsBuffersWhenTheBlockWasAskedAbout(t *testing.T) {
	r := twoDiskRig(t)
	at, _ := NewAgentTracker(r.open(), planDisks())
	if _, err := at.Pass(0); err != nil {
		t.Fatal(err)
	}
	// A write that completed a moment ago: its event is in a session buffer, and no flush or read has brought it in.
	r.emit(write(r.clock-2, 2, 6*blk, 512))
	if ok, _ := at.Marked(0, 6, 0); ok {
		t.Fatal("the event had not been read, so the block cannot be marked yet")
	}
	if err := at.CatchUp(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := at.Marked(0, 6, 0); !ok {
		t.Fatal("a write that completed before the catch-up is not marked after it (the self-check blamed the tracker for events still on their way, #866)")
	}
	if ok, _ := at.Marked(0, 7, 0); ok {
		t.Fatal("a block never written is marked")
	}
}

func TestACatchUpThatSeesNoLaterEventSaysSoAndLeavesTheNextPassACompare(t *testing.T) {
	r := newRig(t)
	tr := r.open()
	if _, err := tr.Pass(0); err != nil {
		t.Fatal(err)
	}
	r.clock += 100 // time passes and nothing is written, not even by the fence
	tr.cfg.Fence = func() error { return nil }
	if err := tr.CatchUp(); err == nil {
		t.Fatal("a catch-up that never saw an event stamped after its start reported success")
	}
}

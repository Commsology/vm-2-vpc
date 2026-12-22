package guestcompare

import (
	"errors"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

type fakeTracker struct {
	marked    map[uint64]bool
	untrusted []uint8
}

func (f *fakeTracker) Marked(_ uint8, block uint64) bool { return f.marked[block] }
func (f *fakeTracker) MarkUntrusted(disk uint8)          { f.untrusted = append(f.untrusted, disk) }

func change(src []byte, blocks ...int) []byte {
	out := append([]byte(nil), src...)
	for _, blk := range blocks {
		for i := blk * B; i < (blk+1)*B; i++ {
			out[i] ^= 0x33
		}
	}
	return out
}

func TestDifferencesTheTrackerMarkedLeaveItTrusted(t *testing.T) {
	src := pattern(6 * B)
	l, _ := copied(t, src)
	tr := &fakeTracker{marked: map[uint64]bool{1: true, 4: true}}
	res := run(t, l, change(src, 1, 4), Options{Tracker: tr})
	if res.Differing != 2 || res.UnmarkedCount != 0 || res.Untrusted || len(tr.untrusted) != 0 {
		t.Fatalf("%+v %v", res, tr.untrusted)
	}
}

func TestOneUnmarkedDifferenceMarksTheTrackerUntrustedOnceAndStillRepairsTheBlock(t *testing.T) {
	src := pattern(6 * B)
	l, dev := copied(t, src)
	tr := &fakeTracker{marked: map[uint64]bool{1: true}}
	changed := change(src, 1, 3, 5)
	res := run(t, l, changed, Options{Tracker: tr})
	if res.UnmarkedCount != 2 || !res.Untrusted || len(res.Unmarked) != 2 || res.Unmarked[0] != 3 || res.Unmarked[1] != 5 {
		t.Fatalf("%+v", res)
	}
	if len(tr.untrusted) != 1 || tr.untrusted[0] != 0 {
		t.Fatalf("untrusted calls %v", tr.untrusted)
	}
	if string(dev.b) != string(changed) {
		t.Fatal("the compare must still send the differing blocks")
	}
}

func TestOnlyWrittenRegionsCountInTheSelfCheck(t *testing.T) {
	src := pattern(6 * B)
	l, _ := copied(t, src)
	tr := &fakeTracker{}
	// Block 2 differs outside any written region (a sector never written on a RAID 1 disk reads differently each time).
	res := run(t, l, change(src, 2), Options{Tracker: tr, Written: []guestcopy.Extent{{Offset: 0, Length: 2 * B}, {Offset: 4 * B, Length: 2 * B}}})
	if res.Differing != 1 || res.UnmarkedCount != 0 || res.Untrusted {
		t.Fatalf("%+v", res)
	}
	l, _ = copied(t, src)
	res = run(t, l, change(src, 2), Options{Tracker: tr, Written: []guestcopy.Extent{{Offset: 2 * B, Length: B}}})
	if res.UnmarkedCount != 1 || !res.Untrusted {
		t.Fatalf("a difference inside a written region must count: %+v", res)
	}
}

func TestWithoutATrackerNothingIsChecked(t *testing.T) {
	src := pattern(3 * B)
	l, _ := copied(t, src)
	res := run(t, l, change(src, 1), Options{})
	if res.UnmarkedCount != 0 || res.Untrusted {
		t.Fatalf("%+v", res)
	}
}

func TestOnlyTheFirstUnmarkedBlocksAreListed(t *testing.T) {
	const n = 300
	src := pattern(n * B)
	l, _ := copied(t, src)
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	res := run(t, l, change(src, all...), Options{Tracker: &fakeTracker{}})
	if res.UnmarkedCount != n || len(res.Unmarked) != MaxListed || MaxListed < 200 {
		t.Fatalf("count %d listed %d (the owners of 7540 missed blocks could not be traced past the first 16, #866)", res.UnmarkedCount, len(res.Unmarked))
	}
}

func TestADifferenceInARegionReadButNotCheckedIsSentAndCountedApart(t *testing.T) {
	src := pattern(6 * B)
	l, dev := copied(t, src)
	tr := &fakeTracker{}
	read := []guestcopy.Extent{{Offset: 0, Length: 6 * B}}
	checked := []guestcopy.Extent{{Offset: 0, Length: 3 * B}}
	changed := change(src, 4)
	res := run(t, l, changed, Options{Tracker: tr, Only: read, Written: checked})
	if res.Differing != 1 || res.Unchecked != 1 || res.UnmarkedCount != 0 || res.Untrusted || len(tr.untrusted) != 0 {
		t.Fatalf("%+v %v", res, tr.untrusted)
	}
	if string(dev.b) != string(changed) {
		t.Fatal("the block was not sent")
	}
}

// lateTracker marks a block only after CatchUp, as a tracker whose events are delivered some seconds after the write does.
type lateTracker struct {
	fakeTracker
	late    map[uint64]bool // blocks the tracker marks once it has caught up
	caught  bool
	catches int
	err     error
}

func (l *lateTracker) Marked(_ uint8, block uint64) bool {
	return l.marked[block] || (l.caught && l.late[block])
}

func (l *lateTracker) CatchUp() error {
	l.catches++
	l.caught = true
	return l.err
}

func TestADifferenceTheTrackerMarksOnceItHasCaughtUpIsNotAMiss(t *testing.T) {
	src := pattern(6 * B)
	l, dev := copied(t, src)
	tr := &lateTracker{fakeTracker: fakeTracker{marked: map[uint64]bool{1: true}}, late: map[uint64]bool{3: true, 5: true}}
	changed := change(src, 1, 3, 5)
	res := run(t, l, changed, Options{Tracker: tr})
	if res.UnmarkedCount != 0 || res.Untrusted || len(tr.untrusted) != 0 {
		t.Fatalf("a write whose event had not arrived was blamed on the tracker: %+v %v", res, tr.untrusted)
	}
	if res.CaughtUp != 2 || tr.catches != 1 {
		t.Fatalf("caught up %d blocks in %d catch-ups, want 2 in 1", res.CaughtUp, tr.catches)
	}
	if string(dev.b) != string(changed) {
		t.Fatal("the compare must still send the differing blocks")
	}
}

func TestABlockStillUnmarkedAfterTheTrackerCaughtUpIsAMiss(t *testing.T) {
	src := pattern(6 * B)
	l, _ := copied(t, src)
	tr := &lateTracker{late: map[uint64]bool{3: true}}
	res := run(t, l, change(src, 3, 5), Options{Tracker: tr})
	if res.UnmarkedCount != 1 || len(res.Unmarked) != 1 || res.Unmarked[0] != 5 || !res.Untrusted || res.CaughtUp != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestTheTrackerIsNotAskedToCatchUpWhenEveryDifferenceIsMarked(t *testing.T) {
	src := pattern(6 * B)
	l, _ := copied(t, src)
	tr := &lateTracker{fakeTracker: fakeTracker{marked: map[uint64]bool{1: true}}}
	run(t, l, change(src, 1), Options{Tracker: tr})
	if tr.catches != 0 {
		t.Fatalf("%d catch-ups for a batch with nothing unmarked", tr.catches)
	}
}

func TestATrackerThatCannotCatchUpIsNotBlamedAndTheErrorIsReturned(t *testing.T) {
	src := pattern(4 * B)
	l, _ := copied(t, src)
	tr := &lateTracker{err: errors.New("session gone")}
	res := run(t, l, change(src, 2), Options{Tracker: tr})
	if res.UnmarkedCount != 0 || res.Untrusted {
		t.Fatalf("a tracker that could not be read was blamed: %+v", res)
	}
	if res.TrackerErr == nil {
		t.Fatal("the compare did not report that the tracker could not catch up")
	}
}

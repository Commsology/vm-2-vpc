package guestcopy

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	mib          = 1 << 20
	unknownOwner = 2 // FMR_OWN_UNKNOWN: blocks in use, owner not known; ext4 reports file data this way
	fsOwner      = 3 // FMR_OWN_FS: superblocks and group descriptors
)

// ubuntu68Pages is the shape of the records the ext4 FS_IOC_GETFSMAP of Ubuntu 6.8 (and of upstream since "ext4: fix
// FS_IOC_GETFSMAP handling", 4a622e4d) gives for a 512 MiB filesystem of 128 MiB block groups. Group 1 ends with 116 MiB in
// use, group 2 is in use from end to end and holds no metadata, and group 3 starts in use. The kernel moves its "reported up
// to here" mark to the start of a group that begins in use even when it reported nothing there, so the in-use end of group 1
// and all of group 2 never appear: there is no record for 140..384 MiB at all, neither in use nor free.
func ubuntu68Pages(dev uint32) [][]rec {
	sp := uint32(special)
	return [][]rec{
		{
			{dev: dev, flags: sp, phys: 0, owner: fsOwner, length: 4096},
			{dev: dev, flags: sp, phys: 4096, owner: unknownOwner, length: mib - 4096},
			{dev: dev, flags: sp, phys: 1 * mib, owner: freeOwner, length: 99 * mib},
			{dev: dev, flags: sp, phys: 100 * mib, owner: unknownOwner, length: 28 * mib},
			{dev: dev, flags: sp, phys: 128 * mib, owner: fsOwner, length: 4096},
		},
		{
			{dev: dev, flags: sp, phys: 128*mib + 4096, owner: unknownOwner, length: 2*mib - 4096},
			{dev: dev, flags: sp, phys: 130 * mib, owner: freeOwner, length: 10 * mib},
			{dev: dev, flags: sp, phys: 384 * mib, owner: unknownOwner, length: 8 * mib},
			{dev: dev, flags: sp | last, phys: 392 * mib, owner: freeOwner, length: 120 * mib},
		},
	}
}

func TestBlocksTheKernelNeitherListsNorMarksFreeAreUsed(t *testing.T) {
	const dev = 0x801
	k := &fakeKernel{t: t, pages: ubuntu68Pages(dev)}
	got, added, err := fsmapUsed(k.ioctl, dev, 5, 512*mib)
	if err != nil {
		t.Fatal(err)
	}
	want := []Extent{{0, 1 * mib}, {100 * mib, 30 * mib}, {140 * mib, 252 * mib}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if added != 244*mib {
		t.Fatalf("added %d bytes, want the 244 MiB the kernel left out", added)
	}
}

func TestTheOldListOfTheSameRecordsMissesTheGroupTail(t *testing.T) {
	// The list of used records alone, as the first copy used it until #713, leaves out 140..384 MiB that the bitmaps mark used.
	k := &fakeKernel{t: t, pages: ubuntu68Pages(1)}
	list, err := fsmapExtents(k.ioctl, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if n, first, _ := uncovered([]Extent{{140 * mib, 244 * mib}}, Align(list, 512*mib)); n != 244*mib || first != 140*mib {
		t.Fatalf("uncovered %d from %d", n, first)
	}
}

func TestFreeRecordsRepeatedAcrossPagesAreMerged(t *testing.T) {
	sp := uint32(special)
	k := &fakeKernel{t: t, pages: [][]rec{
		{{dev: 1, flags: sp, phys: 0, owner: fsOwner, length: mib}, {dev: 1, flags: sp, phys: 4 * mib, owner: freeOwner, length: 4 * mib}},
		{{dev: 1, flags: sp, phys: 2 * mib, owner: freeOwner, length: 4 * mib}, {dev: 1, flags: sp | last, phys: 6 * mib, owner: freeOwner, length: 2 * mib}},
	}}
	got, added, err := fsmapUsed(k.ioctl, 1, 2, 16*mib)
	if err != nil {
		t.Fatal(err)
	}
	want := []Extent{{0, 2 * mib}, {8 * mib, 8 * mib}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if added != 9*mib {
		t.Fatalf("added %d", added)
	}
}

func TestAFreeRecordPastThePartitionIsClipped(t *testing.T) {
	sp := uint32(special)
	k := &fakeKernel{t: t, pages: [][]rec{{
		{dev: 1, flags: sp, phys: 0, owner: fsOwner, length: mib},
		{dev: 1, flags: sp | last, phys: 4 * mib, owner: freeOwner, length: 100 * mib},
	}}}
	got, _, err := fsmapUsed(k.ioctl, 1, 4, 8*mib)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Extent{{0, 4 * mib}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestAMapThatIsAllFreeIsNotBelieved(t *testing.T) {
	k := &fakeKernel{t: t, pages: [][]rec{{{dev: 1, flags: special | last, phys: 0, owner: freeOwner, length: 8 * mib}}}}
	if got, _, err := fsmapUsed(k.ioctl, 1, 4, 8*mib); !errors.Is(err, ErrNoFsmap) || got != nil {
		t.Fatalf("got %v, %v: a filesystem always uses blocks", got, err)
	}
}

func TestARecordOfAnotherDeviceStillMeansAWholeRead(t *testing.T) {
	k := &fakeKernel{t: t, pages: [][]rec{{{dev: 1, phys: 0, owner: 7, length: 4096}, {dev: 2, flags: last, phys: 0, owner: 9, length: 99}}}}
	if got, _, err := fsmapUsed(k.ioctl, 1, 4, 8*mib); !errors.Is(err, ErrNoFsmap) || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestAFreeRecordOverBlocksTheBitmapsMarkUsedIsStillCaught(t *testing.T) {
	// A wrong free record is the one way the new list can still miss used blocks: the bitmap check must refuse it.
	sp := uint32(special)
	k := &fakeKernel{t: t, pages: [][]rec{{
		{dev: 1, flags: sp, phys: 0, owner: fsOwner, length: mib},
		{dev: 1, flags: sp | last, phys: mib, owner: freeOwner, length: 5 * mib},
	}}}
	list, _, err := fsmapUsed(k.ioctl, 1, 4, 6*mib)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	v := verifiedFor(&calls, list, []Extent{{0, mib}, {3 * mib, blk}})
	_, err = v.Used(Partition{Length: 6 * mib, FSType: "ext4", Mount: "/"})
	if !errors.Is(err, ErrNoFsmap) || !strings.Contains(err.Error(), "misses") {
		t.Fatalf("err = %v, want the partition read whole", err)
	}
}

func TestTheMismatchNamesWhereTheFirstMissingRunStartsAndEnds(t *testing.T) {
	var calls []string
	v := verifiedFor(&calls, []Extent{{0, 10 * blk}}, []Extent{{0, 10 * blk}, {20 * blk, 3 * blk}, {50 * blk, blk}})
	_, err := v.Used(ext4Part)
	want := "the kernel's list misses 262144 bytes the filesystem's bitmaps mark in use, the first run from byte 1310720 to byte 1507328 of the partition"
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("err = %v, want it to end %q", err, want)
	}
}

func TestAUsedRecordInsideAFreeRecordStaysUsed(t *testing.T) {
	// XFS has no bitmap check, so the list must never be smaller than the kernel's own used records.
	sp := uint32(special)
	k := &fakeKernel{t: t, pages: [][]rec{{
		{dev: 1, flags: sp, phys: 0, owner: fsOwner, length: mib},
		{dev: 1, flags: sp, phys: mib, owner: freeOwner, length: 7 * mib},
		{dev: 1, flags: last, phys: 3 * mib, owner: 131, length: mib},
	}}}
	got, _, err := fsmapUsed(k.ioctl, 1, 4, 8*mib)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Extent{{0, mib}, {3 * mib, mib}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

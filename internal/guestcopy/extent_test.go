package guestcopy

import (
	"errors"
	"reflect"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

const B = guestlink.BlockSize

func TestAlignRoundsOutwardSortsMergesAndClips(t *testing.T) {
	in := []Extent{{Offset: 5 * B, Length: 100}, {Offset: 100, Length: 10}, {Offset: B - 1, Length: 2}, {Offset: 9 * B, Length: 5 * B}}
	got := Align(in, 10*B+7)
	want := []Extent{{0, 2 * B}, {5 * B, B}, {9 * B, B + 7}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestAlignDropsEmptyExtents(t *testing.T) {
	if got := Align([]Extent{{Offset: 3 * B, Length: 0}, {Offset: 99 * B, Length: B}}, 10*B); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

type fakeMapper struct {
	used map[uint64][]Extent // by partition start
	err  error
	seen []Partition
}

func (f *fakeMapper) Used(p Partition) ([]Extent, error) {
	f.seen = append(f.seen, p)
	return f.used[p.Start], f.err
}

func TestUsedExtentsMapsExt4AndXFSAndReadsEverythingElseWhole(t *testing.T) {
	parts := []Partition{
		{Start: 1 * B, Length: 1 * B, FSType: "vfat", Mount: "/boot/efi"},
		{Start: 2 * B, Length: 10 * B, FSType: "ext4", Mount: "/"},
		{Start: 12 * B, Length: 4 * B, FSType: "swap"},
		{Start: 16 * B, Length: 4 * B, FSType: "xfs", Mount: "/data"},
	}
	m := &fakeMapper{used: map[uint64][]Extent{2 * B: {{0, B}, {4 * B, 2 * B}}, 16 * B: {{B, B}}}}
	got, err := UsedExtents(20*B, parts, m)
	if err != nil {
		t.Fatal(err)
	}
	// 0..2B (table and efi) whole, ext4 used 2B..3B and 6B..8B, swap 12B..16B whole, xfs used 17B..18B
	want := []Extent{{0, 3 * B}, {6 * B, 2 * B}, {12 * B, 4 * B}, {17 * B, B}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if len(m.seen) != 2 {
		t.Fatalf("mapper asked about %v", m.seen)
	}
}

func TestUsedExtentsReadsAFilesystemWholeWhenItIsNotMountedOrFsmapIsMissing(t *testing.T) {
	parts := []Partition{{Start: 0, Length: 4 * B, FSType: "ext4"}, {Start: 4 * B, Length: 4 * B, FSType: "xfs", Mount: "/d"}}
	m := &fakeMapper{err: ErrNoFsmap}
	got, err := UsedExtents(8*B, parts, m)
	if err != nil || !reflect.DeepEqual(got, []Extent{{0, 8 * B}}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if len(m.seen) != 1 {
		t.Fatalf("an unmounted filesystem must not be mapped: %v", m.seen)
	}
}

func TestUsedExtentsStopsOnAnyOtherMapperError(t *testing.T) {
	boom := errors.New("boom")
	_, err := UsedExtents(4*B, []Partition{{Start: 0, Length: 4 * B, FSType: "ext4", Mount: "/"}}, &fakeMapper{err: boom})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestUsedExtentsWithNoPartitionsIsTheWholeDisk(t *testing.T) {
	got, err := UsedExtents(3*B+5, nil, &fakeMapper{})
	if err != nil || !reflect.DeepEqual(got, []Extent{{0, 3*B + 5}}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

// ntfsMapper claims NTFS volumes, as the Windows agent's mapper does; the Linux rule would skip them.
type ntfsMapper struct{ fakeMapper }

func (*ntfsMapper) Handles(p Partition) bool { return p.FSType == "ntfs" }

func TestUsedExtentsAsksAMapperThatClaimsAFileSystemTheLinuxRuleSkips(t *testing.T) {
	parts := []Partition{
		{Start: 1 * B, Length: 4 * B, FSType: "ntfs", Mount: `\\?\Volume{a}\`},
		{Start: 5 * B, Length: 2 * B, FSType: "ext4", Mount: "/"},
	}
	m := &ntfsMapper{fakeMapper{used: map[uint64][]Extent{1 * B: {{B, B}}}}}
	got, err := UsedExtents(8*B, parts, m)
	if err != nil {
		t.Fatal(err)
	}
	// 0..1B outside, ntfs used 2B..3B, then 5B..8B outside any mapped volume: the mapper does not handle ext4, so it is read whole
	want := Align([]Extent{{0, B}, {2 * B, B}, {5 * B, 3 * B}}, 8*B)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if len(m.seen) != 1 || m.seen[0].FSType != "ntfs" {
		t.Fatalf("mapper asked about %v", m.seen)
	}
}

func TestAnnouncedPassesOnWhatItsInnerMapperHandles(t *testing.T) {
	a := Announced{Inner: &ntfsMapper{}, Step: "first copy", Say: func(string) {}}
	if !mappable(a, Partition{FSType: "ntfs", Mount: "x"}) || mappable(a, Partition{FSType: "ext4", Mount: "/"}) {
		t.Fatal("an Announced mapper must decide as its inner mapper does")
	}
	b := Announced{Inner: &fakeMapper{}, Step: "first copy", Say: func(string) {}}
	if !mappable(b, Partition{FSType: "ext4", Mount: "/"}) || mappable(b, Partition{FSType: "ntfs", Mount: "x"}) {
		t.Fatal("an inner mapper that says nothing gets the ext4 and xfs rule")
	}
}

func TestIntersectKeepsTheBytesBothListsHold(t *testing.T) {
	a := []Extent{{0, 4 * B}, {6 * B, 2 * B}, {10 * B, B}}
	b := []Extent{{2 * B, 5 * B}, {10 * B, 3 * B}}
	got := Intersect(a, b)
	want := []Extent{{2 * B, 2 * B}, {6 * B, B}, {10 * B, B}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestIntersectOfListsThatShareNothingIsEmptyButNotNil(t *testing.T) {
	got := Intersect([]Extent{{0, B}}, []Extent{{2 * B, B}})
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v: an empty list must stay a list, because nil means every block", got)
	}
}

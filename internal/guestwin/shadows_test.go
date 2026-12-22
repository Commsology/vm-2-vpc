package guestwin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

type fakeMaker struct {
	created [][]Target
	writers []bool
	deleted [][]ShadowCopy
	failOn  string // a volume it makes no copy of
	failN   int    // the first failN calls of Create fail, as a Diskshadow exit 4 does
	// failVol makes the next n requests that name a volume fail as a Diskshadow exit 4 does, whatever else they name
	failVol map[string]int
	live    map[string]bool
}

func (m *fakeMaker) Create(_ context.Context, ts []Target, writers bool) ([]ShadowCopy, error) {
	m.created, m.writers = append(m.created, ts), append(m.writers, writers)
	if m.failN > 0 {
		m.failN--
		return nil, errors.New("diskshadow: exit status 4")
	}
	for _, t := range ts {
		if m.failVol[t.Volume] > 0 {
			m.failVol[t.Volume]--
			return nil, errors.New("diskshadow: exit status 4")
		}
	}
	var out []ShadowCopy
	for i, t := range ts {
		if t.Volume == m.failOn {
			return nil, errors.New("no copy of " + t.Volume)
		}
		c := ShadowCopy{ID: "{" + t.Mount + "}", Device: `\\?\GLOBALROOT\Device\Shadow` + string(rune('A'+i)), Volume: t.Volume}
		out = append(out, c)
		if m.live == nil {
			m.live = map[string]bool{}
		}
		m.live[c.ID] = true
	}
	return out, nil
}

func (m *fakeMaker) Delete(_ context.Context, cs []ShadowCopy) error {
	m.deleted = append(m.deleted, cs)
	for _, c := range cs {
		delete(m.live, c.ID)
	}
	return nil
}

func volPath(letter string) string { return `\\?\Volume{` + letter + `}\` }

func shadowDisks() []guestcopy.Disk {
	return []guestcopy.Disk{
		{Name: "PhysicalDrive0", Size: 100 << 20, Parts: []guestcopy.Partition{
			{Start: 1 << 20, Length: 500 << 10, FSType: "ntfs", Mount: volPath("sysres")}, // no drive letter
			{Start: 2 << 20, Length: 50 << 20, FSType: "ntfs", Mount: volPath("c")},
			{Start: 60 << 20, Length: 10 << 20, FSType: "refs", Mount: volPath("r")},
		}},
		{Name: "PhysicalDrive2", Size: 100 << 20, Parts: []guestcopy.Partition{{Start: 1 << 20, Length: 20 << 20, FSType: "ntfs", Mount: volPath("e")}}},
	}
}

type fakeShadows struct {
	maker  *fakeMaker
	opened []string
	closed int
	notes  []string
	s      *Shadows
}

func newShadows() *fakeShadows {
	f := &fakeShadows{maker: &fakeMaker{}}
	letters := map[string]string{volPath("c"): `C:\`, volPath("e"): `E:\`}
	f.s = &Shadows{
		Maker: f.maker,
		Mount: func(v string) (string, bool) { l, ok := letters[v]; return l, ok },
		Bitmap: func(device string) (VolumeBitmap, error) {
			return VolumeBitmap{ClusterSize: cs, Clusters: 8, Bits: []byte{0x0f}}, nil
		},
		Open: func(device string) (io.ReaderAt, uint64, func() error, error) {
			f.opened = append(f.opened, device)
			return bytes.NewReader(bytes.Repeat([]byte{'s'}, 1<<20)), 1 << 20, func() error { f.closed++; return nil }, nil
		},
		Note: func(n string) { f.notes = append(f.notes, n) },
	}
	return f
}

func TestTheBitmapOfAVolumeComesFromAShortLivedCopyWithoutWritersThatIsDeleted(t *testing.T) {
	f := newShadows()
	p := shadowDisks()[0].Parts[1]
	v, err := f.s.BitmapOf(context.Background(), p)
	if err != nil || v.Clusters != 8 {
		t.Fatalf("%+v %v", v, err)
	}
	if !reflect.DeepEqual(f.maker.created, [][]Target{{{Mount: `C:\`, Volume: volPath("c")}}}) || f.maker.writers[0] {
		t.Fatalf("a bitmap needs a crash-consistent copy of that volume only, without writers: %v %v", f.maker.created, f.maker.writers)
	}
	if len(f.maker.deleted) != 1 || len(f.maker.live) != 0 {
		t.Fatalf("the copy must be gone: %v", f.maker.live)
	}
}

func TestAVolumeWithNoDriveLetterIsReadWholeNotCopied(t *testing.T) {
	f := newShadows()
	_, err := f.s.BitmapOf(context.Background(), shadowDisks()[0].Parts[0])
	if !errors.Is(err, guestcopy.ErrNoFsmap) || len(f.maker.created) != 0 {
		t.Fatalf("%v %v", err, f.maker.created)
	}
}

// A final set with writers failed in 6 of 9 stops of the third lab run (VSS event 12289, Diskshadow exit 4) and left six writers
// waiting until the next restart (#872). The source is fenced and about to be powered off, so the final set is crash-consistent,
// made without writers; writers are asked for only when Writers says so.
func TestTheFinalSetIsMadeWithoutWritersUnlessAskedFor(t *testing.T) {
	for _, writers := range []bool{false, true} {
		f := newShadows()
		f.s.Writers = writers
		raw := []io.ReaderAt{bytes.NewReader(make([]byte, 100<<20)), bytes.NewReader(make([]byte, 100<<20))}
		_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
		if err != nil {
			t.Fatal(err)
		}
		release()
		if len(f.maker.writers) != 2 || f.maker.writers[0] != writers || f.maker.writers[1] != writers {
			t.Fatalf("Writers %v: the final set was made with writers %v", writers, f.maker.writers)
		}
	}
}

func TestSourcesCopyEveryNTFSVolumeWithALetterAndReadEachDiskThroughItsOverlay(t *testing.T) {
	f := newShadows()
	raw := []io.ReaderAt{bytes.NewReader(bytes.Repeat([]byte{'r'}, 100<<20)), bytes.NewReader(bytes.Repeat([]byte{'r'}, 100<<20))}
	srcs, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.maker.created) != 2 || f.maker.writers[0] || f.maker.writers[1] || len(f.maker.created[0]) != 1 || len(f.maker.created[1]) != 1 {
		t.Fatalf("one set each, without writers, of C: and E: only (the volume without a letter and the ReFS one are not copied): %v", f.maker.created)
	}
	b := make([]byte, 4)
	srcs[0].ReadAt(b, 2<<20) // the start of C:
	if string(b) != "ssss" {
		t.Fatalf("inside a copied volume the read is the shadow copy's: %q", b)
	}
	srcs[0].ReadAt(b, 1<<20) // the volume with no letter
	if string(b) != "rrrr" {
		t.Fatalf("outside a copied volume the read is the raw disk's: %q", b)
	}
	srcs[0].ReadAt(b, 60<<20) // ReFS
	if string(b) != "rrrr" {
		t.Fatalf("%q", b)
	}
	srcs[1].ReadAt(b, 1<<20)
	if string(b) != "ssss" {
		t.Fatalf("%q", b)
	}
	release()
	if f.closed != 2 || len(f.maker.live) != 0 {
		t.Fatalf("closed %d, still live %v", f.closed, f.maker.live)
	}
}

func TestWhileTheFinalSetIsHeldBitmapsComeFromItAndNoOtherCopyIsMade(t *testing.T) {
	f := newShadows()
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	var device string
	f.s.Bitmap = func(d string) (VolumeBitmap, error) {
		device = d
		return VolumeBitmap{ClusterSize: cs, Clusters: 8, Bits: []byte{1}}, nil
	}
	if _, err := f.s.BitmapOf(context.Background(), shadowDisks()[0].Parts[1]); err != nil {
		t.Fatal(err)
	}
	if len(f.maker.created) != 2 || device != `\\?\GLOBALROOT\Device\ShadowA` {
		t.Fatalf("the compare of the final pass lists from the final copy: created %d, device %q", len(f.maker.created), device)
	}
	release()
	if _, err := f.s.BitmapOf(context.Background(), shadowDisks()[0].Parts[1]); err != nil || len(f.maker.created) != 3 {
		t.Fatalf("after the release a bitmap makes its own copy again: %v %d", err, len(f.maker.created))
	}
}

func TestAShadowThatCannotBeOpenedClosesAndDeletesWhatWasMade(t *testing.T) {
	f := newShadows()
	n := 0
	open := f.s.Open
	f.s.Open = func(d string) (io.ReaderAt, uint64, func() error, error) {
		if n++; n == 2 {
			return nil, 0, nil, errors.New("access denied")
		}
		return open(d)
	}
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, _, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatal(err)
	}
	if f.closed != 1 || len(f.maker.live) != 0 {
		t.Fatalf("closed %d, live %v", f.closed, f.maker.live)
	}
}

func TestNoCopyIsMadeWhenNoVolumeCanBeCopied(t *testing.T) {
	f := newShadows()
	f.s.Mount = func(string) (string, bool) { return "", false }
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	srcs, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil || len(f.maker.created) != 0 {
		t.Fatal(err, f.maker.created)
	}
	release()
	if srcs[0] != raw[0] || len(f.notes) == 0 {
		t.Fatal("the raw disks are the sources, and the reason is said")
	}
}

func TestAShadowShorterThanItsPartitionLeavesTheTailToTheRawDisk(t *testing.T) {
	f := newShadows()
	disks := shadowDisks()
	f.s.Open = func(string) (io.ReaderAt, uint64, func() error, error) {
		return bytes.NewReader(bytes.Repeat([]byte{'s'}, 1<<20)), 1<<20 - 512, func() error { return nil }, nil
	}
	disks[0].Parts[1].Length = 1 << 20 // the partition is 512 bytes longer than the shadow copy's device
	raw := []io.ReaderAt{bytes.NewReader(bytes.Repeat([]byte{'r'}, 100<<20)), bytes.NewReader(nil)}
	srcs, _, err := f.s.Sources(context.Background(), disks, raw)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 512)
	srcs[0].ReadAt(b, 2<<20+1<<20-512)
	if string(b) != strings.Repeat("r", 512) {
		t.Fatal("the last sector of the partition is the NTFS backup boot sector, read from the raw disk")
	}
}

func TestAFinalCopyThatFailsOnceIsAskedForAgainAfterAShortWait(t *testing.T) {
	f := newShadows()
	f.maker.failN = 1
	var waits []time.Duration
	f.s.Wait = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(f.maker.created) != 3 || len(waits) != 1 || waits[0] <= 0 || waits[0] > time.Minute {
		t.Fatalf("created %d times (C: failed, C: again, E:), waits %v", len(f.maker.created), waits)
	}
	if !reflect.DeepEqual(f.maker.created[0], f.maker.created[1]) || f.maker.writers[0] != f.maker.writers[1] {
		t.Fatalf("the second request must be the same as the first: %v %v", f.maker.created, f.maker.writers)
	}
	if len(f.notes) == 0 || !strings.Contains(strings.Join(f.notes, "\n"), "exit status 4") {
		t.Fatalf("the retry is not said: %v", f.notes)
	}
}

func TestAFinalCopyThatFailsTwiceFailsPlainlyAfterOneRetryOnly(t *testing.T) {
	f := newShadows()
	f.maker.failN = 5
	f.s.Wait = func(context.Context, time.Duration) {}
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, _, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err == nil || !strings.Contains(err.Error(), "the final shadow copy") || !strings.Contains(err.Error(), "exit status 4") {
		t.Fatalf("%v", err)
	}
	if len(f.maker.created) != 2 {
		t.Fatalf("asked %d times, want 1 try and 1 retry", len(f.maker.created))
	}
}

func TestACancelledFinalCopyIsNotAskedForAgain(t *testing.T) {
	f := newShadows()
	f.maker.failN = 1
	f.s.Wait = func(context.Context, time.Duration) {}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	if _, _, err := f.s.Sources(ctx, shadowDisks(), raw); err == nil {
		t.Fatal("want an error")
	}
	if len(f.maker.created) != 1 {
		t.Fatalf("asked %d times after a cancel", len(f.maker.created))
	}
}

// The retry of a failed final copy is told to the move, not only to the agent's log (#872): the agent keeps the line for the
// report of the stop, and the report is read once.
func TestARetriedFinalCopyLeavesOneLineForTheStopsReportAndItIsReadOnce(t *testing.T) {
	f := newShadows()
	f.maker.failN = 1
	f.s.Wait = func(context.Context, time.Duration) {}
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	got := f.s.TakeFinalNotes()
	if len(got) != 1 || !strings.Contains(got[0], "exit status 4") || !strings.Contains(got[0], "once more") || !strings.Contains(got[0], "worked") {
		t.Fatalf("notes %q", got)
	}
	if again := f.s.TakeFinalNotes(); len(again) != 0 {
		t.Fatalf("read twice: %q", again)
	}
}

func TestAFinalCopyThatWorkedAtOnceLeavesNoLineForTheReport(t *testing.T) {
	f := newShadows()
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := f.s.TakeFinalNotes(); len(got) != 0 {
		t.Fatalf("notes %q", got)
	}
}

// A final copy that fails twice says so in the error that reaches the move's warning, with the second try's output.
func TestAFinalCopyThatFailsTwiceSaysItWasAskedTwice(t *testing.T) {
	f := newShadows()
	f.maker.failN = 5
	f.s.Wait = func(context.Context, time.Duration) {}
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, _, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err == nil || !strings.Contains(err.Error(), "asked for twice") || !strings.Contains(err.Error(), "exit status 4") {
		t.Fatalf("%v", err)
	}
}

// Windows fails a copy of D: when it is made in one set with C: and E: (8 of 52 sets in the sixth lab run of #534, VSS event 12289),
// and never failed in a set of fewer volumes (0 of 24, #872). The source is fenced and about to be powered off, so the volumes need
// not be copied at the same instant: the final copy takes each volume in its own set, one after another.
func TestTheFinalCopyTakesEachVolumeInItsOwnSetOneAfterAnother(t *testing.T) {
	for _, writers := range []bool{false, true} {
		f := newShadows()
		f.s.Writers = writers
		raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
		_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
		if err != nil {
			t.Fatal(err)
		}
		release()
		want := [][]Target{{{Mount: `C:\`, Volume: volPath("c")}}, {{Mount: `E:\`, Volume: volPath("e")}}}
		if !reflect.DeepEqual(f.maker.created, want) {
			t.Fatalf("Writers %v: sets asked for %v, want one set per volume in disk order %v", writers, f.maker.created, want)
		}
		if !reflect.DeepEqual(f.maker.writers, []bool{writers, writers}) {
			t.Fatalf("every set carries the writers setting: %v", f.maker.writers)
		}
		if len(f.maker.live) != 0 {
			t.Fatalf("the release leaves copies: %v", f.maker.live)
		}
	}
}

// Through the real requester the Diskshadow scripts are one create each, a copy backup every time, and never a full backup.
func TestTheFinalCopyRunsOneDiskshadowScriptForEachVolumeAndNeverABackupSession(t *testing.T) {
	f := &fakeSystem{list: existing}
	n := 0
	f.onShadow = func(script string, f *fakeSystem) error {
		if !strings.Contains(script, "create") {
			return nil
		}
		n++
		id := "{n" + strconv.Itoa(n) + "}"
		vol := map[string]string{"C:": volPath("c"), "E:": volPath("e")}[strings.TrimPrefix(strings.Split(script, "\n")[1], "add volume ")]
		item := map[string]string{"ID": id, "SetID": "{s" + strconv.Itoa(n) + "}", "DeviceObject": `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy` + strconv.Itoa(n), "VolumeName": vol}
		b, _ := json.Marshal(item)
		f.list = strings.TrimSuffix(f.list, "]") + "," + string(b) + "]"
		return nil
	}
	f.list = "[" + existing + "]"
	r := newRequester(t, f)
	s := newShadows().s
	s.Maker = r
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	want := []string{"set context persistent nowriters\nadd volume C:\ncreate\n", "set context persistent nowriters\nadd volume E:\ncreate\n"}
	if !reflect.DeepEqual(f.scripts, want) {
		t.Fatalf("scripts %q, want %q", f.scripts, want)
	}
	for _, sc := range f.scripts {
		if strings.Contains(sc, "begin backup") {
			t.Fatal("begin backup starts a full backup, which truncates writers' logs")
		}
	}
}

func TestAVolumeThatFailsOnceIsAskedForAgainAloneAndTheOthersAreNot(t *testing.T) {
	f := newShadows()
	f.maker.failVol = map[string]int{volPath("e"): 1}
	var waits []time.Duration
	f.s.Wait = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, release, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	want := [][]Target{{{Mount: `C:\`, Volume: volPath("c")}}, {{Mount: `E:\`, Volume: volPath("e")}}, {{Mount: `E:\`, Volume: volPath("e")}}}
	if !reflect.DeepEqual(f.maker.created, want) {
		t.Fatalf("only the volume that failed is asked for again: %v", f.maker.created)
	}
	if len(waits) != 1 || waits[0] <= 0 || waits[0] > time.Minute {
		t.Fatalf("waits %v", waits)
	}
	got := f.s.TakeFinalNotes()
	if len(got) != 1 || !strings.Contains(got[0], "exit status 4") || !strings.Contains(got[0], "once more") || !strings.Contains(got[0], "worked") || !strings.Contains(got[0], `E:\`) {
		t.Fatalf("the line for the report names the volume and the retry: %q", got)
	}
}

// A volume that fails twice ends the copy plainly, and the copies of the volumes already made are deleted: nothing is left holding a
// difference area.
func TestAVolumeThatFailsTwiceEndsTheFinalCopyAndDeletesTheCopiesAlreadyMade(t *testing.T) {
	f := newShadows()
	f.maker.failVol = map[string]int{volPath("e"): 2}
	f.s.Wait = func(context.Context, time.Duration) {}
	raw := []io.ReaderAt{bytes.NewReader(nil), bytes.NewReader(nil)}
	_, _, err := f.s.Sources(context.Background(), shadowDisks(), raw)
	if err == nil || !strings.Contains(err.Error(), "asked for twice") || !strings.Contains(err.Error(), "exit status 4") || !strings.Contains(err.Error(), `E:\`) {
		t.Fatalf("%v", err)
	}
	if len(f.maker.created) != 3 {
		t.Fatalf("C: once, E: twice and no more: %v", f.maker.created)
	}
	if len(f.maker.live) != 0 {
		t.Fatalf("the copy of C: is still there: %v", f.maker.live)
	}
}

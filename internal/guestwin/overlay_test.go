package guestwin

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// fill returns n bytes of the value b, so that a byte tells which reader gave it.
func fill(n int, b byte) []byte { return bytes.Repeat([]byte{b}, n) }

func overlay() *Overlay {
	// a 100-byte disk of 'r'. A volume of 'a' at 10..30, a volume of 'b' at 30..60 whose shadow is 20 bytes shorter than the
	// partition would be, so the volume's tail 50..60 is only on the raw disk.
	return &Overlay{
		Raw: bytes.NewReader(fill(100, 'r')),
		Vols: []Vol{
			{Start: 10, Length: 20, R: bytes.NewReader(fill(20, 'a'))},
			{Start: 30, Length: 20, R: bytes.NewReader(fill(20, 'b'))},
		},
	}
}

func read(t *testing.T, o *Overlay, off, n int) string {
	t.Helper()
	b := make([]byte, n)
	if got, err := o.ReadAt(b, int64(off)); err != nil || got != n {
		t.Fatalf("read %d at %d: got %d, %v", n, off, got, err)
	}
	return string(b)
}

func TestOverlayReadsAVolumeFromItsShadowAndTheRestFromTheDisk(t *testing.T) {
	o := overlay()
	if got := read(t, o, 0, 10); got != "rrrrrrrrrr" {
		t.Fatal(got)
	}
	if got := read(t, o, 12, 5); got != "aaaaa" {
		t.Fatal(got)
	}
	if got := read(t, o, 50, 10); got != "rrrrrrrrrr" {
		t.Fatalf("the tail past the shadow volume is read from the raw disk: %s", got)
	}
}

func TestOverlaySplitsAReadThatCrossesVolumeBoundaries(t *testing.T) {
	// a 64 KiB block can start before a partition that is not 64 KiB aligned: raw, then volume a, then volume b, then raw
	if got := read(t, overlay(), 5, 50); got != "rrrrr"+string(fill(20, 'a'))+string(fill(20, 'b'))+"rrrrr" {
		t.Fatal(got)
	}
}

func TestOverlayReadsEachShadowAtTheOffsetFromItsOwnStart(t *testing.T) {
	a := make([]byte, 20)
	for i := range a {
		a[i] = byte('A' + i)
	}
	o := &Overlay{Raw: bytes.NewReader(fill(60, 'r')), Vols: []Vol{{Start: 25, Length: 20, R: bytes.NewReader(a)}}}
	if got := read(t, o, 27, 3); got != "CDE" {
		t.Fatalf("offset 27 is byte 2 of a volume that starts at 25: %s", got)
	}
}

func TestOverlayEndsAtTheEndOfTheDisk(t *testing.T) {
	o := overlay()
	b := make([]byte, 20)
	n, err := o.ReadAt(b, 90)
	if n != 10 || !errors.Is(err, io.EOF) {
		t.Fatalf("%d %v", n, err)
	}
}

func TestOverlayReportsAShadowReadThatFailed(t *testing.T) {
	boom := errors.New("device gone")
	o := &Overlay{Raw: bytes.NewReader(fill(60, 'r')), Vols: []Vol{{Start: 10, Length: 20, R: failing{boom}}}}
	b := make([]byte, 30)
	if n, err := o.ReadAt(b, 0); !errors.Is(err, boom) || n != 10 {
		t.Fatalf("%d %v", n, err)
	}
}

type failing struct{ err error }

func (f failing) ReadAt([]byte, int64) (int, error) { return 0, f.err }

// The shadow copy of an NTFS volume reports the partition's length but cannot be read over its last sector, where the backup
// boot sector lies (found on Windows Server 2022 in #868): a read that runs past what the shadow copy gives takes the rest
// from the raw disk.
func TestOverlayTakesWhatTheShadowCannotGiveFromTheRawDisk(t *testing.T) {
	o := &Overlay{
		Raw:  bytes.NewReader(fill(100, 'r')),
		Vols: []Vol{{Start: 10, Length: 20, R: bytes.NewReader(fill(15, 'a'))}},
	}
	if got := read(t, o, 5, 30); got != "rrrrr"+string(fill(15, 'a'))+"rrrrrrrrrr" {
		t.Fatalf("%q", got)
	}
}

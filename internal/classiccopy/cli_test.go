package classiccopy

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

func TestListWritesTheExtentsAndTheCountsForABootDisk(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	d, _ := ext4Disk(t, goodCfg())
	if err := os.WriteFile(src, d.b, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "list")
	r, err := List(src, ZeroStockArea, out, &fakeFsck{}, func(string) {})
	if err != nil || r.Whole {
		t.Fatalf("%+v %v", r, err)
	}
	got, err := ReadExtents(out)
	if err != nil || len(got) == 0 {
		t.Fatalf("%v %v", got, err)
	}
	// a boot disk under the stock image's size is written whole: the extents are copied and the gaps are zeroed, and the
	// report says how much of each
	var listed uint64
	for _, e := range got {
		listed += e.Length
	}
	if r.Total != 12*mib || r.Report.WillWrite != 12*mib || r.Report.WillCopy != listed || r.Report.WillZero != 12*mib-listed || listed >= 12*mib {
		t.Errorf("total %d, report %+v, listed %d", r.Total, r.Report, listed)
	}
	// the same disk as a data disk writes only what is listed
	r, err = List(src, ZeroNone, out, &fakeFsck{}, func(string) {})
	if err != nil || r.Total != listed || r.Report.WillWrite != listed || r.Report.WillZero != 0 || r.Report.WillCopy != listed {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := List(filepath.Join(dir, "none"), ZeroNone, out, &fakeFsck{}, func(string) {}); err == nil {
		t.Error("a source that is not there was listed")
	} else {
		var re *ReadError
		if !errors.As(err, &re) {
			t.Errorf("%T", err)
		}
	}
}

func TestRunCopiesTheListedExtentsAndWritesProgress(t *testing.T) {
	dir := t.TempDir()
	src, dst, list, prog := filepath.Join(dir, "src"), filepath.Join(dir, "dst"), filepath.Join(dir, "list"), filepath.Join(dir, "progress")
	if err := os.WriteFile(src, bytes.Repeat([]byte("s"), mib), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, bytes.Repeat([]byte("x"), 2*mib), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteExtents(list, []guestcopy.Extent{ext(64<<10, 64<<10)}); err != nil {
		t.Fatal(err)
	}
	if err := Run(src, dst, ZeroStockArea, list, prog, 1000, 5000, &fakeFsck{}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if len(b) != 2*mib || b[0] != 0 || b[64<<10] != 's' || b[mib-1] != 0 || b[mib] != 'x' {
		t.Fatal("the target does not hold the listed extent, the zeroed gaps and what was already past the disk")
	}
	p, _ := os.ReadFile(prog)
	if want := "write 1049576 5000"; strings.TrimSpace(string(p)) != want {
		t.Fatalf("progress %q, want %q", p, want)
	}
	if err := Run(src, filepath.Join(dir, "no", "dst"), ZeroStockArea, list, prog, 0, 1, &fakeFsck{}, func(string) {}); err == nil {
		t.Error("an unwritable target passed")
	} else {
		var we *WriteError
		if !errors.As(err, &we) {
			t.Errorf("%T", err)
		}
	}
}

// A shrunk boot disk is a file as long as the old disk. Listing it up to the drive's size, and copying it, uses only that much.
func TestListUpToAndRunUseOnlyTheDrivesLengthOfALongerSource(t *testing.T) {
	dir := t.TempDir()
	src, dst, list, prog := filepath.Join(dir, "src"), filepath.Join(dir, "dst"), filepath.Join(dir, "list"), filepath.Join(dir, "progress")
	d, _ := ext4Disk(t, goodCfg())
	long := append(append([]byte{}, d.b...), bytes.Repeat([]byte{0}, 20*mib)...)
	if err := os.WriteFile(src, long, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, bytes.Repeat([]byte("x"), 12*mib), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := ListUpTo(src, 12*mib, ZeroAll, list, &fakeFsck{}, func(string) {})
	if err != nil || r.Total != 12*mib || r.Report.Size != 12*mib {
		t.Fatalf("%+v %v", r, err)
	}
	if err := Run(src, dst, ZeroAll, list, prog, 0, r.Total, &fakeFsck{}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); len(got) != 12*mib || bytes.Contains(got, []byte("x")) {
		t.Errorf("the drive holds %d bytes and was not all written", len(got))
	}
}

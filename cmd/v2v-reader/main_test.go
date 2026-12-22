package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classiccopy"
)

func TestCtlRefusesAVerbItDoesNotKnow(t *testing.T) {
	err := dispatch([]string{"ctl", "format-disk"}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "format-disk") {
		t.Fatalf("err %v", err)
	}
}

func TestReceiveRefusesAJobWithNoDisks(t *testing.T) {
	err := dispatch([]string{"receive"}, strings.NewReader(`{"moveId":"m-1","dir":"/nonexistent/x"}`), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "disks") {
		t.Fatalf("err %v", err)
	}
}

func TestCtlNeedsAVerb(t *testing.T) {
	if err := dispatch([]string{"ctl"}, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("want an error")
	}
}

func TestClassicListAndCopyMoveTheUsedBlocksOfAFile(t *testing.T) {
	dir := t.TempDir()
	src, dst, list, prog := dir+"/src", dir+"/dst", dir+"/list", dir+"/progress"
	if err := os.WriteFile(src, bytes.Repeat([]byte("s"), 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	// a file with no partition table and no filesystem is read whole, on any system
	if err := dispatch([]string{"classic-list", src, "1", list}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "1048576 whole" {
		t.Fatalf("listed %q", got)
	}
	if err := dispatch([]string{"classic-copy", src, dst, "1", list, prog, "0", "1048576"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, bytes.Repeat([]byte("s"), 1<<20)) {
		t.Fatal("the disk was not copied whole")
	}
}

func TestClassicCopyExitCodesNameTheSideThatFailed(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	err := dispatch([]string{"classic-list", dir + "/missing", "0", dir + "/list"}, strings.NewReader(""), &out)
	if exitCode(err) != 5 {
		t.Fatalf("a source that cannot be read: exit %d (%v)", exitCode(err), err)
	}
	os.WriteFile(dir+"/src", []byte("x"), 0o600)
	os.WriteFile(dir+"/list", []byte("0 1\n"), 0o600)
	err = dispatch([]string{"classic-copy", dir + "/src", dir + "/nodir/dst", "0", dir + "/list", dir + "/p", "0", "1"}, strings.NewReader(""), &out)
	if exitCode(err) != 6 {
		t.Fatalf("a target that cannot be written: exit %d (%v)", exitCode(err), err)
	}
	if exitCode(dispatch([]string{"classic-copy", "a"}, strings.NewReader(""), &out)) != 1 {
		t.Error("missing arguments are not exit 1")
	}
}

func TestClassicListAndCopyTakeTheZeroWholeDiskFlag(t *testing.T) {
	for in, want := range map[string]classiccopy.Zeroing{"0": classiccopy.ZeroNone, "1": classiccopy.ZeroStockArea, "2": classiccopy.ZeroAll, "3": classiccopy.ZeroAll, "4": classiccopy.ZeroAll} {
		got, err := zeroingArg(in)
		if err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if _, err := zeroingArg("5"); err == nil {
		t.Error("5 was accepted")
	}
}

// BOOT 3 and 4 are a boot disk written onto a bare metal drive that may need to be made smaller: 4 when the drive must also
// keep room for the EFI partition. A disk that fits is listed as before, and one that does not is refused with its own exit
// code, before anything is written.
func TestClassicListShrinksOnlyABootDiskThatDoesNotFitTheDrive(t *testing.T) {
	defer func(old classiccopy.ShrinkTools) { shrinkTools = old }(shrinkTools)
	shrinkTools = classiccopy.ShrinkTools{
		Run:  func(string, ...string) (string, error) { return "", errors.New("a tool ran") },
		Look: func(f string) (string, error) { return "/sbin/" + f, nil },
	}
	dir := t.TempDir()
	src := dir + "/src"
	if err := os.WriteFile(src, make([]byte, 20<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := dispatch([]string{"classic-list", src, "3", dir + "/list", "33554432", dir + "/image"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "20971520 whole" {
		t.Fatalf("a disk that fits the drive: %q", got)
	}
	if _, err := os.Stat(dir + "/image"); err == nil {
		t.Error("an image was made for a disk that fits")
	}
	err := dispatch([]string{"classic-list", src, "3", dir + "/list", "8388608", dir + "/image"}, strings.NewReader(""), &out)
	if exitCode(err) != 11 {
		t.Fatalf("a disk with no table: exit %d (%v)", exitCode(err), err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("the refusal names a path: %v", err)
	}
	// 20 MiB fits a 20.5 MiB drive, but not with the EFI partition's room
	err = dispatch([]string{"classic-list", src, "4", dir + "/list", "21495808", dir + "/image"}, strings.NewReader(""), &out)
	if exitCode(err) != 11 {
		t.Fatalf("a disk that leaves no room for the EFI partition: exit %d (%v)", exitCode(err), err)
	}
}

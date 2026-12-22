package classiccopy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

func TestNeedsShrinkAsksForTheEFIRoomOnlyWhenTheConversionAddsIt(t *testing.T) {
	const drive = 480 << 30
	for name, tc := range map[string]struct {
		src  uint64
		efi  bool
		want bool
	}{
		"fits":                   {100 << 30, true, false},
		"larger than the drive":  {drive + 1, false, true},
		"exactly the drive":      {drive, false, false},
		"exactly, but needs EFI": {drive, true, true},
		"leaves the EFI room":    {drive - EFIRoom, true, false},
	} {
		if got := NeedsShrink(tc.src, drive, tc.efi); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestPartitionEndLeavesTheEFIRoomAndIsAlignedToAMiB(t *testing.T) {
	drive := uint64(480_103_981_056)
	end := PartitionEnd(drive, EFIRoom)
	if end%mib != 0 || end+EFIRoom > drive || drive-(end+EFIRoom) >= mib {
		t.Errorf("end %d of drive %d", end, drive)
	}
}

func TestFitsCountsTenPercentAndTheSlackOnTheSmallestSize(t *testing.T) {
	if !Fits(100, 100+10+4, 4) || Fits(100, 100+10+3, 4) {
		t.Error("the margin is the smallest size, a tenth of it and the slack")
	}
}

func TestCheckShrinkLayout(t *testing.T) {
	const size = 100 * mib
	good := []Part{{Start: mib, Length: 10 * mib, FS: "ext4", Number: 1, Sector: 512}, {Start: 11 * mib, Length: 87 * mib, FS: "ext4", Number: 2, Sector: 512}}
	last, err := CheckShrinkLayout(good, size)
	if err != nil || last.Number != 2 {
		t.Fatalf("%+v %v", last, err)
	}
	xfs := []Part{good[0], {Start: 11 * mib, Length: 87 * mib, FS: "xfs", Number: 2, Sector: 512}}
	mbr := []Part{{Start: mib, Length: 98 * mib, FS: "ext4"}}
	short := []Part{{Start: mib, Length: 50 * mib, FS: "ext4", Number: 1, Sector: 512}}
	big := []Part{{Start: mib, Length: 98 * mib, FS: "ext4", Number: 1, Sector: 4096}}
	for name, tc := range map[string]struct {
		parts []Part
		code  string
	}{
		"xfs last":            {xfs, ShrinkNotExt4},
		"mbr":                 {mbr, ShrinkLayout},
		"free space after it": {short, ShrinkLayout},
		"4096 byte sectors":   {big, ShrinkLayout},
		"no partitions":       {nil, ShrinkLayout},
	} {
		_, err := CheckShrinkLayout(tc.parts, size)
		var se *ShrinkError
		if !errors.As(err, &se) || se.Code != tc.code {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// shrinkFake answers the tools the shrink runs, and records what it was asked.
type shrinkFake struct {
	calls   []string
	minimum string
	failOn  string
}

func (f *shrinkFake) run(name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.failOn == name {
		return "", errors.New(name + " exited 8")
	}
	switch {
	case name == "losetup" && len(args) > 0 && args[0] == "--find":
		return "/dev/loop7\n", nil
	case name == "resize2fs" && args[0] == "-P":
		return "resize2fs 1.47.0\nEstimated minimum size of the filesystem: " + f.minimum + "\n", nil
	case name == "sgdisk" && args[0] == "-i":
		return "Partition GUID code: 0FC63DAF-8483-4772-8E79-3D69D8477DE4 (Linux filesystem)\nPartition unique GUID: 11111111-2222-3333-4444-555555555555\nFirst sector: 2048 (at 1024.0 KiB)\nLast sector: 18433 (at 9.0 MiB)\nPartition size: 16384 sectors (8.0 MiB)\nAttribute flags: 0000000000000000\nPartition name: 'root fs'\n", nil
	}
	return "", nil
}

func (f *shrinkFake) look(string) (string, error) { return "/sbin/x", nil }

// shrinkDisk is an 11 MiB GPT disk whose one ext4 partition runs from 1 MiB to 9 MiB and which has 2 MiB after it, as a real
// disk has its backup table there.
func shrinkDisk(t *testing.T) (*img, uint64) {
	d := newImg(11 * mib)
	d.gpt(512, [2]uint64{2048, 18433})
	copy(d.b[mib:], buildExt4(t, goodCfg()).b)
	return d, uint64(len(d.b))
}

func smallParams() ShrinkParams { return ShrinkParams{Drive: 8 * mib, EFIRoom: mib, Slack: 1 << 20} }

func TestShrinkChecksSizesAndResizesTheCopyNotTheSource(t *testing.T) {
	d, size := shrinkDisk(t)
	f := &shrinkFake{minimum: "2000"}
	image := filepath.Join(t.TempDir(), "boot.img")
	res, err := Shrink(d, size, image, smallParams(), ShrinkTools{Run: f.run, Look: f.look}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if res.PartEnd != 7*mib || res.MinBytes != 2000*1024 {
		t.Errorf("%+v", res)
	}
	st, err := os.Stat(image)
	if err != nil || st.Size() != int64(smallParams().Drive) {
		t.Fatalf("the image is not a file of the drive's size, so its partition table would describe a disk the drive is not: %v %v", st, err)
	}
	want := []string{
		"losetup --find --show --offset 1048576 --sizelimit 8389632 " + image,
		"sh -c e2fsck -f -p \"$1\"; [ $? -le 1 ] sh /dev/loop7",
		"resize2fs -P /dev/loop7",
		"resize2fs /dev/loop7 12288s",
		"losetup -d /dev/loop7",
		"sgdisk -i 1 " + image,
		"sgdisk -d 1 -n 1:2048:14335 -t 1:0FC63DAF-8483-4772-8E79-3D69D8477DE4 -u 1:11111111-2222-3333-4444-555555555555 -c 1:root fs " + image,
		"sgdisk -e " + image,
	}
	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(f.calls, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range f.calls {
		if strings.Contains(c, "/dev/csrc") {
			t.Errorf("a tool was pointed at the source: %s", c)
		}
	}
}

func TestShrinkRefusesWhenTheSmallestSizeDoesNotFitAndWritesNothingToTheDrive(t *testing.T) {
	d, size := shrinkDisk(t)
	f := &shrinkFake{minimum: "9000"} // 9 MB in 1 KiB blocks: more than the 6 MiB partition holds
	_, err := Shrink(d, size, filepath.Join(t.TempDir(), "boot.img"), smallParams(), ShrinkTools{Run: f.run, Look: f.look}, func(string) {})
	var se *ShrinkError
	if !errors.As(err, &se) || se.Code != ShrinkNoFit {
		t.Fatalf("got %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "resize2fs /") || strings.HasPrefix(c, "sgdisk") {
			t.Errorf("the image was changed after the refusal: %s", c)
		}
	}
	if !strings.Contains(se.Detail, "fits") || strings.Contains(se.Error(), "/dev/") {
		t.Errorf("the refusal text: %q", se.Error())
	}
}

func TestShrinkFailureOfAToolIsAShrinkFailureAndDetachesTheLoop(t *testing.T) {
	d, size := shrinkDisk(t)
	f := &shrinkFake{minimum: "2000", failOn: "resize2fs"}
	_, err := Shrink(d, size, filepath.Join(t.TempDir(), "boot.img"), smallParams(), ShrinkTools{Run: f.run, Look: f.look}, func(string) {})
	var se *ShrinkError
	if !errors.As(err, &se) || se.Code != ShrinkFailed {
		t.Fatalf("got %v", err)
	}
	if last := f.calls[len(f.calls)-1]; last != "losetup -d /dev/loop7" {
		t.Errorf("the loop was not detached: %v", f.calls)
	}
}

func TestShrinkRefusesAnXFSLastPartitionBeforeReadingAnything(t *testing.T) {
	d := newImg(11 * mib)
	d.gpt(512, [2]uint64{2048, 18433})
	d.xfsAt(mib)
	f := &shrinkFake{}
	_, err := Shrink(d, 11*mib, filepath.Join(t.TempDir(), "boot.img"), smallParams(), ShrinkTools{Run: f.run, Look: f.look}, func(string) {})
	var se *ShrinkError
	if !errors.As(err, &se) || se.Code != ShrinkNotExt4 || len(f.calls) != 0 {
		t.Fatalf("got %v, calls %v", err, f.calls)
	}
}

func TestCopyNonZeroLeavesZeroBlocksUnwritten(t *testing.T) {
	src := newImg(3 * chunk)
	src.b[chunk+5] = 7
	dst := &countWriter{}
	if err := CopyNonZero(src, dst, []guestcopy.Extent{{Offset: 0, Length: 3 * chunk}}); err != nil {
		t.Fatal(err)
	}
	if len(dst.offs) != 1 || dst.offs[0] != chunk {
		t.Errorf("wrote at %v, want only the block that holds data", dst.offs)
	}
}

type countWriter struct{ offs []int64 }

func (c *countWriter) WriteAt(p []byte, off int64) (int, error) {
	c.offs = append(c.offs, off)
	return len(p), nil
}

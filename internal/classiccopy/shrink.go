package classiccopy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

// Making a Classic boot disk smaller so that it fits a bare metal drive (spec docs/specs/2026-11-30-bare-metal-target.md,
// section 22). The source is read-only and is never changed: the used blocks of the boot disk are written into a sparse image
// file, and the last ext4 file system and its partition are made smaller on that image. The image is then copied to the drive
// as any source is.

const mib = 1 << 20

// EFIRoom is what the conversion of a BIOS guest adds after the guest's partitions: the 512 MiB EFI system partition and 1 MiB
// of alignment (spec 3.7, D357).
const EFIRoom = 513 << 20

// SlackBytes is the fixed part of the margin: 4 GiB for the free space resize2fs needs to move blocks and for the guest to run.
const SlackBytes = 4 << 30

// The codes of a refusal or failure of the shrink. The reader gives each its own exit code (ShrinkExit).
const (
	ShrinkNotExt4 = "not-ext4"
	ShrinkLayout  = "layout"
	ShrinkNoFit   = "no-fit"
	ShrinkScratch = "scratch"
	ShrinkFailed  = "failed"
)

// ShrinkExit is the exit code of v2v-reader for a code of ShrinkError.
func ShrinkExit(code string) int {
	switch code {
	case ShrinkNotExt4:
		return 10
	case ShrinkLayout:
		return 11
	case ShrinkNoFit:
		return 12
	case ShrinkScratch:
		return 13
	}
	return 14
}

// ShrinkError says why a boot disk was not made smaller. Its text names sizes and the disk only: no host, no address and no
// output of a tool, because it reaches the person who started the move (D419). What a tool said goes to the log.
type ShrinkError struct {
	Code   string
	Detail string
}

func (e *ShrinkError) Error() string { return e.Detail }

// NeedsShrink says whether a boot disk of srcSize bytes must be made smaller to go onto a drive of driveSize bytes. When the
// conversion adds an EFI partition, that room is counted too. One rule serves the plan, the move and the reader.
func NeedsShrink(srcSize, driveSize uint64, efiRoom bool) bool {
	need := srcSize
	if efiRoom {
		need += EFIRoom
	}
	return need > driveSize
}

// PartitionEnd is the byte after the last partition once it is made smaller: the drive less the room for the EFI partition,
// rounded down to a whole MiB.
func PartitionEnd(drive, room uint64) uint64 { return (drive - room) / mib * mib }

// Fits says whether a file system whose smallest size is minBytes may be shrunk into room bytes: the smallest size, a tenth
// of it and slack bytes must fit (spec 22.3).
func Fits(minBytes, room, slack uint64) bool { return minBytes+minBytes/10+slack <= room }

// CheckShrinkLayout checks that the disk's last partition is the one to shrink: a GPT with 512-byte sectors, whose last partition
// is ext4 and runs to the end of the disk, where the backup table lies. Anything else is refused: a file system that cannot be
// made smaller (XFS), a table the tool cannot rewrite (MBR), or free space after the partition.
func CheckShrinkLayout(parts []Part, size uint64) (Part, error) {
	if len(parts) == 0 {
		return Part{}, &ShrinkError{ShrinkLayout, "the boot disk has no partition table the tool can change"}
	}
	last := slices.MaxFunc(parts, func(a, b Part) int {
		switch {
		case a.Start < b.Start:
			return -1
		case a.Start > b.Start:
			return 1
		}
		return 0
	})
	switch {
	case last.FS != "ext4" && last.FS != "":
		return Part{}, &ShrinkError{ShrinkNotExt4, fmt.Sprintf("the last partition of the boot disk holds %s, and only an ext4 file system can be made smaller", last.FS)}
	case last.FS == "":
		return Part{}, &ShrinkError{ShrinkNotExt4, "the last partition of the boot disk does not hold an ext4 file system, and only an ext4 file system can be made smaller"}
	case last.Number == 0 || last.Sector != 512:
		return Part{}, &ShrinkError{ShrinkLayout, "the boot disk has no GPT with 512-byte sectors, which is the only table the tool can change"}
	case last.Start+last.Length+2*mib < size:
		return Part{}, &ShrinkError{ShrinkLayout, "the last partition of the boot disk does not run to the end of the disk, so it cannot be made smaller to fit"}
	}
	return last, nil
}

// ShrinkParams is what the shrink must fit: the drive's size, the room kept after the last partition and the slack of the
// margin. The reader uses ShrinkDefaults; the tests use small numbers.
type ShrinkParams struct {
	Drive, EFIRoom, Slack uint64
}

// ShrinkDefaults is the parameters for a drive of drive bytes.
func ShrinkDefaults(drive uint64) ShrinkParams {
	return ShrinkParams{Drive: drive, EFIRoom: EFIRoom, Slack: SlackBytes}
}

// ShrinkTools runs the programs the shrink needs. The tests use a fake.
type ShrinkTools struct {
	Run  func(name string, args ...string) (string, error)
	Look func(file string) (string, error)
}

// NewShrinkTools is the worker's tools.
func NewShrinkTools() ShrinkTools { return ShrinkTools{Run: runCommand, Look: lookPath} }

// Available says why the shrink cannot run (a tool is missing), or is nil.
func (t ShrinkTools) Available() error {
	for _, tool := range []string{"e2fsck", "resize2fs", "sgdisk", "losetup"} {
		if _, err := t.Look(tool); err != nil {
			return fmt.Errorf("%s is not installed on the worker", tool)
		}
	}
	return nil
}

// ShrinkResult is what a shrink found.
type ShrinkResult struct {
	MinBytes uint64 // the smallest size of the file system, from resize2fs -P
	PartEnd  uint64 // the byte after the last partition, once it is smaller
}

var (
	minSizeRE  = regexp.MustCompile(`minimum size of the filesystem: (\d+)`)
	typeGUIDRE = regexp.MustCompile(`(?m)^Partition GUID code: ([0-9A-Fa-f-]+)`)
	uniqueRE   = regexp.MustCompile(`(?m)^Partition unique GUID: ([0-9A-Fa-f-]+)`)
	nameRE     = regexp.MustCompile(`(?m)^Partition name: '(.*)'`)
	firstSecRE = regexp.MustCompile(`(?m)^First sector: (\d+)`)
)

// Shrink makes the last partition of the boot disk src smaller, on a sparse image at imagePath of the same size, so that the
// disk's used data fits params.Drive with the EFI room after it. It refuses, before anything changes, a layout it cannot work
// on; it refuses with ShrinkNoFit, after the file system's smallest size is read, one that does not fit. A tool that fails is
// ShrinkFailed, and a volume that fills is ShrinkScratch.
func Shrink(src io.ReaderAt, size uint64, imagePath string, p ShrinkParams, tools ShrinkTools, logf func(string)) (res ShrinkResult, err error) {
	parts, err := ReadTable(src, size)
	if err != nil {
		return res, &ShrinkError{ShrinkLayout, "the partition table of the boot disk cannot be read"}
	}
	last, err := CheckShrinkLayout(parts, size)
	if err != nil {
		return res, err
	}
	extents, _, report := Plan("boot disk", src, size, nil, logf)
	for _, pr := range report.Parts {
		if pr.Start == last.Start && pr.Whole {
			return res, &ShrinkError{ShrinkFailed, "the used blocks of the last partition cannot be listed (" + pr.Reason + "), so its file system cannot be made smaller"}
		}
	}
	end := PartitionEnd(p.Drive, p.EFIRoom)
	if end <= last.Start+mib {
		return res, &ShrinkError{ShrinkNoFit, fmt.Sprintf("the drive of %d MiB leaves no room for the last partition of the boot disk", p.Drive>>20)}
	}
	res.PartEnd = end
	room := end - last.Start

	image, err := os.OpenFile(imagePath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return res, &ShrinkError{ShrinkScratch, "the worker's scratch space cannot be used for the copy of the boot disk"}
	}
	defer image.Close()
	if err := image.Truncate(int64(size)); err != nil {
		return res, &ShrinkError{ShrinkScratch, "the worker's scratch space cannot hold a copy of the boot disk"}
	}
	if err := CopyNonZero(src, image, extents); err != nil {
		var re *ReadError
		if errors.As(err, &re) || errors.Is(err, syscall.ENOSPC) {
			if errors.As(err, &re) {
				return res, err
			}
			return res, &ShrinkError{ShrinkScratch, "the worker's scratch space is full before the used blocks of the boot disk are copied"}
		}
		return res, &ShrinkError{ShrinkFailed, "the used blocks of the boot disk could not be copied"}
	}
	if err := image.Sync(); err != nil {
		return res, &ShrinkError{ShrinkScratch, "the worker's scratch space could not hold the copy of the boot disk"}
	}

	failed := func(what string, err error) error {
		logf(what + ": " + err.Error())
		return &ShrinkError{ShrinkFailed, "the " + what + " of the boot disk's file system failed"}
	}
	out, err := tools.Run("losetup", "--find", "--show", "--offset", strconv.FormatUint(last.Start, 10), "--sizelimit", strconv.FormatUint(last.Length, 10), imagePath)
	if err != nil {
		return res, failed("attach", err)
	}
	dev := strings.TrimSpace(out)
	if !strings.HasPrefix(dev, "/dev/loop") {
		return res, failed("attach", fmt.Errorf("losetup gave %q", dev))
	}
	detached := false
	detach := func() error {
		if detached {
			return nil
		}
		detached = true
		_, derr := tools.Run("losetup", "-d", dev)
		return derr
	}
	defer func() {
		if derr := detach(); derr != nil && err == nil {
			err = failed("detach", derr)
		}
	}()
	// e2fsck exits 1 when it corrected something, which is not a failure; 2 and more are.
	if _, err := tools.Run("sh", "-c", `e2fsck -f -p "$1"; [ $? -le 1 ]`, "sh", dev); err != nil {
		return res, failed("check", err)
	}
	out, err = tools.Run("resize2fs", "-P", dev)
	if err != nil {
		return res, failed("size read", err)
	}
	m := minSizeRE.FindStringSubmatch(out)
	if m == nil {
		return res, failed("size read", errors.New("no size in the answer"))
	}
	blocks, _ := strconv.ParseUint(m[1], 10, 64)
	bs, err := fsBlockSize(image, last.Start)
	if err != nil {
		return res, failed("size read", err)
	}
	res.MinBytes = blocks * bs
	if !Fits(res.MinBytes, room, p.Slack) {
		return res, &ShrinkError{ShrinkNoFit, fmt.Sprintf("the used data of the boot disk needs %s with its margin, but only %s fits on the drive after the room kept for the EFI partition", sizeText(res.MinBytes+res.MinBytes/10+p.Slack), sizeText(room))}
	}
	if _, err := tools.Run("resize2fs", dev, strconv.FormatUint(room/512, 10)+"s"); err != nil {
		return res, failed("shrink", err)
	}
	if err := detach(); err != nil {
		return res, failed("detach", err)
	}
	if err := shrinkPartition(tools, imagePath, last, end); err != nil {
		return res, failed("partition change", err)
	}
	// The image is still as long as the old disk, so its partition table says the disk ends there. Only the drive's length of
	// it is written, so the image is cut to that and the backup table is moved to its end: otherwise the drive holds a table
	// whose last usable sector lies past the drive, which the kernel rejects, and no partition shows on it (#853).
	if err := image.Truncate(int64(p.Drive)); err != nil {
		return res, failed("partition change", err)
	}
	if _, err := tools.Run("sgdisk", "-e", imagePath); err != nil {
		return res, failed("partition change", err)
	}
	return res, nil
}

// fsBlockSize is the block size of the ext4 file system that starts at start.
func fsBlockSize(r io.ReaderAt, start uint64) (uint64, error) {
	b := make([]byte, 4)
	if _, err := r.ReadAt(b, int64(start)+1024+24); err != nil {
		return 0, err
	}
	shift := uint64(b[0]) | uint64(b[1])<<8
	if shift > 6 {
		return 0, errors.New("the block size in the superblock is not one ext4 uses")
	}
	return 1024 << shift, nil
}

// shrinkPartition makes the GPT entry of last end at byte end on the image, keeping its type, its unique id and its name.
func shrinkPartition(tools ShrinkTools, image string, last Part, end uint64) error {
	n := strconv.Itoa(last.Number)
	out, err := tools.Run("sgdisk", "-i", n, image)
	if err != nil {
		return err
	}
	typ, uid, name, first := typeGUIDRE.FindStringSubmatch(out), uniqueRE.FindStringSubmatch(out), nameRE.FindStringSubmatch(out), firstSecRE.FindStringSubmatch(out)
	if typ == nil || uid == nil || first == nil {
		return errors.New("sgdisk did not give the partition's type, id and first sector")
	}
	if want := strconv.FormatUint(last.Start/512, 10); first[1] != want {
		return fmt.Errorf("the partition starts at sector %s, not %s", first[1], want)
	}
	args := []string{"-d", n, "-n", fmt.Sprintf("%s:%s:%d", n, first[1], end/512-1), "-t", n + ":" + typ[1], "-u", n + ":" + uid[1]}
	if name != nil && name[1] != "" {
		args = append(args, "-c", n+":"+name[1])
	}
	_, err = tools.Run("sgdisk", append(args, image)...)
	return err
}

// CopyNonZero writes each listed range of src to dst in chunks, and leaves a chunk that is all zeros unwritten, so that a
// sparse destination takes space only for data. A read error is a *ReadError.
func CopyNonZero(src io.ReaderAt, dst io.WriterAt, list []guestcopy.Extent) error {
	buf := make([]byte, chunk)
	for _, e := range list {
		for off, end := e.Offset, e.Offset+e.Length; off < end; {
			n := min(uint64(chunk), end-off)
			data := buf[:n]
			if got, err := src.ReadAt(data, int64(off)); uint64(got) < n {
				if err == nil || err == io.EOF {
					err = io.ErrUnexpectedEOF
				}
				return &ReadError{fmt.Errorf("at byte %d: %w", off, err)}
			}
			if !allZero(data) {
				if _, err := dst.WriteAt(data, int64(off)); err != nil {
					return err
				}
			}
			off += n
		}
	}
	return nil
}

// sizeText is a size in GiB, or in MiB when it is under one GiB.
func sizeText(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MiB", b>>20)
}

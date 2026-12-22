package guestcopy

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

// Disk is a whole physical disk of the guest with what the first copy needs to know about it.
type Disk struct {
	Name string
	Path string // the device node, opened read-only through guestlink.OpenSource
	// Major and Minor are the kernel's numbers for the whole disk, which the tracker names a disk by.
	Major, Minor uint32
	Size         uint64
	Parts        []Partition
}

// notDisk lists the kinds of block device that are not a whole physical disk the worker copies.
var notDisk = []string{"loop", "ram", "zram", "dm-", "md", "sr", "nbd", "fd"}

type mountKey struct{ major, minor uint32 }

type mountEntry struct{ fsType, mount string }

// ListDisks reads the block devices from sysBlock (/sys/block) and the mounts from mountinfo (/proc/self/mountinfo).
// Disks come in name order; names are not trusted to be the same after a reboot, so callers match by size (Assign).
func ListDisks(sysBlock string, mountinfo io.Reader) ([]Disk, error) {
	mounts, err := parseMountinfo(mountinfo)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(sysBlock)
	if err != nil {
		return nil, err
	}
	var disks []Disk
	for _, e := range entries {
		name := e.Name()
		if slices.ContainsFunc(notDisk, func(p string) bool { return strings.HasPrefix(name, p) }) {
			continue
		}
		dir := filepath.Join(sysBlock, name)
		sectors, err := readUint(filepath.Join(dir, "size"))
		if err != nil {
			return nil, err
		}
		d := Disk{Name: name, Path: "/dev/" + name, Size: sectors * 512}
		major, minor, err := readDev(filepath.Join(dir, "dev"))
		if err != nil {
			return nil, err
		}
		d.Major, d.Minor = major, minor
		subs, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, s := range subs {
			if _, err := os.Stat(filepath.Join(dir, s.Name(), "partition")); err != nil {
				continue
			}
			p, err := readPartition(filepath.Join(dir, s.Name()), mounts)
			if err != nil {
				return nil, err
			}
			d.Parts = append(d.Parts, p)
		}
		slices.SortFunc(d.Parts, func(a, b Partition) int { return cmp.Compare(a.Start, b.Start) })
		if m, ok := mounts[mountKey{major, minor}]; ok && len(d.Parts) == 0 {
			d.Parts = []Partition{{Length: d.Size, Major: major, Minor: minor, FSType: m.fsType, Mount: m.mount}}
		}
		disks = append(disks, d)
	}
	return disks, nil
}

func readPartition(dir string, mounts map[mountKey]mountEntry) (Partition, error) {
	start, err := readUint(filepath.Join(dir, "start"))
	if err != nil {
		return Partition{}, err
	}
	sectors, err := readUint(filepath.Join(dir, "size"))
	if err != nil {
		return Partition{}, err
	}
	major, minor, err := readDev(filepath.Join(dir, "dev"))
	if err != nil {
		return Partition{}, err
	}
	p := Partition{Start: start * 512, Length: sectors * 512, Major: major, Minor: minor}
	if m, ok := mounts[mountKey{major, minor}]; ok {
		p.FSType, p.Mount = m.fsType, m.mount
	}
	return p, nil
}

func readUint(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func readDev(path string) (uint32, uint32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	var major, minor uint32
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d:%d", &major, &minor); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", path, err)
	}
	return major, minor, nil
}

// parseMountinfo keeps, for each device, the mount of the filesystem's root when there is one (a bind mount of a
// subdirectory is not where the filesystem's extents are listed from).
func parseMountinfo(r io.Reader) (map[mountKey]mountEntry, error) {
	out := map[mountKey]mountEntry{}
	root := map[mountKey]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		left, right, ok := strings.Cut(sc.Text(), " - ")
		if !ok {
			continue
		}
		f := strings.Fields(left)
		g := strings.Fields(right)
		if len(f) < 5 || len(g) < 1 {
			continue
		}
		var k mountKey
		if _, err := fmt.Sscanf(f[2], "%d:%d", &k.major, &k.minor); err != nil {
			continue
		}
		isRoot := f[3] == "/"
		if _, seen := out[k]; seen && (root[k] || !isRoot) {
			continue
		}
		out[k] = mountEntry{fsType: g[0], mount: unescape(f[4])}
		root[k] = isRoot
	}
	return out, sc.Err()
}

// unescape undoes the octal escapes the kernel uses for a space, tab, newline or backslash in a path.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// configDiskMax is the size of Classic's metadata disk: 64 MiB and 16 KiB, 67125248 bytes (D232, #636).
const configDiskMax = 64<<20 + 16<<10

// smallestPlannedDisk is the smallest disk a plan can list: --machine-disk-gb takes whole gigabytes of 1 or more.
const smallestPlannedDisk = 1 << 30

// IsConfigDisk says whether a disk of size bytes is a disk the move leaves out (D232, D460): a configuration disk of no
// more than 64 MiB with a filesystem (FAT, ISO 9660 or ext) labelled config-2 (Classic) or cidata (cloud-init NoCloud, on
// every VPC server), or a swap area smaller than the smallest disk a plan lists. Role decides, not the device name.
func IsConfigDisk(r io.ReaderAt, size uint64) bool {
	if size > configDiskMax && size >= smallestPlannedDisk {
		return false
	}
	buf := make([]byte, 0x8028+32)
	n, _ := r.ReadAt(buf, 0)
	buf = buf[:n]
	if len(buf) >= 4096 && string(buf[4086:4096]) == "SWAPSPACE2" && size < smallestPlannedDisk {
		return true
	}
	if size > configDiskMax {
		return false
	}
	label := func(off, length int) string {
		if off+length > len(buf) {
			return ""
		}
		return strings.TrimRight(string(bytes.TrimRight(buf[off:off+length], "\x00")), " ")
	}
	var got string
	switch {
	case len(buf) >= 0x8006 && string(buf[0x8001:0x8006]) == "CD001":
		got = label(0x8028, 32)
	case len(buf) > 1082 && buf[1080] == 0x53 && buf[1081] == 0xEF:
		got = label(1144, 16)
	case len(buf) > 90 && string(buf[82:87]) == "FAT32":
		got = label(71, 11)
	case len(buf) > 62 && string(buf[54:57]) == "FAT":
		got = label(43, 11)
	}
	return got == "config-2" || strings.EqualFold(got, "cidata")
}

// bootDiskSlack is how much larger than Classic reports a guest's disk may be: Classic says 25 GB for a boot disk that is
// a few KiB bigger (#577, #632). A hardware RAID volume of a bare metal server is bigger by more, because Classic gives its
// size as a round decimal figure ("4 TB" for 4000225165312 bytes), so the slack also grows by 0.01% of the planned size.
const bootDiskSlack = 16 << 20

// slackFor is the most that a disk of the planned size may be larger than the plan says.
func slackFor(planned uint64) uint64 { return bootDiskSlack + planned/10000 }

// Assign pairs the disks the guest has, minus its config disk, with the sizes the plan lists, by size, because device
// names differ between boots. A planned size that no disk has exactly takes a disk that is larger by at most bootDiskSlack.
// It returns them in plan order. A guest disk the plan does not list, or a planned disk the guest lacks, is an error: a
// disk that was added or resized stops the move (spec 6).
func Assign(disks []Disk, planned []uint64) ([]Disk, error) {
	out := make([]Disk, len(planned))
	taken := make([]bool, len(disks))
	done := make([]bool, len(planned))
	// the first planned disk is the boot disk: it takes the disk that holds the root file system when that disk fits it, so a
	// data disk of exactly the planned size is not taken for it
	if len(planned) > 0 {
		for j, d := range disks {
			if d.Size >= planned[0] && d.Size-planned[0] <= slackFor(planned[0]) && slices.ContainsFunc(d.Parts, func(p Partition) bool { return p.Mount == "/" }) {
				taken[j], done[0], out[0] = true, true, d
				break
			}
		}
	}
	// slack is 0 for the exact sizes, which go first so that a close size never takes a disk that is an exact match
	for _, loose := range []bool{false, true} {
		for i, size := range planned {
			if done[i] {
				continue
			}
			slack := uint64(0)
			if loose {
				slack = slackFor(size)
			}
			for j, d := range disks {
				if !taken[j] && d.Size >= size && d.Size-size <= slack {
					taken[j], done[i], out[i] = true, true, d
					break
				}
			}
		}
	}
	for i, size := range planned {
		if !done[i] {
			return nil, fmt.Errorf("the plan lists a disk of %d bytes that this guest does not have", size)
		}
	}
	for j, d := range disks {
		if !taken[j] {
			return nil, fmt.Errorf("disk %s (%d bytes) is not in the plan", d.Name, d.Size)
		}
	}
	return out, nil
}

// WithoutConfigDisk drops the disks IsConfigDisk names (D232, D460). open is guestlink.OpenSource: read-only, never writable.
func WithoutConfigDisk(disks []Disk, open func(path string) (*guestlink.Source, error)) ([]Disk, error) {
	var out []Disk
	for _, d := range disks {
		f, err := open(d.Path)
		if err != nil {
			return nil, err
		}
		config := IsConfigDisk(f, d.Size)
		f.Close()
		if !config {
			out = append(out, d)
		}
	}
	return out, nil
}

package guestwin

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

// DiskExtent is a run of bytes of one disk that a volume occupies (DISK_EXTENT).
type DiskExtent struct {
	Disk           uint32
	Offset, Length uint64
}

// VolumeInfo is one volume as Windows lists it: its volume GUID path, the name of its file system ("NTFS", or empty when
// Windows cannot say), and where it lies on disk.
type VolumeInfo struct {
	Path    string
	FS      string
	Extents []DiskExtent
}

// ParseVolumeDiskExtents reads the output of IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS: a VOLUME_DISK_EXTENTS, which is a count
// of extents (DWORD), padding to 8 bytes, then that many DISK_EXTENT of DiskNumber (DWORD, padded), StartingOffset and
// ExtentLength (8 bytes each). Layout from the cited struct definitions; the padding is the C compiler's alignment of a
// LARGE_INTEGER (tested on a real server in the lab run, see the plan).
func ParseVolumeDiskExtents(b []byte) ([]DiskExtent, error) {
	const head, size = 8, 24
	if len(b) < head {
		return nil, errors.New("the volume's disk extents are shorter than their header")
	}
	n := int(binary.LittleEndian.Uint32(b))
	if n < 0 || len(b) < head+n*size {
		return nil, fmt.Errorf("the volume's disk extents say %d extents but hold %d bytes", n, len(b))
	}
	out := make([]DiskExtent, n)
	for i := range out {
		o := head + i*size
		out[i] = DiskExtent{
			Disk:   binary.LittleEndian.Uint32(b[o:]),
			Offset: binary.LittleEndian.Uint64(b[o+8:]),
			Length: binary.LittleEndian.Uint64(b[o+16:]),
		}
	}
	return out, nil
}

// DiskName is the name the agent gives physical drive n, and the way its device is opened is DiskPath.
func DiskName(n uint32) string { return fmt.Sprintf("PhysicalDrive%d", n) }

// DiskPath is the device path of physical drive n in the Win32 device namespace.
func DiskPath(n uint32) string { return `\\.\` + DiskName(n) }

// DiskNumber is the number of the physical drive a Disk from BuildDisks stands for. It is kept in Major, the field that the
// Linux agent uses for the kernel's number of the disk; Windows has no Minor.
func DiskNumber(d guestcopy.Disk) uint32 { return d.Major }

// BuildDisks makes the agent's disk list from the physical drives and the volumes on them, in drive number order. A volume
// whose single extent lies on a known drive becomes a partition of that drive, with its file system name in lower case; a
// volume that spans drives, or lies on a drive that is not listed, is left out and each such volume is said once in notes,
// so the copy reads the space it occupies whole. Space that is in no volume (the partition table, the boot and recovery
// partitions) is read whole too.
func BuildDisks(disks []DiskInfo, vols []VolumeInfo) (out []guestcopy.Disk, notes []string) {
	byNumber := map[uint32]int{}
	sorted := slices.Clone(disks)
	slices.SortFunc(sorted, func(a, b DiskInfo) int { return cmp.Compare(a.Number, b.Number) })
	for i, d := range sorted {
		byNumber[d.Number] = i
		out = append(out, guestcopy.Disk{Name: DiskName(d.Number), Path: DiskPath(d.Number), Major: d.Number, Size: d.Size})
	}
	for _, v := range vols {
		if len(v.Extents) != 1 {
			notes = append(notes, fmt.Sprintf("volume %s lies on %d extents, so it is read whole", v.Path, len(v.Extents)))
			continue
		}
		e := v.Extents[0]
		i, ok := byNumber[e.Disk]
		if !ok {
			notes = append(notes, fmt.Sprintf("volume %s lies on disk %d, which is not a listed disk, so it is not mapped", v.Path, e.Disk))
			continue
		}
		out[i].Parts = append(out[i].Parts, guestcopy.Partition{Start: e.Offset, Length: e.Length, FSType: strings.ToLower(v.FS), Mount: v.Path})
	}
	for i := range out {
		slices.SortFunc(out[i].Parts, func(a, b guestcopy.Partition) int { return cmp.Compare(a.Start, b.Start) })
	}
	return out, notes
}

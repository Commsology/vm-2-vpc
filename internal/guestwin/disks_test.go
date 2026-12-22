package guestwin

import (
	"encoding/binary"
	"reflect"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

// volumeExtents builds a VOLUME_DISK_EXTENTS buffer: NumberOfDiskExtents (4 bytes, then 4 of padding so the extents are
// 8-aligned), then one DISK_EXTENT each: DiskNumber (4, then 4 of padding), StartingOffset (8), ExtentLength (8).
func volumeExtents(ext ...[3]uint64) []byte {
	b := make([]byte, 8+24*len(ext))
	binary.LittleEndian.PutUint32(b, uint32(len(ext)))
	for i, e := range ext {
		o := 8 + 24*i
		binary.LittleEndian.PutUint32(b[o:], uint32(e[0]))
		binary.LittleEndian.PutUint64(b[o+8:], e[1])
		binary.LittleEndian.PutUint64(b[o+16:], e[2])
	}
	return b
}

func TestParseVolumeDiskExtentsReadsEachExtent(t *testing.T) {
	got, err := ParseVolumeDiskExtents(volumeExtents([3]uint64{2, 1 << 20, 100 << 20}, [3]uint64{3, 4096, 8192}))
	if err != nil {
		t.Fatal(err)
	}
	want := []DiskExtent{{Disk: 2, Offset: 1 << 20, Length: 100 << 20}, {Disk: 3, Offset: 4096, Length: 8192}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestParseVolumeDiskExtentsRefusesATruncatedBuffer(t *testing.T) {
	b := volumeExtents([3]uint64{0, 0, 1}, [3]uint64{1, 0, 1})
	if _, err := ParseVolumeDiskExtents(b[:len(b)-1]); err == nil {
		t.Fatal("a buffer too short for its own count was accepted")
	}
	if _, err := ParseVolumeDiskExtents(b[:3]); err == nil {
		t.Fatal("a buffer shorter than its header was accepted")
	}
}

func TestBuildDisksPlacesEachVolumeOnItsDisk(t *testing.T) {
	disks := []DiskInfo{{Number: 2, Size: 200 << 30}, {Number: 0, Size: 100 << 30}}
	vols := []VolumeInfo{
		{Path: `\\?\Volume{a}\`, FS: "NTFS", Extents: []DiskExtent{{Disk: 0, Offset: 1 << 20, Length: 99 << 30}}},
		{Path: `\\?\Volume{b}\`, FS: "NTFS", Extents: []DiskExtent{{Disk: 2, Offset: 1 << 20, Length: 199 << 30}}},
	}
	got, notes := BuildDisks(disks, vols)
	if len(notes) != 0 {
		t.Fatalf("%v", notes)
	}
	if len(got) != 2 || got[0].Name != "PhysicalDrive0" || got[1].Name != "PhysicalDrive2" {
		t.Fatalf("disks must be in number order: %+v", got)
	}
	d := got[0]
	if d.Path != `\\.\PhysicalDrive0` || d.Major != 0 || d.Size != 100<<30 || DiskNumber(d) != 0 || DiskNumber(got[1]) != 2 {
		t.Fatalf("%+v", d)
	}
	want := guestcopy.Partition{Start: 1 << 20, Length: 99 << 30, FSType: "ntfs", Mount: `\\?\Volume{a}\`}
	if len(d.Parts) != 1 || d.Parts[0] != want {
		t.Fatalf("%+v", d.Parts)
	}
}

func TestBuildDisksLeavesASpannedVolumeUnmappedAndSaysSo(t *testing.T) {
	disks := []DiskInfo{{Number: 0, Size: 10 << 30}, {Number: 1, Size: 10 << 30}}
	vols := []VolumeInfo{{Path: `\\?\Volume{s}\`, FS: "NTFS", Extents: []DiskExtent{{Disk: 0, Offset: 0, Length: 5 << 30}, {Disk: 1, Offset: 0, Length: 5 << 30}}}}
	got, notes := BuildDisks(disks, vols)
	if len(got[0].Parts) != 0 || len(got[1].Parts) != 0 {
		t.Fatalf("a volume on two disks must not be given to either: %+v", got)
	}
	if len(notes) != 1 {
		t.Fatalf("the reason must be said once: %v", notes)
	}
}

func TestBuildDisksSkipsAVolumeThatIsNotOnAKnownDisk(t *testing.T) {
	got, notes := BuildDisks([]DiskInfo{{Number: 0, Size: 1 << 30}}, []VolumeInfo{{Path: "v", FS: "NTFS", Extents: []DiskExtent{{Disk: 9, Offset: 0, Length: 1}}}})
	if len(got[0].Parts) != 0 || len(notes) != 1 {
		t.Fatalf("%+v %v", got, notes)
	}
}

func TestBuildDisksKeepsAVolumeWithNoFileSystemNameAsUnknown(t *testing.T) {
	got, _ := BuildDisks([]DiskInfo{{Number: 0, Size: 1 << 30}}, []VolumeInfo{{Path: "v", FS: "", Extents: []DiskExtent{{Disk: 0, Offset: 0, Length: 512}}}})
	if len(got[0].Parts) != 1 || got[0].Parts[0].FSType != "" {
		t.Fatalf("%+v", got[0].Parts)
	}
}

package guestwin

import (
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

func ext(off, n uint64) guestcopy.Extent { return guestcopy.Extent{Offset: off, Length: n} }

const cs = 4096 // bytes per cluster in these tests

func TestUsedFromBitmapJoinsRunsOfAllocatedClusters(t *testing.T) {
	// bits from bit 0 of byte 0: clusters 0, 1 and 3 are used (0b00001011); byte 1 is free; byte 2 is full; bit 0 of byte 3 is cluster 24
	got := UsedFromBitmap(0, []byte{0b00001011, 0x00, 0xff, 0x01}, 25, cs)
	want := []guestcopy.Extent{ext(0, 2*cs), ext(3*cs, cs), ext(16*cs, 9*cs)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestUsedFromBitmapIgnoresBitsPastTheClusterCount(t *testing.T) {
	// the last byte's spare bits are 1 in this buffer; only 10 clusters exist
	got := UsedFromBitmap(0, []byte{0x00, 0xff}, 10, cs)
	want := []guestcopy.Extent{ext(8*cs, 2*cs)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestUsedFromBitmapAddsTheStartingClusterThatWindowsRoundedDown(t *testing.T) {
	got := UsedFromBitmap(0xA000, []byte{0x01}, 8, cs)
	if want := []guestcopy.Extent{ext(0xA000*cs, cs)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func bitmapOf(clusters uint64, bits ...byte) VolumeBitmap {
	return VolumeBitmap{ClusterSize: cs, Clusters: clusters, Bits: bits}
}

func TestShadowMapperListsUsedClustersAndTheTailPastTheLastWholeCluster(t *testing.T) {
	// a 10-cluster volume whose partition is 3 sectors longer: the last sector is NTFS's backup boot sector
	p := guestcopy.Partition{Start: 1 << 20, Length: 10*cs + 1536, FSType: "ntfs", Mount: "v"}
	m := ShadowMapper{Volume: func(guestcopy.Partition) (VolumeBitmap, error) { return bitmapOf(10, 0x03, 0x00), nil }}
	got, err := m.Used(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []guestcopy.Extent{ext(0, 2*cs), ext(10*cs, 1536)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestShadowMapperHandlesNTFSOnly(t *testing.T) {
	m := ShadowMapper{}
	if !m.Handles(guestcopy.Partition{FSType: "ntfs", Mount: "v"}) || m.Handles(guestcopy.Partition{FSType: "refs", Mount: "v"}) || m.Handles(guestcopy.Partition{FSType: "fat32", Mount: "v"}) {
		t.Fatal("only NTFS has a bitmap this mapper reads")
	}
}

func TestShadowMapperFailsClosedOnABitmapShorterThanItsClusterCount(t *testing.T) {
	m := ShadowMapper{Volume: func(guestcopy.Partition) (VolumeBitmap, error) { return bitmapOf(100, 0xff), nil }}
	_, err := m.Used(guestcopy.Partition{Length: 100 * cs, FSType: "ntfs", Mount: "v"})
	if !errors.Is(err, guestcopy.ErrNoFsmap) {
		t.Fatalf("a short bitmap must send the partition to be read whole, got %v", err)
	}
}

func TestShadowMapperDoesNotBelieveAnEmptyBitmap(t *testing.T) {
	m := ShadowMapper{Volume: func(guestcopy.Partition) (VolumeBitmap, error) { return bitmapOf(8, 0x00), nil }}
	if _, err := m.Used(guestcopy.Partition{Length: 8 * cs, FSType: "ntfs", Mount: "v"}); !errors.Is(err, guestcopy.ErrNoFsmap) {
		t.Fatalf("a volume always uses clusters, got %v", err)
	}
}

func TestShadowMapperPassesOnAFailureToReadTheBitmap(t *testing.T) {
	boom := errors.New("no shadow copy")
	m := ShadowMapper{Volume: func(guestcopy.Partition) (VolumeBitmap, error) { return VolumeBitmap{}, boom }}
	if _, err := m.Used(guestcopy.Partition{FSType: "ntfs", Mount: "v"}); !errors.Is(err, boom) || errors.Is(err, guestcopy.ErrNoFsmap) {
		t.Fatalf("a shadow copy that could not be made is an error, not a reason to read whole: %v", err)
	}
}

func TestParseBitmapBufferReadsTheHeaderAndTheBits(t *testing.T) {
	b := make([]byte, 16+2)
	binary.LittleEndian.PutUint64(b[0:], 0xA000)
	binary.LittleEndian.PutUint64(b[8:], 12)
	b[16], b[17] = 0xff, 0x0f
	start, n, bits, err := ParseBitmapBuffer(b)
	if err != nil || start != 0xA000 || n != 12 || !reflect.DeepEqual(bits, []byte{0xff, 0x0f}) {
		t.Fatal(start, n, bits, err)
	}
}

func TestParseBitmapBufferRefusesABufferShorterThanItsBitmapSize(t *testing.T) {
	b := make([]byte, 16+1)
	binary.LittleEndian.PutUint64(b[8:], 9) // 9 clusters need 2 bytes
	if _, _, _, err := ParseBitmapBuffer(b); err == nil {
		t.Fatal("a bitmap that says 9 clusters in 1 byte was accepted")
	}
	if _, _, _, err := ParseBitmapBuffer(b[:15]); err == nil {
		t.Fatal("a buffer shorter than its header was accepted")
	}
}

func TestParseNtfsVolumeDataReadsClusterSizeAndCount(t *testing.T) {
	b := make([]byte, 96)
	binary.LittleEndian.PutUint64(b[16:], 26214144) // TotalClusters
	binary.LittleEndian.PutUint32(b[40:], 512)      // BytesPerSector
	binary.LittleEndian.PutUint32(b[44:], 4096)     // BytesPerCluster
	sector, cluster, total, err := ParseNtfsVolumeData(b)
	if err != nil || sector != 512 || cluster != 4096 || total != 26214144 {
		t.Fatal(sector, cluster, total, err)
	}
	if _, _, _, err := ParseNtfsVolumeData(b[:47]); err == nil {
		t.Fatal("a short buffer was accepted")
	}
}

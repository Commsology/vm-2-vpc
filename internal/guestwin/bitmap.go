package guestwin

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

// VolumeBitmap is the allocation bitmap of one NTFS volume, read from a shadow copy of it: one bit for each cluster, bit 0 of
// byte 0 first, 1 for a cluster in use (FSCTL_GET_VOLUME_BITMAP, cited in spec 4.2 evidence 6).
type VolumeBitmap struct {
	ClusterSize uint64 // bytes per cluster (NTFS_VOLUME_DATA_BUFFER.BytesPerCluster)
	Clusters    uint64 // clusters in the volume (NTFS_VOLUME_DATA_BUFFER.TotalClusters)
	StartLcn    uint64 // the first cluster Bits describes; Windows may round the one asked for down
	Bits        []byte
}

// UsedFromBitmap lists, as byte ranges from the start of the volume, the runs of clusters whose bit is 1, for n clusters
// starting at cluster startLcn. Bits past the n clusters are ignored: the last byte's spare bits mean nothing.
func UsedFromBitmap(startLcn uint64, bits []byte, n, clusterSize uint64) []guestcopy.Extent {
	var out []guestcopy.Extent
	var runStart uint64
	inRun := false
	end := func(at uint64) {
		out = append(out, guestcopy.Extent{Offset: (startLcn + runStart) * clusterSize, Length: (at - runStart) * clusterSize})
		inRun = false
	}
	for i := uint64(0); i < n; {
		b := bits[i/8]
		if i%8 == 0 && i+8 <= n && (b == 0x00 || b == 0xff) { // a whole byte of free or used clusters at once
			switch {
			case b == 0xff && !inRun:
				runStart, inRun = i, true
			case b == 0x00 && inRun:
				end(i)
			}
			i += 8
			continue
		}
		set := b&(1<<(i%8)) != 0
		switch {
		case set && !inRun:
			runStart, inRun = i, true
		case !set && inRun:
			end(i)
		}
		i++
	}
	if inRun {
		end(n)
	}
	return out
}

// ShadowMapper lists the clusters an NTFS volume uses, from the bitmap of a shadow copy of it (spec 4.2 item 6). It is the
// Windows agent's guestcopy.FSMapper. Volume reads the bitmap; the Windows implementation makes a shadow copy, reads it
// and deletes it.
type ShadowMapper struct {
	Volume func(p guestcopy.Partition) (VolumeBitmap, error)
}

// Handles implements guestcopy.PartitionMapper: only NTFS has the bitmap this reads. Other volumes are read whole.
func (ShadowMapper) Handles(p guestcopy.Partition) bool { return p.FSType == "ntfs" }

// Used lists the used clusters of the volume as offsets from the start of its partition. It adds the bytes of the partition
// past the last whole cluster, which hold NTFS's backup boot sector and are in no cluster (tested, S-515 W1: they were read
// from the raw disk). A bitmap that is shorter than the volume's cluster count, or that holds no used cluster, is not
// believed: the partition is then read whole (guestcopy.ErrNoFsmap).
func (m ShadowMapper) Used(p guestcopy.Partition) ([]guestcopy.Extent, error) {
	v, err := m.Volume(p)
	if err != nil {
		return nil, err
	}
	if v.ClusterSize == 0 || uint64(len(v.Bits))*8 < v.Clusters-min(v.StartLcn, v.Clusters) {
		return nil, fmt.Errorf("%w: the shadow copy's bitmap does not cover its %d clusters", guestcopy.ErrNoFsmap, v.Clusters)
	}
	used := UsedFromBitmap(v.StartLcn, v.Bits, v.Clusters-min(v.StartLcn, v.Clusters), v.ClusterSize)
	if len(used) == 0 {
		return nil, fmt.Errorf("%w: the shadow copy's bitmap holds no used cluster", guestcopy.ErrNoFsmap)
	}
	if whole := v.Clusters * v.ClusterSize; whole < p.Length {
		used = append(used, guestcopy.Extent{Offset: whole, Length: p.Length - whole})
	}
	return used, nil
}

// ParseBitmapBuffer reads a VOLUME_BITMAP_BUFFER: StartingLcn and BitmapSize (8 bytes each), then the bitmap. It returns the
// first cluster the bitmap describes (Windows may round the one asked for down), the number of clusters, and the bits.
func ParseBitmapBuffer(b []byte) (startLcn, clusters uint64, bits []byte, err error) {
	if len(b) < 16 {
		return 0, 0, nil, errors.New("the volume bitmap is shorter than its header")
	}
	startLcn, clusters = binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
	need := (clusters + 7) / 8
	if uint64(len(b)-16) < need {
		return 0, 0, nil, fmt.Errorf("the volume bitmap says %d clusters but holds %d bytes", clusters, len(b)-16)
	}
	return startLcn, clusters, b[16 : 16+need], nil
}

// ParseNtfsVolumeData reads the start of an NTFS_VOLUME_DATA_BUFFER: TotalClusters at byte 16, BytesPerSector at 40 and
// BytesPerCluster at 44 (cited: the struct's member order).
func ParseNtfsVolumeData(b []byte) (bytesPerSector, bytesPerCluster uint32, totalClusters uint64, err error) {
	if len(b) < 48 {
		return 0, 0, 0, errors.New("the NTFS volume data is shorter than its fixed part")
	}
	return binary.LittleEndian.Uint32(b[40:]), binary.LittleEndian.Uint32(b[44:]), binary.LittleEndian.Uint64(b[16:]), nil
}

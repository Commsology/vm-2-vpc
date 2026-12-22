package guestcopy

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// The layout of the kernel's struct fsmap_head and struct fsmap (linux/fsmap.h): a 64-byte header, a low and a high key
// of one record each, then the records.
const (
	fsmapHead = 64
	fsmapRec  = 64

	fmrOfSpecialOwner = 0x10
	fmrOfLast         = 0x20
	fmrOwnFree        = 1
)

// fsmapExtents asks the kernel through call (the FS_IOC_GETFSMAP ioctl on a buffer) for every extent of the filesystem on
// device dev, page records at a time, and returns the ones that are not free space. It fails closed: a count the buffer
// cannot hold is an error, and a record of another device or no used extent at all is ErrNoFsmap, so the caller reads the
// partition whole instead of trusting a partial or empty list.
func fsmapExtents(call func(buf []byte) error, dev uint32, page int) ([]Extent, error) {
	used, _, err := fsmapRecords(call, dev, page)
	if err != nil {
		return nil, err
	}
	if len(used) == 0 {
		return nil, noFsmap("the kernel's map holds no used extent") // a filesystem always uses blocks; an empty map is not believed
	}
	return used, nil
}

// fsmapUsed returns the extents of a filesystem of size bytes that the kernel does not report free, and how many of their
// bytes the kernel's own records of used space left out. The ext4 map of Ubuntu's 6.8 kernel, and of upstream since
// 4a622e4d ("ext4: fix FS_IOC_GETFSMAP handling"), skips used blocks: its record of where it has reported up to jumps to
// the start of a block group that begins in use and holds no metadata, so the used end of the group before, and every
// such group in full, get no record at all (#713). Its free records come straight from the block allocator's bitmaps and
// are not affected, so whatever the map does not call free is treated as used, as is every record it calls used. A wrong free record is the one way this
// list can still miss used blocks, and Verified compares it with the bitmaps for that.
func fsmapUsed(call func(buf []byte) error, dev uint32, page int, size uint64) (used []Extent, added uint64, err error) {
	listed, free, err := fsmapRecords(call, dev, page)
	if err != nil {
		return nil, 0, err
	}
	listed = merge(listed, size)
	used = merge(append(complement(merge(free, size), size), listed...), size) // never less than the kernel's own used records
	if len(used) == 0 {
		return nil, 0, noFsmap("the kernel's map holds no used extent") // a filesystem always uses blocks; an empty map is not believed
	}
	added, _, _ = uncovered(used, listed)
	return used, added, nil
}

// fsmapRecords pages through the kernel's map and returns its used and its free extents, as the kernel gave them.
func fsmapRecords(call func(buf []byte) error, dev uint32, page int) (used, free []Extent, err error) {
	buf := make([]byte, fsmapHead+2*fsmapRec+page*fsmapRec)
	high := buf[fsmapHead+fsmapRec : fsmapHead+2*fsmapRec]
	for i := 0; i < 32; i++ {
		high[i] = 0xff
	}
	for {
		binary.NativeEndian.PutUint32(buf[8:], uint32(page))
		binary.NativeEndian.PutUint32(buf[12:], 0)
		if err := call(buf); err != nil {
			return nil, nil, err
		}
		count := binary.NativeEndian.Uint32(buf[12:])
		if count > uint32(page) {
			return nil, nil, fmt.Errorf("the kernel returned %d extents for a buffer of %d", count, page)
		}
		n := int(count)
		if n == 0 {
			return nil, nil, errors.New("the kernel returned no extents and did not say it was done")
		}
		var lastRec []byte
		for i := 0; i < n; i++ {
			r := buf[fsmapHead+2*fsmapRec+i*fsmapRec:][:fsmapRec]
			lastRec = r
			if binary.NativeEndian.Uint32(r[0:]) != dev {
				return nil, nil, noFsmap("the map holds an extent of another device") // an external journal: do not trust a partial map
			}
			flags := binary.NativeEndian.Uint32(r[4:])
			owner := binary.NativeEndian.Uint64(r[16:])
			e := Extent{binary.NativeEndian.Uint64(r[8:]), binary.NativeEndian.Uint64(r[32:])}
			switch {
			case e.Length == 0:
			case flags&fmrOfSpecialOwner != 0 && owner == fmrOwnFree:
				free = append(free, e)
			default:
				used = append(used, e)
			}
		}
		if binary.NativeEndian.Uint32(lastRec[4:])&fmrOfLast != 0 {
			return used, free, nil
		}
		copy(buf[fsmapHead:fsmapHead+fsmapRec], lastRec)
	}
}

// merge clips extents to size bytes and returns them sorted, with overlapping and touching ones joined.
func merge(in []Extent, size uint64) []Extent {
	var out []Extent
	for _, e := range in {
		if e.Offset >= size {
			continue
		}
		out = append(out, Extent{e.Offset, min(e.Length, size-e.Offset)})
	}
	slices.SortFunc(out, func(a, b Extent) int { return cmp.Compare(a.Offset, b.Offset) })
	var merged []Extent
	for _, e := range out {
		if k := len(merged); k > 0 && e.Offset <= merged[k-1].Offset+merged[k-1].Length {
			merged[k-1].Length = max(merged[k-1].Length, e.Offset+e.Length-merged[k-1].Offset)
			continue
		}
		merged = append(merged, e)
	}
	return merged
}

// complement returns the parts of [0, size) that the sorted, merged extents do not cover.
func complement(in []Extent, size uint64) []Extent {
	var out []Extent
	var pos uint64
	for _, e := range in {
		if e.Offset > pos {
			out = append(out, Extent{pos, e.Offset - pos})
		}
		pos = e.Offset + e.Length
	}
	if pos < size {
		out = append(out, Extent{pos, size - pos})
	}
	return out
}

// encodeDev is the kernel's device number as the records carry it.
func encodeDev(major, minor uint32) uint32 {
	return minor&0xff | major<<8 | (minor&^0xff)<<12
}

// listCoversUse says whether the extents the kernel listed can be all the blocks the filesystem uses. statfs says how many
// blocks are used; the list holds those and the metadata, so a list that is shorter than that by more than a small
// allowance is missing used blocks (seen on kernel 6.8 with ext4: 2.0 GB listed for 9.85 GB used, #656) and is not believed.
func listCoversUse(ext []Extent, usedBytes uint64) bool {
	return listedBytes(ext)+64<<20+usedBytes/64 >= usedBytes
}

func noFsmap(reason string) error { return fmt.Errorf("%w: %s", ErrNoFsmap, reason) }

// shortListError is the refusal of a list that holds fewer bytes than statfs says the filesystem uses.
func shortListError(listed, used uint64) error {
	return noFsmap(fmt.Sprintf("list shorter than statfs used: %d listed of %d used bytes", listed, used))
}

func listedBytes(ext []Extent) uint64 {
	var n uint64
	for _, e := range ext {
		n += e.Length
	}
	return n
}

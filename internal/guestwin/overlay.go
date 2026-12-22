package guestwin

import (
	"io"
	"slices"
)

// Vol is a volume whose bytes are read from a shadow copy of it. Start and Length are where it lies on the disk; R reads the
// shadow copy's device from its own byte 0. Length is the length of the shadow copy's device, which can be less than the
// partition's: the NTFS backup boot sector is past it, and is read from the raw disk.
type Vol struct {
	Start, Length uint64
	R             io.ReaderAt
}

// Overlay is a whole disk as the final pass reads it (spec 4.2 item 8): inside a volume with a shadow copy the shadow copy's
// bytes, everywhere else the raw disk's. Volumes must not overlap.
type Overlay struct {
	Raw  io.ReaderAt
	Vols []Vol
}

// ReadAt reads len(p) bytes at off, splitting the read where it crosses the edge of a volume, so a block that starts before a
// partition that is not aligned to it takes its first bytes from the disk and the rest from the shadow copy.
func (o *Overlay) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for done < len(p) {
		pos := uint64(off) + uint64(done)
		want := uint64(len(p) - done)
		src, at, n := io.ReaderAt(o.Raw), pos, want
		inVolume := false
		if i := o.volume(pos); i >= 0 {
			v := o.Vols[i]
			src, at, n, inVolume = v.R, pos-v.Start, min(want, v.Start+v.Length-pos), true
		} else if next, ok := o.nextStart(pos); ok {
			n = min(want, next-pos)
		}
		got, err := src.ReadAt(p[done:done+int(n)], int64(at))
		if inVolume && uint64(got) < n && (err == nil || err == io.EOF) {
			// a shadow copy of an NTFS volume reports the partition's length but cannot be read over its last sector, where the
			// backup boot sector lies (#868): what it cannot give is read from the raw disk
			more, rerr := o.Raw.ReadAt(p[done+got:done+int(n)], int64(pos)+int64(got))
			got, err = got+more, rerr
		}
		done += got
		if err != nil && !(err == io.EOF && uint64(got) == n) {
			return done, err
		}
		if uint64(got) < n {
			return done, io.ErrUnexpectedEOF
		}
	}
	return done, nil
}

// volume is the index of the volume that holds byte pos, or -1.
func (o *Overlay) volume(pos uint64) int {
	return slices.IndexFunc(o.Vols, func(v Vol) bool { return pos >= v.Start && pos < v.Start+v.Length })
}

// nextStart is where the first volume that begins after pos starts.
func (o *Overlay) nextStart(pos uint64) (uint64, bool) {
	var best uint64
	found := false
	for _, v := range o.Vols {
		if v.Start > pos && (!found || v.Start < best) {
			best, found = v.Start, true
		}
	}
	return best, found
}

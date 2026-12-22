//go:build windows

package guestlink

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

var errInvalid = windows.ERROR_INVALID_PARAMETER

// OpenSource opens a source disk, or a shadow copy volume, for reading only (spec 9, D266). The handle is opened with
// FILE_FLAG_NO_BUFFERING, so reads go to the device and not through the cache, and every read must then be a whole number
// of sectors at a sector-aligned offset in an aligned buffer, which Source.ReadAt makes them (cited: Microsoft, File
// Buffering, "Alignment and File Access Requirements"). Sharing is read and write: the disk is in use by the system.
func OpenSource(path string) (*Source, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_NO_BUFFERING, 0)
	if err != nil {
		return nil, errors.New("cannot open " + path + " for reading: " + err.Error())
	}
	s := &Source{File: os.NewFile(uintptr(h), path)}
	s.direct.Store(true)
	return s, nil
}

// readUncached is a plain read. The handle is never buffered, so there is no cache to drop first.
func readUncached(r io.ReaderAt, p []byte, off int64) (int, error) { return r.ReadAt(p, off) }

// fallBack changes nothing: a device that refuses an aligned read has no unaligned way to be read.
func (s *Source) fallBack() {}

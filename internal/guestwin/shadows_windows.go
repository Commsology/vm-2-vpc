//go:build windows

package guestwin

import (
	"errors"
	"fmt"
	"io"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

// SystemShadows is Shadows for the running system: Diskshadow and Win32_ShadowCopy through the Requester, shadow copy devices
// opened with guestlink.OpenSource (read only, sector-aligned), and drive letters from Windows. note logs a line.
func SystemShadows(note func(string)) *Shadows {
	return &Shadows{
		Maker:  &Requester{Run: ExecRunner, Dir: DataDir, Note: note},
		Mount:  driveLetter,
		Bitmap: ReadBitmap,
		Open:   openShadow,
		Note:   note,
	}
}

// SystemRequester is the Requester of the running system, for the clean-up at start and at uninstall.
func SystemRequester() *Requester { return &Requester{Run: ExecRunner, Dir: DataDir} }

// driveLetter is the drive letter root (`C:\`) of a volume given by its GUID path, from the volume's mount paths.
func driveLetter(volume string) (string, bool) {
	p, err := windows.UTF16PtrFromString(volume)
	if err != nil {
		return "", false
	}
	buf := make([]uint16, 1024)
	var n uint32
	if err := windows.GetVolumePathNamesForVolumeName(p, &buf[0], uint32(len(buf)), &n); err != nil {
		return "", false
	}
	for start := 0; start < len(buf) && buf[start] != 0; {
		end := start
		for buf[end] != 0 {
			end++
		}
		s := windows.UTF16ToString(buf[start:end])
		if len(s) == 3 && s[1] == ':' && s[2] == '\\' {
			return s, true
		}
		start = end + 1
	}
	return "", false
}

func openShadow(device string) (io.ReaderAt, uint64, func() error, error) {
	src, err := guestlink.OpenSource(device)
	if err != nil {
		return nil, 0, nil, err
	}
	var size int64
	var got uint32
	if err := windows.DeviceIoControl(windows.Handle(src.Fd()), ioctlDiskGetLengthInfo, nil, 0, (*byte)(unsafe.Pointer(&size)), 8, &got, nil); err != nil {
		src.Close()
		return nil, 0, nil, fmt.Errorf("the length of %s: %w", device, err)
	}
	if size <= 0 {
		src.Close()
		return nil, 0, nil, errors.New("the shadow copy device " + device + " reports no length")
	}
	return src, uint64(size), src.Close, nil
}

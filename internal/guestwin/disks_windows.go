//go:build windows

package guestwin

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

const ioctlVolumeGetVolumeDiskExtents = 0x00560000

// Volumes lists every volume Windows knows, with its file system name and the disk extents it occupies. A volume that
// cannot be opened or asked is kept with no extents, and is therefore left out of the partition list (BuildDisks).
func Volumes() ([]VolumeInfo, error) {
	buf := make([]uint16, windows.MAX_PATH+1)
	h, err := windows.FindFirstVolume(&buf[0], uint32(len(buf)))
	if err != nil {
		return nil, fmt.Errorf("list volumes: %w", err)
	}
	defer windows.FindVolumeClose(h)
	var out []VolumeInfo
	for {
		path := windows.UTF16ToString(buf)
		out = append(out, volume(path))
		if err := windows.FindNextVolume(h, &buf[0], uint32(len(buf))); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return out, nil
			}
			return nil, fmt.Errorf("list volumes: %w", err)
		}
	}
}

// volume asks for one volume's file system and extents. The path ends in a backslash, which GetVolumeInformation needs and
// opening the volume as a device must not have.
func volume(path string) VolumeInfo {
	v := VolumeInfo{Path: path}
	root, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return v
	}
	fs := make([]uint16, windows.MAX_PATH+1)
	if windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))) == nil {
		v.FS = windows.UTF16ToString(fs)
	}
	dev, err := windows.UTF16PtrFromString(path[:len(path)-1])
	if err != nil {
		return v
	}
	h, err := windows.CreateFile(dev, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return v
	}
	defer windows.CloseHandle(h)
	out := make([]byte, 8+24*16)
	var got uint32
	// ERROR_MORE_DATA says there are more extents than the buffer holds; a volume that spans so many disks is left unmapped
	if err := windows.DeviceIoControl(h, ioctlVolumeGetVolumeDiskExtents, nil, 0, &out[0], uint32(len(out)), &got, nil); err != nil {
		return v
	}
	if ext, err := ParseVolumeDiskExtents(out[:got]); err == nil {
		v.Extents = ext
	}
	return v
}

// ListDisks is the agent's disk list on the running system: every physical drive, with the volumes on it (spec 4.2 item 8).
// The note says why a volume is read whole; the agent logs it.
func ListDisks(note func(string)) ([]guestcopy.Disk, error) {
	disks, err := PhysicalDisks()
	if err != nil {
		return nil, err
	}
	vols, err := Volumes()
	if err != nil {
		return nil, err
	}
	out, notes := BuildDisks(disks, vols)
	for _, n := range notes {
		note(n)
	}
	return out, nil
}

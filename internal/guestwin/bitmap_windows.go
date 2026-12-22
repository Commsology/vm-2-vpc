//go:build windows

package guestwin

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsctlGetNtfsVolumeData = 0x00090064
	fsctlGetVolumeBitmap   = 0x0009006F
)

// ReadBitmap reads the allocation bitmap of the NTFS volume that device names, normally a shadow copy's device
// (`\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopyN`, opened without a trailing backslash). The bitmap is that of the
// shadow copy's moment, so it is exact for it (cited, FSCTL_GET_VOLUME_BITMAP); the handle is a volume handle, which only
// Administrators can open.
func ReadBitmap(device string) (VolumeBitmap, error) {
	h, err := openDevice(device)
	if err != nil {
		return VolumeBitmap{}, err
	}
	defer windows.CloseHandle(h)
	data := make([]byte, 96)
	var got uint32
	if err := windows.DeviceIoControl(h, fsctlGetNtfsVolumeData, nil, 0, &data[0], uint32(len(data)), &got, nil); err != nil {
		return VolumeBitmap{}, fmt.Errorf("the NTFS volume data of %s: %w", device, err)
	}
	_, cluster, total, err := ParseNtfsVolumeData(data[:got])
	if err != nil {
		return VolumeBitmap{}, err
	}
	// The buffer holds the whole bitmap, so there is no ERROR_MORE_DATA to page through.
	buf := make([]byte, 16+(total+7)/8+4096)
	var start int64 // StartingLcn 0, the input
	if err := windows.DeviceIoControl(h, fsctlGetVolumeBitmap, (*byte)(unsafe.Pointer(&start)), 8, &buf[0], uint32(len(buf)), &got, nil); err != nil {
		return VolumeBitmap{}, fmt.Errorf("the volume bitmap of %s: %w", device, err)
	}
	lcn, n, bits, err := ParseBitmapBuffer(buf[:got])
	if err != nil {
		return VolumeBitmap{}, err
	}
	if lcn+n != total {
		return VolumeBitmap{}, fmt.Errorf("the volume bitmap of %s covers clusters %d to %d of %d", device, lcn, lcn+n, total)
	}
	return VolumeBitmap{ClusterSize: uint64(cluster), Clusters: total, StartLcn: lcn, Bits: bits}, nil
}

// openDevice opens a volume or shadow copy device for reading with no access to its data beyond what the ioctls need.
func openDevice(device string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(device)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, errors.New("cannot open " + device + ": " + err.Error())
	}
	return h, nil
}

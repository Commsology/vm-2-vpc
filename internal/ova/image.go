package ova

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/url"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// Disk image formats the tool reads from a file in Object Storage (spec 2026-12-15-disk-image-source).
const (
	FormatQCOW2 = "qcow2"
	FormatVMDK  = "vmdk"
	FormatVHD   = "vhd"
	FormatVHDX  = "vhdx"
	FormatRaw   = "raw"
)

// ImageFormats are the formats a request may name, in the order they are listed to a person.
var ImageFormats = []string{FormatQCOW2, FormatVMDK, FormatVHD, FormatVHDX, FormatRaw}

// QemuFormat is the name qemu-img uses for a format of ImageFormats: a VHD is called vpc.
func QemuFormat(format string) string {
	if format == FormatVHD {
		return "vpc"
	}
	return format
}

// ImageInfo is what the header of a disk image file says.
type ImageInfo struct {
	// Format is one of ImageFormats.
	Format string
	// VirtualBytes is the size the disk has as a disk; FileBytes is the size of the file.
	VirtualBytes, FileBytes int64
	// FinalURL is the address the file was read from after redirects, when that is not the address given.
	FinalURL string
}

const (
	imageHeadBytes = 4096
	vhdFooterBytes = 512
	vhdxRegionAt   = 192 << 10
)

var (
	vhdxMetadataRegion = []byte{0x06, 0xA2, 0x7C, 0x8B, 0x90, 0x47, 0x9A, 0x4B, 0xB8, 0xFE, 0x57, 0x5F, 0x05, 0x0F, 0x88, 0x6E}
	vhdxVirtualSize    = []byte{0x24, 0x42, 0xA5, 0x2F, 0x1B, 0xCD, 0x76, 0x48, 0xB2, 0x11, 0x5D, 0xBE, 0xD8, 0x3B, 0xF4, 0xB8}
	compressedMagics   = [][]byte{{0x1f, 0x8b}, []byte("\xfd7zXZ\x00"), []byte("PK\x03\x04"), []byte("BZh"), {0x28, 0xb5, 0x2f, 0xfd}}
)

// DescribeImage reads the header of a disk image at a https address with HTTP range requests (the head, and the end for
// a VHD, never the disk's content) and says its format and virtual size. declared is the format the request names, or "".
// A raw file has no header: it must be declared, and a file declared raw whose bytes are those of another format is
// refused, so that the format qemu-img is told is never one the file contradicts. The address's query is never in an error.
func DescribeImage(ctx context.Context, client *http.Client, rawURL, declared string) (ImageInfo, error) {
	if u, err := url.Parse(rawURL); err != nil || u.Scheme != "https" || u.Host == "" || CarriesCredentials(rawURL) {
		return ImageInfo{}, help.Errorf("ova-url-refused", SafeURL(rawURL))
	}
	if declared != "" && !validImageFormat(declared) {
		return ImageInfo{}, help.Errorf("image-format-unsupported", declared)
	}
	if client == nil {
		client = NewClient()
	}
	ctx, cancel := context.WithTimeout(ctx, describeTimeout)
	defer cancel()
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects || req.URL.Scheme != "https" {
			return errBadRedirect
		}
		return nil
	}
	r := &ranger{ctx: ctx, client: &c, url: rawURL}
	safe := SafeURL(rawURL)
	head, err := r.fetch(0, imageHeadBytes)
	if err != nil {
		return ImageInfo{}, err
	}
	if len(head) == 0 {
		return ImageInfo{}, help.Errorf("image-format-unknown", safe)
	}
	for _, m := range compressedMagics {
		if bytes.HasPrefix(head, m) {
			return ImageInfo{}, help.Errorf("image-compressed", safe)
		}
	}
	found, virtual, err := r.readHeader(head, safe)
	if err != nil {
		return ImageInfo{}, err
	}
	switch {
	case found == "" && declared == "":
		return ImageInfo{}, help.Errorf("image-format-unknown", safe)
	case found == "" && declared != FormatRaw:
		return ImageInfo{}, help.Errorf("image-format-mismatch", safe, declared, "none of the formats the tool knows")
	case found != "" && declared == FormatRaw:
		return ImageInfo{}, help.Errorf("image-raw-looks-like-another", safe, found)
	case found != "" && declared != "" && found != declared:
		return ImageInfo{}, help.Errorf("image-format-mismatch", safe, declared, found)
	}
	if found == "" {
		found, virtual = FormatRaw, r.total
	}
	if virtual <= 0 {
		return ImageInfo{}, help.Errorf("image-size-unreadable", safe)
	}
	info := ImageInfo{Format: found, VirtualBytes: virtual, FileBytes: r.total}
	if r.final != "" && r.final != rawURL {
		info.FinalURL = r.final
	}
	return info, nil
}

func validImageFormat(f string) bool {
	for _, k := range ImageFormats {
		if k == f {
			return true
		}
	}
	return false
}

// readHeader recognises a format by its magic bytes and reads its virtual size. found is "" for a file that matches
// none, which is raw when the request says so.
func (r *ranger) readHeader(head []byte, safe string) (found string, virtual int64, err error) {
	switch {
	case bytes.HasPrefix(head, []byte("QFI\xfb")):
		if len(head) < 40 || binary.BigEndian.Uint32(head[4:]) < 2 {
			return "", 0, help.Errorf("image-format-unknown", safe)
		}
		if binary.BigEndian.Uint64(head[8:]) != 0 {
			return "", 0, help.Errorf("image-backing-file", safe)
		}
		if binary.BigEndian.Uint32(head[32:]) != 0 {
			return "", 0, help.Errorf("image-encrypted", safe)
		}
		return FormatQCOW2, int64(binary.BigEndian.Uint64(head[24:])), nil
	case bytes.HasPrefix(head, []byte("KDMV")):
		if len(head) < 20 {
			return "", 0, help.Errorf("image-format-unknown", safe)
		}
		return FormatVMDK, int64(binary.LittleEndian.Uint64(head[12:])) * 512, nil
	case bytes.HasPrefix(head, []byte("# Disk DescriptorFile")):
		return "", 0, help.Errorf("image-vmdk-descriptor", safe)
	case bytes.HasPrefix(head, []byte("vhdxfile")):
		v, err := r.vhdxSize(safe)
		return FormatVHDX, v, err
	}
	if r.total >= vhdFooterBytes {
		foot, err := r.fetch(r.total-vhdFooterBytes, vhdFooterBytes)
		if err != nil {
			return "", 0, err
		}
		if len(foot) == vhdFooterBytes && bytes.HasPrefix(foot, []byte("conectix")) {
			if binary.BigEndian.Uint32(foot[60:]) == 4 {
				return "", 0, help.Errorf("image-backing-file", safe)
			}
			return FormatVHD, int64(binary.BigEndian.Uint64(foot[48:])), nil
		}
	}
	return "", 0, nil
}

// vhdxSize finds the metadata region through the region table and reads the virtual disk size item in it.
func (r *ranger) vhdxSize(safe string) (int64, error) {
	bad := help.Errorf("image-size-unreadable", safe)
	rt, err := r.fetch(vhdxRegionAt, imageHeadBytes)
	if err != nil {
		return 0, err
	}
	if len(rt) < 16 || !bytes.HasPrefix(rt, []byte("regi")) {
		return 0, bad
	}
	n := int(binary.LittleEndian.Uint32(rt[8:]))
	var region int64 = -1
	for i := 0; i < n && 16+32*(i+1) <= len(rt); i++ {
		e := rt[16+32*i:]
		if bytes.Equal(e[:16], vhdxMetadataRegion) {
			region = int64(binary.LittleEndian.Uint64(e[16:]))
		}
	}
	if region < 0 {
		return 0, bad
	}
	md, err := r.fetch(region, imageHeadBytes)
	if err != nil {
		return 0, err
	}
	if len(md) < 32 || !bytes.HasPrefix(md, []byte("metadata")) {
		return 0, bad
	}
	items := int(binary.LittleEndian.Uint16(md[10:]))
	for i := 0; i < items && 32+32*(i+1) <= len(md); i++ {
		e := md[32+32*i:]
		if !bytes.Equal(e[:16], vhdxVirtualSize) {
			continue
		}
		v, err := r.fetch(region+int64(binary.LittleEndian.Uint32(e[16:])), 8)
		if err != nil {
			return 0, err
		}
		if len(v) < 8 {
			return 0, bad
		}
		return int64(binary.LittleEndian.Uint64(v)), nil
	}
	return 0, bad
}

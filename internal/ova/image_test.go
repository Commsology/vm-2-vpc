package ova

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// qcow2Head is a qcow2 header: magic, version, no backing file, no encryption, a virtual size.
func qcow2Head(version uint32, virtual uint64, backing uint64, crypt uint32) []byte {
	b := make([]byte, 4096)
	copy(b, "QFI\xfb")
	binary.BigEndian.PutUint32(b[4:], version)
	binary.BigEndian.PutUint64(b[8:], backing)
	binary.BigEndian.PutUint32(b[32:], crypt)
	binary.BigEndian.PutUint64(b[24:], virtual)
	return b
}

func vmdkHead(sectors uint64) []byte {
	b := make([]byte, 4096)
	copy(b, "KDMV")
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint64(b[12:], sectors)
	return b
}

// vhdFile is a dynamic VHD: a copy of the footer at the start, a body, and the footer at the end.
func vhdFile(current uint64) []byte {
	foot := make([]byte, 512)
	copy(foot, "conectix")
	binary.BigEndian.PutUint64(foot[48:], current)
	body := bytes.Repeat([]byte{0}, 2048)
	return append(append(append([]byte{}, foot...), body...), foot...)
}

// vhdxFile has the file type id, a region table at 192 KiB naming a metadata region at 2 MiB, and in it a metadata table
// whose virtual disk size item points at 64 KiB into the region.
func differencingVHD() []byte {
	b := vhdFile(1 << 30)
	binary.BigEndian.PutUint32(b[len(b)-512+60:], 4)
	return b
}

func vhdxFile(virtual uint64) []byte {
	b := make([]byte, 3<<20)
	copy(b, "vhdxfile")
	rt := 192 << 10
	copy(b[rt:], "regi")
	binary.LittleEndian.PutUint32(b[rt+8:], 1)
	copy(b[rt+16:], []byte{0x06, 0xA2, 0x7C, 0x8B, 0x90, 0x47, 0x9A, 0x4B, 0xB8, 0xFE, 0x57, 0x5F, 0x05, 0x0F, 0x88, 0x6E})
	binary.LittleEndian.PutUint64(b[rt+32:], 2<<20)
	binary.LittleEndian.PutUint32(b[rt+40:], 1<<20)
	md := 2 << 20
	copy(b[md:], "metadata")
	binary.LittleEndian.PutUint16(b[md+10:], 1)
	copy(b[md+32:], []byte{0x24, 0x42, 0xA5, 0x2F, 0x1B, 0xCD, 0x76, 0x48, 0xB2, 0x11, 0x5D, 0xBE, 0xD8, 0x3B, 0xF4, 0xB8})
	binary.LittleEndian.PutUint32(b[md+48:], 64<<10)
	binary.LittleEndian.PutUint32(b[md+52:], 8)
	binary.LittleEndian.PutUint64(b[md+64<<10:], virtual)
	return b
}

func TestDescribeImageReadsEachFormatsVirtualSizeFromItsHeader(t *testing.T) {
	const gb = int64(1) << 30
	cases := []struct {
		name, declared, format string
		data                   []byte
		virtual                int64
	}{
		{"qcow2", "", "qcow2", qcow2Head(3, uint64(10*gb), 0, 0), 10 * gb},
		{"qcow2 v2", "", "qcow2", qcow2Head(2, uint64(3*gb), 0, 0), 3 * gb},
		{"vmdk", "", "vmdk", vmdkHead(uint64(20 * gb / 512)), 20 * gb},
		{"vhd", "", "vhd", vhdFile(uint64(8 * gb)), 8 * gb},
		{"vhdx", "", "vhdx", vhdxFile(uint64(16 * gb)), 16 * gb},
		{"raw", "raw", "raw", bytes.Repeat([]byte{0}, 8192), 8192},
		{"declared the same", "qcow2", "qcow2", qcow2Head(3, uint64(gb), 0, 0), gb},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newOVAServer(t, c.data, true)
			info, err := DescribeImage(context.Background(), s.Client(), s.url(), c.declared)
			if err != nil {
				t.Fatal(err)
			}
			if info.Format != c.format || info.VirtualBytes != c.virtual || info.FileBytes != int64(len(c.data)) {
				t.Fatalf("got %+v", info)
			}
		})
	}
}

func TestDescribeImageRefusals(t *testing.T) {
	const gb = int64(1) << 30
	cases := []struct {
		name, declared, code string
		data                 []byte
	}{
		{"qcow2 with a backing file", "", "image-backing-file", qcow2Head(3, uint64(gb), 512, 0)},
		{"qcow2 encrypted", "", "image-encrypted", qcow2Head(3, uint64(gb), 0, 1)},
		{"qcow2 version 1", "", "image-format-unknown", qcow2Head(1, uint64(gb), 0, 0)},
		{"declared raw but qcow2", "raw", "image-raw-looks-like-another", qcow2Head(3, uint64(gb), 0, 0)},
		{"declared raw but vhd", "raw", "image-raw-looks-like-another", vhdFile(uint64(gb))},
		{"declared qcow2 but vmdk", "qcow2", "image-format-mismatch", vmdkHead(100)},
		{"gzip", "", "image-compressed", append([]byte{0x1f, 0x8b, 8}, make([]byte, 4096)...)},
		{"xz", "", "image-compressed", append([]byte("\xfd7zXZ\x00"), make([]byte, 4096)...)},
		{"zip", "", "image-compressed", append([]byte("PK\x03\x04"), make([]byte, 4096)...)},
		{"nothing known and not declared", "", "image-format-unknown", bytes.Repeat([]byte{7}, 8192)},
		{"unknown declared format", "iso", "image-format-unsupported", bytes.Repeat([]byte{7}, 8192)},
		{"vmdk descriptor", "", "image-vmdk-descriptor", append([]byte("# Disk DescriptorFile\nversion=1\n"), make([]byte, 4096)...)},
		{"differencing vhd", "", "image-backing-file", differencingVHD()},
		{"empty virtual size", "", "image-size-unreadable", qcow2Head(3, 0, 0, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newOVAServer(t, c.data, true)
			_, err := DescribeImage(context.Background(), s.Client(), s.url(), c.declared)
			if err == nil || help.CodeOf(err) != c.code {
				t.Fatalf("want %s, got %v", c.code, err)
			}
			if strings.Contains(err.Error(), "SECRET123") {
				t.Fatalf("the error shows the query: %v", err)
			}
		})
	}
}

func TestDescribeImageNeedsRangeRequests(t *testing.T) {
	s := newOVAServer(t, qcow2Head(3, 1<<30, 0, 0), false)
	_, err := DescribeImage(context.Background(), s.Client(), s.url(), "")
	if help.CodeOf(err) != "ova-range-unsupported" {
		t.Fatalf("got %v", err)
	}
}

func TestDescribeImageAsksOnlyForTheHeadAndTheEnd(t *testing.T) {
	data := append(qcow2Head(3, 1<<30, 0, 0), bytes.Repeat([]byte{0xEE}, 1<<20)...)
	s := newOVAServer(t, data, true)
	if _, err := DescribeImage(context.Background(), s.Client(), s.url(), ""); err != nil {
		t.Fatal(err)
	}
	for _, sp := range s.bytesAsked(t) {
		if sp[1]-sp[0] > 1<<16 {
			t.Fatalf("a request asked for %d bytes", sp[1]-sp[0])
		}
	}
}

func TestDescribeImageRefusesAnAddressWithCredentials(t *testing.T) {
	_, err := DescribeImage(context.Background(), nil, "https://u:p@example.com/a.qcow2", "")
	if help.CodeOf(err) != "ova-url-refused" {
		t.Fatalf("got %v", err)
	}
}

func TestQemuFormatNamesVHDAsVPC(t *testing.T) {
	if QemuFormat("vhd") != "vpc" || QemuFormat("qcow2") != "qcow2" || QemuFormat("vhdx") != "vhdx" || QemuFormat("raw") != "raw" || QemuFormat("vmdk") != "vmdk" {
		t.Fatal("wrong names")
	}
}

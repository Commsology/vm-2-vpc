package kvm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// descriptionVersion is the version of machine.json this tool reads.
const descriptionVersion = 1

// The partition type GUIDs that decide whether a disk can boot under the firmware the machine used.
const (
	espType      = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"
	biosBootType = "21686148-6449-6e6f-744e-656564454649"
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// machineJSON is machine.json, which `v2v-p2v describe` prints on a machine booted from the boot image. Only the fields
// below are read: any other field (a serial number, a credential, an address) is dropped when the text is decoded.
type machineJSON struct {
	Version   int    `json:"version"`
	Hostname  string `json:"hostname"`
	Firmware  string `json:"firmware"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int    `json:"memoryMiB"`
	TPM       bool   `json:"tpm"`
	Disks     []struct {
		Name       string `json:"name"`
		Bytes      int64  `json:"bytes"`
		Table      string `json:"table"`
		Partitions []struct {
			FSType   string `json:"fstype"`
			PartType string `json:"parttype"`
		} `json:"partitions"`
		System *struct {
			Family  string `json:"family"`
			ID      string `json:"id"`
			Version string `json:"version"`
		} `json:"system"`
		Needs []string `json:"needs"`
	} `json:"disks"`
	Arrays []struct {
		Disks []string `json:"disks"`
	} `json:"arrays"`
	Export *struct {
		Disk   string `json:"disk"`
		Format string `json:"format"`
		Bytes  int64  `json:"bytes"`
		SHA256 string `json:"sha256"`
	} `json:"export"`
}

// ParsePhysical reads the text `v2v-p2v describe` prints. disk names the disk to move; it may be empty when the machine has
// one disk. Nothing of the text is quoted in an error: it may sit next to a credential.
func ParsePhysical(text, disk string) (Guest, error) {
	invalid := func(why string, a ...any) (Guest, error) {
		return Guest{}, help.Errorf("p2v-description-invalid", fmt.Sprintf(why, a...))
	}
	var m machineJSON
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return invalid("the text is not the JSON that v2v-p2v describe prints")
	}
	switch {
	case m.Version != descriptionVersion:
		return invalid("the description is version %d and this tool reads version %d", m.Version, descriptionVersion)
	case m.CPUs <= 0 || m.MemoryMiB <= 0:
		return invalid("it has no CPU count or memory size")
	case m.Firmware != "bios" && m.Firmware != "efi":
		return invalid("its firmware is neither bios nor efi")
	}
	if len(m.Disks) == 0 {
		return Guest{}, help.Errorf("kvm-no-disk")
	}
	pick := -1
	switch {
	case disk == "" && len(m.Disks) > 1:
		names := make([]string, len(m.Disks))
		for i, d := range m.Disks {
			names[i] = d.Name
		}
		return Guest{}, help.Errorf("p2v-several-disks", len(m.Disks), strings.Join(names, ", "))
	case disk == "":
		pick = 0
	default:
		for i, d := range m.Disks {
			if d.Name == disk {
				pick = i
			}
		}
		if pick < 0 {
			return invalid("the machine has no disk called %q", disk)
		}
	}
	d := m.Disks[pick]
	if d.Bytes <= 0 {
		return invalid("the disk has no size")
	}
	if d.System == nil || d.System.Family == "" {
		return Guest{}, help.Errorf("p2v-system-unknown", d.Name)
	}
	if d.System.Family == "windows" {
		return Guest{}, help.Errorf("p2v-windows-not-proved")
	}
	hasESP, hasBIOSBoot := false, false
	for _, p := range d.Partitions {
		switch p.FSType {
		case "crypto_LUKS", "BitLocker":
			return Guest{}, help.Errorf("kvm-unsupported-device", "an encrypted disk")
		}
		hasESP = hasESP || p.PartType == espType
		hasBIOSBoot = hasBIOSBoot || p.PartType == biosBootType
	}
	if m.Firmware == "efi" && (!hasESP || d.Table != "gpt") {
		return Guest{}, help.Errorf("p2v-firmware-mismatch", d.Name, "EFI", "an EFI system partition on a GPT table")
	}
	if m.Firmware == "bios" && d.Table == "gpt" && !hasBIOSBoot {
		return Guest{}, help.Errorf("p2v-firmware-mismatch", d.Name, "BIOS", "a BIOS boot partition, which a GPT table needs to boot a BIOS machine")
	}
	for _, a := range m.Arrays {
		on, others := false, false
		for _, n := range a.Disks {
			if n == d.Name {
				on = true
			} else {
				others = true
			}
		}
		if on && others {
			return Guest{}, help.Errorf("p2v-array-spans-disks", d.Name)
		}
	}
	if len(d.Needs) > 0 {
		return Guest{}, help.Errorf("p2v-disk-needed", d.Name, strings.Join(d.Needs, ", "))
	}
	g := Guest{Kind: Physical, Name: m.Hostname, CPUs: m.CPUs, MemoryMB: m.MemoryMiB, Firmware: m.Firmware,
		DiskSizeBytes: d.Bytes, StateKnown: true, TPM: m.TPM, System: strings.TrimSpace(d.System.ID + " " + d.System.Version)}
	for i, o := range m.Disks {
		if i != pick {
			g.OtherDisks = append(g.OtherDisks, o.Name)
		}
	}
	if e := m.Export; e != nil {
		switch {
		case e.Disk != d.Name:
			return invalid("the last export was of disk %q, not of disk %q, which is the one to move", e.Disk, d.Name)
		case e.Bytes != d.Bytes:
			return invalid("the last export holds %d bytes and the disk %d", e.Bytes, d.Bytes)
		case e.Format != "raw" && e.Format != "qcow2":
			return invalid("the last export has a format the image source does not take")
		case e.SHA256 != "" && !sha256Hex.MatchString(e.SHA256):
			return invalid("the last export's SHA-256 is not 64 hexadecimal digits")
		}
		g.DiskFormat, g.SHA256 = e.Format, e.SHA256
	}
	return g, nil
}

// ReadPhysical reads the machine the runner reaches, which is booted from the boot image: it runs the one read-only command
// of the image. A booted image means the machine's own system is not running, so the machine is never "running".
func ReadPhysical(ctx context.Context, r Runner, disk string) (Guest, error) {
	cmd := asRoot("v2v-p2v describe")
	out, err := r.Run(ctx, cmd)
	if err != nil {
		return Guest{}, help.Errorf("kvm-host-failed", cmd, err)
	}
	return ParsePhysical(out, disk)
}

// Package kvm reads a guest of a KVM host managed by libvirt, or of a Proxmox VE host: the description the host keeps
// of it (CPUs, memory, firmware, disk), read over SSH or from text the person saved, and its state. It moves nothing: the
// disk is a disk image file (internal/ova), and this description fills in what an image does not hold.
package kvm

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// The two kinds of host.
const (
	Libvirt    = "libvirt"
	Proxmox    = "proxmox"
	VirtualBox = "virtualbox"
	Xen        = "xen"
	XenServer  = "xenserver"
	Physical   = "physical"
)

// Kinds are the kinds of host a guest is read from, in the order they are listed to a person.
var Kinds = []string{Libvirt, Proxmox, VirtualBox, Xen, XenServer, Physical}

// Guest is what the host's description says of a guest. It has exactly one disk.
type Guest struct {
	Kind string
	Name string
	// CPUs and MemoryMB are the guest's.
	CPUs, MemoryMB int
	// Firmware is "bios" or "efi".
	Firmware string
	// DiskFormat is "qcow2" or "raw" when the description says it, and "" when it does not.
	DiskFormat string
	// DiskSizeBytes is the disk's size when the description gives it (Proxmox does, libvirt does not), else 0.
	DiskSizeBytes int64
	// Running is true when the guest is not shut off; StateKnown is false when the guest was read from saved text.
	Running, StateKnown bool
	// A physical machine only: the hash of the exported disk when the boot image has exported it, a note of the system on the disk
	// ("ubuntu 24.04"), and the disks of the machine that are not moved.
	SHA256, System string
	OtherDisks     []string
	TPM            bool
}

type domainXML struct {
	XMLName xml.Name `xml:"domain"`
	Name    string   `xml:"name"`
	Memory  struct {
		Unit  string `xml:"unit,attr"`
		Value int64  `xml:",chardata"`
	} `xml:"memory"`
	VCPU int `xml:"vcpu"`
	OS   struct {
		Firmware string `xml:"firmware,attr"`
		Loader   *struct {
			Type string `xml:"type,attr"`
			Path string `xml:",chardata"`
		} `xml:"loader"`
	} `xml:"os"`
	Devices struct {
		Disks []struct {
			TypeAttr   string `xml:"type,attr"`
			DeviceAttr string `xml:"device,attr"`
			Driver     struct {
				Type string `xml:"type,attr"`
			} `xml:"driver"`
			Source struct {
				File string `xml:"file,attr"`
			} `xml:"source"`
			BackingStore *struct {
				Type string `xml:"type,attr"`
			} `xml:"backingStore"`
			Encryption *struct{} `xml:"encryption"`
		} `xml:"disk"`
		TPM     []struct{} `xml:"tpm"`
		Hostdev []struct{} `xml:"hostdev"`
	} `xml:"devices"`
}

// ParseLibvirt reads a libvirt domain description (virsh dumpxml).
func ParseLibvirt(b []byte) (Guest, error) {
	var d domainXML
	if err := xml.NewDecoder(bytes.NewReader(b)).Decode(&d); err != nil {
		return Guest{}, help.Errorf("kvm-config-invalid", Libvirt, err)
	}
	if d.Name == "" || d.VCPU <= 0 || d.Memory.Value <= 0 {
		return Guest{}, help.Errorf("kvm-config-invalid", Libvirt, fmt.Errorf("the domain has no name, CPU count or memory"))
	}
	mem, err := libvirtMiB(d.Memory.Value, d.Memory.Unit)
	if err != nil {
		return Guest{}, help.Errorf("kvm-config-invalid", Libvirt, err)
	}
	g := Guest{Kind: Libvirt, Name: d.Name, CPUs: d.VCPU, MemoryMB: mem, Firmware: "bios"}
	if d.OS.Firmware == "efi" || (d.OS.Loader != nil && d.OS.Loader.Type == "pflash") {
		g.Firmware = "efi"
	}
	if len(d.Devices.TPM) > 0 {
		return Guest{}, help.Errorf("kvm-unsupported-device", "a TPM")
	}
	if len(d.Devices.Hostdev) > 0 {
		return Guest{}, help.Errorf("kvm-unsupported-device", "a passed-through device")
	}
	disks := 0
	for _, dk := range d.Devices.Disks {
		if dk.DeviceAttr != "disk" {
			continue // a CD-ROM or a floppy is not moved
		}
		disks++
		if disks > 1 {
			return Guest{}, help.Errorf("kvm-several-disks", 2)
		}
		if dk.TypeAttr != "file" || dk.Source.File == "" {
			return Guest{}, help.Errorf("kvm-disk-not-file", dk.TypeAttr)
		}
		if dk.Encryption != nil {
			return Guest{}, help.Errorf("kvm-unsupported-device", "an encrypted disk")
		}
		if dk.BackingStore != nil && dk.BackingStore.Type != "" {
			return Guest{}, help.Errorf("kvm-unsupported-device", "a disk with a backing file")
		}
		g.DiskFormat = dk.Driver.Type
	}
	if disks == 0 {
		return Guest{}, help.Errorf("kvm-no-disk")
	}
	return g, nil
}

// libvirtMiB converts a libvirt memory value and its unit (KiB when none) to MiB, rounding up.
func libvirtMiB(v int64, unit string) (int, error) {
	var bytes int64
	switch unit {
	case "", "KiB", "k":
		bytes = v << 10
	case "b", "bytes":
		bytes = v
	case "KB":
		bytes = v * 1000
	case "MiB", "M":
		bytes = v << 20
	case "MB":
		bytes = v * 1000 * 1000
	case "GiB", "G":
		bytes = v << 30
	case "GB":
		bytes = v * 1000 * 1000 * 1000
	case "TiB", "T":
		bytes = v << 40
	case "TB":
		bytes = v * 1000 * 1000 * 1000 * 1000
	default:
		return 0, fmt.Errorf("the memory unit %q is not one the tool reads", unit)
	}
	return int((bytes + (1 << 20) - 1) >> 20), nil
}

var proxmoxDisk = regexp.MustCompile(`^(scsi|virtio|sata|ide)\d+$`)

// ParseProxmox reads the text of qm config. Only the first section is read: a [PENDING] or snapshot section after it holds
// changes that are not in force.
func ParseProxmox(text string) (Guest, error) {
	g := Guest{Kind: Proxmox, Firmware: "bios"}
	var cores, sockets, vcpus int
	disks := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "[") {
			break
		}
		key, val, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch {
		case key == "name":
			g.Name = val
		case key == "memory":
			g.MemoryMB, _ = strconv.Atoi(val)
		case key == "cores":
			cores, _ = strconv.Atoi(val)
		case key == "sockets":
			sockets, _ = strconv.Atoi(val)
		case key == "vcpus":
			vcpus, _ = strconv.Atoi(val)
		case key == "bios":
			if val == "ovmf" {
				g.Firmware = "efi"
			}
		case key == "tpmstate0":
			return Guest{}, help.Errorf("kvm-unsupported-device", "a TPM")
		case strings.HasPrefix(key, "hostpci") || strings.HasPrefix(key, "usb") && strings.Contains(val, "host="):
			return Guest{}, help.Errorf("kvm-unsupported-device", "a passed-through device")
		case proxmoxDisk.MatchString(key):
			opts := strings.Split(val, ",")
			if slicesContains(opts, "media=cdrom") {
				continue
			}
			disks++
			if disks > 1 {
				return Guest{}, help.Errorf("kvm-several-disks", 2)
			}
			vol := opts[0]
			if strings.HasPrefix(vol, "/") || !strings.Contains(vol, ":") {
				return Guest{}, help.Errorf("kvm-disk-not-file", "a device")
			}
			switch {
			case strings.HasSuffix(vol, ".qcow2"):
				g.DiskFormat = "qcow2"
			case strings.HasSuffix(vol, ".raw"):
				g.DiskFormat = "raw"
			}
			for _, o := range opts[1:] {
				if s, ok := strings.CutPrefix(o, "size="); ok {
					n, err := proxmoxBytes(s)
					if err != nil {
						return Guest{}, help.Errorf("kvm-config-invalid", Proxmox, err)
					}
					g.DiskSizeBytes = n
				}
			}
		}
	}
	if disks == 0 {
		if g.MemoryMB == 0 && cores == 0 {
			return Guest{}, help.Errorf("kvm-config-invalid", Proxmox, fmt.Errorf("the text holds no guest configuration"))
		}
		return Guest{}, help.Errorf("kvm-no-disk")
	}
	if cores == 0 {
		cores = 1
	}
	if sockets == 0 {
		sockets = 1
	}
	g.CPUs = cores * sockets
	if vcpus > 0 {
		g.CPUs = vcpus
	}
	if g.MemoryMB <= 0 {
		return Guest{}, help.Errorf("kvm-config-invalid", Proxmox, fmt.Errorf("the guest has no memory size"))
	}
	return g, nil
}

func slicesContains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func proxmoxBytes(s string) (int64, error) {
	if s == "" {
		return 0, fmt.Errorf("the disk size is empty")
	}
	mult := int64(1)
	switch s[len(s)-1] {
	case 'K':
		mult = 1 << 10
	case 'M':
		mult = 1 << 20
	case 'G':
		mult = 1 << 30
	case 'T':
		mult = 1 << 40
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
	default:
		return 0, fmt.Errorf("the disk size %q has a unit the tool does not read", s)
	}
	if mult != 1 {
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("the disk size %q is not a number", s)
	}
	return n * mult, nil
}

// Runner runs one command on the host and returns what it printed.
type Runner interface {
	Run(ctx context.Context, cmd string) (string, error)
}

var (
	libvirtName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	proxmoxID   = regexp.MustCompile(`^[0-9]{1,9}$`)
	xenUUID     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// checkName refuses a name that is not plain: the name goes into a command the host runs.
func checkName(kind, name string) error {
	ok := libvirtName.MatchString(name)
	what := "the name of a guest (letters, digits, dot, dash and underscore)"
	switch kind {
	case Proxmox:
		ok, what = proxmoxID.MatchString(name), "the numeric ID of a Proxmox guest"
	case XenServer:
		ok, what = xenUUID.MatchString(name), "the UUID of a XenServer guest (lower-case hexadecimal, as xe vm-list prints it)"
	}
	if !ok {
		return help.Errorf("kvm-name-invalid", name, what)
	}
	return nil
}

// asRoot runs a command that needs root: directly for root, which has no sudo on some hosts, else through sudo without a password.
func asRoot(cmd string) string {
	return `if [ "$(id -u)" -eq 0 ]; then ` + cmd + "; else sudo -n " + cmd + "; fi"
}

func commands(kind, name string) (state, config, shutdown, force string) {
	switch kind {
	case VirtualBox:
		show := "VBoxManage showvminfo --machinereadable " + name
		return show + " | grep '^VMState='", show, "VBoxManage controlvm " + name + " acpipowerbutton", "VBoxManage controlvm " + name + " poweroff"
	case Xen:
		// xl list with no name prints every running guest; an error (no sudo, no xl) is an error, never a stopped guest
		return asRoot("xl list"), "cat /etc/xen/" + name + ".cfg",
			asRoot("xl shutdown -F " + name), asRoot("xl destroy " + name)
	case XenServer:
		return asRoot("xe vm-param-get uuid=" + name + " param-name=power-state"),
			asRoot("xe vm-param-list uuid="+name) + " && " + asRoot("xe vm-disk-list uuid="+name),
			asRoot("xe vm-shutdown uuid=" + name), asRoot("xe vm-shutdown uuid=" + name + " force=true")
	}
	if kind == Proxmox {
		// a Proxmox host is usually reached as root, which has no sudo; any other user needs sudo without a password
		qm := func(sub string) string {
			return `if [ "$(id -u)" -eq 0 ]; then qm ` + sub + " " + name + "; else sudo -n qm " + sub + " " + name + "; fi"
		}
		return qm("status"), qm("config"), qm("shutdown"), qm("stop")
	}
	const v = "virsh -c qemu:///system "
	return v + "domstate -- " + name, v + "dumpxml --inactive -- " + name, v + "shutdown -- " + name, v + "destroy -- " + name
}

func isRunning(kind, name, out string) bool {
	out = strings.TrimSpace(out)
	switch kind {
	case Proxmox:
		return strings.TrimPrefix(out, "status: ") != "stopped"
	case VirtualBox:
		return out != `VMState="poweroff"` && out != `VMState="aborted"`
	case XenServer:
		return out != "halted"
	case Xen:
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) > 0 && f[0] == name {
				return true
			}
		}
		return false
	}
	return out != "shut off"
}

// IsKind says whether source is one of Kinds.
func IsKind(source string) bool {
	for _, k := range Kinds {
		if k == source {
			return true
		}
	}
	return false
}

// ParseDescription reads the text a host of the kind prints for a guest.
func ParseDescription(kind, text string) (Guest, error) {
	switch kind {
	case Proxmox:
		return ParseProxmox(text)
	case VirtualBox:
		return ParseVirtualBox(text)
	case Xen:
		return ParseXen(text)
	case XenServer:
		return ParseXenServer(text)
	case Physical:
		return ParsePhysical(text, "")
	}
	return ParseLibvirt([]byte(text))
}

// Read reads the guest called name (a libvirt domain name or a Proxmox VMID) from the host the runner reaches, and says
// whether it is running.
func Read(ctx context.Context, r Runner, kind, name string) (Guest, error) {
	if kind == Physical {
		return ReadPhysical(ctx, r, "")
	}
	if err := checkName(kind, name); err != nil {
		return Guest{}, err
	}
	stateCmd, configCmd, _, _ := commands(kind, name)
	st, err := r.Run(ctx, stateCmd)
	if err != nil {
		return Guest{}, help.Errorf("kvm-host-failed", stateCmd, err)
	}
	cfg, err := r.Run(ctx, configCmd)
	if err != nil {
		return Guest{}, help.Errorf("kvm-host-failed", configCmd, err)
	}
	g, err := ParseDescription(kind, cfg)
	if err != nil {
		return Guest{}, err
	}
	g.Running, g.StateKnown = isRunning(kind, name, st), true
	return g, nil
}

// Stop shuts the guest down and waits up to wait for it to stop, asking the host every poll. It forces the guest off only when
// force is true and the guest has not stopped in time.
func Stop(ctx context.Context, r Runner, kind, name string, force bool, wait, poll time.Duration) error {
	if kind == Physical {
		return help.Errorf("plan-physical-takes-no-option", "--stop-source")
	}
	if err := checkName(kind, name); err != nil {
		return err
	}
	stateCmd, _, shutdown, forceCmd := commands(kind, name)
	if _, err := r.Run(ctx, shutdown); err != nil {
		return help.Errorf("kvm-host-failed", shutdown, err)
	}
	stopped := func(until time.Time) (bool, error) {
		for {
			out, err := r.Run(ctx, stateCmd)
			if err != nil {
				return false, help.Errorf("kvm-host-failed", stateCmd, err)
			}
			if !isRunning(kind, name, out) {
				return true, nil
			}
			if time.Now().After(until) {
				return false, nil
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(poll):
			}
		}
	}
	if ok, err := stopped(time.Now().Add(wait)); ok || err != nil {
		return err
	}
	if !force {
		return help.Errorf("kvm-stop-timeout", name, wait)
	}
	if _, err := r.Run(ctx, forceCmd); err != nil {
		return help.Errorf("kvm-host-failed", forceCmd, err)
	}
	if ok, err := stopped(time.Now().Add(wait)); err != nil || !ok {
		if err == nil {
			err = help.Errorf("kvm-stop-timeout", name, wait)
		}
		return err
	}
	return nil
}

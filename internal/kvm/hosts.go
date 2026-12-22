package kvm

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// ParseVirtualBox reads the text of VBoxManage showvminfo --machinereadable.
func ParseVirtualBox(text string) (Guest, error) {
	vals := map[string]string{}
	var keys []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		var k, v string
		if strings.HasPrefix(line, `"`) {
			end := strings.Index(line[1:], `"`)
			if end < 0 || !strings.HasPrefix(line[end+2:], "=") {
				continue
			}
			k, v = line[1:end+1], line[end+3:]
		} else {
			var ok bool
			if k, v, ok = strings.Cut(line, "="); !ok {
				continue
			}
		}
		vals[k] = strings.Trim(v, `"`)
		keys = append(keys, k)
	}
	g := Guest{Kind: VirtualBox, Name: vals["name"], Firmware: "bios"}
	mem, _ := strconv.Atoi(vals["memory"])
	cpus, _ := strconv.Atoi(vals["cpus"])
	if g.Name == "" || mem <= 0 || cpus <= 0 {
		return Guest{}, help.Errorf("kvm-config-invalid", VirtualBox, fmt.Errorf("the text has no name, CPU count or memory"))
	}
	g.MemoryMB, g.CPUs = mem, cpus
	if fw, ok := vals["firmware"]; ok {
		switch strings.ToUpper(fw) {
		case "BIOS":
		case "EFI", "EFI32", "EFI64":
			g.Firmware = "efi"
		default:
			return Guest{}, help.Errorf("kvm-config-invalid", VirtualBox, fmt.Errorf("the firmware %q is not one the tool reads", fw))
		}
	}
	if vals["encryption"] == "enabled" {
		return Guest{}, help.Errorf("kvm-unsupported-device", "an encrypted guest")
	}
	for _, k := range keys {
		if strings.HasPrefix(k, "Snapshot") || strings.HasPrefix(k, "CurrentSnapshot") {
			return Guest{}, help.Errorf("kvm-unsupported-device", "a snapshot")
		}
	}
	disks := 0
	for _, k := range keys {
		if !strings.HasPrefix(k, "storagecontrollername") {
			continue
		}
		attach := regexp.MustCompile(`^` + regexp.QuoteMeta(vals[k]) + `-\d+-\d+$`)
		for _, ak := range keys {
			if !attach.MatchString(ak) {
				continue
			}
			if isNotADisk(vals[ak]) {
				continue
			}
			disks++
			if disks > 1 {
				return Guest{}, help.Errorf("kvm-several-disks", 2)
			}
		}
	}
	if disks == 0 {
		return Guest{}, help.Errorf("kvm-no-disk")
	}
	return g, nil
}

// isNotADisk says whether a medium named on a VirtualBox storage controller is an empty drive, the Guest Additions image or an
// optical disc, none of which is moved.
func isNotADisk(v string) bool {
	switch strings.ToLower(v) {
	case "", "none", "emptydrive", "additions":
		return true
	}
	if strings.HasPrefix(v, "host:") {
		return true
	}
	switch strings.ToLower(v[strings.LastIndex(v, ".")+1:]) {
	case "iso", "viso", "dmg", "cdr":
		return strings.Contains(v, ".")
	}
	return false
}

// pairs splits the value of a Python-style assignment of a list into the strings it holds.
var quoted = regexp.MustCompile(`'([^']*)'|"([^"]*)"`)

// ParseXen reads the text of the configuration file xl create reads (/etc/xen/<name>.cfg).
func ParseXen(text string) (Guest, error) {
	scalars := map[string]string{}
	lists := map[string][]string{}
	var key, buf string
	depth := 0
	flush := func() {
		if key == "" {
			return
		}
		if strings.HasPrefix(strings.TrimSpace(buf), "[") {
			for _, m := range quoted.FindAllStringSubmatch(buf, -1) {
				lists[key] = append(lists[key], m[1]+m[2])
			}
			if _, ok := lists[key]; !ok {
				lists[key] = []string{}
			}
		} else {
			scalars[key] = strings.Trim(strings.TrimSpace(buf), `'"`)
		}
		key, buf = "", ""
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if depth == 0 {
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key, buf = strings.TrimSpace(k), ""
			line = v
		}
		buf += " " + line
		depth += strings.Count(line, "[") - strings.Count(line, "]")
		if depth <= 0 {
			depth = 0
			flush()
		}
	}
	flush()
	g := Guest{Kind: Xen, Name: scalars["name"], Firmware: "bios", CPUs: 1}
	mem, _ := strconv.Atoi(scalars["memory"])
	if g.Name == "" || mem <= 0 {
		return Guest{}, help.Errorf("kvm-config-invalid", Xen, fmt.Errorf("the text has no name or memory size"))
	}
	g.MemoryMB = mem
	if v, ok := scalars["vcpus"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return Guest{}, help.Errorf("kvm-config-invalid", Xen, fmt.Errorf("vcpus is not a positive number"))
		}
		g.CPUs = n
	}
	typ := scalars["type"]
	if typ == "" {
		typ = scalars["builder"]
	}
	k := scalars["kernel"]
	if typ == "pv" || typ == "pvh" || scalars["bootloader"] != "" || (k != "" && !strings.HasSuffix(k, "hvmloader")) {
		return Guest{}, help.Errorf("kvm-paravirtualized", Xen)
	}
	if scalars["bios"] == "ovmf" {
		g.Firmware = "efi"
	}
	if _, ok := lists["vtpm"]; ok {
		return Guest{}, help.Errorf("kvm-unsupported-device", "a TPM")
	}
	for _, dev := range []string{"pci", "usbdev"} {
		if len(lists[dev]) > 0 {
			return Guest{}, help.Errorf("kvm-unsupported-device", "a passed-through device")
		}
	}
	disks := 0
	for _, spec := range lists["disk"] {
		format, target, cdrom, block := xenDisk(spec)
		if cdrom {
			continue
		}
		disks++
		if disks > 1 {
			return Guest{}, help.Errorf("kvm-several-disks", 2)
		}
		if block || target == "" {
			return Guest{}, help.Errorf("kvm-disk-not-file", "a device")
		}
		g.DiskFormat = format
	}
	if disks == 0 {
		return Guest{}, help.Errorf("kvm-no-disk")
	}
	return g, nil
}

// xenDisk reads one entry of a Xen guest's disk list, in the key=value form or in the older positional form
// ([format:script:]target,[format,]vdev,access). It returns the image format when the entry gives one the tool moves.
func xenDisk(spec string) (format, target string, cdrom, block bool) {
	fields := strings.Split(spec, ",")
	known := func(f string) string {
		switch f {
		case "raw", "aio":
			return "raw"
		case "qcow2", "vhd", "vmdk":
			return f
		}
		return ""
	}
	if strings.Contains(fields[0], "=") {
		var backend string
		for _, f := range fields {
			k, v, _ := strings.Cut(strings.TrimSpace(f), "=")
			switch k {
			case "format":
				format = known(v)
			case "target":
				target = v
			case "devtype":
				cdrom = cdrom || v == "cdrom"
			case "backend":
				backend = v
			case "vdev":
				cdrom = cdrom || strings.HasSuffix(v, ":cdrom")
			}
		}
		block = strings.HasPrefix(target, "/dev/") || backend == "phy"
	} else {
		parts := strings.SplitN(fields[0], ":", 3)
		switch {
		case len(parts) == 3 && parts[0] == "tap":
			format, target = known(parts[1]), parts[2]
		case len(parts) >= 2 && (parts[0] == "file" || parts[0] == "tap" || parts[0] == "phy"):
			target = strings.Join(parts[1:], ":")
			block = parts[0] == "phy"
		default:
			target = fields[0]
			if len(fields) > 1 && known(fields[1]) != "" {
				format = known(fields[1])
			}
		}
		if strings.HasPrefix(target, "/dev/") {
			block = true
		}
		for _, f := range fields[1:] {
			if f == "cdrom" || strings.HasSuffix(f, ":cdrom") {
				cdrom = true
			}
		}
	}
	// xl documents raw as the format of a disk that names none
	if format == "" && target != "" && !block {
		format = "raw"
	}
	return format, target, cdrom, block
}

var xeLine = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*\(\s*[A-Z]+\)\s*:\s?(.*)$`)

// ParseXenServer reads the text of xe vm-param-list followed by the text of xe vm-disk-list for the same guest.
func ParseXenServer(text string) (Guest, error) {
	g := Guest{Kind: XenServer, Firmware: "bios"}
	var memBytes int64
	var cpus int
	var hvm, sawBoot bool
	vdis, section := 0, ""
	var sawParams bool
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "Disk ") && strings.HasSuffix(line, ":") {
			section = strings.Fields(line)[2]
			if section == "VDI:" {
				vdis++
			}
			continue
		}
		m := xeLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key, val := m[1], strings.TrimSpace(m[2])
		if section != "" {
			if section == "VDI:" && key == "virtual-size" {
				n, err := strconv.ParseInt(val, 10, 64)
				if err != nil || n <= 0 {
					return Guest{}, help.Errorf("kvm-config-invalid", XenServer, fmt.Errorf("the disk size %q is not a number", val))
				}
				g.DiskSizeBytes = n
			}
			continue
		}
		sawParams = true
		switch key {
		case "name-label":
			g.Name = val
		case "memory-static-max":
			memBytes, _ = strconv.ParseInt(val, 10, 64)
		case "VCPUs-max":
			cpus, _ = strconv.Atoi(val)
		case "HVM-boot-policy":
			sawBoot, hvm = true, val != ""
		case "HVM-boot-params":
			if strings.Contains(val, "firmware: uefi") {
				g.Firmware = "efi"
			}
		case "VTPMs":
			if val != "" {
				return Guest{}, help.Errorf("kvm-unsupported-device", "a TPM")
			}
		}
	}
	if !sawParams || g.Name == "" || memBytes <= 0 || cpus <= 0 {
		return Guest{}, help.Errorf("kvm-config-invalid", XenServer, fmt.Errorf("the text has no name, CPU count or memory"))
	}
	if sawBoot && !hvm {
		return Guest{}, help.Errorf("kvm-paravirtualized", XenServer)
	}
	g.MemoryMB, g.CPUs = int((memBytes+(1<<20)-1)>>20), cpus
	switch {
	case vdis > 1:
		return Guest{}, help.Errorf("kvm-several-disks", 2)
	case vdis == 0:
		return Guest{}, help.Errorf("kvm-no-disk")
	case g.DiskSizeBytes == 0:
		return Guest{}, help.Errorf("kvm-config-invalid", XenServer, fmt.Errorf("the disk has no size"))
	}
	return g, nil
}

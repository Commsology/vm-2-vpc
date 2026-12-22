package kvm

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func domain(body string) []byte {
	return []byte("<domain type='kvm'><name>g1</name><memory unit='KiB'>2097152</memory><vcpu placement='static'>2</vcpu><os>" + os1 + "</os><devices>" + body + "</devices></domain>")
}

const os1 = "<type arch='x86_64' machine='pc-q35-noble'>hvm</type>"

const diskA = "<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/var/lib/libvirt/images/a.qcow2'/><target dev='vda' bus='virtio'/></disk>"

func code(t *testing.T, err error, want string) {
	t.Helper()
	if got := help.CodeOf(err); got != want {
		t.Fatalf("code %q (%v), want %q", got, err, want)
	}
}

func TestLibvirtRealDomain(t *testing.T) {
	b, err := os.ReadFile("testdata/libvirt-ubuntu.xml")
	if err != nil {
		t.Fatal(err)
	}
	g, err := ParseLibvirt(b)
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != Libvirt || g.Name != "kvmguest1" || g.CPUs != 2 || g.MemoryMB != 2048 || g.Firmware != "bios" || g.DiskFormat != "qcow2" || g.DiskSizeBytes != 0 {
		t.Fatalf("%+v", g)
	}
}

func TestLibvirtFirmwareAndMemoryUnits(t *testing.T) {
	for _, c := range []struct{ x, fw string }{
		{"<os firmware='efi'>" + os1 + "</os>", "efi"},
		{"<os>" + os1 + "<loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE.fd</loader></os>", "efi"},
		{"<os>" + os1 + "<loader type='rom'>/usr/share/seabios/bios.bin</loader></os>", "bios"},
	} {
		x := "<domain><name>g</name><memory unit='GiB'>3</memory><vcpu>1</vcpu>" + c.x + "<devices>" + diskA + "</devices></domain>"
		g, err := ParseLibvirt([]byte(x))
		if err != nil || g.Firmware != c.fw || g.MemoryMB != 3072 {
			t.Fatalf("%s: %+v %v", c.fw, g, err)
		}
	}
	g, err := ParseLibvirt([]byte("<domain><name>g</name><memory>1048576</memory><vcpu>1</vcpu><devices>" + diskA + "</devices></domain>"))
	if err != nil || g.MemoryMB != 1024 {
		t.Fatalf("default unit is KiB: %+v %v", g, err)
	}
}

func TestLibvirtIgnoresCDROMAndRefusesWhatCannotMove(t *testing.T) {
	cd := "<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><source file='/x.iso'/><target dev='sda' bus='sata'/></disk>"
	if g, err := ParseLibvirt(domain(diskA + cd)); err != nil || g.DiskFormat != "qcow2" {
		t.Fatalf("%+v %v", g, err)
	}
	second := strings.Replace(diskA, "a.qcow2", "b.qcow2", 1)
	_, err := ParseLibvirt(domain(diskA + second))
	code(t, err, "kvm-several-disks")
	_, err = ParseLibvirt(domain(cd))
	code(t, err, "kvm-no-disk")
	_, err = ParseLibvirt(domain("<disk type='block' device='disk'><driver name='qemu' type='raw'/><source dev='/dev/vg/lv'/><target dev='vda'/></disk>"))
	code(t, err, "kvm-disk-not-file")
	_, err = ParseLibvirt(domain("<disk type='network' device='disk'><driver name='qemu' type='raw'/><source protocol='rbd' name='p/i'/><target dev='vda'/></disk>"))
	code(t, err, "kvm-disk-not-file")
	_, err = ParseLibvirt(domain("<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/a'/><target dev='vda'/><encryption format='luks'/></disk>"))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseLibvirt(domain(diskA + "<tpm model='tpm-crb'><backend type='emulator'/></tpm>"))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseLibvirt(domain(diskA + "<hostdev mode='subsystem' type='pci'><source/></hostdev>"))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseLibvirt(domain("<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/a'/><backingStore type='file'><format type='qcow2'/><source file='/b'/></backingStore><target dev='vda'/></disk>"))
	code(t, err, "kvm-unsupported-device")
}

func TestLibvirtRefusesBrokenInput(t *testing.T) {
	for _, x := range []string{"", "not xml", "<domain></domain>", "<other/>", "<domain><name>g</name><vcpu>0</vcpu><memory>1</memory><devices></devices></domain>"} {
		if _, err := ParseLibvirt([]byte(x)); err == nil {
			t.Errorf("%q accepted", x)
		}
	}
	// a document with an external entity is refused, not read
	if _, err := ParseLibvirt([]byte(`<!DOCTYPE d [<!ENTITY e SYSTEM "file:///etc/passwd">]><domain><name>&e;</name></domain>`)); err == nil {
		t.Error("entity accepted")
	}
}

const pveConfig = `agent: 1
balloon: 0
bios: ovmf
boot: order=scsi0;ide2;net0
cores: 2
cpu: x86-64-v2-AES
efidisk0: local-lvm:vm-100-disk-1,efitype=4m,size=4M
ide2: local:iso/ubuntu.iso,media=cdrom,size=1G
memory: 4096
name: pve-guest
net0: virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,firewall=1
ostype: l26
scsi0: local:100/vm-100-disk-0.qcow2,iothread=1,size=32G
scsihw: virtio-scsi-single
sockets: 2
smbios1: uuid=8bf1a2c3-0000-4000-8000-000000000000

[PENDING]
cores: 8
scsi1: local:100/extra.qcow2,size=1G
`

func TestProxmoxConfig(t *testing.T) {
	g, err := ParseProxmox(pveConfig)
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != Proxmox || g.Name != "pve-guest" || g.CPUs != 4 || g.MemoryMB != 4096 || g.Firmware != "efi" || g.DiskFormat != "qcow2" || g.DiskSizeBytes != 32<<30 {
		t.Fatalf("%+v", g)
	}
	g, err = ParseProxmox("name: a\nmemory: 512\ncores: 1\nvcpus: 3\nvirtio0: store:vm-5-disk-0,size=512M\n")
	if err != nil || g.CPUs != 3 || g.Firmware != "bios" || g.DiskSizeBytes != 512<<20 || g.DiskFormat != "" {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestProxmoxRefusals(t *testing.T) {
	base := "name: a\nmemory: 512\ncores: 1\n"
	_, err := ParseProxmox(base + "scsi0: s:vm-1-disk-0,size=1G\nscsi1: s:vm-1-disk-1,size=1G\n")
	code(t, err, "kvm-several-disks")
	_, err = ParseProxmox(base)
	code(t, err, "kvm-no-disk")
	_, err = ParseProxmox(base + "scsi0: s:vm-1-disk-0,size=1G\ntpmstate0: s:vm-1-disk-2,size=4M,version=v2.0\n")
	code(t, err, "kvm-unsupported-device")
	_, err = ParseProxmox(base + "scsi0: s:vm-1-disk-0,size=1G\nhostpci0: 0000:01:00.0\n")
	code(t, err, "kvm-unsupported-device")
	_, err = ParseProxmox(base + "scsi0: /dev/sdb,size=1G\n")
	code(t, err, "kvm-disk-not-file")
	if _, err = ParseProxmox("memory: 512\ncores: 1\nscsi0: s:v,size=1G\nthis line has no colon-space\n"); err != nil {
		t.Fatalf("a name-less guest is read: %v", err)
	}
	if _, err = ParseProxmox(""); err == nil {
		t.Fatal("empty accepted")
	}
}

func TestProxmoxUnknownUnit(t *testing.T) {
	if _, err := ParseProxmox("name: a\nmemory: 512\ncores: 1\nscsi0: s:vm-1-disk-0.raw,size=7X\n"); err == nil {
		t.Fatal("unit X accepted")
	}
}

type fakeRunner struct {
	out   map[string]string
	ran   []string
	state []string
}

func (f *fakeRunner) Run(_ context.Context, cmd string) (string, error) {
	f.ran = append(f.ran, cmd)
	if strings.Contains(cmd, "destroy") || strings.Contains(cmd, "qm stop") || strings.Contains(cmd, "controlvm g poweroff") || strings.Contains(cmd, "force=true") {
		f.state = []string{"shut off"}
		switch {
		case strings.Contains(cmd, "VBoxManage"):
			f.state = []string{`VMState="poweroff"`}
		case strings.Contains(cmd, "xe vm-"):
			f.state = []string{"halted"}
		case strings.Contains(cmd, "xl destroy"):
			f.state = []string{xlTableStopped}
		}
	}
	if strings.Contains(cmd, "domstate") || strings.Contains(cmd, " status ") || strings.Contains(cmd, "xl list") || strings.Contains(cmd, "param-name=power-state") || strings.Contains(cmd, "grep '^VMState='") {
		if len(f.state) == 0 {
			return "", errors.New("no state")
		}
		s := f.state[0]
		if len(f.state) > 1 {
			f.state = f.state[1:]
		}
		return s, nil
	}
	for k, v := range f.out {
		if strings.Contains(cmd, k) {
			return v, nil
		}
	}
	return "", nil
}

func TestReadLibvirtOverARunner(t *testing.T) {
	b, _ := os.ReadFile("testdata/libvirt-ubuntu.xml")
	r := &fakeRunner{out: map[string]string{"dumpxml": string(b)}, state: []string{"shut off\n"}}
	g, err := Read(context.Background(), r, Libvirt, "kvmguest1")
	if err != nil || g.Running || g.Name != "kvmguest1" || !g.StateKnown {
		t.Fatalf("%+v %v", g, err)
	}
	for _, c := range r.ran {
		if !strings.HasPrefix(c, "virsh -c qemu:///system ") || !strings.Contains(c, " -- kvmguest1") {
			t.Errorf("command %q", c)
		}
	}
	r.state = []string{"running\n"}
	if g, _ = Read(context.Background(), r, Libvirt, "kvmguest1"); !g.Running {
		t.Fatal("running not seen")
	}
	r2 := &fakeRunner{out: map[string]string{"qm config": pveConfig}, state: []string{"status: stopped\n"}}
	g, err = Read(context.Background(), r2, Proxmox, "100")
	if err != nil || g.Running || g.Name != "pve-guest" {
		t.Fatalf("%+v %v", g, err)
	}
	// Proxmox hosts are usually logged in to as root, which has no sudo: the command asks for sudo only for another user
	if !strings.Contains(r2.ran[0], `[ "$(id -u)" -eq 0 ]`) || !strings.Contains(r2.ran[0], "then qm status 100;") || !strings.Contains(r2.ran[0], "else sudo -n qm status 100;") {
		t.Errorf("command %q", r2.ran[0])
	}
}

func TestNamesCannotInjectCommands(t *testing.T) {
	r := &fakeRunner{}
	for _, n := range []string{"", "a b", "a;id", "$(id)", "-c", "a\nb", strings.Repeat("a", 65), "`id`", "a'b"} {
		if _, err := Read(context.Background(), r, Libvirt, n); help.CodeOf(err) != "kvm-name-invalid" {
			t.Errorf("name %q: %v", n, err)
		}
	}
	if _, err := Read(context.Background(), r, Proxmox, "abc"); help.CodeOf(err) != "kvm-name-invalid" {
		t.Errorf("a Proxmox VMID is digits: %v", err)
	}
	if len(r.ran) != 0 {
		t.Fatalf("ran %v", r.ran)
	}
}

func TestStopWaitsAndNeverForcesUnlessAsked(t *testing.T) {
	r := &fakeRunner{state: []string{"running", "running", "shut off"}}
	if err := Stop(context.Background(), r, Libvirt, "g1", false, time.Second, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !contains(r.ran, "virsh -c qemu:///system shutdown -- g1") {
		t.Fatalf("%v", r.ran)
	}
	r = &fakeRunner{state: []string{"running"}}
	err := Stop(context.Background(), r, Libvirt, "g1", false, 20*time.Millisecond, time.Millisecond)
	code(t, err, "kvm-stop-timeout")
	for _, c := range r.ran {
		if strings.Contains(c, "destroy") {
			t.Fatalf("forced: %v", r.ran)
		}
	}
	r = &fakeRunner{state: []string{"running"}}
	if err := Stop(context.Background(), r, Libvirt, "g1", true, 20*time.Millisecond, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !contains(r.ran, "virsh -c qemu:///system destroy -- g1") {
		t.Fatalf("%v", r.ran)
	}
	r = &fakeRunner{state: []string{"status: running", "status: stopped"}}
	if err := Stop(context.Background(), r, Proxmox, "100", false, time.Second, time.Millisecond); err != nil || !containsPart(r.ran, "then qm shutdown 100;") {
		t.Fatalf("%v %v", err, r.ran)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func containsPart(l []string, s string) bool {
	for _, x := range l {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}

func TestProxmoxRealConfig(t *testing.T) {
	b, err := os.ReadFile("testdata/proxmox-ubuntu.conf")
	if err != nil {
		t.Fatal(err)
	}
	g, err := ParseProxmox(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != Proxmox || g.Name != "pvegst" || g.CPUs != 2 || g.MemoryMB != 2048 || g.Firmware != "bios" || g.DiskFormat != "qcow2" || g.DiskSizeBytes != 10<<30 {
		t.Fatalf("%+v", g)
	}
}

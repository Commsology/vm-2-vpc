package kvm

import (
	"context"
	"strings"
	"testing"
	"time"
)

const xlHVM = `# the file xl create reads
name = "xenguest1"
type = "hvm"
memory = 2048
vcpus = 2
bios = "ovmf"
disk = [
    'format=qcow2, vdev=xvda, access=rw, target=/var/lib/xen/images/xenguest1.qcow2',
    'file:/srv/iso/seed.iso,hdc:cdrom,r',
]
vif = [ 'bridge=xenbr0' ]
`

func TestXenConfigHVMWithACDROM(t *testing.T) {
	g, err := ParseXen(xlHVM)
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != Xen || g.Name != "xenguest1" || g.CPUs != 2 || g.MemoryMB != 2048 || g.Firmware != "efi" || g.DiskFormat != "qcow2" || g.DiskSizeBytes != 0 {
		t.Fatalf("%+v", g)
	}
}

func TestXenConfigOldStyleDiskAndDefaults(t *testing.T) {
	g, err := ParseXen("name = 'a'\nbuilder = 'hvm'\nmemory = 512\ndisk = ['tap:qcow2:/x/a.qcow2,xvda,w']\n")
	if err != nil || g.CPUs != 1 || g.Firmware != "bios" || g.DiskFormat != "qcow2" {
		t.Fatalf("%+v %v", g, err)
	}
	g, err = ParseXen("name = 'a'\ntype = 'hvm'\nmemory = 512\ndisk = ['file:/x/a.img,xvda,w']\n")
	if err != nil || g.DiskFormat != "raw" {
		t.Fatalf("%+v %v", g, err)
	}
	g, err = ParseXen("name = 'a'\nmemory = 512\ndisk = ['/x/a.img,raw,xvda,rw']\n")
	if err != nil || g.DiskFormat != "raw" {
		t.Fatalf("a bare path with a format: %+v %v", g, err)
	}
}

func TestXenConfigRefusals(t *testing.T) {
	base := "name = 'a'\ntype = 'hvm'\nmemory = 512\n"
	ok := "disk = ['file:/x/a.img,xvda,w']\n"
	_, err := ParseXen(base + "disk = ['file:/x/a.img,xvda,w', 'file:/x/b.img,xvdb,w']\n")
	code(t, err, "kvm-several-disks")
	_, err = ParseXen(base + "disk = ['file:/x/a.iso,hdc:cdrom,r']\n")
	code(t, err, "kvm-no-disk")
	_, err = ParseXen(base)
	code(t, err, "kvm-no-disk")
	_, err = ParseXen(base + "disk = ['phy:/dev/vg/a,xvda,w']\n")
	code(t, err, "kvm-disk-not-file")
	_, err = ParseXen(base + "disk = ['format=raw, vdev=xvda, target=/dev/vg/a']\n")
	code(t, err, "kvm-disk-not-file")
	_, err = ParseXen("name = 'a'\ntype = 'pv'\nmemory = 512\n" + ok)
	code(t, err, "kvm-paravirtualized")
	_, err = ParseXen("name = 'a'\nmemory = 512\nkernel = '/boot/vmlinuz'\n" + ok)
	code(t, err, "kvm-paravirtualized")
	_, err = ParseXen("name = 'a'\nmemory = 512\nbootloader = 'pygrub'\n" + ok)
	code(t, err, "kvm-paravirtualized")
	_, err = ParseXen(base + ok + "pci = ['01:00.0']\n")
	code(t, err, "kvm-unsupported-device")
	_, err = ParseXen(base + ok + "vtpm = ['backend=dom0']\n")
	code(t, err, "kvm-unsupported-device")
	for _, bad := range []string{"", "nothing here", "name = 'a'\nmemory = lots\n" + ok, "memory = 512\n" + ok + "vcpus = 0\n"} {
		if _, err := ParseXen(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

const (
	xlTableRunning = "Name                                        ID   Mem VCPUs\tState\tTime(s)\nDomain-0                                     0 16159     4     r-----     175.0\nxenguest1                                    5  2048     1     ------       0.0\n"
	xlTableStopped = "Name                                        ID   Mem VCPUs\tState\tTime(s)\nDomain-0                                     0 16159     4     r-----     175.0\n"
)

func TestXenReadCommandsAndState(t *testing.T) {
	r := &fakeRunner{out: map[string]string{"cat /etc/xen/xenguest1.cfg": xlHVM}, state: []string{xlTableStopped}}
	g, err := Read(context.Background(), r, Xen, "xenguest1")
	if err != nil || g.Running || g.Name != "xenguest1" || !g.StateKnown {
		t.Fatalf("%+v %v", g, err)
	}
	r.state = []string{xlTableRunning}
	if g, _ = Read(context.Background(), r, Xen, "xenguest1"); !g.Running {
		t.Fatal("running not seen")
	}
	// a guest whose name only starts like the guest's, or is a part of another, is not the guest
	r.state = []string{"Name ID Mem VCPUs State Time(s)\nDomain-0 0 16159 4 r----- 1.0\nxenguest10 7 512 1 ------ 0.0\nmy-xenguest1 8 512 1 ------ 0.0\n"}
	if g, _ = Read(context.Background(), r, Xen, "xenguest1"); g.Running {
		t.Fatal("another guest taken for this one")
	}
	for _, c := range r.ran {
		if strings.Contains(c, "xl list") && (strings.Contains(c, "xenguest1") || strings.Contains(c, "/dev/null") || strings.Contains(c, "||")) {
			t.Errorf("the state command names the guest or masks an error: %q", c)
		}
	}
	for _, n := range []string{"a b", "a;id", "$(id)", "../x", "a/b", "-c"} {
		if _, err := Read(context.Background(), &fakeRunner{}, Xen, n); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
}

func TestXenStopNeverForcesUnlessAsked(t *testing.T) {
	r := &fakeRunner{state: []string{xlTableRunning}}
	err := Stop(context.Background(), r, Xen, "xenguest1", false, 20*time.Millisecond, time.Millisecond)
	code(t, err, "kvm-stop-timeout")
	for _, c := range r.ran {
		if strings.Contains(c, "xl destroy") {
			t.Fatalf("forced: %v", r.ran)
		}
	}
	if !containsPart(r.ran, "xl shutdown -F xenguest1") {
		t.Fatalf("%v", r.ran)
	}
	r = &fakeRunner{state: []string{xlTableRunning}}
	if err := Stop(context.Background(), r, Xen, "xenguest1", true, 20*time.Millisecond, time.Millisecond); err != nil || !containsPart(r.ran, "xl destroy xenguest1") {
		t.Fatalf("%v %v", err, r.ran)
	}
}

// a login that cannot run xl must not read as a guest that is stopped: the refusal of a running guest would be skipped
func TestXenStateCommandFailureIsAnErrorNotAStoppedGuest(t *testing.T) {
	r := &fakeRunner{out: map[string]string{"cat /etc/xen/xenguest1.cfg": xlHVM}}
	_, err := Read(context.Background(), r, Xen, "xenguest1")
	code(t, err, "kvm-host-failed")
}

func TestXenDiskWithNoFormatIsRaw(t *testing.T) {
	for spec, want := range map[string]string{
		"file:/x/a.img,xvda,w":                     "raw",
		"tap:aio:/x/a.img,xvda,w":                  "raw",
		"/x/a.img,xvda,w":                          "raw",
		"target=/x/a.img, vdev=xvda":               "raw",
		"tap:qcow2:/x/a.qcow2,xvda,w":              "qcow2",
		"tap:vhd:/x/a.vhd,xvda,w":                  "vhd",
		"format=vmdk, vdev=xvda, target=/x/a.vmdk": "vmdk",
	} {
		g, err := ParseXen("name = 'a'\ntype = 'hvm'\nmemory = 512\ndisk = ['" + spec + "']\n")
		if err != nil || g.DiskFormat != want {
			t.Errorf("%s: %+v %v", spec, g, err)
		}
	}
}

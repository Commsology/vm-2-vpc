package kvm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVirtualBoxRealShowvminfo(t *testing.T) {
	b, err := os.ReadFile("testdata/virtualbox-ubuntu.txt")
	if err != nil {
		t.Fatal(err)
	}
	g, err := ParseVirtualBox(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != VirtualBox || g.Name != "vboxguest1" || g.CPUs != 2 || g.MemoryMB != 2048 || g.Firmware != "bios" || g.DiskFormat != "" || g.DiskSizeBytes != 0 {
		t.Fatalf("%+v", g)
	}
}

func vbox(extra ...string) string {
	return "name=\"g\"\nmemory=1024\ncpus=1\nfirmware=\"EFI\"\nstoragecontrollername0=\"SATA Controller\"\n\"SATA Controller-0-0\"=\"/vm/g.vmdk\"\n\"SATA Controller-1-0\"=\"/vm/seed.iso\"\n\"SATA Controller-2-0\"=\"none\"\n" + strings.Join(extra, "\n")
}

func TestVirtualBoxFirmwareAndDisks(t *testing.T) {
	g, err := ParseVirtualBox(vbox())
	if err != nil || g.Firmware != "efi" || g.CPUs != 1 || g.MemoryMB != 1024 {
		t.Fatalf("%+v %v", g, err)
	}
	// an empty DVD drive, the Guest Additions image and a medium on the IDE controller are not disks
	g, err = ParseVirtualBox("name=\"g\"\nmemory=512\ncpus=1\nfirmware=\"BIOS\"\nstoragecontrollername0=\"IDE Controller\"\n\"IDE Controller-0-0\"=\"/vm/g.vdi\"\n\"IDE Controller-1-0\"=\"emptydrive\"\n\"IDE Controller-1-1\"=\"additions\"\n")
	if err != nil || g.Firmware != "bios" {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestVirtualBoxRefusals(t *testing.T) {
	_, err := ParseVirtualBox(vbox("\"SATA Controller-3-0\"=\"/vm/b.vdi\""))
	code(t, err, "kvm-several-disks")
	_, err = ParseVirtualBox(strings.Replace(vbox(), "\"SATA Controller-0-0\"=\"/vm/g.vmdk\"\n", "", 1))
	code(t, err, "kvm-no-disk")
	_, err = ParseVirtualBox(vbox("SnapshotName=\"Snapshot 1\"", "SnapshotUUID=\"1111\""))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseVirtualBox(vbox("CurrentSnapshotName=\"s\""))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseVirtualBox(vbox("encryption=\"enabled\""))
	code(t, err, "kvm-unsupported-device")
	_, err = ParseVirtualBox(strings.Replace(vbox(), "firmware=\"EFI\"", "firmware=\"something\"", 1))
	code(t, err, "kvm-config-invalid")
	for _, bad := range []string{"", "nothing", "name=\"g\"\nmemory=0\ncpus=1\n\"SATA Controller-0-0\"=\"/a.vdi\"\n", "name=\"g\"\nmemory=1\ncpus=0\n\"SATA Controller-0-0\"=\"/a.vdi\"\n"} {
		if _, err := ParseVirtualBox(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestVirtualBoxReadCommandsAndState(t *testing.T) {
	b, _ := os.ReadFile("testdata/virtualbox-ubuntu.txt")
	r := &fakeRunner{out: map[string]string{"showvminfo": string(b)}, state: []string{"VMState=\"poweroff\"\n"}}
	g, err := Read(context.Background(), r, VirtualBox, "vboxguest1")
	if err != nil || g.Running || !g.StateKnown || g.Name != "vboxguest1" {
		t.Fatalf("%+v %v", g, err)
	}
	for _, c := range r.ran {
		if !strings.HasPrefix(c, "VBoxManage showvminfo --machinereadable vboxguest1") {
			t.Errorf("command %q", c)
		}
	}
	for _, s := range []string{"running", "paused", "saved", "stopping"} {
		r.state = []string{"VMState=\"" + s + "\"\n"}
		if g, _ = Read(context.Background(), r, VirtualBox, "vboxguest1"); !g.Running {
			t.Errorf("%s is not stopped", s)
		}
	}
	for _, s := range []string{"poweroff", "aborted"} {
		r.state = []string{"VMState=\"" + s + "\"\n"}
		if g, _ = Read(context.Background(), r, VirtualBox, "vboxguest1"); g.Running {
			t.Errorf("%s is stopped", s)
		}
	}
	for _, n := range []string{"a b", "a;id", "$(id)", "-x", "a'b"} {
		if _, err := Read(context.Background(), &fakeRunner{}, VirtualBox, n); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
}

func TestVirtualBoxStopNeverForcesUnlessAsked(t *testing.T) {
	r := &fakeRunner{state: []string{"VMState=\"running\""}}
	err := Stop(context.Background(), r, VirtualBox, "g", false, 20*time.Millisecond, time.Millisecond)
	code(t, err, "kvm-stop-timeout")
	if !containsPart(r.ran, "VBoxManage controlvm g acpipowerbutton") {
		t.Fatalf("%v", r.ran)
	}
	for _, c := range r.ran {
		if strings.Contains(c, "poweroff") {
			t.Fatalf("forced: %v", r.ran)
		}
	}
	r = &fakeRunner{state: []string{"VMState=\"running\""}}
	if err := Stop(context.Background(), r, VirtualBox, "g", true, 20*time.Millisecond, time.Millisecond); err != nil || !containsPart(r.ran, "VBoxManage controlvm g poweroff") {
		t.Fatalf("%v %v", err, r.ran)
	}
}

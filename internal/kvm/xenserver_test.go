package kvm

import (
	"context"
	"strings"
	"testing"
	"time"
)

const xeUUID = "6b9b7a1e-1c2d-4e3f-8a9b-0c1d2e3f4a5b"

// the format of xe vm-param-list and xe vm-disk-list as XenServer's documentation shows it
const xeParams = `uuid ( RO)                    : 6b9b7a1e-1c2d-4e3f-8a9b-0c1d2e3f4a5b
                    name-label ( RW): xsguest1
              power-state ( RO): halted
         memory-static-max ( RW): 2147483648
                 VCPUs-max ( RW): 2
          HVM-boot-policy ( RW): BIOS order
          HVM-boot-params (MRW): order: cn
                  VTPMs (SRO): 
                  platform (MRW): nx: true; acpi: 1
`

const xeDisks = `Disk 0 VBD:
uuid ( RO)             : 1111aaaa-0000-4000-8000-000000000001
    vm-name-label ( RO): xsguest1
       userdevice ( RW): 0


Disk 0 VDI:
uuid ( RO)             : 2222bbbb-0000-4000-8000-000000000002
       name-label ( RW): xsguest1 0
    sr-name-label ( RO): Local storage
     virtual-size ( RO): 10737418240
`

func TestXenServerParamsAndDisk(t *testing.T) {
	g, err := ParseXenServer(xeParams + xeDisks)
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != XenServer || g.Name != "xsguest1" || g.CPUs != 2 || g.MemoryMB != 2048 || g.Firmware != "bios" || g.DiskSizeBytes != 10<<30 || g.DiskFormat != "" {
		t.Fatalf("%+v", g)
	}
	uefi := strings.Replace(xeParams, "order: cn", "firmware: uefi", 1)
	if g, err = ParseXenServer(uefi + xeDisks); err != nil || g.Firmware != "efi" {
		t.Fatalf("%+v %v", g, err)
	}
	if g, err = ParseXenServer(strings.Replace(xeParams, "2147483648", "1073741825", 1) + xeDisks); err != nil || g.MemoryMB != 1025 {
		t.Fatalf("memory rounds up: %+v %v", g, err)
	}
}

func TestXenServerRefusals(t *testing.T) {
	_, err := ParseXenServer(strings.Replace(xeParams, "BIOS order", "", 1) + xeDisks)
	code(t, err, "kvm-paravirtualized")
	_, err = ParseXenServer(strings.Replace(xeParams, "VTPMs (SRO): ", "VTPMs (SRO): 9999aaaa-0000-4000-8000-000000000009", 1) + xeDisks)
	code(t, err, "kvm-unsupported-device")
	_, err = ParseXenServer(xeParams + xeDisks + "\nDisk 1 VDI:\nuuid ( RO): 3333\n virtual-size ( RO): 5\n")
	code(t, err, "kvm-several-disks")
	_, err = ParseXenServer(xeParams)
	code(t, err, "kvm-no-disk")
	for _, bad := range []string{"", "nothing", strings.Replace(xeParams, "VCPUs-max ( RW): 2", "VCPUs-max ( RW): x", 1) + xeDisks, strings.Replace(xeDisks, "10737418240", "big", 1) + xeParams} {
		if _, err := ParseXenServer(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestXenServerReadCommandsAndStop(t *testing.T) {
	r := &fakeRunner{out: map[string]string{"vm-param-list": xeParams + xeDisks}, state: []string{"halted\n"}}
	g, err := Read(context.Background(), r, XenServer, xeUUID)
	if err != nil || g.Running || g.Name != "xsguest1" || !g.StateKnown {
		t.Fatalf("%+v %v", g, err)
	}
	if !containsPart(r.ran, "xe vm-param-list uuid="+xeUUID) || !containsPart(r.ran, "xe vm-disk-list uuid="+xeUUID) {
		t.Errorf("%v", r.ran)
	}
	r.state = []string{"running\n"}
	if g, _ = Read(context.Background(), r, XenServer, xeUUID); !g.Running {
		t.Fatal("running not seen")
	}
	for _, n := range []string{"xsguest1", "a;id", "$(id)", xeUUID + " x", "6B9B7A1E"} {
		if _, err := Read(context.Background(), &fakeRunner{}, XenServer, n); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	r = &fakeRunner{state: []string{"running"}}
	err = Stop(context.Background(), r, XenServer, xeUUID, false, 20*time.Millisecond, time.Millisecond)
	code(t, err, "kvm-stop-timeout")
	for _, c := range r.ran {
		if strings.Contains(c, "force=true") {
			t.Fatalf("forced: %v", r.ran)
		}
	}
	r = &fakeRunner{state: []string{"running"}}
	if err := Stop(context.Background(), r, XenServer, xeUUID, true, 20*time.Millisecond, time.Millisecond); err != nil || !containsPart(r.ran, "xe vm-shutdown uuid="+xeUUID+" force=true") {
		t.Fatalf("%v %v", err, r.ran)
	}
}

package moves

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/kvm"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

const (
	vboxText = "name=\"vboxguest1\"\nmemory=2048\ncpus=2\nfirmware=\"BIOS\"\nstoragecontrollername0=\"SATA Controller\"\n\"SATA Controller-0-0\"=\"/vm/guest.vdi\"\n\"SATA Controller-1-0\"=\"/vm/seed.iso\"\n"
	xenText  = "name = \"xenguest1\"\ntype = \"hvm\"\nmemory = 4096\nvcpus = 2\nbios = \"ovmf\"\ndisk = ['format=qcow2, vdev=xvda, target=/x/g.qcow2']\n"
	xsText   = "uuid ( RO): 6b9b7a1e-1c2d-4e3f-8a9b-0c1d2e3f4a5b\n name-label ( RW): xsguest1\n memory-static-max ( RW): 2147483648\n VCPUs-max ( RW): 2\n HVM-boot-policy ( RW): BIOS order\n VTPMs (SRO): \n" +
		"Disk 0 VBD:\nuuid ( RO): 1\n\nDisk 0 VDI:\nuuid ( RO): 2\n virtual-size ( RO): 10737418240\n"
)

var hypervisorGuests = map[string]string{kvm.VirtualBox: vboxText, kvm.Xen: xenText, kvm.XenServer: xsText}

// fakeHypervisor answers the state and description commands of VirtualBox, Xen and XenServer hosts.
type fakeHypervisor struct {
	config string
	ran    []string
}

func (f *fakeHypervisor) Run(_ context.Context, cmd string) (string, error) {
	f.ran = append(f.ran, cmd)
	switch {
	case strings.Contains(cmd, "VMState="):
		return "VMState=\"poweroff\"\n", nil
	case strings.Contains(cmd, "xl list"):
		return "Name ID Mem VCPUs State Time(s)\nDomain-0 0 16159 4 r----- 1.0\n", nil
	case strings.Contains(cmd, "power-state"):
		return "halted\n", nil
	}
	return f.config, nil
}
func (f *fakeHypervisor) Close() error { return nil }

func TestProposeVirtualBoxXenAndXenServerGuestsFromTheirDescriptions(t *testing.T) {
	for kind, text := range hypervisorGuests {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		p, warns, err := d.Propose(context.Background(), kvmRequest(host, kind, text))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if p.SourceKind() != plan.SourceImage || p.Image == nil || p.Mode != plan.ModeCold || p.Target.Profile == "" {
			t.Fatalf("%s: plan %+v", kind, p)
		}
		if _, ok := warning(warns, "plan-kvm-state-unknown"); !ok {
			t.Errorf("%s: saved text does not say whether the guest runs", kind)
		}
	}
	// the description decides the firmware, and the memory and CPUs decide the profile
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	p, _, err := d.Propose(context.Background(), kvmRequest(host, kvm.Xen, xenText))
	if err != nil || p.Guest.Firmware != "efi" || p.Target.Name != "xenguest1" {
		t.Fatalf("%v %+v", err, p.Guest)
	}
	// XenServer gives the disk's size, so a file of another size is refused
	_, host, d = imageHarness(t, qcow2Image(20*uint64(gib)))
	if _, _, err := d.Propose(context.Background(), kvmRequest(host, kvm.XenServer, xsText)); refusalCodes(err) != "kvm-size-differs" {
		t.Fatalf("got %v", err)
	}
}

func TestProposeNewKindsOverTheHostStopARunningGuestOnlyWhenAsked(t *testing.T) {
	names := map[string]string{kvm.VirtualBox: "vboxguest1", kvm.Xen: "xenguest1", kvm.XenServer: "6b9b7a1e-1c2d-4e3f-8a9b-0c1d2e3f4a5b"}
	for kind, text := range hypervisorGuests {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		allowKVM(&d, "root@hv.example")
		f := &fakeHypervisor{config: text}
		d.NewKVM = func(context.Context, string) (KVMHost, error) { return f, nil }
		req := kvmRequest(host, kind, "")
		req.VM, req.KVMHost = names[kind], "root@hv.example"
		if _, _, err := d.Propose(context.Background(), req); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for _, c := range f.ran {
			if strings.Contains(c, "acpipowerbutton") || strings.Contains(c, "xl shutdown") || strings.Contains(c, "vm-shutdown") {
				t.Fatalf("%s: stopped a guest nobody asked to stop: %v", kind, f.ran)
			}
		}
	}
}

// the host is the operator's to name, for every kind: nothing is dialed for a host that is not listed, and the refusal names no host
func TestNewKindsRefuseAHostTheOperatorDidNotList(t *testing.T) {
	for kind := range hypervisorGuests {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		dialed := false
		d.NewKVM = func(context.Context, string) (KVMHost, error) { dialed = true; return &fakeHypervisor{}, nil }
		for _, list := range []string{"", "root@other.example", "root@hv.example:2222", "hv.example"} {
			allowKVM(&d, list)
			req := kvmRequest(host, kind, "")
			req.VM, req.KVMHost = "g1", "root@hv.example"
			_, _, err := d.Propose(context.Background(), req)
			if refusalCodes(err) != "kvm-host-not-allowed" || dialed || strings.Contains(err.Error(), "hv.example") {
				t.Errorf("%s list %q: got %v dialed %v", kind, list, err, dialed)
			}
		}
	}
}

// a failed login shows the caller neither the host nor what the network said, for every kind
func TestNewKindsLoginFailureShowsNoHostAndNoNetworkText(t *testing.T) {
	for kind := range hypervisorGuests {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		allowKVM(&d, "root@hv.example")
		d.NewKVM = func(context.Context, string) (KVMHost, error) {
			return nil, errors.New("dial tcp 10.9.8.7:22: connect: connection refused")
		}
		req := kvmRequest(host, kind, "")
		req.VM, req.KVMHost = "g1", "root@hv.example"
		_, _, err := d.Propose(context.Background(), req)
		if err == nil || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "hv.example") {
			t.Errorf("%s: got %v", kind, err)
		}
	}
}

// the signed link reaches no warning, no refusal and no redacted plan, for every kind
func TestNewKindsPlansCarryNoSignedLink(t *testing.T) {
	for kind, text := range hypervisorGuests {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		req := kvmRequest(host, kind, text)
		req.Image += "?X-Amz-Signature=SECRET123&X-Amz-Credential=KEYID999"
		p, warns, err := d.Propose(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for _, w := range warns {
			if strings.Contains(w.Message, "SECRET123") || strings.Contains(w.Message, "KEYID999") {
				t.Errorf("%s: warning %s leaks the link", kind, w.Code)
			}
		}
		red := p.Redacted()
		if red.FileLink() == nil || strings.Contains(red.FileLink().URL, "SECRET123") || strings.Contains(red.FileLink().URL, "KEYID999") {
			t.Errorf("%s: redacted plan keeps the signature", kind)
		}
		req.KVMConfig = "garbage"
		if _, _, err := d.Propose(context.Background(), req); err == nil || strings.Contains(err.Error(), "SECRET123") {
			t.Errorf("%s: error %v", kind, err)
		}
	}
}

// a Xen disk with no format is raw, as xl documents; VirtualBox and XenServer give no format, so the request may say it
func TestProposeRawDisksOfXenVirtualBoxAndXenServer(t *testing.T) {
	raw := make([]byte, 8192)
	xenRaw := strings.Replace(xenText, "'format=qcow2, vdev=xvda, target=/x/g.qcow2'", "'file:/x/a.img,xvda,w'", 1)
	_, host, d := imageHarness(t, raw)
	req := kvmRequest(host, kvm.Xen, xenRaw)
	if p, _, err := d.Propose(context.Background(), req); err != nil || p.Image == nil || p.Image.Format != "raw" {
		t.Fatalf("a Xen file: disk is raw: %v %+v", err, p.Image)
	}
	req = kvmRequest(host, kvm.VirtualBox, vboxText)
	req.ImageFormat = "raw"
	if p, _, err := d.Propose(context.Background(), req); err != nil || p.Image == nil || p.Image.Format != "raw" {
		t.Fatalf("a raw VirtualBox disk: %v %+v", err, p.Image)
	}
	req = kvmRequest(host, kvm.XenServer, strings.Replace(xsText, "10737418240", "8192", 1))
	req.ImageFormat = "raw"
	if p, _, err := d.Propose(context.Background(), req); err != nil || p.Image == nil || p.Image.Format != "raw" {
		t.Fatalf("a raw XenServer export: %v %+v", err, p.Image)
	}
	// without the format, a file with no header is not guessed
	if _, _, err := d.Propose(context.Background(), kvmRequest(host, kvm.VirtualBox, vboxText)); err == nil {
		t.Fatal("a headerless file was accepted without a format")
	}
	// a request cannot contradict the format the description gives
	req = kvmRequest(host, kvm.Xen, xenText)
	req.ImageFormat = "raw"
	if _, _, err := d.Propose(context.Background(), req); refusalCodes(err) != "plan-kvm-takes-no-option" {
		t.Fatalf("got %v", err)
	}
}

package moves

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/kvm"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

const kvmDomain = `<domain type='kvm'><name>kvmguest1</name><memory unit='KiB'>2097152</memory><vcpu>2</vcpu><os><type arch='x86_64' machine='pc-q35-noble'>hvm</type></os>` +
	`<devices><disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/var/lib/libvirt/images/guest1.qcow2'/><target dev='vda'/></disk></devices></domain>`

const kvmProxmox = "name: pvg\nmemory: 4096\ncores: 2\nbios: ovmf\nscsi0: local:100/vm-100-disk-0.qcow2,size=10G\n"

func kvmRequest(host *ovaHost, kind, cfg string) ProposeRequest {
	r := imageRequest(host)
	r.Source, r.Profile, r.KVMConfig = kind, "", cfg
	return r
}

// fakeKVMHost is a host that answers the state and description commands, and records what it was told to do.
type fakeKVMHost struct {
	state  string
	config string
	ran    []string
	closed bool
}

func (f *fakeKVMHost) Run(_ context.Context, cmd string) (string, error) {
	f.ran = append(f.ran, cmd)
	switch {
	case strings.Contains(cmd, "domstate") || strings.Contains(cmd, " status "):
		return f.state, nil
	case strings.Contains(cmd, "shutdown"), strings.Contains(cmd, "destroy"), strings.Contains(cmd, "qm stop"):
		f.state = "shut off"
		if strings.Contains(cmd, "qm") {
			f.state = "status: stopped"
		}
		return "", nil
	case strings.Contains(cmd, "dumpxml"), strings.Contains(cmd, "qm config"):
		return f.config, nil
	}
	return "", errors.New("unexpected " + cmd)
}
func (f *fakeKVMHost) Close() error { f.closed = true; return nil }

func TestProposeLibvirtGuestFromItsDescription(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	p, warns, err := d.Propose(context.Background(), kvmRequest(host, kvm.Libvirt, kvmDomain))
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceKind() != plan.SourceImage || p.Image == nil || p.Image.Format != "qcow2" || p.Guest.Firmware != "bios" || p.Mode != plan.ModeCold {
		t.Fatalf("plan %+v", p)
	}
	if p.Target.Profile == "" || p.Target.Name != "kvmguest1" || p.VM.Name != "kvmguest1" {
		t.Fatalf("target %+v vm %+v", p.Target, p.VM)
	}
	for _, c := range []string{"plan-kvm-export-unchecked", "plan-kvm-state-unknown"} {
		if _, ok := warning(warns, c); !ok {
			t.Errorf("no warning %s in %+v", c, warns)
		}
	}
}

func TestProposeProxmoxGuestChecksTheDiskSizeAndTakesEFI(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	p, _, err := d.Propose(context.Background(), kvmRequest(host, kvm.Proxmox, kvmProxmox))
	if err != nil || p.Guest.Firmware != "efi" || p.Target.Name != "pvg" {
		t.Fatalf("%v %+v", err, p.Guest)
	}
	_, _, err = d.Propose(context.Background(), kvmRequest(host, kvm.Proxmox, strings.Replace(kvmProxmox, "size=10G", "size=20G", 1)))
	if refusalCodes(err) != "kvm-size-differs" {
		t.Fatalf("got %v", err)
	}
}

func TestProposeKVMRefusesAFileThatIsNotTheGuestsDiskFormat(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	raw := strings.Replace(kvmDomain, "type='qcow2'", "type='raw'", 1)
	_, _, err := d.Propose(context.Background(), kvmRequest(host, kvm.Libvirt, raw))
	if c := refusalCodes(err); c != "image-raw-looks-like-another" && c != "image-format-mismatch" {
		t.Fatalf("got %v", err)
	}
}

func TestProposeKVMRequestRefusals(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	for name, tc := range map[string]struct {
		edit func(*ProposeRequest)
		code string
	}{
		"nothing to read":        {func(r *ProposeRequest) { r.KVMConfig = "" }, "plan-kvm-needs-host-or-config"},
		"both":                   {func(r *ProposeRequest) { r.KVMHost = "u@h" }, "plan-kvm-needs-host-or-config"},
		"no image":               {func(r *ProposeRequest) { r.Image = "" }, "plan-no-image"},
		"no stock image":         {func(r *ProposeRequest) { r.StockImage = "" }, "image-needs-stock-image"},
		"no ip":                  {func(r *ProposeRequest) { r.IP = "" }, "plan-ova-needs-ip"},
		"warm":                   {func(r *ProposeRequest) { r.Warm = true }, "move-warm-needs-vsphere"},
		"firmware is the guests": {func(r *ProposeRequest) { r.Firmware = "efi" }, "plan-kvm-takes-no-option"},
		"garbage":                {func(r *ProposeRequest) { r.KVMConfig = "not xml" }, "kvm-config-invalid"},
		"stop without a host":    {func(r *ProposeRequest) { r.StopSource = true }, "plan-kvm-stop-needs-host"},
	} {
		req := kvmRequest(host, kvm.Libvirt, kvmDomain)
		tc.edit(&req)
		_, _, err := d.Propose(context.Background(), req)
		if refusalCodes(err) != tc.code && help.CodeOf(err) != tc.code {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// the kvm options belong to the kvm sources
	req := imageRequest(host)
	req.KVMConfig = kvmDomain
	if _, _, err := d.Propose(context.Background(), req); refusalCodes(err) != "plan-kvm-option-needs-kvm" {
		t.Errorf("got %v", err)
	}
}

func TestProposeKVMOverTheHostStopsARunningGuestOnlyWhenAsked(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	f := &fakeKVMHost{state: "running\n", config: kvmDomain}
	allowKVM(&d, "root@kvm.example")
	var dialed string
	d.NewKVM = func(_ context.Context, target string) (KVMHost, error) { dialed = target; return f, nil }
	req := kvmRequest(host, kvm.Libvirt, "")
	req.VM, req.KVMHost = "kvmguest1", "root@kvm.example"
	_, _, err := d.Propose(context.Background(), req)
	if refusalCodes(err) != "kvm-guest-running" || dialed != "root@kvm.example" || !f.closed {
		t.Fatalf("got %v dialed %q closed %v", err, dialed, f.closed)
	}
	for _, c := range f.ran {
		if strings.Contains(c, "shutdown") || strings.Contains(c, "destroy") {
			t.Fatalf("stopped a guest nobody asked to stop: %v", f.ran)
		}
	}
	req.StopSource = true
	p, warns, err := d.Propose(context.Background(), req)
	if err != nil || p.Image == nil {
		t.Fatalf("%v", err)
	}
	if _, ok := warning(warns, "plan-kvm-state-unknown"); ok {
		t.Error("the state was read, so it is not unknown")
	}
	stopped := false
	for _, c := range f.ran {
		stopped = stopped || strings.Contains(c, "shutdown -- kvmguest1")
		if strings.Contains(c, "destroy") {
			t.Fatalf("forced: %v", f.ran)
		}
	}
	if !stopped {
		t.Fatalf("not stopped: %v", f.ran)
	}
}

func TestProposeKVMDoesNotStopTheGuestWhenTheRestOfTheRequestIsRefused(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	f := &fakeKVMHost{state: "running\n", config: kvmDomain}
	allowKVM(&d, "root@kvm.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) { return f, nil }
	req := kvmRequest(host, kvm.Libvirt, "")
	req.VM, req.KVMHost, req.StopSource, req.IP = "kvmguest1", "root@kvm.example", true, ""
	if _, _, err := d.Propose(context.Background(), req); err == nil {
		t.Fatal("accepted")
	}
	for _, c := range f.ran {
		if strings.Contains(c, "shutdown") {
			t.Fatalf("stopped: %v", f.ran)
		}
	}
}

func TestProposeKVMOverTheHostWithAStoppedGuestNeedsNoWarning(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	allowKVM(&d, "root@kvm.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) {
		return &fakeKVMHost{state: "shut off\n", config: kvmDomain}, nil
	}
	req := kvmRequest(host, kvm.Libvirt, "")
	req.VM, req.KVMHost = "kvmguest1", "root@kvm.example"
	_, warns, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := warning(warns, "plan-kvm-state-unknown"); ok {
		t.Error("state unknown warning for a read state")
	}
}

func TestProposeKVMNeedsTheVMName(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	allowKVM(&d, "root@kvm.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) { return &fakeKVMHost{}, nil }
	req := kvmRequest(host, kvm.Libvirt, "")
	req.KVMHost = "root@kvm.example"
	if _, _, err := d.Propose(context.Background(), req); refusalCodes(err) != "plan-kvm-needs-vm" {
		t.Fatalf("got %v", err)
	}
}

// the signed link of the image never reaches an error that mentions the request, a warning or the plan's summary
func TestKVMPlanMessagesCarryNoSignedLink(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	req := kvmRequest(host, kvm.Libvirt, kvmDomain)
	req.Image += "?X-Amz-Signature=SECRET123"
	p, warns, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range warns {
		if strings.Contains(w.Message, "SECRET123") {
			t.Errorf("warning %s leaks the link", w.Code)
		}
	}
	if red := p.Redacted(); red.FileLink() == nil || strings.Contains(red.FileLink().URL, "SECRET123") {
		t.Errorf("redacted plan keeps the signature")
	}
	// a refusal does not repeat the link either
	req.KVMConfig = "not xml"
	if _, _, err := d.Propose(context.Background(), req); err == nil || strings.Contains(err.Error(), "SECRET123") {
		t.Errorf("error %v", err)
	}
}

func allowKVM(d *Deps, hosts string) {
	inner := d.Getenv
	d.Getenv = func(k string) string {
		if k == "KVM_HOSTS" {
			return hosts
		}
		return inner(k)
	}
}

// the host is the operator's to name: a request can only pick one of the hosts v2vd's KVM_HOSTS setting lists, so a caller
// cannot make the server connect to any address or learn from an error what listens there
func TestProposeKVMHostMustBeOneTheOperatorListed(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	dialed := false
	d.NewKVM = func(context.Context, string) (KVMHost, error) { dialed = true; return &fakeKVMHost{}, nil }
	for _, list := range []string{"", "root@other.example", "root@kvm.example:2222", "kvm.example", " , "} {
		allowKVM(&d, list)
		req := kvmRequest(host, kvm.Libvirt, "")
		req.VM, req.KVMHost = "kvmguest1", "root@kvm.example"
		_, _, err := d.Propose(context.Background(), req)
		if refusalCodes(err) != "kvm-host-not-allowed" || dialed || strings.Contains(err.Error(), "kvm.example") {
			t.Errorf("list %q: got %v dialed %v", list, err, dialed)
		}
	}
	allowKVM(&d, "root@other.example, root@kvm.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) {
		return &fakeKVMHost{state: "shut off", config: kvmDomain}, nil
	}
	req := kvmRequest(host, kvm.Libvirt, "")
	req.VM, req.KVMHost = "kvmguest1", "root@kvm.example"
	if _, _, err := d.Propose(context.Background(), req); err != nil {
		t.Fatalf("a listed host is refused: %v", err)
	}
}

func TestProposeKVMLoginFailureShowsNoNetworkText(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	allowKVM(&d, "root@kvm.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) {
		return nil, errors.New("dial tcp 10.9.8.7:22: connect: connection refused")
	}
	req := kvmRequest(host, kvm.Libvirt, "")
	req.VM, req.KVMHost = "kvmguest1", "root@kvm.example"
	_, _, err := d.Propose(context.Background(), req)
	if err == nil || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "refused") {
		t.Fatalf("got %v", err)
	}
}

func TestProposeKVMGuestOntoBareMetalMapsTheDiskToADrive(t *testing.T) {
	h, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	b := newBMVPC()
	b.fakeVPC = h.vpc
	d.NewVPC = func(string, string) (VPC, error) { return b, nil }
	req := kvmRequest(host, kvm.Libvirt, kvmDomain)
	req.TargetKind, req.Profile, req.StockImage = plan.TargetBareMetal, bmProfile, bmUbuntu
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceKind() != plan.SourceImage || !p.Target.IsBareMetal() || p.Target.BareMetal == nil || len(p.Target.BareMetal.Disks) != 1 || p.Target.BareMetal.Disks[0].Disk != "noble.qcow2" {
		t.Fatalf("plan %+v bare metal %+v", p.Kind, p.Target.BareMetal)
	}
	if p.Guest.Firmware != "bios" {
		t.Fatalf("guest %+v", p.Guest)
	}
}

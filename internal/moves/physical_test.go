package moves

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/kvm"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

// physicalText is what v2v-p2v describe prints for a machine with one 10 GiB disk that was exported as a qcow2 file.
func physicalText(t *testing.T, change func(m map[string]any)) string {
	t.Helper()
	m := map[string]any{
		"version": 1, "hostname": "p2vlab", "firmware": "efi", "cpus": 2, "memoryMiB": 7813, "tpm": true,
		"disks": []any{map[string]any{
			"name": "sda", "bytes": 10 * gib, "table": "gpt",
			"partitions": []any{
				map[string]any{"name": "sda1", "fstype": "ext4", "parttype": "0fc63daf-8483-4772-8e79-3d69d8477de4"},
				map[string]any{"name": "sda15", "fstype": "vfat", "parttype": "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"},
			},
			"system": map[string]any{"family": "linux", "id": "ubuntu", "version": "24.04"}, "needs": []any{},
		}},
		"arrays": []any{},
		"export": map[string]any{"disk": "sda", "object": "disk.qcow2", "format": "qcow2", "bytes": 10 * gib, "sha256": strings.Repeat("cd", 32)},
	}
	if change != nil {
		change(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

type fakePhysicalHost struct {
	config string
	ran    []string
}

func (f *fakePhysicalHost) Run(_ context.Context, cmd string) (string, error) {
	f.ran = append(f.ran, cmd)
	if strings.Contains(cmd, "v2v-p2v describe") {
		return f.config, nil
	}
	return "", errors.New("unexpected " + cmd)
}
func (f *fakePhysicalHost) Close() error { return nil }

func physicalRequest(host *ovaHost, text string) ProposeRequest {
	r := kvmRequest(host, kvm.Physical, text)
	r.SHA256 = ""
	return r
}

func TestProposePhysicalMachineFromItsDescription(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	p, warns, err := d.Propose(context.Background(), physicalRequest(host, physicalText(t, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceKind() != plan.SourceImage || p.Image == nil || p.Mode != plan.ModeCold || p.Target.Profile == "" || p.Target.Name != "p2vlab" ||
		p.Guest.Firmware != "efi" || p.Image.SHA256 != strings.Repeat("cd", 32) {
		t.Fatalf("plan %+v image %+v", p, p.Image)
	}
	for _, c := range []string{"plan-p2v-export-unchecked", "plan-p2v-network-changes", "plan-p2v-tpm", "plan-p2v-system"} {
		if _, ok := warning(warns, c); !ok {
			t.Errorf("no %s in %+v", c, warns)
		}
	}
	for _, c := range []string{"plan-kvm-export-unchecked", "plan-kvm-state-unknown"} {
		if _, ok := warning(warns, c); ok {
			t.Errorf("%s says a guest was running: it does not apply to a booted image", c)
		}
	}
}

func TestProposePhysicalMachineChecksTheFileAgainstTheDescription(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(20*uint64(gib)))
	if _, _, err := d.Propose(context.Background(), physicalRequest(host, physicalText(t, nil))); refusalCodes(err) != "kvm-size-differs" {
		t.Fatalf("got %v", err)
	}
	_, host, d = imageHarness(t, qcow2Image(10*uint64(gib)))
	req := physicalRequest(host, physicalText(t, nil))
	req.SHA256 = strings.Repeat("ef", 32)
	if _, _, err := d.Propose(context.Background(), req); refusalCodes(err) != "p2v-checksum-differs" {
		t.Fatalf("a checksum that is not the exported one: got %v", err)
	}
	req.SHA256 = strings.Repeat("cd", 32)
	if _, _, err := d.Propose(context.Background(), req); err != nil {
		t.Fatalf("the same checksum is refused: %v", err)
	}
}

func TestProposePhysicalMachineTakesNoOptionTheDescriptionAnswers(t *testing.T) {
	for opt, set := range map[string]func(r *ProposeRequest){
		"--vm":             func(r *ProposeRequest) { r.VM = "x" },
		"--stop-source":    func(r *ProposeRequest) { r.StopSource = true },
		"--allow-turn-off": func(r *ProposeRequest) { r.AllowTurnOff = true },
		"--firmware":       func(r *ProposeRequest) { r.Firmware = "bios" },
		"--guest-family":   func(r *ProposeRequest) { r.GuestFamily = "linux" },
	} {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		req := physicalRequest(host, physicalText(t, nil))
		set(&req)
		if _, _, err := d.Propose(context.Background(), req); refusalCodes(err) != "plan-physical-takes-no-option" {
			t.Errorf("%s: got %v", opt, err)
		}
	}
}

func TestProposePhysicalMachineWithSeveralDisksNeedsTheDiskNamed(t *testing.T) {
	two := func(m map[string]any) {
		m["disks"] = append(m["disks"].([]any), map[string]any{"name": "sdb", "bytes": 1 * gib, "table": "gpt", "partitions": []any{}, "needs": []any{}})
	}
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	if _, _, err := d.Propose(context.Background(), physicalRequest(host, physicalText(t, two))); refusalCodes(err) != "p2v-several-disks" {
		t.Fatalf("got %v", err)
	}
	req := physicalRequest(host, physicalText(t, two))
	req.BootDisk = "sda"
	_, warns, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := warning(warns, "plan-p2v-other-disks-left"); !ok || !strings.Contains(w.Message, "sdb") {
		t.Fatalf("warnings %+v", warns)
	}
}

func TestProposePhysicalMachineOverTheHostRunsOnlyTheDescribeCommand(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	allowKVM(&d, "v2v@boot.example")
	f := &fakePhysicalHost{config: physicalText(t, nil)}
	d.NewKVM = func(context.Context, string) (KVMHost, error) { return f, nil }
	req := physicalRequest(host, "")
	req.KVMHost = "v2v@boot.example"
	if _, _, err := d.Propose(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 1 || !strings.Contains(f.ran[0], "v2v-p2v describe") {
		t.Fatalf("ran %v", f.ran)
	}
}

// the host is the operator's to name, and a refusal or a failed login shows the caller no host and no network text
func TestPhysicalMachineHostIsAllowListedAndErrorsShowNoHost(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	dialed := false
	d.NewKVM = func(context.Context, string) (KVMHost, error) { dialed = true; return &fakePhysicalHost{}, nil }
	for _, list := range []string{"", "v2v@other.example", "v2v@boot.example:2222", "boot.example"} {
		allowKVM(&d, list)
		req := physicalRequest(host, "")
		req.KVMHost = "v2v@boot.example"
		_, _, err := d.Propose(context.Background(), req)
		if refusalCodes(err) != "kvm-host-not-allowed" || dialed || strings.Contains(err.Error(), "boot.example") {
			t.Errorf("list %q: got %v dialed %v", list, err, dialed)
		}
	}
	allowKVM(&d, "v2v@boot.example")
	d.NewKVM = func(context.Context, string) (KVMHost, error) {
		return nil, errors.New("dial tcp 10.9.8.7:22: connect: connection refused")
	}
	req := physicalRequest(host, "")
	req.KVMHost = "v2v@boot.example"
	_, _, err := d.Propose(context.Background(), req)
	if err == nil || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "boot.example") {
		t.Fatalf("got %v", err)
	}
	// a command that fails on the machine shows the caller no command output either
	d.NewKVM = func(context.Context, string) (KVMHost, error) { return &failingHost{}, nil }
	_, _, err = d.Propose(context.Background(), req)
	if err == nil || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "/home/") {
		t.Fatalf("got %v", err)
	}
}

type failingHost struct{}

func (failingHost) Run(context.Context, string) (string, error) {
	return "", errors.New("exit 1: /home/v2v/secret-path: 10.9.8.7 unreachable")
}
func (failingHost) Close() error { return nil }

// no key, secret or signed link that reaches the request, the description or an error is in any output of the plan
func TestPhysicalMachinePlansCarryNoSecret(t *testing.T) {
	text := physicalText(t, func(m map[string]any) {
		m["accessKey"], m["secretKey"] = "AKIASECRET0001", "SECRETVALUE0002"
		m["export"].(map[string]any)["url"] = "https://s3.example/disk.qcow2?X-Amz-Signature=SIGSECRET0003"
	})
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	req := physicalRequest(host, text)
	req.Image += "?X-Amz-Signature=SECRET123&X-Amz-Credential=KEYID999"
	p, warns, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	all := fmt.Sprintf("%+v", warns)
	red, _ := json.Marshal(p.Redacted())
	all += string(red) + fmt.Sprintf("%+v", p.Redacted().Guest) + fmt.Sprintf("%+v", p.Redacted().Target)
	for _, s := range []string{"SECRET123", "KEYID999", "AKIASECRET0001", "SECRETVALUE0002", "SIGSECRET0003"} {
		if strings.Contains(all, s) {
			t.Errorf("%s is in the plan or its warnings", s)
		}
	}
	req.KVMConfig = `{"accessKey":"AKIASECRET0001"` // broken text with a secret in it
	if _, _, err := d.Propose(context.Background(), req); err == nil || strings.Contains(err.Error(), "AKIASECRET0001") || strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("error %v", err)
	}
}

func TestProposePhysicalMachineOntoBareMetalMapsTheDiskToADrive(t *testing.T) {
	h, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	b := newBMVPC()
	b.fakeVPC = h.vpc
	d.NewVPC = func(string, string) (VPC, error) { return b, nil }
	req := physicalRequest(host, physicalText(t, nil))
	req.TargetKind, req.Profile, req.StockImage = plan.TargetBareMetal, bmProfile, bmUbuntu
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceKind() != plan.SourceImage || !p.Target.IsBareMetal() || p.Target.BareMetal == nil || len(p.Target.BareMetal.Disks) != 1 || p.Guest.Firmware != "efi" {
		t.Fatalf("plan %+v bare metal %+v guest %+v", p.Kind, p.Target.BareMetal, p.Guest)
	}
}

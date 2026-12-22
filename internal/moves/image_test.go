package moves

import (
	"context"
	"encoding/binary"
	"slices"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/engine"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/nfc"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/source"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/vbr"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

func qcow2Image(virtual uint64) []byte {
	b := make([]byte, 8192)
	copy(b, "QFI\xfb")
	binary.BigEndian.PutUint32(b[4:], 3)
	binary.BigEndian.PutUint64(b[24:], virtual)
	return b
}

func imageHarness(t *testing.T, data []byte) (*harness, *ovaHost, Deps) {
	t.Helper()
	host := newOVAHost(t, data, int64(len(data)), true)
	h := newHarness(t)
	d := h.deps()
	d.HTTPClient = host.Client()
	return h, host, d
}

func imageRequest(host *ovaHost) ProposeRequest {
	return ProposeRequest{Source: plan.SourceImage, Image: strings.Replace(host.url(), "web01.ova", "noble.qcow2", 1), SHA256: strings.Repeat("ab", 32),
		Subnet: "sn-1", IP: "10.1.0.20", StockImage: "ibm-ubuntu-24-04-3-minimal-amd64-2", Profile: "bx2-2x8"}
}

func TestProposeImageBuildsThePlan(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	p, warns, err := d.Propose(context.Background(), imageRequest(host))
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceKind() != plan.SourceImage || p.Mode != plan.ModeCold || p.Image == nil || p.OVA != nil || p.Image.Format != "qcow2" ||
		p.Image.VirtualBytes != 10*gib || p.Image.TotalFileBytes != 8192 || p.Image.SHA256 != strings.Repeat("ab", 32) {
		t.Fatalf("plan %+v image %+v", p, p.Image)
	}
	if p.Guest.Family != "linux" || p.Guest.Firmware != "bios" || p.Guest.OSSystem != "ubuntu" || p.Guest.OSVersion != "24.04" {
		t.Fatalf("guest %+v", p.Guest)
	}
	if p.Target.Profile != "bx2-2x8" || p.Target.Name != "noble" || p.Target.IP != "10.1.0.20" || p.Target.Zone != "eu-de-3" {
		t.Fatalf("target %+v", p.Target)
	}
	if len(p.Disks) != 1 || p.Disks[0].Role != plan.RoleBoot || p.Disks[0].SizeBytes != 10*gib || p.Disks[0].CapacityGB != 10 || p.Disks[0].Name != "noble.qcow2" {
		t.Fatalf("disks %+v", p.Disks)
	}
	if p.Worker.ScratchGB < plan.DefaultScratchGB {
		t.Fatalf("worker %+v", p.Worker)
	}
	if _, ok := warning(warns, "plan-image-address-unchecked"); !ok {
		t.Fatalf("warnings %+v", warns)
	}
}

func TestProposeImageTakesFirmwareFromTheRequest(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	req := imageRequest(host)
	req.Firmware, req.Profile, req.ImageFormat = "efi", "bx3d-4x20", "qcow2"
	p, _, err := d.Propose(context.Background(), req)
	if err != nil || p.Guest.Firmware != "efi" {
		t.Fatalf("got %v, %+v", err, p.Guest)
	}
}

func TestProposeImageRefusals(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	for name, tc := range map[string]struct {
		edit func(*ProposeRequest)
		code string
	}{
		"no address":      {func(r *ProposeRequest) { r.Image = "" }, "plan-no-image"},
		"http":            {func(r *ProposeRequest) { r.Image = strings.Replace(r.Image, "https", "http", 1) }, "plan-ova-url-not-https"},
		"bad sha":         {func(r *ProposeRequest) { r.SHA256 = "xyz" }, "plan-ova-sha256-invalid"},
		"no ip":           {func(r *ProposeRequest) { r.IP = "" }, "plan-ova-needs-ip"},
		"no stock image":  {func(r *ProposeRequest) { r.StockImage = "" }, "image-needs-stock-image"},
		"unknown image":   {func(r *ProposeRequest) { r.StockImage = "my-own-image" }, "image-needs-stock-image"},
		"no profile":      {func(r *ProposeRequest) { r.Profile = "" }, "image-needs-profile"},
		"warm":            {func(r *ProposeRequest) { r.Warm = true }, "move-warm-needs-vsphere"},
		"wrong format":    {func(r *ProposeRequest) { r.ImageFormat = "vmdk" }, "image-format-mismatch"},
		"raw is qcow2":    {func(r *ProposeRequest) { r.ImageFormat = "raw" }, "image-raw-looks-like-another"},
		"format unknown":  {func(r *ProposeRequest) { r.ImageFormat = "iso" }, "image-format-unsupported"},
		"firmware unsure": {func(r *ProposeRequest) { r.Firmware = "legacy" }, "plan-firmware-unknown"},
	} {
		req := imageRequest(host)
		tc.edit(&req)
		_, _, err := d.Propose(context.Background(), req)
		if refusalCodes(err) != tc.code && help.CodeOf(err) != tc.code || (err != nil && strings.Contains(err.Error(), "SECRET123")) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if host.hits == 0 {
		t.Fatal("the image was never read")
	}
}

func TestProposeImageRefusesARequestThatNamesNothingToReadBeforeReadingAnything(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	req := imageRequest(host)
	req.StockImage = ""
	if _, _, err := d.Propose(context.Background(), req); err == nil || host.hits != 0 {
		t.Fatalf("hits %d, err %v", host.hits, err)
	}
}

func TestOnlyAnImagePlanTakesTheImageOptions(t *testing.T) {
	_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	for _, src := range []string{"", plan.SourceVSphere, plan.SourceVeeam, plan.SourceOVA} {
		req := ProposeRequest{Source: src, VM: "app01", Subnet: "sn-1", Image: host.url()}
		_, _, err := d.Propose(context.Background(), req)
		if refusalCodes(err) != "plan-image-option-needs-image" || strings.Contains(err.Error(), "SECRET123") {
			t.Errorf("source %q: got %v", src, err)
		}
	}
}

func TestProposeImageOntoBareMetalMapsTheDiskToADrive(t *testing.T) {
	h, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
	b := newBMVPC()
	b.fakeVPC = h.vpc
	d.NewVPC = func(string, string) (VPC, error) { return b, nil }
	req := imageRequest(host)
	req.TargetKind, req.Profile, req.StockImage = plan.TargetBareMetal, bmProfile, bmUbuntu
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.BareMetalDisk{{Disk: "noble.qcow2", Drive: 0, DriveGB: 480}}
	if p.SourceKind() != plan.SourceImage || !p.Target.IsBareMetal() || p.Target.BareMetal == nil || !slices.Equal(p.Target.BareMetal.Disks, want) {
		t.Fatalf("plan %+v bare metal %+v", p.Kind, p.Target.BareMetal)
	}
}

func TestPrepareAndCancelOfAnImageMoveUseTheOVAEngine(t *testing.T) {
	h := newHarness(t)
	d := h.deps()
	d.NewVPC = func(string, string) (VPC, error) { return h.vpc, nil }
	d.Getenv = func(k string) string {
		if k == "IC_API_KEY" {
			return "key"
		}
		return ""
	}
	logins, ovaEngines, others := 0, 0, 0
	d.NewSource = func(context.Context, nfc.VCenterConfig) (VMSource, error) { logins++; return &fakeSource{}, nil }
	d.NewBackup = func(vbr.Config) (engine.Backup, error) { logins++; return nil, nil }
	d.NewEngine = func(source.Source, vpc.Client, *store.FileStore) Mover { others++; return fakeMover{} }
	d.NewOVAEngine = func(vpc.Client, *store.FileStore) Mover { ovaEngines++; return fakeMover{} }
	d.Reader = func() []byte { return nil }
	if m, err := d.Prepare(context.Background(), kindPlan(plan.SourceImage), nil); err != nil || m == nil {
		t.Fatalf("prepare: %v, %v", m, err)
	}
	rec := store.Record{ID: "i1", Plan: plan.Plan{Kind: plan.SourceImage, Target: plan.Target{Region: "eu-de"}}, Outcome: store.Outcome{Status: store.StatusRunning}}
	if _, err := d.recordEngine(rec, h.vpc); err != nil {
		t.Fatal(err)
	}
	if logins != 0 || others != 0 || ovaEngines != 2 {
		t.Fatalf("logins %d, other engines %d, OVA engines %d", logins, others, ovaEngines)
	}
}

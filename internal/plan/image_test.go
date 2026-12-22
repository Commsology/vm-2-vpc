package plan

import (
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

const signedImageURL = "https://s3.eu-de.example/bucket/noble.qcow2?X-Amz-Signature=SECRET123"

func goodImagePlan() Plan {
	return Plan{
		Version: 1,
		Kind:    SourceImage,
		VM:      Source{Name: "noble"},
		Image:   &OVA{URL: signedImageURL, SHA256: goodSHA, Format: "qcow2", TotalFileBytes: 600 << 20, VirtualBytes: 10 * gib},
		Guest:   Guest{Family: "linux", OSSystem: "ubuntu", OSVersion: "24.04", Firmware: "bios"},
		Target: Target{Region: "eu-de", Zone: "eu-de-3", ResourceGroup: "rg", VPC: "vpc", Subnet: "sn", IP: "10.1.0.20",
			Name: "noble", Profile: "bx2-2x8", StockImage: "ibm-ubuntu-24-04-5-minimal-amd64-2"},
		Worker: Worker{Profile: "bx2-4x16", Image: "ibm-ubuntu-24-04-5-minimal-amd64-2", BootGB: 50},
		Disks:  []Disk{{Name: "noble.qcow2", SizeBytes: 10 * gib, Role: RoleBoot, CapacityGB: 10, VolumeProfile: "general-purpose"}},
		Mode:   ModeCold,
	}
}

func TestImagePlanChecks(t *testing.T) {
	if errs := goodImagePlan().Check("10.1.0.0/24"); len(errs) != 0 {
		t.Fatalf("a good image plan was refused: %v", errs)
	}
	for name, tc := range map[string]struct {
		edit func(*Plan)
		code string
	}{
		"no image":     {func(p *Plan) { p.Image = nil }, "plan-no-image"},
		"no url":       {func(p *Plan) { p.Image.URL = "" }, "plan-no-ova"},
		"http":         {func(p *Plan) { p.Image.URL = "http://s3.example/a.qcow2?X-Amz-Signature=SECRET123" }, "plan-ova-url-not-https"},
		"short sha":    {func(p *Plan) { p.Image.SHA256 = "abc" }, "plan-ova-sha256-invalid"},
		"no format":    {func(p *Plan) { p.Image.Format = "" }, "plan-image-format-unknown"},
		"format iso":   {func(p *Plan) { p.Image.Format = "iso" }, "plan-image-format-unknown"},
		"no size":      {func(p *Plan) { p.Image.VirtualBytes = 0 }, "plan-image-size-unknown"},
		"size differs": {func(p *Plan) { p.Disks[0].SizeBytes = 20 * gib }, "plan-image-size-differs"},
		"no ip":        {func(p *Plan) { p.Target.IP = "" }, "plan-ova-needs-ip"},
		"warm":         {func(p *Plan) { p.Mode = ModeWarm }, "plan-image-cold-only"},
		"names a vm":   {func(p *Plan) { p.VM.MoRef = "vm-9" }, "plan-image-names-vm"},
		"names ova":    {func(p *Plan) { p.OVA = &OVA{URL: signedURL} }, "plan-image-names-ova"},
		"over scratch": {func(p *Plan) { p.Image.TotalFileBytes = 300 * gib }, "plan-ova-over-scratch"},
		"two disks": {func(p *Plan) {
			p.Disks = append(p.Disks, Disk{Name: "b", SizeBytes: gib, Role: RoleData, CapacityGB: 1, VolumeProfile: "general-purpose"})
		}, "plan-image-one-disk"},
		"efi gen2":       {func(p *Plan) { p.Guest.Firmware = "efi" }, "plan-efi-needs-gen3"},
		"no boot":        {func(p *Plan) { p.Disks[0].Role = RoleData }, "boot-disk-count"},
		"names a backup": {func(p *Plan) { p.Backup = &Backup{} }, "plan-image-names-backup"},
	} {
		p := goodImagePlan()
		tc.edit(&p)
		errs := p.Check("10.1.0.0/24")
		found := false
		for _, e := range errs {
			found = found || help.CodeOf(e) == tc.code
			if strings.Contains(e.Error(), "SECRET123") {
				t.Errorf("%s: a refusal carries the link's query: %v", name, e)
			}
		}
		if !found {
			t.Errorf("%s: want %s, got %v", name, tc.code, ovaCodes(errs))
		}
	}
}

func TestImageScratchIsTheFileWithTenPerCent(t *testing.T) {
	p := goodImagePlan()
	p.Image.TotalFileBytes = 150 * gib
	if errs := p.Check("10.1.0.0/24"); len(errs) != 0 {
		t.Fatalf("150 GiB fits the 200 GiB default scratch of an image, which holds no second copy: %v", errs)
	}
	p.Image.TotalFileBytes = 190 * gib
	found := false
	for _, e := range p.Check("10.1.0.0/24") {
		found = found || help.CodeOf(e) == "plan-ova-over-scratch"
	}
	if !found {
		t.Fatal("190 GiB plus 10 per cent is over 200 GiB")
	}
}

func TestImagePlanRedactsTheLink(t *testing.T) {
	p := goodImagePlan()
	if got := p.Redacted().Image.URL; strings.Contains(got, "SECRET") || !strings.HasSuffix(got, "noble.qcow2") {
		t.Fatalf("redacted link %q", got)
	}
	if !strings.Contains(p.Image.URL, "SECRET123") {
		t.Fatal("Redacted changed the plan it was called on")
	}
	shown := p.Redacted()
	if back := shown.WithOVAURL(signedImageURL); back.Image.URL != signedImageURL {
		t.Fatalf("the full link did not come back: %q", back.Image.URL)
	}
	saved := *p.Image
	edited := shown
	edited.Image = &OVA{URL: shown.Image.URL, Format: "raw"}
	if got := edited.WithSavedOVA(saved); got.Image.Format != "qcow2" || got.Image.URL != signedImageURL {
		t.Fatalf("the saved link and its checks did not come back: %+v", got.Image)
	}
}

func TestImagePlanTakesABareMetalTarget(t *testing.T) {
	if !BareMetalSource(SourceImage) {
		t.Fatal("an image may move onto a bare metal server")
	}
}

func TestImagePlanWarnsTheAddressIsNotChecked(t *testing.T) {
	var found bool
	for _, w := range goodImagePlan().Warnings() {
		found = found || w.Code == "plan-image-address-unchecked"
	}
	if !found {
		t.Fatal("no warning about the unchecked address")
	}
}

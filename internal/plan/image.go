package plan

import (
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/ova"
)

// IsFile says whether the plan moves a file the worker downloads (an OVA or a disk image) and not a machine.
func (p Plan) IsFile() bool { return p.SourceKind() == SourceOVA || p.SourceKind() == SourceImage }

// FileLink is the file section of a plan that moves a file: the OVA's or the image's. It is nil for any other plan.
func (p Plan) FileLink() *OVA {
	if p.SourceKind() == SourceImage {
		return p.Image
	}
	return p.OVA
}

// checkImage is the part of Check that only a disk image plan is held to. An image is one disk, and the guest, profile,
// boot volume and firmware are checked as for an OVA.
func (p Plan) checkImage() []error {
	var errs []error
	if p.Mode != ModeCold {
		errs = append(errs, help.Errorf("plan-image-cold-only"))
	}
	if p.VM.MoRef != "" {
		errs = append(errs, help.Errorf("plan-image-names-vm"))
	}
	if p.Backup != nil {
		errs = append(errs, help.Errorf("plan-image-names-backup"))
	}
	if p.OVA != nil {
		errs = append(errs, help.Errorf("plan-image-names-ova"))
	}
	if p.Image == nil {
		errs = append(errs, help.Errorf("plan-no-image"))
	} else {
		errs = append(errs, CheckOVAURL(p.Image.URL, p.Image.SHA256)...)
		if !validImageFormat(p.Image.Format) {
			errs = append(errs, help.Errorf("plan-image-format-unknown", p.Image.Format))
		}
		if p.Image.VirtualBytes <= 0 {
			errs = append(errs, help.Errorf("plan-image-size-unknown"))
		}
		// the file is converted from where it was downloaded: there is no second copy beside it
		if limit := p.Worker.ScratchLimitBytes(); ova.ScratchNeededBytes(p.Image.TotalFileBytes, 0) > limit {
			errs = append(errs, ova.OverScratch(ova.SafeURL(p.Image.URL), p.Image.TotalFileBytes, 0, limit))
		}
		if len(p.Disks) == 1 && p.Image.VirtualBytes > 0 && p.Disks[0].SizeBytes != p.Image.VirtualBytes {
			errs = append(errs, help.Errorf("plan-image-size-differs", p.Disks[0].SizeBytes, p.Image.VirtualBytes))
		}
	}
	if len(p.Disks) != 1 {
		errs = append(errs, help.Errorf("plan-image-one-disk", len(p.Disks)))
	}
	if p.Worker.ScratchGB > MaxScratchGB {
		errs = append(errs, help.Errorf("plan-ova-scratch-over-max", p.Worker.ScratchGB, MaxScratchGB))
	}
	if p.Target.IP == "" {
		errs = append(errs, help.Errorf("plan-ova-needs-ip"))
	}
	return append(errs, p.checkFileSourceGuest()...)
}

func validImageFormat(f string) bool {
	for _, k := range ova.ImageFormats {
		if k == f {
			return true
		}
	}
	return false
}

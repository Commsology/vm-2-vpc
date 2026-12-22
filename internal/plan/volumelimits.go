package plan

import (
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

// CheckVolumeProfiles checks every disk's volume against the capacity limits the VPC API gives for its profile: the
// boot limit for the boot disk and the data limit for a data disk. The limits are read from the API, so they follow
// the account (sdp is listed only for an account that can use it) and IBM's changes. A bare metal target has drives,
// not volumes, and is not checked here.
func (p Plan) CheckVolumeProfiles(limits []vpc.VolumeLimits) []error {
	if p.Target.IsBareMetal() {
		return nil
	}
	byName := map[string]vpc.VolumeLimits{}
	var names []string
	for _, l := range limits {
		byName[l.Name] = l
		names = append(names, l.Name)
	}
	var errs []error
	for _, d := range p.Disks {
		l, ok := byName[d.VolumeProfile]
		switch {
		case !ok && d.VolumeProfile == "sdp":
			errs = append(errs, help.Errorf("plan-sdp-not-available", d.Name, d.CapacityGB))
		case !ok:
			errs = append(errs, help.Errorf("plan-volume-profile-unknown", d.Name, d.VolumeProfile, strings.Join(names, ", ")))
		case d.Role == RoleBoot && l.BootMaxGB > 0 && d.CapacityGB > l.BootMaxGB:
			errs = append(errs, help.Errorf("plan-boot-over-profile-maximum", d.Name, d.CapacityGB, l.BootMaxGB, d.VolumeProfile))
		case d.Role != RoleBoot && l.DataMaxGB > 0 && d.CapacityGB > l.DataMaxGB:
			errs = append(errs, help.Errorf("plan-data-over-profile-maximum", d.Name, d.CapacityGB, l.DataMaxGB, d.VolumeProfile, fitting(limits, d.CapacityGB)))
		}
	}
	return errs
}

// fitting names the profiles whose data volume limit allows gb GB, for a message that says what to change.
func fitting(limits []vpc.VolumeLimits, gb int) string {
	var out []string
	for _, l := range limits {
		if l.DataMaxGB >= gb {
			out = append(out, l.Name)
		}
	}
	if len(out) == 0 {
		return "none of the profiles this account can use"
	}
	return strings.Join(out, ", ")
}

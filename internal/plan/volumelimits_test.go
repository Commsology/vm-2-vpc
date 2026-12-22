package plan

import (
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

var gen1Only = []vpc.VolumeLimits{
	{Name: "general-purpose", BootMinGB: 10, BootMaxGB: 250, DataMinGB: 10, DataMaxGB: 16000},
	{Name: "5iops-tier", BootMinGB: 10, BootMaxGB: 250, DataMinGB: 10, DataMaxGB: 9600},
}

var withSDP = append(append([]vpc.VolumeLimits(nil), gen1Only...),
	vpc.VolumeLimits{Name: "sdp", BootMinGB: 1, BootMaxGB: 32000, DataMinGB: 1, DataMaxGB: 32000})

func planWithDataDisk(gb int, profile string) Plan {
	p := validPlan()
	p.Disks = append(p.Disks, Disk{Key: 2001, Name: "disk1", SizeBytes: int64(gb) << 30, Role: RoleData, CapacityGB: gb, VolumeProfile: profile, Datastore: "nfs1", DatastoreType: "nfs"})
	return p
}

func TestVolumeProfilesRefuseADataDiskAboveTheProfileMaximumAtPlanTime(t *testing.T) {
	errs := planWithDataDisk(20000, "general-purpose").CheckVolumeProfiles(withSDP)
	if !hasCode(errs, "plan-data-over-profile-maximum") {
		t.Fatalf("a 20000 GB data disk on general-purpose must be refused: %v", errs)
	}
	text := errors.Join(errs...).Error()
	for _, want := range []string{"disk1", "20000 GB", "16000 GB", "general-purpose", "sdp"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q: %s", want, text)
		}
	}
	if errs := planWithDataDisk(16000, "general-purpose").CheckVolumeProfiles(withSDP); len(errs) != 0 {
		t.Errorf("a data disk at the maximum is allowed: %v", errs)
	}
	if errs := planWithDataDisk(20000, "sdp").CheckVolumeProfiles(withSDP); len(errs) != 0 {
		t.Errorf("20000 GB fits sdp: %v", errs)
	}
}

func TestVolumeProfilesUseTheLimitsTheAPIGaveNotFixedNumbers(t *testing.T) {
	limits := []vpc.VolumeLimits{{Name: "general-purpose", BootMinGB: 10, BootMaxGB: 2000, DataMinGB: 10, DataMaxGB: 100}}
	p := validPlan()
	p.Disks[0].CapacityGB = 1500
	if errs := p.CheckVolumeProfiles(limits); len(errs) != 0 {
		t.Errorf("the API allows a 1500 GB boot volume here: %v", errs)
	}
	p.Disks[0].CapacityGB = 2500
	if errs := p.CheckVolumeProfiles(limits); !hasCode(errs, "plan-boot-over-profile-maximum") {
		t.Errorf("a boot volume over the API's maximum must be refused: %v", errs)
	}
	if errs := planWithDataDisk(150, "general-purpose").CheckVolumeProfiles(limits); !hasCode(errs, "plan-data-over-profile-maximum") {
		t.Errorf("a data disk over the API's maximum must be refused: %v", errs)
	}
}

func TestVolumeProfilesSayPlainlyThatTheAccountCannotUseSDP(t *testing.T) {
	p := validPlan()
	p.Disks[0].CapacityGB, p.Disks[0].VolumeProfile = 300, "sdp"
	errs := p.CheckVolumeProfiles(gen1Only)
	if !hasCode(errs, "plan-sdp-not-available") {
		t.Fatalf("an sdp disk on an account without sdp must be refused: %v", errs)
	}
	if hasCode(errs, "plan-volume-profile-unknown") {
		t.Errorf("sdp has its own message: %v", errs)
	}
}

func TestVolumeProfilesRefuseAProfileTheAPIDoesNotList(t *testing.T) {
	p := validPlan()
	p.Disks[0].VolumeProfile = "made-up"
	errs := p.CheckVolumeProfiles(withSDP)
	if !hasCode(errs, "plan-volume-profile-unknown") {
		t.Fatalf("an unlisted profile must be refused: %v", errs)
	}
	if !strings.Contains(errors.Join(errs...).Error(), "general-purpose, 5iops-tier, sdp") {
		t.Errorf("the message should list the profiles the account has: %v", errs)
	}
}

func TestVolumeProfilesDoNotCheckABareMetalTargetsDrives(t *testing.T) {
	p := planWithDataDisk(20000, "general-purpose")
	p.Target.Kind = TargetBareMetal
	if errs := p.CheckVolumeProfiles(gen1Only); len(errs) != 0 {
		t.Errorf("a bare metal target has drives, not volumes: %v", errs)
	}
}

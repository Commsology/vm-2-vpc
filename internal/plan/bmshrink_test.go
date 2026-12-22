package plan

import "testing"

// A Classic boot disk larger than the bare metal drive is not refused at plan time, because the plan cannot know how much of
// the disk is used; it warns, and the move checks the fit in the fetch step, before it writes to the drive (spec 22).
func TestClassicBootDiskLargerThanTheDriveWarnsInsteadOfRefusing(t *testing.T) {
	for _, kind := range []string{SourceClassicVSI, SourceClassicBM} {
		p := classicBareMetalPlan(kind)
		p.Guest.Firmware = "efi"
		p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 3725*gib, 3725
		got := classicCodes(p, "10.250.0.0/24")
		if contains(got, "bm-boot-disk-too-large") {
			t.Errorf("%s: refused for the boot disk size: %v", kind, got)
		}
		if !contains(messageCodes(p.Warnings()), "note-bm-boot-disk-shrunk") {
			t.Errorf("%s: no shrink warning in %v", kind, messageCodes(p.Warnings()))
		}
	}
}

func TestClassicBootDiskThatFitsTheDriveHasNoShrinkWarning(t *testing.T) {
	p := classicBareMetalPlan(SourceClassicBM)
	if contains(messageCodes(p.Warnings()), "note-bm-boot-disk-shrunk") {
		t.Error("a disk that fits got the shrink warning")
	}
}

func TestClassicBiosGuestWithABigBootDiskIsNotRefusedForEFIRoom(t *testing.T) {
	p := classicBareMetalPlan(SourceClassicBM)
	p.Target.BareMetal.BiosToUEFI = BiosConvert
	p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 3725*gib, 3725
	if got := classicCodes(p, "10.250.0.0/24"); contains(got, "bm-uefi-no-room") {
		t.Errorf("refused for EFI room although the shrink makes it: %v", got)
	}
}

func TestOtherSourcesAndDataDisksStillRefuseADiskLargerThanTheDrive(t *testing.T) {
	p := bmPlan()
	p.Disks[0].SizeBytes = 3725 * gib
	wantCode(t, p, "bm-boot-disk-too-large")
	if contains(messageCodes(p.Warnings()), "note-bm-boot-disk-shrunk") {
		t.Error("a vSphere plan got the shrink warning")
	}
	c := classicBareMetalPlan(SourceClassicBM)
	c.Disks[1].SizeBytes, c.Disks[1].CapacityGB = 3725*gib, 3725
	if !contains(classicCodes(c, "10.250.0.0/24"), "bm-data-disk-too-large") {
		t.Error("a Classic data disk larger than its drive was not refused")
	}
}

// A BIOS guest that is converted adds an EFI partition after its disk. A Classic disk that fits the drive but leaves too little
// room for it is made smaller by the move, so the plan warns and does not refuse; one that leaves room is copied as it is.
func TestClassicBiosGuestThatFitsButLeavesNoEFIRoomWarnsAndOneThatLeavesRoomDoesNot(t *testing.T) {
	p := classicBareMetalPlan(SourceClassicBM)
	p.Target.BareMetal.BiosToUEFI = BiosConvert
	p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 447*gib, 447
	got := classicCodes(p, "10.250.0.0/24")
	if contains(got, "bm-uefi-no-room") || !contains(messageCodes(p.Warnings()), "note-bm-boot-disk-shrunk") {
		t.Errorf("fits the drive with no EFI room: %v / %v", got, messageCodes(p.Warnings()))
	}
	p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 100*gib, 100
	if contains(messageCodes(p.Warnings()), "note-bm-boot-disk-shrunk") {
		t.Error("a disk with room for the EFI partition got the warning")
	}
}

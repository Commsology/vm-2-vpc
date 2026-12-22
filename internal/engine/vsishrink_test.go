package engine

import (
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/rescue"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

// shrunkVSIPlan is a Classic server whose 30 GB boot disk goes onto a 10 GB boot volume of a virtual server (spec 23).
func shrunkVSIPlan() plan.Plan {
	p := clTestPlan()
	p.Disks[0].CapacityGB = 10
	p.Target.ShrinkBootToGB = 10
	return p
}

func TestAShrunkBootDiskIsFetchedWithTheShrinkFlagAndNoRoomForAnEFIPartition(t *testing.T) {
	r := &run{targets: map[string]worker.Device{"device-0": {Name: "vdb"}, "device-1": {Name: "vdc"}, "device-2": {Name: "vdd"}}}
	f, _ := r.classicFetch(shrunkVSIPlan())
	boot, data := f.Pairs[0], f.Pairs[1]
	if !boot.Boot || !boot.ShrinkToDrive || !boot.WholeDrive || boot.EFIRoom {
		t.Errorf("boot pair %+v", boot)
	}
	if data.ShrinkToDrive || data.WholeDrive || data.EFIRoom {
		t.Errorf("data pair %+v", data)
	}
	plain, _ := r.classicFetch(clTestPlan())
	if got := plain.Pairs[0]; got.ShrinkToDrive || got.WholeDrive {
		t.Errorf("a plan without shrinkBootToGB shrinks: %+v", got)
	}
}

func TestAShrunkBootDiskMayBeLargerThanItsVolumeButADataDiskMayNot(t *testing.T) {
	disks := []rescue.Disk{{Path: "/dev/xvda", SizeBytes: 30 * gib}, {Path: "/dev/xvdb", SizeBytes: 2 * gib}, {Path: "/dev/xvdc", SizeBytes: 5 * gib}, {Path: "/dev/xvdi", SizeBytes: 64 << 20}}
	if _, _, err := classicDrives(shrunkVSIPlan(), disks); err != nil {
		t.Fatalf("a shrunk boot disk was refused: %v", err)
	}
	unshrunk := clTestPlan()
	unshrunk.Disks[0].CapacityGB = 10
	if _, _, err := classicDrives(unshrunk, disks); help.CodeOf(err) != "classic-rescue-disks-differ" {
		t.Errorf("a boot disk larger than its volume with no shrink: %v", err)
	}
	data := shrunkVSIPlan()
	data.Disks[2].CapacityGB = 1
	if _, _, err := classicDrives(data, disks); help.CodeOf(err) != "classic-rescue-disks-differ" {
		t.Errorf("a data disk larger than its volume: %v", err)
	}
}

func TestAFailedShrinkOntoAVirtualServerNamesTheVolumeNotTheDrive(t *testing.T) {
	for exit, want := range map[int]string{10: "vsi-shrink-not-ext4", 11: "vsi-shrink-layout", 12: "vsi-shrink-no-fit", 13: "vsi-shrink-scratch-too-small", 14: "vsi-shrink-failed"} {
		got := worker.ClassicStatus{OVAStatus: worker.OVAStatus{Done: true, ExitCode: exit, Tail: "x\nv2v-reader: the reason"}}.ErrToVolume()
		if help.CodeOf(got) != want {
			t.Errorf("exit %d: %v", exit, got)
		}
	}
	if got := (worker.ClassicStatus{OVAStatus: worker.OVAStatus{Done: true, ExitCode: 6, Tail: "x"}}).ErrToVolume(); help.CodeOf(got) != "classic-disk-write-failed" {
		t.Errorf("another failure keeps its own code: %v", got)
	}
}

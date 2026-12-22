package plan

import "testing"

// A Classic move onto a virtual server may make an oversized ext4 boot disk smaller, when the plan names the size of the boot
// volume it wants (target.shrinkBootToGB). The plan cannot read how much of the disk is used, so it warns, and the move checks
// the fit in the fetch step (spec 23).
func shrinkVSIPlan(kind string) Plan {
	p := goodClassicPlan(kind)
	p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 3725*gib, 100
	p.Disks[0].VolumeProfile = "general-purpose"
	p.Target.ShrinkBootToGB = 100
	return p
}

func TestShrinkBootOfAClassicLinuxMoveIsAcceptedAndWarns(t *testing.T) {
	for _, kind := range []string{SourceClassicVSI, SourceClassicBM} {
		p := shrinkVSIPlan(kind)
		if errs := p.Check("10.250.0.0/24"); len(errs) != 0 {
			t.Fatalf("%s: refused: %v", kind, ovaCodes(errs))
		}
		if !contains(messageCodes(p.Warnings()), "note-vsi-boot-disk-shrunk") {
			t.Errorf("%s: no shrink warning in %v", kind, messageCodes(p.Warnings()))
		}
	}
}

func TestShrinkBootIsRefusedWhenItCannotBeSafe(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Plan)
		code string
	}{
		"windows by name": {func(p *Plan) { p.Guest.Family = "windows" }, "plan-shrink-boot-windows"},
		"windows system":  {func(p *Plan) { p.Guest.OSSystem = "windows-server" }, "plan-shrink-boot-windows"},
		"warm":            {func(p *Plan) { p.Mode, p.SourceMode = ModeWarm, SourceModeAgent }, "plan-shrink-boot-cold-only"},
		"read by image":   {func(p *Plan) { p.Classic.ReadWay = ReadWayImage }, "plan-shrink-boot-rescue-only"},
		"not smaller":     {func(p *Plan) { p.Target.ShrinkBootToGB = 3725; p.Disks[0].CapacityGB = 3725 }, "plan-shrink-boot-not-smaller"},
		"negative":        {func(p *Plan) { p.Target.ShrinkBootToGB = -5 }, "plan-shrink-boot-not-smaller"},
		"bare metal":      {func(p *Plan) { p.Target.Kind = TargetBareMetal }, "plan-shrink-boot-bare-metal"},
		"over 250 no sdp": {func(p *Plan) { p.Target.ShrinkBootToGB = 300; p.Disks[0].CapacityGB = 300 }, "plan-boot-over-250-needs-sdp"},
		"below minimum":   {func(p *Plan) { p.Target.ShrinkBootToGB = 5; p.Disks[0].CapacityGB = 5 }, "plan-volume-below-profile-minimum"},
	} {
		p := shrinkVSIPlan(SourceClassicVSI)
		tc.edit(&p)
		if got := classicCodes(p, "10.250.0.0/24"); !contains(got, tc.code) {
			t.Errorf("%s: want %s, got %v", name, tc.code, got)
		}
	}
}

func TestShrinkBootNamedOnAnotherSourceIsRefused(t *testing.T) {
	p := bmPlan()
	p.Target.Kind, p.Target.BareMetal = "", nil
	p.Target.ShrinkBootToGB = 100
	if got := ovaCodes(p.Check("10.250.0.0/24")); !contains(got, "plan-shrink-boot-classic-only") {
		t.Errorf("a vSphere plan with shrinkBootToGB: %v", got)
	}
}

func TestAnOversizedClassicBootDiskGetsAHintToShrinkIt(t *testing.T) {
	p := goodClassicPlan(SourceClassicBM)
	p.Disks[0].SizeBytes, p.Disks[0].CapacityGB, p.Disks[0].VolumeProfile = 3725*gib, 3725, "sdp"
	if !contains(messageCodes(p.Warnings()), "note-vsi-boot-disk-oversized") {
		t.Errorf("no hint in %v", messageCodes(p.Warnings()))
	}
	p.Target.ShrinkBootToGB = 100
	if contains(messageCodes(p.Warnings()), "note-vsi-boot-disk-oversized") {
		t.Error("the hint stays when the plan already shrinks the disk")
	}
	small := goodClassicPlan(SourceClassicBM)
	if contains(messageCodes(small.Warnings()), "note-vsi-boot-disk-oversized") {
		t.Error("a 25 GB disk got the hint")
	}
}

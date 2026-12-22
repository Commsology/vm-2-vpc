package plan

import "github.com/neil1taylor/vm-2-vpc/internal/help"

// A cold Classic move onto a virtual server can make an oversized boot disk smaller (spec 23). The plan names the size of the
// boot volume (target.shrinkBootToGB). It cannot read how much of the disk is used, so it checks only what it can know, and the
// move checks the fit in the fetch step, before the first write to the new boot volume.

// hintShrinkAboveGB is the boot disk size above which the plan tells a Classic Linux move that the disk can be made smaller.
// It is the largest boot volume a first-generation profile holds; a larger one needs sdp.
const hintShrinkAboveGB = maxNonSDPBootGB

func (p Plan) shrinksBootVolume() bool { return p.Target.ShrinkBootToGB != 0 }

func (p Plan) isClassicSource() bool {
	k := p.SourceKind()
	return k == SourceClassicVSI || k == SourceClassicBM
}

// checkShrinkBoot refuses a shrinkBootToGB that the move cannot honour: a source that is not Classic, a guest that is not
// Linux, a move that is not cold or does not read from rescue, a bare metal target (its drive is fixed, and spec 22 applies),
// and a size that is not smaller than the disk. The file system is checked in the move: only ext4 is made smaller, so XFS,
// btrfs, LVM and encrypted disks are refused there (D444).
func (p Plan) checkShrinkBoot() []error {
	if !p.shrinksBootVolume() {
		return nil
	}
	switch {
	case !p.isClassicSource():
		return []error{help.Errorf("plan-shrink-boot-classic-only", p.SourceKind())}
	case p.Target.IsBareMetal():
		return []error{help.Errorf("plan-shrink-boot-bare-metal")}
	case p.Guest.IsWindows() || p.Guest.OSSystem == "windows-server":
		return []error{help.Errorf("plan-shrink-boot-windows")}
	case p.Mode != ModeCold || p.IsAgent():
		return []error{help.Errorf("plan-shrink-boot-cold-only")}
	case p.Classic != nil && p.Classic.ReadsByImage():
		return []error{help.Errorf("plan-shrink-boot-rescue-only")}
	}
	for _, d := range p.Disks {
		if d.Role != RoleBoot {
			continue
		}
		if p.Target.ShrinkBootToGB < 0 || int64(d.CapacityGB)<<30 >= d.SizeBytes {
			return []error{help.Errorf("plan-shrink-boot-not-smaller", d.Name, d.SizeBytes>>30, p.Target.ShrinkBootToGB)}
		}
	}
	return nil
}

// shrinkBootWarnings are what a person should know about a Classic plan onto a virtual server whose boot disk is large.
func (p Plan) shrinkBootWarnings() []help.Message {
	if !p.isClassicSource() || p.Target.IsBareMetal() || p.Guest.IsWindows() || p.Guest.OSSystem == "windows-server" {
		return nil
	}
	for _, d := range p.Disks {
		if d.Role != RoleBoot {
			continue
		}
		switch {
		case p.shrinksBootVolume():
			return []help.Message{help.New("note-vsi-boot-disk-shrunk", d.Name, d.SizeBytes>>30, d.CapacityGB)}
		case d.CapacityGB > hintShrinkAboveGB:
			return []help.Message{help.New("note-vsi-boot-disk-oversized", d.Name, d.CapacityGB)}
		}
	}
	return nil
}

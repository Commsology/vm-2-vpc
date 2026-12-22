package plan

import (
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func goodAgentPlan(kind string) Plan {
	p := goodClassicPlan(kind)
	p.Mode = ModeWarm
	p.SourceMode = SourceModeAgent
	if kind == SourceClassicBM {
		p.Target.BareMetal = nil
	}
	return p
}

func codes(errs []error) []string {
	var out []string
	for _, e := range errs {
		out = append(out, help.CodeOf(e))
	}
	return out
}

func TestAnAgentPlanForAClassicServerIsAccepted(t *testing.T) {
	for _, kind := range []string{SourceClassicVSI, SourceClassicBM} {
		if errs := goodAgentPlan(kind).Check("10.250.0.0/24"); len(errs) != 0 {
			t.Fatalf("a good %s agent plan was refused: %v", kind, errs)
		}
	}
}

func TestAgentModeAcceptsAWindowsClassicVirtualServer(t *testing.T) {
	p := goodAgentPlan(SourceClassicVSI)
	p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"}
	for _, e := range p.Check("10.250.0.0/24") {
		if help.CodeOf(e) == "plan-agent-windows-not-built" {
			t.Fatalf("a Windows Classic virtual server is refused: %v", e)
		}
	}
}

func TestAgentModeRefusesWhatTheEngineCannotMoveSafely(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Plan)
		code string
	}{
		"cold":         {func(p *Plan) { p.Mode = ModeCold }, "plan-agent-needs-warm"},
		"unknown mode": {func(p *Plan) { p.SourceMode = "rescue-ish" }, "plan-source-mode-unknown"},
		"windows to bare metal": {func(p *Plan) {
			p.Target.Kind = "bare-metal"
			p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"}
		}, "plan-agent-bare-metal-target"},
		"windows on a Classic bare metal server": {func(p *Plan) {
			p.Kind = SourceClassicBM
			p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"}
		}, "plan-agent-windows-not-built"},
		"vsphere": {func(p *Plan) { p.Kind = SourceVSphere }, "plan-agent-source-kind"},
		"final pass": {func(p *Plan) {
			p.Agent = &AgentSettings{FinalPassSeconds: 0, StreamIntervalSeconds: 10, WatchdogMinutes: 5}
		}, "plan-agent-setting-out-of-range"},
		"stream interval": {func(p *Plan) {
			p.Agent = &AgentSettings{FinalPassSeconds: 60, StreamIntervalSeconds: 0, WatchdogMinutes: 5}
		}, "plan-agent-setting-out-of-range"},
		"watchdog": {func(p *Plan) {
			p.Agent = &AgentSettings{FinalPassSeconds: 60, StreamIntervalSeconds: 10, WatchdogMinutes: 0}
		}, "plan-agent-setting-out-of-range"},
		"catch-up passes": {func(p *Plan) {
			p.Warm = &WarmSettings{IntervalMinutes: 10, FinalPassMinutes: 1, MaxCatchUpPasses: 99, StopWaitMinutes: 10}
		}, "plan-warm-setting-out-of-range"},
	} {
		p := goodAgentPlan(SourceClassicVSI)
		tc.edit(&p)
		found := false
		for _, e := range p.Check("10.250.0.0/24") {
			found = found || help.CodeOf(e) == tc.code
		}
		if !found {
			t.Errorf("%s: want %s, got %v", name, tc.code, codes(p.Check("10.250.0.0/24")))
		}
	}
}

func TestAWarmClassicPlanWithNoSourceModeIsStillRefused(t *testing.T) {
	p := goodClassicPlan(SourceClassicVSI)
	p.Mode = ModeWarm
	got := codes(p.Check("10.250.0.0/24"))
	if len(got) == 0 || got[0] != "plan-classic-cold-only" {
		t.Fatalf("got %v", got)
	}
}

// On the Windows server of the lab the tracker missed writes in every move (#866), so every pass read whole disks in 177 to 183
// seconds and the default limit of 60 seconds refused every stop. A Windows plan with no agent block gets 400 seconds, the
// value the third run used for stops that finished in 3 m 11 s and 3 m 12 s; a Linux plan keeps 60, and a limit the plan sets
// is kept.
func TestAWindowsAgentPlanDefaultsTheFinalPassLimitToWhatAWholeDiskPassNeeds(t *testing.T) {
	p := goodAgentPlan(SourceClassicVSI)
	p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"}
	if got := p.AgentSettings().FinalPassSeconds; got != 400 {
		t.Fatalf("a Windows plan's final pass limit is %d seconds, want 400", got)
	}
	if got := goodAgentPlan(SourceClassicVSI).AgentSettings().FinalPassSeconds; got != 60 {
		t.Fatalf("a Linux plan's final pass limit is %d seconds, want 60", got)
	}
	p.Agent = &AgentSettings{FinalPassSeconds: 90, StreamIntervalSeconds: 10, WatchdogMinutes: 5}
	if got := p.AgentSettings().FinalPassSeconds; got != 90 {
		t.Fatalf("the plan's own limit was replaced: %d", got)
	}
}

func TestAgentSettingsDefaultsAreTheSpecs(t *testing.T) {
	a := goodAgentPlan(SourceClassicVSI).AgentSettings()
	if a.FinalPassSeconds != 60 || a.StreamIntervalSeconds != 10 || a.WatchdogMinutes != 5 || !a.FenceOn() || !a.QuiesceOn() || a.PreCutoverHook != "" {
		t.Fatalf("defaults %+v", a)
	}
	off := false
	p := goodAgentPlan(SourceClassicVSI)
	p.Agent = &AgentSettings{FinalPassSeconds: 30, StreamIntervalSeconds: 5, WatchdogMinutes: 2, Fence: &off, PreCutoverHook: "/usr/local/bin/stop-db"}
	a = p.AgentSettings()
	if a.FinalPassSeconds != 30 || a.StreamIntervalSeconds != 5 || a.WatchdogMinutes != 2 || a.FenceOn() || !a.QuiesceOn() || a.PreCutoverHook != "/usr/local/bin/stop-db" {
		t.Fatalf("set %+v", a)
	}
	if errs := p.Check("10.250.0.0/24"); len(errs) != 0 {
		t.Fatalf("settings in range were refused: %v", errs)
	}
}

func TestAgentPlanRoundTripsThroughYAML(t *testing.T) {
	off := false
	p := goodAgentPlan(SourceClassicVSI)
	p.Agent = &AgentSettings{FinalPassSeconds: 30, StreamIntervalSeconds: 5, WatchdogMinutes: 2, Quiesce: &off}
	b, err := Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.SourceMode != SourceModeAgent || !got.IsAgent() || got.Agent == nil || got.Agent.Quiesce == nil || *got.Agent.Quiesce || got.Agent.FinalPassSeconds != 30 {
		t.Fatalf("%+v", got.Agent)
	}
}

func TestOnlyAClassicAgentPlanIsAnAgentPlan(t *testing.T) {
	if goodClassicPlan(SourceClassicVSI).IsAgent() {
		t.Fatal("a plan with no source mode is not an agent plan")
	}
}

// A plan that writes only the fingerprint in its agent block (the refusal for a Windows server says to put it "with the other agent
// settings") gets the defaults for the three numbers, as a plan with no agent block does (#929). A zero beside a number the plan
// did set is still refused.
func TestAnAgentBlockThatHoldsOnlyTheFingerprintTakesTheDefaults(t *testing.T) {
	for name, guest := range map[string]Guest{
		"linux":   {},
		"windows": {Family: "windows", OSSystem: "windows-server", Firmware: "bios"},
	} {
		p := goodAgentPlan(SourceClassicVSI)
		if name == "windows" {
			p.Guest = guest
		}
		want := p.AgentSettings()
		p.Agent = &AgentSettings{WinRMCertSHA256: "AB:CD"}
		for _, e := range p.Check("10.250.0.0/24") {
			if help.CodeOf(e) == "plan-agent-setting-out-of-range" {
				t.Fatalf("%s: a block with only the fingerprint was refused: %v", name, e)
			}
		}
		got := p.AgentSettings()
		if got.FinalPassSeconds != want.FinalPassSeconds || got.StreamIntervalSeconds != want.StreamIntervalSeconds || got.WatchdogMinutes != want.WatchdogMinutes {
			t.Fatalf("%s: defaults %+v, want those of a plan with no block %+v", name, got, want)
		}
		if got.WinRMCertSHA256 != "AB:CD" {
			t.Fatalf("%s: the fingerprint was lost: %+v", name, got)
		}
	}
	if got := func() int {
		p := goodAgentPlan(SourceClassicVSI)
		p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "bios"}
		p.Agent = &AgentSettings{WinRMCertSHA256: "AB:CD"}
		return p.AgentSettings().FinalPassSeconds
	}(); got != 400 {
		t.Fatalf("a Windows plan's final pass limit is %d, want 400", got)
	}
}

func TestAnAgentBlockThatSetsOtherSettingsKeepsTheDefaultsOfTheThreeNumbers(t *testing.T) {
	off := false
	p := goodAgentPlan(SourceClassicVSI)
	p.Agent = &AgentSettings{Fence: &off}
	if errs := p.Check("10.250.0.0/24"); len(errs) != 0 {
		t.Fatalf("%v", errs)
	}
	if a := p.AgentSettings(); a.FinalPassSeconds != 60 || a.StreamIntervalSeconds != 10 || a.WatchdogMinutes != 5 || a.FenceOn() {
		t.Fatalf("%+v", a)
	}
}

// goodAgentBareMetalPlan is an agent plan of a Linux server onto a VPC bare metal server: the guest boots by EFI, so no
// conversion is needed, and the drive holds the disk.
func goodAgentBareMetalPlan(kind string) Plan {
	p := goodAgentPlan(kind)
	if kind == SourceMachine {
		p = goodMachinePlan()
	}
	p.Guest.Firmware = "efi"
	p.Target.Kind = TargetBareMetal
	p.Target.Profile = "mx3d-metal-24x192"
	p.Target.IP = ""
	p.Target.BareMetal = &BareMetalTarget{Disks: []BareMetalDisk{{Disk: "device-0", Drive: 0, DriveGB: 480}, {Disk: "device-2", Drive: 1, DriveGB: 480}}}
	return p
}

func TestAnAgentPlanOfALinuxServerMayTargetAVPCBareMetalServer(t *testing.T) {
	for _, kind := range []string{SourceClassicVSI, SourceClassicBM, SourceMachine} {
		if errs := goodAgentBareMetalPlan(kind).Check("10.250.0.0/24"); len(errs) != 0 {
			t.Errorf("%s: a Linux agent plan onto bare metal was refused: %v", kind, errs)
		}
	}
}

func TestAnAgentPlanOntoBareMetalKeepsTheRefusalsThatStayInForce(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Plan)
		code string
	}{
		"windows":          {func(p *Plan) { p.Guest = Guest{Family: "windows", OSSystem: "windows-server", Firmware: "efi"} }, "plan-agent-bare-metal-target"},
		"a warm shrink":    {func(p *Plan) { p.Target.ShrinkBootToGB = 20 }, "plan-shrink-boot-bare-metal"},
		"cold":             {func(p *Plan) { p.Mode = ModeCold }, "plan-agent-needs-warm"},
		"bios not allowed": {func(p *Plan) { p.Guest.Firmware = "bios" }, "bm-no-efi-partition"},
	} {
		p := goodAgentBareMetalPlan(SourceClassicVSI)
		tc.edit(&p)
		if got := codes(p.Check("10.250.0.0/24")); !contains(got, tc.code) {
			t.Errorf("%s: want %s, got %v", name, tc.code, got)
		}
	}
}

// a warm move sends changed blocks to the same places on the drive, so a Classic boot disk that is larger than its drive
// cannot be made smaller on the way, as a cold move does (spec 22; P-535)
func TestAnAgentPlanOntoBareMetalRefusesABootDiskLargerThanItsDrive(t *testing.T) {
	for _, kind := range []string{SourceClassicBM, SourceClassicVSI, SourceMachine} {
		p := goodAgentBareMetalPlan(kind)
		p.Disks[0].SizeBytes, p.Disks[0].CapacityGB = 3600*gib, 3600
		want := "plan-shrink-boot-cold-only"
		if kind == SourceMachine {
			want = "bm-boot-disk-too-large" // a machine's disk is never shrunk, cold or warm
		}
		if got := codes(p.Check("10.250.0.0/24")); !contains(got, want) {
			t.Errorf("%s: want %s, got %v", kind, want, got)
		}
	}
}

func TestAMachineOrClassicAgentPlanOntoBareMetalWithBiosNeedsTheConversion(t *testing.T) {
	for _, kind := range []string{SourceClassicBM, SourceMachine} {
		p := goodAgentBareMetalPlan(kind)
		p.Guest.Firmware = "bios"
		if got := codes(p.Check("10.250.0.0/24")); !contains(got, "bm-no-efi-partition") {
			t.Errorf("%s: want bm-no-efi-partition, got %v", kind, got)
		}
		p.Target.BareMetal.BiosToUEFI = BiosConvert
		p.Guest.OSSystem = "ubuntu"
		if got := codes(p.Check("10.250.0.0/24")); contains(got, "bm-no-efi-partition") {
			t.Errorf("%s: a converted BIOS guest was refused: %v", kind, got)
		}
	}
}

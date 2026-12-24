package plan

import (
	"fmt"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// Limits and defaults of the agent settings (spec docs/specs/2026-12-04-warm-agent.md, 7.1 and D255, D258).
const (
	defaultAgentFinalPassSeconds = 60
	// defaultAgentWindowsFinalPassSeconds is the limit of a Windows source: its tracker missed writes in every lab move (#866), so
	// every pass read whole disks in 177 to 183 seconds, and the stops that finished with a limit of 400 took 3 m 11 s and 3 m 12 s.
	defaultAgentWindowsFinalPassSeconds = 400
	minAgentFinalPassSeconds            = 1
	defaultAgentStreamIntervalSecond    = 10
	minAgentStreamIntervalSeconds       = 1
	defaultAgentWatchdogMinutes         = 5
	minAgentWatchdogMinutes             = 1
)

// AgentSettings are the settings of a move through an agent inside the guest.
type AgentSettings struct {
	// FinalPassSeconds is the longest the final pass may be predicted to take for the switchover to stop the source: the
	// limit of the existing catch-up rule, which for agent moves is 60 seconds (400 for a Windows source), not 5 minutes. 1 or more.
	FinalPassSeconds int `yaml:"finalPassSeconds" json:"finalPassSeconds"`
	// StreamIntervalSeconds is the time between passes while the source runs. 1 or more.
	StreamIntervalSeconds int `yaml:"streamIntervalSeconds" json:"streamIntervalSeconds"`
	// WatchdogMinutes is how long the worker may take to confirm the final pass before the agent thaws and unfences the
	// source and the switchover is abandoned. 1 or more.
	WatchdogMinutes int `yaml:"watchdogMinutes" json:"watchdogMinutes"`
	// Fence drops all inbound traffic to the source, except the worker link and the tool's own control path, for the final
	// pass. Nil is on.
	Fence *bool `yaml:"fence,omitempty" json:"fence,omitempty"`
	// Quiesce runs PreCutoverHook and freezes the filesystems for the final pass. Nil is on.
	Quiesce *bool `yaml:"quiesce,omitempty" json:"quiesce,omitempty"`
	// PreCutoverHook is a program already on the source that the agent runs before the final pass, for example one that
	// stops the database service. Empty runs none.
	PreCutoverHook string `yaml:"preCutoverHook,omitempty" json:"preCutoverHook,omitempty"`
	// WinRMCertSHA256 is the SHA-256 fingerprint of the WinRM HTTPS certificate of a Windows server, read at the server itself
	// (D457). The first login pins it, so the Administrator password is never sent to a certificate the tool only saw on the
	// network. Required for a Windows source, unused for any other.
	WinRMCertSHA256 string `yaml:"winrmCertSHA256,omitempty" json:"winrmCertSHA256,omitempty"`
}

// FenceOn is whether the source is fenced for the final pass.
func (a AgentSettings) FenceOn() bool { return a.Fence == nil || *a.Fence }

// QuiesceOn is whether the source is quiesced for the final pass.
func (a AgentSettings) QuiesceOn() bool { return a.Quiesce == nil || *a.Quiesce }

// IsAgent is whether the plan is a warm move through an agent inside the guest.
func (p Plan) IsAgent() bool { return p.SourceMode == SourceModeAgent }

// numbersUnset is whether the plan left all three numbers (final pass limit, stream interval, watchdog) at zero, as an agent
// block does that holds only other settings, such as the WinRM fingerprint. A zero beside a number the plan did set is a mistake.
func (a AgentSettings) numbersUnset() bool {
	return a.FinalPassSeconds == 0 && a.StreamIntervalSeconds == 0 && a.WatchdogMinutes == 0
}

// AgentSettings are the plan's agent settings. A plan with no agent block, or one that leaves all three numbers unset, gets their
// defaults (#929); a plan that is not an agent plan gets the defaults too. A Windows source has a longer final pass limit than
// the rest (D445).
func (p Plan) AgentSettings() AgentSettings {
	var a AgentSettings
	if p.Agent != nil {
		a = *p.Agent
	}
	if p.Agent == nil || a.numbersUnset() {
		a.FinalPassSeconds, a.StreamIntervalSeconds, a.WatchdogMinutes = defaultAgentFinalPassSeconds, defaultAgentStreamIntervalSecond, defaultAgentWatchdogMinutes
		if p.Guest.IsWindows() || p.Guest.OSSystem == "windows-server" {
			a.FinalPassSeconds = defaultAgentWindowsFinalPassSeconds
		}
	}
	return a
}

// check refuses a setting outside its range. A zero beside a number the plan did set is out of range: only a missing agent block,
// or one that leaves all three numbers unset, takes the defaults.
func (a AgentSettings) check() []error {
	var errs []error
	if a.numbersUnset() {
		return nil
	}
	bound := func(name string, v, lo int) {
		if v < lo {
			errs = append(errs, help.Errorf("plan-agent-setting-out-of-range", name, v, fmt.Sprintf("%d or more", lo)))
		}
	}
	bound("finalPassSeconds", a.FinalPassSeconds, minAgentFinalPassSeconds)
	bound("streamIntervalSeconds", a.StreamIntervalSeconds, minAgentStreamIntervalSeconds)
	bound("watchdogMinutes", a.WatchdogMinutes, minAgentWatchdogMinutes)
	return errs
}

// checkSourceMode refuses a source mode that is unknown or that the plan's kind does not have, and an agent plan that the
// engine cannot move safely: it needs a warm move, a Windows guest only on a Classic virtual server and onto a virtual server.
// It returns nil when the source mode is fine.
func (p Plan) checkSourceMode() []error {
	switch p.SourceMode {
	case "":
		if p.Agent != nil {
			return []error{help.Errorf("plan-agent-settings-need-agent-mode")}
		}
		return nil
	case SourceModeAgent:
	default:
		return []error{help.Errorf("plan-source-mode-unknown", p.SourceMode)}
	}
	if !p.IsClassic() && !p.IsMachine() {
		return []error{help.Errorf("plan-agent-source-kind", p.SourceKind())}
	}
	var errs []error
	if p.Mode != ModeWarm {
		errs = append(errs, help.Errorf("plan-agent-needs-warm"))
	}
	// a Linux guest goes to a bare metal server through its drives (spec 8.3, D118); a Windows guest does not (D136, D244)
	if p.Target.IsBareMetal() && (p.Guest.IsWindows() || p.Guest.OSSystem == "windows-server") {
		errs = append(errs, help.Errorf("plan-agent-bare-metal-target"))
	}
	// a Windows server moves through an agent only when it is a Classic virtual server, whose agent the engine installs and drives
	// (D432); a Windows machine and a Classic bare metal server stay refused
	if (p.Guest.IsWindows() || p.Guest.OSSystem == "windows-server") && p.Kind != SourceClassicVSI {
		errs = append(errs, help.Errorf("plan-agent-windows-not-built"))
	}
	errs = append(errs, p.checkAgentWindowsAge()...)
	if p.Target.IsBareMetal() && p.isClassicSource() && p.bootDiskNeedsShrink() {
		// a cold move makes the boot disk smaller to fit the drive (spec 22); a warm move sends each changed block to the same
		// place on the drive, so it cannot (P-535)
		errs = append(errs, help.Errorf("plan-shrink-boot-cold-only"))
	}
	if p.Agent != nil {
		errs = append(errs, p.Agent.check()...)
	}
	return errs
}

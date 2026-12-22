package plan

import (
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func reachWarning(p Plan) *help.Message {
	var got *help.Message
	for _, w := range p.Warnings() {
		if w.Code == "plan-confirm-reach" {
			w := w
			got = &w
		}
	}
	return got
}

// The confirm step probes tcp 22 for a Linux guest and tcp 3389 or tcp 5985 for a Windows guest, from the control server,
// so every source kind warns that the groups of the new server must allow that port (#729).
func TestEveryKindOfPlanWarnsThatTheSecurityGroupsMustLetTheControlServerReachTheConfirmPort(t *testing.T) {
	kinds := map[string]func() Plan{
		"vsphere": validPlan,
		"veeam":   goodVeeamPlan,
		"hyperv":  goodHyperVPlan,
		"ocpv":    goodOCPVPlan,
		"ova":     goodOVAPlan,
		"classic": func() Plan { return goodClassicPlan(SourceClassicVSI) },
	}
	for name, mk := range kinds {
		linux := mk()
		linux.Guest.Family, linux.Guest.OSSystem = "linux", ""
		linux.Target.SecurityGroups = []string{"v2v-sg"}
		got := reachWarning(linux)
		if got == nil {
			t.Errorf("%s Linux: no plan-confirm-reach in %v", name, linux.Warnings())
			continue
		}
		for _, want := range []string{"tcp 22", "control server", "v2v-sg"} {
			if !strings.Contains(got.Message, want) {
				t.Errorf("%s Linux: the warning does not say %q: %s", name, want, got.Message)
			}
		}
		if strings.Contains(got.Message, "3389") {
			t.Errorf("%s Linux: the warning names a Windows port: %s", name, got.Message)
		}

		win := mk()
		win.Guest.Family = "windows"
		win.Target.SecurityGroups = nil
		got = reachWarning(win)
		if got == nil {
			t.Errorf("%s Windows: no plan-confirm-reach", name)
			continue
		}
		for _, want := range []string{"tcp 3389", "tcp 5985", "control server", "default security group"} {
			if !strings.Contains(got.Message, want) {
				t.Errorf("%s Windows: the warning does not say %q: %s", name, want, got.Message)
			}
		}
	}
}

package plan

import (
	"strings"
	"testing"
)

// VBR gives each published restore point its own iSCSI port, from 3260 up, so a Veeam plan says which tcp ports the VBR
// server must allow from the worker's subnet for as many moves as may run at once (#730).
func TestAVeeamPlanWarnsWhichIscsiPortsTheVBRServerMustAllowFromTheWorkerSubnet(t *testing.T) {
	p := goodVeeamPlan()
	msg := warningByCode(p, "plan-veeam-iscsi-ports")
	if msg == "" {
		t.Fatalf("no plan-veeam-iscsi-ports in %v", warningCodes(p))
	}
	for _, want := range []string{"tcp 3260 to 3261", "2 Veeam moves", "worker", "VBR server"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the warning does not say %q: %s", want, msg)
		}
	}
}

func TestOnlyAVeeamPlanWarnsAboutIscsiPorts(t *testing.T) {
	if got := warningByCode(validPlan(), "plan-veeam-iscsi-ports"); got != "" {
		t.Errorf("a vSphere plan warns: %s", got)
	}
}

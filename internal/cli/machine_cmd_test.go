package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

func TestPlanSourceMachineSendsItsFields(t *testing.T) {
	h := newHarness(t)
	proposed := plan.Plan{Kind: plan.SourceMachine, Mode: plan.ModeWarm, SourceMode: plan.SourceModeAgent, VM: plan.Source{Name: "db01"},
		Machine: &plan.Machine{Address: "192.168.10.20"}, Target: plan.Target{Region: "eu-de", Name: "db01"}}
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != plan.SourceMachine || req.VM != "db01" || req.Subnet != "sn-1" ||
			req.MachineAddress != "192.168.10.20" || req.MachineOS != "Ubuntu 22.04" || req.MachineCores != 4 || req.MachineMemoryMB != 8192 ||
			!reflect.DeepEqual(req.MachineDisksGB, []int{25, 100}) {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: proposed})
	})
	out := filepath.Join(h.dir, "m.yaml")
	code, text := h.runRaw("plan", "--source", "machine", "--vm", "db01", "--subnet", "sn-1", "--machine-address", "192.168.10.20", "--machine-os", "Ubuntu 22.04",
		"--machine-cores", "4", "--machine-memory-mb", "8192", "--machine-disk-gb", "25", "--machine-disk-gb", "100", "-o", out)
	if code != 0 || !strings.Contains(text, "wrote "+out) {
		t.Fatalf("exit %d: %s", code, text)
	}
	got, err := plan.Load(out)
	if err != nil || got.Machine == nil || got.Machine.Address != "192.168.10.20" || got.SourceKind() != plan.SourceMachine {
		t.Fatalf("%+v %v", got.Machine, err)
	}
}

func TestPlanMachineOptions(t *testing.T) {
	h := newHarness(t)
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"address on a vsphere plan": {[]string{"plan", "--vm", "vm-9", "--subnet", "sn-1", "--machine-address", "192.168.10.20"}, "plan-machine-option-needs-machine"},
		"disks on a classic plan":   {[]string{"plan", "--source", "classic-vsi", "--vm", "1001", "--subnet", "sn-1", "--machine-disk-gb", "10"}, "plan-machine-option-needs-machine"},
		"restore point":             {[]string{"plan", "--source", "machine", "--vm", "db01", "--subnet", "sn-1", "--restore-point", "latest"}, "plan-machine-takes-no-option"},
		"guest family":              {[]string{"plan", "--source", "machine", "--vm", "db01", "--subnet", "sn-1", "--guest-family", "windows"}, "plan-machine-takes-no-option"},
		"classic storage":           {[]string{"plan", "--source", "machine", "--vm", "db01", "--subnet", "sn-1", "--accept-network-storage-left"}, "plan-classic-option-needs-classic"},
	} {
		code, out := h.run(tc.args...)
		if code != 2 || !strings.Contains(out, tc.code) {
			t.Errorf("%s: exit %d: %s", name, code, out)
		}
	}
}

func TestPlanHelpNamesTheMachineSource(t *testing.T) {
	h := newHarness(t)
	_, text := h.runRaw("plan", "--help")
	for _, want := range []string{"--source machine", "--machine-address", "agent"} {
		if !strings.Contains(text, want) {
			t.Errorf("the help of plan lacks %q", want)
		}
	}
}

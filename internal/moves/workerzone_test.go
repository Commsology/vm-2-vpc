package moves

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

// zoneDeps is a harness whose target subnet is in eu-de-3 and whose region also has the worker subnets v2v-workers-3
// (eu-de-3) and v2v-workers-2 (eu-de-2) in the same VPC.
func zoneDeps(t *testing.T, setting string) (Deps, *harness) {
	t.Helper()
	h := newHarness(t)
	h.vpc.regionSubnets = []vpc.Subnet{
		{ID: "sn-1", Name: "v2v-sn", Zone: "eu-de-3", VPC: "v2v-vpc"},
		{ID: "sn-w3", Name: "v2v-workers-3", Zone: "eu-de-3", VPC: "v2v-vpc"},
		{ID: "sn-w2", Name: "v2v-workers-2", Zone: "eu-de-2", VPC: "v2v-vpc"},
	}
	d := h.deps()
	d.Getenv = func(k string) string {
		if k == WorkerSubnetSetting {
			return setting
		}
		return testEnv[k]
	}
	return d, h
}

func refusalCode(t *testing.T, err error) help.Message {
	t.Helper()
	var r help.Refusals
	if !errors.As(err, &r) || len(r) != 1 || r[0].Code != "worker-subnet-zone-differs" {
		t.Fatalf("err %v", err)
	}
	return r[0]
}

// The lab move to eu-de-2 passed the plan check and failed at the order step, because the install's worker subnet was
// in eu-de-3 and VPC does not place a worker in another zone than the server it builds (#748).
func TestProposeRefusesAWorkerSubnetOfAnotherZoneThanTheTargetNamingBothZonesAndTheSetting(t *testing.T) {
	d, _ := zoneDeps(t, "v2v-workers-2")
	_, _, err := d.Propose(context.Background(), proposeRequest())
	m := refusalCode(t, err)
	for _, want := range []string{"eu-de-2", "eu-de-3", "V2V_WORKER_SUBNET", "v2v-workers-2", "--worker-subnet"} {
		if !strings.Contains(m.Message, want) {
			t.Errorf("the message %q lacks %q", m.Message, want)
		}
	}
}

func TestProposeAcceptsAWorkerSubnetInTheTargetZone(t *testing.T) {
	d, _ := zoneDeps(t, "v2v-workers-3")
	if _, _, err := d.Propose(context.Background(), proposeRequest()); err != nil {
		t.Fatal(err)
	}
}

func TestAPlanCanNameItsOwnWorkerSubnetAndItBeatsTheInstallSetting(t *testing.T) {
	d, h := zoneDeps(t, "v2v-workers-2")
	s := &sshVPC{fakeVPC: h.vpc, admit: vpc.AdmitYes}
	d.NewVPC = func(string, string) (VPC, error) { return s, nil }
	d.ControlAddr = func(string) string { return "10.1.0.4" }
	req := proposeRequest()
	req.WorkerSubnet = "v2v-workers-3"
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Worker.Subnet != "v2v-workers-3" {
		t.Fatalf("worker subnet %q", p.Worker.Subnet)
	}
	if !slices.Contains(h.vpc.addressesOf, "v2v-workers-3") {
		t.Fatalf("SSH was checked toward %v, not the plan's worker subnet", h.vpc.addressesOf)
	}
}

func TestProposeRefusesAPlansWorkerSubnetOfAnotherZoneAndSaysItIsTheOneTheRequestNamed(t *testing.T) {
	d, _ := zoneDeps(t, "")
	req := proposeRequest()
	req.WorkerSubnet = "v2v-workers-2"
	_, _, err := d.Propose(context.Background(), req)
	m := refusalCode(t, err)
	if !strings.Contains(m.Message, "worker.subnet") || !strings.Contains(m.Message, "eu-de-2") || !strings.Contains(m.Message, "eu-de-3") {
		t.Errorf("message %q", m.Message)
	}
}

func TestACheckedPlanGetsTheSameWorkerZoneRefusal(t *testing.T) {
	d, _ := zoneDeps(t, "")
	p, _, err := d.Propose(context.Background(), proposeRequest())
	if err != nil {
		t.Fatal(err)
	}
	p.Worker.Subnet = "v2v-workers-2"
	_, err = d.CheckPlan(context.Background(), p)
	refusalCode(t, err)
}

func TestAWorkerSubnetThatCannotBeFoundOrHasNoZoneIsNotRefused(t *testing.T) {
	d, _ := zoneDeps(t, "no-such-subnet")
	if _, _, err := d.Propose(context.Background(), proposeRequest()); err != nil {
		t.Fatal(err)
	}
}

// The worker subnet option was dropped by the OVA and disk image plans (#800), so a plan for either went to the
// install's setting or the target subnet.
func TestAnOVAOrImagePlanKeepsTheWorkerSubnetTheRequestNamed(t *testing.T) {
	t.Run("ova", func(t *testing.T) {
		_, host, d := ovaHarness(t, "ubuntu64Guest", "bios", true, 1<<20)
		req := ovaRequest(host)
		req.WorkerSubnet = " v2v-workers-3 "
		p, _, err := d.Propose(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if p.Worker.Subnet != "v2v-workers-3" {
			t.Fatalf("worker subnet %q", p.Worker.Subnet)
		}
	})
	t.Run("image", func(t *testing.T) {
		_, host, d := imageHarness(t, qcow2Image(10*uint64(gib)))
		req := imageRequest(host)
		req.WorkerSubnet = "v2v-workers-3"
		p, _, err := d.Propose(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if p.Worker.Subnet != "v2v-workers-3" {
			t.Fatalf("worker subnet %q", p.Worker.Subnet)
		}
	})
}

func TestAnOVAOrImagePlanRefusesAWorkerSubnetOfAnotherZone(t *testing.T) {
	subnets := []vpc.Subnet{
		{ID: "sn-1", Name: "v2v-sn", Zone: "eu-de-3", VPC: "v2v-vpc"},
		{ID: "sn-w2", Name: "v2v-workers-2", Zone: "eu-de-2", VPC: "v2v-vpc"},
	}
	for _, kind := range []string{"ova", "image"} {
		t.Run(kind, func(t *testing.T) {
			var d Deps
			var req ProposeRequest
			if kind == "ova" {
				h, host, dd := ovaHarness(t, "ubuntu64Guest", "bios", true, 1<<20)
				h.vpc.regionSubnets, d, req = subnets, h.deps(), ovaRequest(host)
				d.HTTPClient = dd.HTTPClient
			} else {
				h, host, dd := imageHarness(t, qcow2Image(10*uint64(gib)))
				h.vpc.regionSubnets, d, req = subnets, h.deps(), imageRequest(host)
				d.HTTPClient = dd.HTTPClient
			}
			req.WorkerSubnet = "v2v-workers-2"
			_, _, err := d.Propose(context.Background(), req)
			m := refusalCode(t, err)
			for _, want := range []string{"eu-de-2", "eu-de-3", "worker.subnet"} {
				if !strings.Contains(m.Message, want) {
					t.Errorf("the message %q lacks %q", m.Message, want)
				}
			}
		})
	}
}

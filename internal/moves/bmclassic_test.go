package moves

import (
	"context"
	"slices"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

// bmClassicDeps is clDeps with a VPC client that has the bare metal calls.
func bmClassicDeps(s classic.Server) (*fakeClassic, *bmVPC, Deps) {
	f, d := clDeps(s)
	b := newBMVPC()
	b.fakeVPC = &fakeVPC{subnet: vpc.SubnetDetail{ID: "sn-1", Name: "v2v-sn", Zone: "eu-de-3", CIDR: "10.250.0.0/24", VPC: "v2v-vpc", ResourceGroup: "vsphere-2-vpc-rg"}}
	d.NewVPC = func(string, string) (VPC, error) { return b, nil }
	return f, b, d
}

func bmClassicRequest(source string) ProposeRequest {
	req := clRequest(source)
	req.TargetKind, req.Profile, req.StockImage, req.BiosToUEFI = plan.TargetBareMetal, bmProfile, "", plan.BiosConvert
	return req
}

func ubuntu24Server() classic.Server {
	s := clServer()
	s.OS, s.OSCode = "Ubuntu 24.04-64 Minimal for VSI", "UBUNTU_24_64"
	return s
}

// A Classic server proposed for a bare metal target gets the server's image and a drive for each disk, mapped by name, and the
// plan says the BIOS guest is converted when the request asks for it (D355).
func TestProposeClassicOntoBareMetalFillsTheServerImageAndMapsEachDiskToADriveByName(t *testing.T) {
	for _, kind := range []string{plan.SourceClassicVSI, plan.SourceClassicBM} {
		s := ubuntu24Server()
		if kind == plan.SourceClassicBM {
			s.Kind = classic.BareMetal
		}
		_, b, d := bmClassicDeps(s)
		p, warns, err := d.Propose(context.Background(), bmClassicRequest(kind))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if p.SourceKind() != kind || !p.Target.IsBareMetal() || p.Target.Profile != bmProfile || p.Target.StockImage != bmUbuntu || p.Target.BareMetal == nil {
			t.Fatalf("%s: plan %+v target %+v", kind, p.Kind, p.Target)
		}
		want := []plan.BareMetalDisk{{Disk: "device-0", Drive: 0, DriveGB: 480}, {Disk: "device-1", Drive: 1, DriveGB: 3200}, {Disk: "device-2", Drive: 2, DriveGB: 3200}}
		if !slices.Equal(p.Target.BareMetal.Disks, want) {
			t.Fatalf("%s: disks %+v, want %+v", kind, p.Target.BareMetal.Disks, want)
		}
		if p.Target.BareMetal.BiosToUEFI != plan.BiosConvert || p.Guest.Firmware != "bios" || p.Classic.ReadsByImage() {
			t.Errorf("%s: guest %+v bare metal %+v", kind, p.Guest, p.Target.BareMetal)
		}
		if _, ok := warning(warns, "note-bm-cost"); !ok {
			t.Errorf("%s: no cost note in %v", kind, warns)
		}
		if !slices.Contains(b.zonesAsked, "eu-de-3") {
			t.Errorf("%s: capacity in the subnet's zone was not asked: %v", kind, b.zonesAsked)
		}
	}
}

// Without the request's biosToUefi the plan is refused where it is written: a Classic server always boots by BIOS.
func TestProposeClassicOntoBareMetalWithoutTheBiosSettingIsRefusedAtOnce(t *testing.T) {
	_, _, d := bmClassicDeps(ubuntu24Server())
	req := bmClassicRequest(plan.SourceClassicVSI)
	req.BiosToUEFI = ""
	_, _, err := d.Propose(context.Background(), req)
	refusal(t, err, "bm-no-efi-partition")
}

// The bare metal options are for a bare metal target only.
func TestProposeBiosToUEFIOnAVirtualServerTargetIsRefused(t *testing.T) {
	_, d := clDeps(ubuntu24Server())
	req := clRequest(plan.SourceClassicVSI)
	req.BiosToUEFI = plan.BiosConvert
	_, _, err := d.Propose(context.Background(), req)
	refusal(t, err, "bm-block-on-vsi-target")
}

// --worker-subnet names the subnet the worker goes in, and a Classic plan keeps it as a vSphere plan does (D352); without it
// a bare metal server in a zone other than V2V_WORKER_SUBNET's is refused.
func TestProposeClassicKeepsTheWorkerSubnetOfTheRequest(t *testing.T) {
	_, _, d := bmClassicDeps(ubuntu24Server())
	req := bmClassicRequest(plan.SourceClassicVSI)
	req.WorkerSubnet = "v2v-sn"
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	if p.Worker.Subnet != "v2v-sn" {
		t.Fatalf("worker subnet %q, want v2v-sn", p.Worker.Subnet)
	}
}

// A warm Classic server moved by its agent onto a bare metal server is proposed as a bare metal plan that the engine accepts: the
// disks are mapped to drives by name and the move is warm through an agent (#532).
func TestProposeWarmClassicOntoBareMetalIsAnAgentPlanWithDrives(t *testing.T) {
	for _, kind := range []string{plan.SourceClassicVSI, plan.SourceClassicBM} {
		s := ubuntu24Server()
		if kind == plan.SourceClassicBM {
			s.Kind = classic.BareMetal
		}
		_, _, d := bmClassicDeps(s)
		req := bmClassicRequest(kind)
		req.Warm = true
		p, _, err := d.Propose(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if !p.IsAgent() || p.Mode != plan.ModeWarm || !p.Target.IsBareMetal() || len(p.Target.BareMetal.Disks) != 3 {
			t.Errorf("%s: agent %v mode %s target %+v", kind, p.IsAgent(), p.Mode, p.Target)
		}
	}
}

// A machine proposed for a bare metal target gets the server's image and a drive for each disk, as a Classic server does.
func TestProposeMachineOntoBareMetalFillsTheServerImageAndMapsEachDiskToADrive(t *testing.T) {
	_, b, d := bmClassicDeps(clServer())
	req := machineRequest()
	req.TargetKind, req.Profile, req.StockImage, req.BiosToUEFI = plan.TargetBareMetal, bmProfile, "", plan.BiosConvert
	p, _, err := d.Propose(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []plan.BareMetalDisk{{Disk: "device-0", Drive: 0, DriveGB: 480}, {Disk: "device-1", Drive: 1, DriveGB: 3200}}
	if !p.IsMachine() || !p.IsAgent() || !p.Target.IsBareMetal() || p.Target.StockImage != bmUbuntu || p.Target.BareMetal == nil || !slices.Equal(p.Target.BareMetal.Disks, want) {
		t.Fatalf("plan %+v target %+v", p.Kind, p.Target)
	}
	if !slices.Contains(b.zonesAsked, "eu-de-3") {
		t.Errorf("capacity in the subnet's zone was not asked: %v", b.zonesAsked)
	}
}

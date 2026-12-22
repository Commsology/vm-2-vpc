package moves

import (
	"context"
	"strconv"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

// proposeMachine proposes the plan of a machine move. No API describes the machine, so the request holds what the plan needs
// of it: its address, operating system, size and disks (D370). The plan is always a warm Linux agent plan, with or without Warm; the cloud side (subnet, profile,
// images, worker) is chosen as for a Classic plan.
func (d Deps) proposeMachine(ctx context.Context, req ProposeRequest) (plan.Plan, []help.Message, error) {
	refuse := func(code string) (plan.Plan, []help.Message, error) {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf(code))}
	}
	switch {
	case len(req.MachineDisksGB) == 0:
		return refuse("plan-machine-no-disks")
	case req.MachineOS == "":
		return refuse("plan-machine-no-os")
	case req.Profile == "" && (req.MachineCores <= 0 || req.MachineMemoryMB <= 0):
		return refuse("plan-machine-no-size")
	}
	for _, gb := range req.MachineDisksGB {
		if gb < 1 {
			return refuse("plan-machine-no-disks")
		}
	}
	guest, err := guestOSOf("", "", req.MachineOS, req.StockImage)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	if guest.System == "windows-server" {
		return refuse("plan-agent-windows-not-built")
	}
	region, workerProfile, workerBootGB := req.Region, req.WorkerProfile, req.WorkerBootGB
	if region == "" {
		region = DefaultRegion
	}
	if workerProfile == "" {
		workerProfile = DefaultWorkerProfile
	}
	if workerBootGB == 0 {
		workerBootGB = DefaultWorkerBootGB
	}
	cloud, err := d.vpcClient(region)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	subnetID, err := requestSubnetID(ctx, cloud, req.Subnet)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	sn, err := cloud.SubnetByID(ctx, subnetID)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	firmware := req.Firmware
	if firmware == "" {
		firmware = "bios"
	}
	bareMetal := req.TargetKind == plan.TargetBareMetal
	profile := req.Profile
	if profile == "" && !bareMetal {
		profiles, perr := cloud.Profiles(ctx)
		if perr != nil {
			return plan.Plan{}, nil, perr
		}
		if profile, err = plan.ProposeProfile(profiles, req.MachineCores, req.MachineMemoryMB, firmware); err != nil {
			return plan.Plan{}, nil, err
		}
	}
	images, err := cloud.Images(ctx)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	stockImage := req.StockImage
	if stockImage == "" && !bareMetal {
		if stockImage, err = stockImageOf(images, guest); err != nil {
			return plan.Plan{}, nil, err
		}
	}
	workerImage, workerPrebuilt := d.prebuiltWorkerChoice(req.WorkerImage, req.WorkerPrebuilt)
	if workerImage == "" {
		if workerImage, err = pickWorkerImage(images); err != nil {
			return plan.Plan{}, nil, err
		}
	}
	name := req.Name
	if name == "" {
		name = serverName(req.VM)
	}
	licence := req.Licence
	if licence == "" {
		licence = plan.LicenceIBM
	}
	p := plan.Plan{Version: 1, Kind: plan.SourceMachine, Mode: plan.ModeWarm, SourceMode: plan.SourceModeAgent,
		VM:      plan.Source{Name: req.VM},
		Machine: &plan.Machine{Address: req.MachineAddress},
		Guest: plan.Guest{Family: "linux", OS: req.MachineOS, OSSystem: guest.System, OSVersion: guest.Version, Firmware: firmware,
			Licence: licence, AcceptDoubleCharge: req.AcceptDoubleCharge},
		Target: plan.Target{Region: region, Zone: sn.Zone, ResourceGroup: sn.ResourceGroup, VPC: sn.VPC, Subnet: sn.Name, IP: req.IP,
			Name: name, Profile: profile, StockImage: stockImage, SSHKey: req.SSHKey, Tags: req.Tags, Kind: req.TargetKind},
		Worker: plan.Worker{Profile: workerProfile, Image: workerImage, BootGB: workerBootGB, Prebuilt: workerPrebuilt, Subnet: strings.TrimSpace(req.WorkerSubnet)}}
	for i, gb := range req.MachineDisksGB {
		role := plan.RoleData
		if i == 0 {
			role = plan.RoleBoot
		}
		p.Disks = append(p.Disks, plan.Disk{Name: "device-" + strconv.Itoa(i), SizeBytes: int64(gb) << 30, Role: role, CapacityGB: gb, VolumeProfile: plan.VolumeProfileFor(role, gb)})
	}
	p.Target.SecurityGroups, p.Worker.SecurityGroups = copyList(req.SecurityGroups), workerGroups(req)
	var (
		bm    bareMetalCloud
		facts bareMetalFacts
	)
	if bareMetal {
		// the disks are written onto the server's drives, over its image, so the image and the drives are chosen as for a Classic server
		p.Target.BareMetal = &plan.BareMetalTarget{NICDriver: req.NICDriver, KeepFailedHours: req.KeepFailedHours, ReuseServer: req.ReuseServer, ConfirmWipe: req.ConfirmWipe, BiosToUEFI: req.BiosToUEFI}
		if bm, err = bareMetalOf(cloud); err != nil {
			return plan.Plan{}, nil, err
		}
		if facts, err = loadBareMetal(ctx, bm, p); err != nil {
			return plan.Plan{}, nil, err
		}
		if p.Target.StockImage == "" {
			if p.Target.StockImage, err = bareMetalImageOf(facts, p.Guest); err != nil {
				return plan.Plan{}, nil, err
			}
		}
		fillDrives(&p, facts.profile)
		if err := canonicalReuse(ctx, bm, &p); err != nil {
			return plan.Plan{}, nil, err
		}
		if err := chooseDrives(&p, facts.profile, req.BareMetalDrives); err != nil {
			return plan.Plan{}, nil, err
		}
	} else {
		minGB, err := cloud.ImageMinimumGB(ctx, p.Target.StockImage)
		if err != nil {
			return plan.Plan{}, nil, help.Errorf("image-check-failed", "stock", p.Target.StockImage, err)
		}
		raiseBoot(p.Disks, minGB)
		raiseToProfileMinimum(p.Disks)
	}
	if err := raisePrebuiltWorkerBoot(ctx, cloud, &p.Worker); err != nil {
		return plan.Plan{}, nil, err
	}
	addrs, err := cloud.SubnetAddresses(ctx, sn.VPC, sn.Name)
	if err != nil {
		return plan.Plan{}, nil, help.Errorf("fixed-ip-check-failed", p.Target.IP, sn.Name, err)
	}
	addrs.CIDR = sn.CIDR
	if err := refuseIfInvalid(p, sn.CIDR, addrs); err != nil {
		return plan.Plan{}, nil, err
	}
	warns := p.Warnings()
	if bareMetal {
		bmWarns, err := d.checkBareMetalCloud(ctx, cloud, bm, p, facts)
		if err != nil {
			return plan.Plan{}, nil, err
		}
		warns = append(warns, bmWarns...)
	}
	return p, warns, nil
}

package moves

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/guestos"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/ova"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

// proposeOVA proposes an OVA plan: the disks, firmware, guest, CPUs and memory come from the OVA's descriptor (read by
// range requests, never the disks), the subnet and images from IBM Cloud, and nothing from vCenter. An OVA has no
// network to read an address from, so the request must give one. The URL's query is a secret: it goes into the plan
// and into no message.
func (d Deps) proposeOVA(ctx context.Context, req ProposeRequest) (plan.Plan, []help.Message, error) {
	if req.Warm {
		return plan.Plan{}, nil, help.Errorf("move-warm-needs-vsphere")
	}
	if errs := plan.CheckOVAURL(req.OVA, req.SHA256); len(errs) > 0 {
		var r help.Refusals
		for _, e := range errs {
			r = append(r, help.FromError(e))
		}
		return plan.Plan{}, nil, r
	}
	if req.IP == "" {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("plan-ova-needs-ip"))}
	}
	// a scratch size in the request is a limit; with none, the plan is given the size the OVA needs
	var limit int64
	if req.WorkerScratchGB > 0 {
		limit = plan.Worker{ScratchGB: req.WorkerScratchGB}.ScratchLimitBytes()
	}
	desc, err := ova.Describe(ctx, d.HTTPClient, req.OVA, limit)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	return d.proposeFile(ctx, req, plan.SourceOVA, desc)
}

// proposeFile is the rest of a proposal for a file the worker downloads, from the descriptor of an OVA or the one an
// image's header makes: the subnet, images and worker from IBM Cloud, the disks from the descriptor, the target from the
// request. kind is plan.SourceOVA or plan.SourceImage.
func (d Deps) proposeFile(ctx context.Context, req ProposeRequest, kind string, desc ova.Descriptor) (plan.Plan, []help.Message, error) {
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
	fileURL, isImage := req.OVA, kind == plan.SourceImage
	if isImage {
		fileURL = req.Image
	}
	cloud, err := d.vpcClient(region)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	var disks []plan.SourceDisk
	for _, dk := range desc.Disks {
		disks = append(disks, plan.SourceDisk{Name: dk.File, SizeBytes: dk.CapacityBytes})
	}
	boot := desc.Disks[0].File
	if req.BootDisk != "" {
		if boot, err = plan.ResolveBootDisk(req.BootDisk, disks); err != nil {
			return plan.Plan{}, nil, err
		}
	}
	subnetID, err := requestSubnetID(ctx, cloud, req.Subnet)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	sn, err := cloud.SubnetByID(ctx, subnetID)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	var guest guestos.OS
	if isImage {
		// an image says nothing of its guest: the stock image the request names does
		guest, _ = guestos.FromImage(req.StockImage)
	} else if guest, err = guestOSOf(desc.OSType, desc.OSDescription, "", req.StockImage); err != nil {
		return plan.Plan{}, nil, err
	}
	bareMetal := req.TargetKind == plan.TargetBareMetal
	profile := req.Profile
	// a bare metal profile is the engineer's choice, or listed by the cloud check below: it is not sized from the OVA
	if profile == "" && !bareMetal {
		if desc.CPUs == 0 || desc.MemoryMB == 0 {
			return plan.Plan{}, nil, help.Errorf("ova-no-size")
		}
		profiles, perr := cloud.Profiles(ctx)
		if perr != nil {
			return plan.Plan{}, nil, perr
		}
		if profile, err = plan.ProposeProfile(profiles, desc.CPUs, desc.MemoryMB, desc.Firmware); err != nil {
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
		name = serverName(ovaName(fileURL))
	}
	licence := req.Licence
	if licence == "" {
		licence = plan.LicenceIBM
	}
	family := "linux"
	if strings.HasPrefix(strings.ToLower(desc.OSType), "windows") || (isImage && guest.System == "windows-server") {
		family = "windows"
	}
	ovaURL := fileURL
	if desc.FinalURL != "" {
		ovaURL = desc.FinalURL // the worker follows no redirect
	}
	scratchGB := req.WorkerScratchGB
	if scratchGB == 0 {
		needed := ova.ScratchNeededGB(desc.TotalFileBytes, desc.LargestDiskFileBytes())
		if needed > plan.MaxAutoScratchGB {
			return plan.Plan{}, nil, help.Errorf("ova-scratch-too-large", ova.SafeURL(fileURL), needed, plan.MaxAutoScratchGB, needed)
		}
		scratchGB = max(plan.DefaultScratchGB, needed)
	}
	link := &plan.OVA{URL: ovaURL, SHA256: strings.ToLower(req.SHA256), TotalFileBytes: desc.TotalFileBytes, LargestDiskBytes: desc.LargestDiskFileBytes()}
	p := plan.Plan{Version: 1, Kind: kind, Mode: plan.ModeCold,
		VM: plan.Source{Name: name},
		Guest: plan.Guest{Family: family, OS: desc.OSDescription, OSSystem: guest.System, OSVersion: guest.Version, Firmware: desc.Firmware,
			Licence: licence, AcceptDoubleCharge: req.AcceptDoubleCharge},
		Target: plan.Target{Region: region, Zone: sn.Zone, ResourceGroup: sn.ResourceGroup, VPC: sn.VPC, Subnet: sn.Name, IP: req.IP,
			Name: name, Profile: profile, StockImage: stockImage, SSHKey: req.SSHKey, Tags: req.Tags, Kind: req.TargetKind},
		Worker: plan.Worker{Profile: workerProfile, Image: workerImage, BootGB: workerBootGB, Prebuilt: workerPrebuilt, ScratchGB: scratchGB, Subnet: strings.TrimSpace(req.WorkerSubnet)}}
	if isImage {
		link.Format, link.VirtualBytes, link.LargestDiskBytes = req.ImageFormat, desc.Disks[0].CapacityBytes, 0
		p.Image = link
	} else {
		p.OVA = link
	}
	for _, dk := range desc.Disks {
		role := plan.RoleData
		if dk.File == boot {
			role = plan.RoleBoot
		}
		gb := int((dk.CapacityBytes + (1 << 30) - 1) >> 30)
		p.Disks = append(p.Disks, plan.Disk{Name: dk.File, SizeBytes: dk.CapacityBytes, Role: role, CapacityGB: gb, VolumeProfile: plan.VolumeProfileFor(role, gb)})
	}
	p.Target.SecurityGroups, p.Worker.SecurityGroups = copyList(req.SecurityGroups), workerGroups(req)
	if req.Mapping != "" {
		mp, err := d.loadMapping(req.Mapping)
		if err != nil {
			return plan.Plan{}, nil, err
		}
		applyMappingTarget(&p, mp, req)
	}
	p.Guest.DiskKeys = append([]plan.DiskKey(nil), req.DiskKeys...)
	p.Guest.BitLockerAfterMove = req.BitLockerAfterMove
	var (
		bm    bareMetalCloud
		facts bareMetalFacts
	)
	if bareMetal {
		// the disks are written onto the server's drives, over its image, so the image and the drives are chosen as for a vSphere guest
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
		return plan.Plan{}, nil, help.Errorf("fixed-ip-check-failed", req.IP, sn.Name, err)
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

// ovaName is the OVA file's name without its extension, which names the new server when the request does not.
func ovaName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	base := path.Base(u.Path)
	return strings.TrimSuffix(base, path.Ext(base))
}

// imageDiskName is the name a disk image's plan gives its one disk: the file's name in the address, cut to what the worker accepts.
func imageDiskName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "disk.img"
	}
	n := regexp.MustCompile(`[^A-Za-z0-9._+ -]`).ReplaceAllString(path.Base(u.Path), "_")
	n = strings.TrimLeft(n, ".-")
	if n == "" || n == "_" {
		return "disk.img"
	}
	if len(n) > 200 {
		n = n[:200]
	}
	return n
}

// proposeImage proposes an image plan. The image has no descriptor: its header says its format and the size of its disk,
// and the request says the rest (the guest by its stock image, the profile and the firmware). Nothing is read before the
// request is complete. The link's query is a secret: it goes into the plan and into no message.
func (d Deps) proposeImage(ctx context.Context, req ProposeRequest) (plan.Plan, []help.Message, error) {
	if req.Warm {
		return plan.Plan{}, nil, help.Errorf("move-warm-needs-vsphere")
	}
	if req.OVA != "" {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("plan-ova-option-needs-ova", "the OVA address"))}
	}
	if errs := plan.CheckOVAURL(req.Image, req.SHA256); len(errs) > 0 {
		var r help.Refusals
		for _, e := range errs {
			if help.CodeOf(e) == "plan-no-ova" {
				e = help.Errorf("plan-no-image")
			}
			r = append(r, help.FromError(e))
		}
		return plan.Plan{}, nil, r
	}
	if req.IP == "" {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("plan-ova-needs-ip"))}
	}
	if _, ok := guestos.FromImage(req.StockImage); !ok {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("image-needs-stock-image"))}
	}
	if req.Profile == "" && req.kvmGuest == nil {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("image-needs-profile"))}
	}
	info, err := ova.DescribeImage(ctx, d.HTTPClient, req.Image, req.ImageFormat)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	req.ImageFormat = info.Format
	if g := req.kvmGuest; g != nil && g.DiskSizeBytes > 0 && g.DiskSizeBytes != info.VirtualBytes {
		return plan.Plan{}, nil, help.Refusals{help.FromError(help.Errorf("kvm-size-differs", g.DiskSizeBytes, info.VirtualBytes))}
	}
	firmware := req.Firmware
	if firmware == "" {
		firmware = "bios"
	}
	desc := ova.Descriptor{Disks: []ova.Disk{{File: imageDiskName(req.Image), CapacityBytes: info.VirtualBytes}}, Firmware: firmware, TotalFileBytes: info.FileBytes, FinalURL: info.FinalURL}
	if g := req.kvmGuest; g != nil {
		desc.CPUs, desc.MemoryMB = g.CPUs, g.MemoryMB
	}
	return d.proposeFile(ctx, req, plan.SourceImage, desc)
}

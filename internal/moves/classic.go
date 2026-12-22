package moves

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/engine"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/rescue"
	"github.com/neil1taylor/vm-2-vpc/internal/sources"
	"github.com/neil1taylor/vm-2-vpc/internal/vpc"
)

// Classic is the Classic account a plan is read from. *classic.Client is the real one.
type Classic interface {
	ResolveID(ctx context.Context, kind classic.Kind, ref string) (int, error)
	Describe(ctx context.Context, kind classic.Kind, id int) (classic.Server, error)
}

// classicSettingNames are the variables that make up the Classic source, as the messages name them.
const classicSettingNames = "CLASSIC_API_KEY (an IBM Cloud API key)"

// classicConfig reads the Classic key of the source d is for. A source that is not configured is source-not-configured,
// worded for what the caller was doing.
func (d Deps) classicConfig(subject string) (classic.Config, error) {
	cfg, set, err := sources.ClassicConfig(d.Getenv, d.source)
	if err != nil {
		return classic.Config{}, err
	}
	if !set {
		return classic.Config{}, help.Errorf("source-not-configured", subject, "Classic", classicSettingNames)
	}
	return cfg, nil
}

// classicSource connects to the account and gathers what the engine of a Classic move needs: the account, whether the setting
// lets the tool start a rescue system, and the login to it. The account must be one that can control a server.
//
// When the settings name an Object Storage instance, the source also holds the image calls and that instance in region, which
// a plan that reads by image uses; a plan that does not never touches them.
func (d Deps) classicSource(cfg classic.Config, region string) (*engine.ClassicSource, error) {
	account, err := d.NewClassic(cfg)
	if err != nil {
		return nil, err
	}
	api, ok := account.(engine.ClassicAPI)
	if !ok {
		return nil, help.Errorf("source-not-configured", "a Classic move", "Classic", classicSettingNames)
	}
	src := &engine.ClassicSource{API: api, AllowRescue: cfg.AllowRescue, Login: rescue.Prepare}
	if cfg.HasObjectStorage() && d.NewClassicImage != nil && d.NewObjectStore != nil {
		if src.Image, err = d.NewClassicImage(cfg); err != nil {
			return nil, err
		}
		if src.Objects, err = d.NewObjectStore(region, cfg.COSInstance, cfg.COSAPIKey); err != nil {
			return nil, err
		}
	}
	return src, nil
}

// ClassicServerView is one Classic server as the web interface shows it before a plan is proposed: what the Classic API's
// describe call reports, and which way a plan would read its disks. It says nothing about whether the server can move; a
// plan does that. It holds no key and no password.
type ClassicServerView struct {
	ID         int    `json:"id"`
	Hostname   string `json:"hostname"`
	Datacenter string `json:"datacenter"`
	OS         string `json:"os"`
	Cores      int    `json:"cores"`
	MemoryMB   int    `json:"memoryMB"`
	PowerState string `json:"powerState"`
	// Disks and DiskBytes are the disks a plan would copy: the configuration disk is left out, and so is a Windows server's
	// swap disk.
	Disks     int   `json:"disks"`
	DiskBytes int64 `json:"diskBytes"`
	// NetworkStorage is the number of Classic Block and File Storage volumes the server may reach. They are not moved.
	NetworkStorage int `json:"networkStorage"`
	// ReadWay is "image" for a Windows virtual server and "rescue" for any other server.
	ReadWay string `json:"readWay"`
	// RescueAllowed is the source's CLASSIC_ALLOW_RESCUE; ObjectStorage says the source names an Object Storage instance
	// and a key for it, which the image way needs.
	RescueAllowed        bool `json:"rescueAllowed"`
	ObjectStorage        bool `json:"objectStorage"`
	RootPasswordRecorded bool `json:"rootPasswordRecorded"`
}

// ClassicServer finds one Classic server of the account of the named source (the default when empty) by its Classic id or
// host name and answers what the describe call reports. A source that is not set is source-not-configured.
func (d Deps) ClassicServer(ctx context.Context, sourceName string, kind classic.Kind, ref string) (_ ClassicServerView, err error) {
	d, _, err = d.at(sources.Classic, sourceName, "")
	if err != nil {
		return ClassicServerView{}, err
	}
	defer func() { err = d.unreachable(ctx, err) }()
	cfg, err := d.classicConfig("looking up a Classic server")
	if err != nil {
		return ClassicServerView{}, err
	}
	account, err := d.NewClassic(cfg)
	if err != nil {
		return ClassicServerView{}, err
	}
	id, err := account.ResolveID(ctx, kind, ref)
	if err != nil {
		return ClassicServerView{}, classicRefusal(err)
	}
	srv, err := account.Describe(ctx, kind, id)
	if err != nil {
		return ClassicServerView{}, classicRefusal(err)
	}
	byImage := kind == classic.VirtualServer && classicIsWindows(srv)
	v := ClassicServerView{ID: srv.ID, Hostname: srv.Hostname, Datacenter: srv.Datacenter, OS: srv.OS, Cores: srv.Cores, MemoryMB: srv.MemoryMB,
		PowerState: string(srv.PowerState), NetworkStorage: len(srv.Storage), ReadWay: plan.ReadWayRescue, RescueAllowed: cfg.AllowRescue,
		ObjectStorage: cfg.HasObjectStorage(), RootPasswordRecorded: srv.RootPasswordRecorded}
	if srv.Domain != "" {
		v.Hostname += "." + srv.Domain
	}
	if byImage {
		v.ReadWay = plan.ReadWayImage
	}
	for _, dk := range srv.Disks {
		if dk.Metadata || dk.Swap && byImage {
			continue
		}
		v.Disks++
		v.DiskBytes += dk.SizeBytes
	}
	return v, nil
}

// ClassicListLimit is the most servers one listing answers with. A larger account is cut here, and the answer says so.
const ClassicListLimit = 500

// ClassicLister is the part of a Classic account that lists its servers. *classic.Client is one.
type ClassicLister interface {
	List(ctx context.Context, kind classic.Kind, limit int) ([]classic.Summary, bool, error)
}

// ClassicServerLine is one server of an account listing: enough to choose it by. A bare metal server has no power state,
// because Classic gives that one server at a time.
type ClassicServerLine struct {
	ID         int    `json:"id"`
	Hostname   string `json:"hostname"`
	Datacenter string `json:"datacenter"`
	OS         string `json:"os"`
	Cores      int    `json:"cores"`
	MemoryMB   int    `json:"memoryMB"`
	Disks      int    `json:"disks"`
	DiskBytes  int64  `json:"diskBytes"`
	PowerState string `json:"powerState"`
	PrivateIP  string `json:"privateIP"`
	PublicIP   string `json:"publicIP"`
}

// ClassicServerList is the servers of an account, up to Limit. More is true when the account has more than Limit.
type ClassicServerList struct {
	Servers []ClassicServerLine `json:"servers"`
	Limit   int                 `json:"limit"`
	More    bool                `json:"more"`
	// Account is the IBM Cloud account the source reads, so a person with several Classic sources can tell them apart.
	Account ClassicAccountView `json:"account"`
}

// ClassicAccounter is the part of a Classic account that says which account it is. *classic.Client is one.
type ClassicAccounter interface {
	Account(ctx context.Context) (classic.Account, error)
}

// ClassicAccountView is the account a Classic source reads: its number and company name, or a note saying why they could not
// be read. A failed read never fails what asked for it.
type ClassicAccountView struct {
	ID   int    `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Note string `json:"note,omitempty"`
}

// AccountCache keeps the account of each Classic source, read once. The key is the source name with a hash of its API key, so a
// key that a reload changes is read again. Only a read that worked is kept. A nil cache keeps nothing.
type AccountCache struct {
	mu sync.Mutex
	m  map[string]ClassicAccountView
}

// NewAccountCache returns an empty cache.
func NewAccountCache() *AccountCache { return &AccountCache{m: map[string]ClassicAccountView{}} }

func (c *AccountCache) get(k string) (ClassicAccountView, bool) {
	if c == nil {
		return ClassicAccountView{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *AccountCache) put(k string, v ClassicAccountView) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
}

// accountReadTimeout bounds one read of an account's identity.
const accountReadTimeout = 15 * time.Second

// ClassicAccount is the account the named Classic source (the default when empty) reads. It asks the Classic API once per
// source and key and keeps the answer. When the source is not set, or the account cannot be read, the answer holds a note and
// nothing else; the note names the failure's code and never carries the key.
func (d Deps) ClassicAccount(ctx context.Context, sourceName string) ClassicAccountView {
	d, src, err := d.at(sources.Classic, sourceName, "")
	if err != nil {
		return accountNote(err)
	}
	if src != nil {
		sourceName = src.Name
	}
	cfg, err := d.classicConfig("reading the Classic account")
	if err != nil {
		return accountNote(err)
	}
	sum := sha256.Sum256([]byte(cfg.APIKey))
	key := sourceName + "\x00" + hex.EncodeToString(sum[:])
	if v, ok := d.AccountCache.get(key); ok {
		return v
	}
	account, err := d.NewClassic(cfg)
	if err != nil {
		return accountNote(err)
	}
	reader, ok := account.(ClassicAccounter)
	if !ok {
		return ClassicAccountView{Note: "the account could not be read: this Classic client does not say"}
	}
	ctx, cancel := context.WithTimeout(ctx, accountReadTimeout)
	defer cancel()
	a, err := reader.Account(ctx)
	if err != nil {
		return accountNote(err)
	}
	v := ClassicAccountView{ID: a.ID, Name: a.CompanyName}
	d.AccountCache.put(key, v)
	return v
}

func accountNote(err error) ClassicAccountView {
	code := help.CodeOf(err)
	if code == "" {
		code = "classic-request-failed"
	}
	return ClassicAccountView{Note: "the account could not be read (" + code + ")"}
}

// ClassicServers lists the servers of one kind in the account of the named source (the default when empty), sorted by name,
// up to ClassicListLimit. A source that is not set is source-not-configured.
func (d Deps) ClassicServers(ctx context.Context, sourceName string, kind classic.Kind) (_ ClassicServerList, err error) {
	d, _, err = d.at(sources.Classic, sourceName, "")
	if err != nil {
		return ClassicServerList{}, err
	}
	defer func() { err = d.unreachable(ctx, err) }()
	cfg, err := d.classicConfig("listing Classic servers")
	if err != nil {
		return ClassicServerList{}, err
	}
	account, err := d.NewClassic(cfg)
	if err != nil {
		return ClassicServerList{}, err
	}
	lister, ok := account.(ClassicLister)
	if !ok {
		return ClassicServerList{}, help.Errorf("source-not-configured", "listing Classic servers", "Classic", classicSettingNames)
	}
	found, more, err := lister.List(ctx, kind, ClassicListLimit)
	if err != nil {
		return ClassicServerList{}, err
	}
	out := ClassicServerList{Servers: []ClassicServerLine{}, Limit: ClassicListLimit, More: more, Account: d.ClassicAccount(ctx, sourceName)}
	for _, s := range found {
		name := s.Hostname
		if s.Domain != "" {
			name += "." + s.Domain
		}
		out.Servers = append(out.Servers, ClassicServerLine{ID: s.ID, Hostname: name, Datacenter: s.Datacenter, OS: s.OS, Cores: s.Cores,
			MemoryMB: s.MemoryMB, Disks: s.Disks, DiskBytes: s.DiskBytes, PowerState: string(s.PowerState), PrivateIP: s.PrivateIP, PublicIP: s.PublicIP})
	}
	sort.SliceStable(out.Servers, func(i, j int) bool {
		return strings.ToLower(out.Servers[i].Hostname) < strings.ToLower(out.Servers[j].Hostname)
	})
	return out, nil
}

// proposeClassic proposes a plan for one Classic virtual server or bare metal server. The Classic API is asked for the
// server (its place, size, disks, system, cards, addresses and attached storage); IBM Cloud is asked for the subnet and
// images. Every reason the server cannot be moved is reported together. The key and the server's root password go into
// no message and no plan: the password is never read.
func (d Deps) proposeClassic(ctx context.Context, req ProposeRequest) (plan.Plan, []help.Message, error) {
	cfg, err := d.classicConfig("a Classic plan")
	if err != nil {
		return plan.Plan{}, nil, err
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
	kind := classic.VirtualServer
	if req.Source == plan.SourceClassicBM {
		kind = classic.BareMetal
	}
	account, err := d.NewClassic(cfg)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	id, err := account.ResolveID(ctx, kind, req.VM)
	if err != nil {
		return plan.Plan{}, nil, classicRefusal(err)
	}
	srv, err := account.Describe(ctx, kind, id)
	if err != nil {
		return plan.Plan{}, nil, classicRefusal(err)
	}
	// a Windows virtual server cannot be put into rescue (finding S-503), so the plan reads it by image capture (way I): its
	// swap disk is left out, because an image holds no data of it, and its root password is never needed. A warm plan is an
	// agent plan, which reads the running server and never by image, and keeps the swap disk as a Linux plan does
	byImage := !req.Warm && kind == classic.VirtualServer && classicIsWindows(srv)
	disks, refusals := classicDisks(srv, byImage)
	if !byImage && !srv.RootPasswordRecorded {
		refusals = append(refusals, help.Errorf("classic-no-recorded-password", srv.ID))
	}
	if len(refusals) > 0 {
		var r help.Refusals
		for _, e := range refusals {
			r = append(r, help.FromError(e))
		}
		return plan.Plan{}, nil, r
	}
	guest, err := guestOSOf("", "", srv.OS, req.StockImage)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	nics := classicNICs(srv)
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
	bareMetal := req.TargetKind == plan.TargetBareMetal
	profile := req.Profile
	if profile == "" && !bareMetal {
		profiles, perr := cloud.Profiles(ctx)
		if perr != nil {
			return plan.Plan{}, nil, perr
		}
		// a Classic server boots by BIOS (spike S-503), so the plan's firmware is bios
		if profile, err = plan.ProposeProfile(profiles, srv.Cores, srv.MemoryMB, "bios"); err != nil {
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
		name = serverName(srv.Hostname)
	}
	licence := req.Licence
	if licence == "" {
		licence = plan.LicenceIBM
	}
	family := "linux"
	if guest.System == "windows-server" {
		family = "windows"
	}
	p := plan.Plan{Version: 1, Kind: req.Source, Mode: plan.ModeCold,
		VM:      plan.Source{Name: srv.Hostname, NICs: nics},
		Classic: classicBlock(srv, req.AcceptNetworkStorageLeft),
		Guest: plan.Guest{Family: family, OS: srv.OS, OSSystem: guest.System, OSVersion: guest.Version, Firmware: "bios",
			Licence: licence, AcceptDoubleCharge: req.AcceptDoubleCharge},
		Target: plan.Target{Region: region, Zone: sn.Zone, ResourceGroup: sn.ResourceGroup, VPC: sn.VPC, Subnet: sn.Name, IP: req.IP,
			Name: name, Profile: profile, StockImage: stockImage, SSHKey: req.SSHKey, Tags: req.Tags, Kind: req.TargetKind},
		Worker: plan.Worker{Profile: workerProfile, Image: workerImage, BootGB: workerBootGB, Prebuilt: workerPrebuilt, Subnet: strings.TrimSpace(req.WorkerSubnet)}}
	if req.Warm {
		p.Mode, p.SourceMode = plan.ModeWarm, plan.SourceModeAgent
	}
	if byImage {
		p.Classic.ReadWay = plan.ReadWayImage
	}
	// a typed address that is the server's private one keeps it, and the plan says so
	p.Classic.KeepAddress = p.KeepsPrivateAddress()
	for i, dk := range disks {
		role := plan.RoleData
		if i == 0 {
			role = plan.RoleBoot
		}
		gb := int((dk.SizeBytes + (1 << 30) - 1) >> 30)
		if req.Source == plan.SourceClassicBM {
			// the system shows a little more than the decimal GB the API gives (4,000,225,165,312 bytes for 4000 GB), so the
			// volume holds the disk plus 0.1%, which the move checks again at the rescue login
			gb = int((dk.SizeBytes + dk.SizeBytes/1000 + (1 << 30) - 1) >> 30)
		}
		if i == 0 && req.Source == plan.SourceClassicVSI {
			// the image adds a little to a virtual server's boot disk, so a volume of the size Classic reports cannot hold it
			gb++
		}
		p.Disks = append(p.Disks, plan.Disk{Name: "device-" + dk.Device, SizeBytes: dk.SizeBytes, Role: role, CapacityGB: gb, VolumeProfile: plan.VolumeProfileFor(role, gb)})
	}
	if req.BootDisk != "" {
		var src []plan.SourceDisk
		for _, dk := range p.Disks {
			src = append(src, plan.SourceDisk{Name: dk.Name, SizeBytes: dk.SizeBytes})
		}
		boot, err := plan.ResolveBootDisk(req.BootDisk, src)
		if err != nil {
			return plan.Plan{}, nil, err
		}
		for i := range p.Disks {
			p.Disks[i].Role = plan.RoleData
			if p.Disks[i].Name == boot {
				p.Disks[i].Role = plan.RoleBoot
			}
			p.Disks[i].VolumeProfile = plan.VolumeProfileFor(p.Disks[i].Role, p.Disks[i].CapacityGB)
		}
	}
	if req.ShrinkBootToGB != 0 {
		p.Target.ShrinkBootToGB = req.ShrinkBootToGB
		for i := range p.Disks {
			if p.Disks[i].Role == plan.RoleBoot && req.ShrinkBootToGB > 0 {
				p.Disks[i].CapacityGB = req.ShrinkBootToGB
				p.Disks[i].VolumeProfile = plan.VolumeProfileFor(plan.RoleBoot, req.ShrinkBootToGB)
			}
		}
	}
	p.Target.SecurityGroups, p.Worker.SecurityGroups = copyList(req.SecurityGroups), workerGroups(req)
	if req.Mapping != "" {
		mp, err := d.loadMapping(req.Mapping)
		if err != nil {
			return plan.Plan{}, nil, err
		}
		applyMappingTarget(&p, mp, req)
	}
	if byImage {
		// the worker holds one downloaded disk at a time on its scratch volume
		var largest int64
		for _, dk := range disks {
			largest = max(largest, dk.SizeBytes)
		}
		p.Worker.ScratchGB = min(plan.MaxScratchGB, max(plan.DefaultScratchGB, int((largest>>30)+10)))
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
		return plan.Plan{}, nil, help.Errorf("fixed-ip-check-failed", p.Target.IP, sn.Name, err)
	}
	addrs.CIDR = sn.CIDR
	if err := refuseIfInvalid(p, sn.CIDR, addrs); err != nil {
		return plan.Plan{}, nil, err
	}
	if err := checkKeptClassicAddressVPC(ctx, cloud, p); err != nil {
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
	for _, dk := range srv.Disks {
		if dk.Metadata {
			warns = append(warns, help.New("note-classic-config-disk-left", dk.Device, dk.Name))
		}
		if byImage && dk.Swap && !dk.Metadata {
			warns = append(warns, help.New("note-classic-swap-left", dk.Device, dk.Name))
		}
	}
	for _, dk := range disks {
		if dk.Drives > 1 {
			level := dk.Raid
			if level == "" {
				level = "RAID"
			}
			warns = append(warns, help.New("note-classic-raid", srv.Hostname, level, dk.Drives, "device-"+dk.Device, classicSizeText(dk.SizeBytes)))
		}
	}
	if req.Source == plan.SourceClassicVSI && !bareMetal {
		warns = append(warns, help.New("note-classic-boot-volume-larger", disks[0].SizeBytes>>30, p.Disks[0].CapacityGB))
	}
	for _, dev := range srv.CDDevices {
		warns = append(warns, help.New("note-classic-cd-left", dev))
	}
	return p, warns, nil
}

// classicSizeText is a disk size for a note, in decimal units.
func classicSizeText(bytes int64) string {
	if bytes >= 1_000_000_000_000 {
		return fmt.Sprintf("%.1f TB", float64(bytes)/1e12)
	}
	return fmt.Sprintf("%.0f GB", float64(bytes)/1e9)
}

// classicRefusal makes an error the Classic client coded as a refusal into a refusal, so the plan call reports it as the
// caller's to fix; any other error passes through.
func classicRefusal(err error) error {
	switch help.CodeOf(err) {
	case "classic-not-found", "classic-server-ambiguous", "classic-name-invalid":
		return help.Refusals{help.FromError(err)}
	case "classic-access-denied":
		return help.Refusals{help.FromError(help.Errorf("classic-permission-missing", err.Error()))}
	}
	return err
}

// classicDisks lists the disks to move in Classic's device order, without the 64 MB metadata disk, and every reason the
// server cannot be moved. The swap disk is moved like any data disk. The first disk, device 0, is the boot disk.
func classicDisks(s classic.Server, leaveSwap bool) ([]classic.Disk, []error) {
	var errs []error
	var out []classic.Disk
	for _, dk := range s.Disks {
		switch {
		case dk.Metadata, dk.Swap && leaveSwap:
			continue
		case dk.SizeBytes <= 0:
			errs = append(errs, help.Errorf("classic-disk-size-unknown", dk.Device, s.Hostname))
		default:
			out = append(out, dk)
		}
	}
	if len(out) == 0 && len(errs) == 0 {
		errs = append(errs, help.Errorf("classic-no-disks", s.Hostname))
	}
	if len(out) > 13 {
		errs = append(errs, help.Errorf("plan-data-disks-over-12", len(out)-1))
	}
	return out, errs
}

// classicNICs are the server's cards for the plan: the private card first, which the move carries (it becomes the one VPC
// card), then the public one. A card the API does not place on the private network is public.
func classicNICs(s classic.Server) []plan.NIC {
	var private, public []classic.NIC
	for _, n := range s.NICs {
		if n.Private {
			private = append(private, n)
		} else {
			public = append(public, n)
		}
	}
	var nics []plan.NIC
	for _, n := range private {
		nics = append(nics, plan.NIC{Key: int32(len(nics)), Label: "private", MAC: n.MAC, IPs: classicIPs(n)})
	}
	for _, n := range public {
		nics = append(nics, plan.NIC{Key: int32(len(nics)), Label: "public", MAC: n.MAC, IPs: classicIPs(n)})
	}
	return plan.MarkCarried(nics, "")
}

func classicIPs(n classic.NIC) []string {
	if n.IP == "" {
		return nil
	}
	return []string{n.IP}
}

// classicBlock is what the plan shows of the Classic server.
func classicBlock(s classic.Server, acceptNetworkStorageLeft bool) *plan.Classic {
	c := &plan.Classic{ID: s.ID, Hostname: s.Hostname, Datacenter: s.Datacenter, Cores: s.Cores, MemoryMB: s.MemoryMB, OS: s.OS,
		PrivateIP: s.PrivateIP, PublicIP: s.PublicIP, PrivateVLAN: s.PrivateVLAN, PublicVLAN: s.PublicVLAN, PortRedundancy: s.PortRedundancy,
		PowerState: string(s.PowerState), AcceptNetworkStorageLeft: acceptNetworkStorageLeft}
	if s.Domain != "" {
		c.Hostname = s.Hostname + "." + s.Domain
	}
	for _, st := range s.Storage {
		c.NetworkStorage = append(c.NetworkStorage, plan.ClassicStorage{Kind: string(st.Kind), ID: st.ID, Name: st.Name, CapacityGB: st.CapacityGB})
	}
	return c
}

// classicIsWindows says whether the server's operating system is Windows, by the code Classic gives it or its name.
func classicIsWindows(s classic.Server) bool {
	return strings.HasPrefix(strings.ToUpper(s.OSCode), "WIN") || strings.Contains(strings.ToLower(s.OS), "windows")
}

// checkKeptClassicAddressVPC refuses a plan that keeps the Classic server's private address in a VPC with Classic access: that
// VPC's addresses are routed to Classic, so the two servers would share one address on one network. A VPC client that cannot
// read it is not checked. Transit Gateways are not read; the plan's note-classic-keep-address asks the engineer to check them.
func checkKeptClassicAddressVPC(ctx context.Context, cloud VPC, p plan.Plan) error {
	if !p.KeepsPrivateAddress() {
		return nil
	}
	reader, ok := cloud.(vpc.ClassicAccessReader)
	if !ok {
		return nil
	}
	access, err := reader.ClassicAccess(ctx, p.Target.VPC)
	switch {
	case err != nil:
		return help.Refusals{help.FromError(help.Errorf("classic-keep-address-vpc-unread", p.Classic.PrivateIP, p.Target.VPC, err))}
	case access:
		return help.Refusals{help.FromError(help.Errorf("classic-keep-address-classic-access", p.Classic.PrivateIP, p.Target.VPC))}
	}
	return nil
}

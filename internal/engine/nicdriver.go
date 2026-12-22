package engine

import (
	"context"

	"github.com/neil1taylor/vm-2-vpc/internal/guestos"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

// DriverFetcher fetches a guest's network card driver packages into the worker's cache, reading the copied disks
// without writing to them. *worker.Session is one.
type DriverFetcher interface {
	FetchDriverPackages(ctx context.Context, devs []string, root string, facts worker.BareMetalFacts, pkgs []string, mode string, src worker.PackageSources) ([]worker.DriverPackage, error)
}

var _ DriverFetcher = (*worker.Session)(nil)

// fetchBareMetalDriver is the driver half of step 5 of a bare metal move (spec 3.6, 3.7, D124, D125): after the first
// copy and before switchover, it fetches into the worker's cache the packages that give the guest's default kernel the
// network card driver. facts is what checkBareMetalGuest read. A kernel that has the driver gets nothing (nil). The mode
// is what the guest's system needs (the same-kernel package, or a newer kernel), and a newer kernel only when the plan
// allows it; otherwise the refusal of the after-first-copy check is returned and nothing is fetched. The result is
// given to the guest fixes after the final pass (worker.GuestFix.Driver) and kept with recordDriver.
func fetchBareMetalDriver(ctx context.Context, c DriverFetcher, p plan.Plan, devs []string, root string, facts worker.BareMetalFacts, mirrors []string) (*worker.DriverInstall, error) {
	if facts.HasIonic {
		return nil, nil
	}
	g := guestos.OS{System: p.Guest.OSSystem, Version: p.Guest.OSVersion}
	rule, ok := guestos.BareMetalRule(g)
	if !ok {
		return nil, help.Errorf("bm-guest-not-proved", g, guestos.BareMetalProved())
	}
	mode := plan.NICSameKernel
	if p.Target.BareMetal != nil {
		mode = p.Target.BareMetal.NICDriverMode()
	}
	if errs := nicDriverRefusals(g, rule, mode, facts); len(errs) > 0 {
		return nil, errs[0]
	}
	install := worker.DriverSameKernel
	if rule == guestos.NewerKernel {
		install = worker.DriverNewerKernel
	}
	pkgs, err := c.FetchDriverPackages(ctx, devs, root, facts, bareMetalDriverPackages[g.System], install, worker.PackageSources{System: g.System, Mirrors: mirrors})
	if err != nil {
		return nil, help.Errorf("bm-driver-fetch-failed", kernelText(facts.Kernel), err)
	}
	return &worker.DriverInstall{Mode: install, Kernel: facts.Kernel, Packages: pkgs}, nil
}

// recordDriver keeps the driver step in the move record, so the record lists every package added and a resumed move
// installs the same packages; nil clears it.
func recordDriver(rec *store.Record, d *worker.DriverInstall) {
	if d == nil {
		if rec.BareMetal != nil {
			rec.BareMetal.Driver = nil
		}
		return
	}
	if rec.BareMetal == nil {
		rec.BareMetal = &store.BareMetalRecord{}
	}
	r := &store.DriverRecord{Mode: d.Mode, KernelBefore: d.Kernel}
	for _, p := range d.Packages {
		r.Packages = append(r.Packages, store.DriverPackage{Name: p.Name, Version: p.Version, File: p.File})
	}
	rec.BareMetal.Driver = r
}

// driverFromRecord gives back the driver step a move recorded, or nil when it has none.
func driverFromRecord(rec store.Record) *worker.DriverInstall {
	if rec.BareMetal == nil || rec.BareMetal.Driver == nil {
		return nil
	}
	r := rec.BareMetal.Driver
	d := &worker.DriverInstall{Mode: r.Mode, Kernel: r.KernelBefore}
	for _, p := range r.Packages {
		d.Packages = append(d.Packages, worker.DriverPackage{Name: p.Name, Version: p.Version, File: p.File})
	}
	return d
}

// verifyBareMetalDriver reads the converted and fixed disks devs again, read only, after the guest fixes, and fails
// the move unless the kernel GRUB will boot has the network card driver. It records that kernel with the driver step.
func verifyBareMetalDriver(ctx context.Context, c BareMetalChecker, rec *store.Record, devs []string, root string) error {
	facts, err := c.BareMetalCheck(ctx, devs, root, nil, worker.PackageSources{})
	if err != nil {
		return err
	}
	if !facts.HasIonic {
		return help.Errorf("bm-driver-not-in-boot-kernel", kernelText(facts.Kernel))
	}
	if rec.BareMetal != nil && rec.BareMetal.Driver != nil {
		rec.BareMetal.Driver.BootKernel = facts.Kernel
	}
	return nil
}

// UEFIFetcher fetches the boot loader packages of the conversion of a BIOS guest to UEFI boot into the worker's cache,
// and makes the first write of such a conversion. *worker.Session is one.
type UEFIFetcher interface {
	FetchUEFIPackages(ctx context.Context, devs []string, root string, facts worker.BareMetalFacts, pkgs []string, src worker.PackageSources) ([]worker.DriverPackage, error)
	WriteHeadConvertingToUEFI(ctx context.Context, srv worker.BMServer) error
}

var _ UEFIFetcher = (*worker.Session)(nil)

// fetchBareMetalUEFI is the boot loader half of step 5 for a BIOS-only disk the plan converts (D355, D358): it fetches
// into the worker's cache the packages of the guest's system that give the disk a UEFI boot loader, before switchover. It
// returns nil for a disk that already boots by EFI, and for a plan that does not convert. facts is what
// checkBareMetalGuest read, which has already refused a disk the conversion cannot change.
func fetchBareMetalUEFI(ctx context.Context, c UEFIFetcher, p plan.Plan, devs []string, root string, facts worker.BareMetalFacts, mirrors []string) (*worker.UEFIInstall, error) {
	if facts.EFI != "none" || !convertsBios(p) {
		return nil, nil
	}
	sys := p.Guest.OSSystem
	pkgs, err := c.FetchUEFIPackages(ctx, devs, root, facts, bareMetalUEFIPackages[sys], worker.PackageSources{System: sys, Mirrors: mirrors})
	if err != nil {
		return nil, help.Errorf("bm-uefi-fetch-failed", err)
	}
	return &worker.UEFIInstall{Packages: pkgs, AlreadyInstalled: len(pkgs) == 0}, nil
}

// recordUEFI keeps the boot loader step in the move record, so a resumed move installs the same packages; nil clears it.
func recordUEFI(rec *store.Record, u *worker.UEFIInstall) {
	if u == nil {
		if rec.BareMetal != nil {
			rec.BareMetal.UEFI = nil
		}
		return
	}
	if rec.BareMetal == nil {
		rec.BareMetal = &store.BareMetalRecord{}
	}
	r := &store.UEFIRecord{AlreadyInstalled: u.AlreadyInstalled}
	for _, p := range u.Packages {
		r.Packages = append(r.Packages, store.DriverPackage{Name: p.Name, Version: p.Version, File: p.File})
	}
	rec.BareMetal.UEFI = r
}

// uefiFromRecord gives back the boot loader step a move recorded, or nil when it has none.
func uefiFromRecord(rec store.Record) *worker.UEFIInstall {
	if rec.BareMetal == nil || rec.BareMetal.UEFI == nil {
		return nil
	}
	u := &worker.UEFIInstall{AlreadyInstalled: rec.BareMetal.UEFI.AlreadyInstalled}
	for _, p := range rec.BareMetal.UEFI.Packages {
		u.Packages = append(u.Packages, worker.DriverPackage{Name: p.Name, Version: p.Version, File: p.File})
	}
	return u
}

// verifyBareMetalUEFI reads the converted and fixed disks devs again, read only, and fails the move unless the boot disk
// now has an EFI system partition with a loader the firmware starts (the fallback loader).
func verifyBareMetalUEFI(ctx context.Context, c BareMetalChecker, devs []string, root string) error {
	facts, err := c.BareMetalCheck(ctx, devs, root, nil, worker.PackageSources{})
	if err != nil {
		return err
	}
	if facts.EFI != "fallback" {
		return help.Errorf("bm-uefi-not-bootable", facts.EFI)
	}
	return nil
}

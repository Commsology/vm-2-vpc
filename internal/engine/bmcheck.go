package engine

import (
	"context"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/guestos"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/pkgmirror"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

// BareMetalChecker reads the copied disks of a guest bound for a bare metal server, with every device opened read only.
// *worker.Session is one.
type BareMetalChecker interface {
	BareMetalCheck(ctx context.Context, devs []string, root string, pkgs []string, src worker.PackageSources) (worker.BareMetalFacts, error)
}

var _ BareMetalChecker = (*worker.Session)(nil)

// bareMetalDriverPackages are the packages the driver step may add to a guest of a system when its default kernel has no
// network card driver (spec 3.7), named as bm-check.sh takes them: {kernel} is the default kernel's version, and a
// name@word package must come from a source whose name has the word. Only a system whose driver comes from a package has
// an entry; a guest of any other system that lacks the driver is refused.
var bareMetalDriverPackages = map[string][]string{
	"ubuntu": {"linux-modules-extra-{kernel}"},
	"debian": {"linux-image-amd64@backports"},
}

// bareMetalUEFIPackages are the packages the conversion of a BIOS guest to UEFI boot (D358) adds: GRUB for UEFI, its
// signed copy and the signed shim. They are fetched before switchover and installed with dpkg, like the driver packages;
// only a system that uses dpkg has an entry (the plan refuses convert for another, D356).
var bareMetalUEFIPackages = map[string][]string{
	"ubuntu": {"grub-efi-amd64", "grub-efi-amd64-signed", "shim-signed"},
	"debian": {"grub-efi-amd64", "grub-efi-amd64-signed", "shim-signed"},
}

// convertsBios says whether the plan has the tool convert a guest that boots by BIOS.
func convertsBios(p plan.Plan) bool {
	return p.Target.BareMetal != nil && p.Target.BareMetal.BiosToUEFIMode() == plan.BiosConvert && p.Guest.Firmware != "efi"
}

// gptHeaderBytes is what a GPT needs in front of the first partition: the protective MBR, the header and 32 sectors of
// entries.
const gptHeaderBytes = 34 * 512

// uefiConversionRefusals says why a BIOS-only boot disk cannot be converted to UEFI boot, or nothing when it can (D358).
// An MBR table is converted to GPT in place, which needs room in front of the first partition and changes every
// partition's PARTUUID; a GPT table is kept, and the EFI partition added to it.
func uefiConversionRefusals(g guestos.OS, f worker.BareMetalFacts) []error {
	var errs []error
	switch {
	case f.Table != "msdos" && f.Table != "gpt":
		errs = append(errs, help.Errorf("bm-uefi-table-unknown"))
	case f.Table == "msdos" && f.FirstStart < gptHeaderBytes:
		errs = append(errs, help.Errorf("bm-uefi-no-gap", f.FirstStart))
	case f.Table == "msdos" && f.PartUUID:
		errs = append(errs, help.Errorf("bm-uefi-partuuid"))
	}
	var missing []string
	for _, p := range bareMetalUEFIPackages[g.System] {
		if !f.PackageAvailable[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		errs = append(errs, help.Errorf("bm-uefi-packages-unavailable", strings.Join(missing, ", "), sourcesReason(f)))
	}
	return errs
}

// checkBareMetalGuest runs the checks of spec 3.4 marked "after first copy" on the copied disks devs (the boot disk
// first), while the source still runs. It writes nothing. needVMD is true when a data disk goes to a secondary drive
// on a profile that needs the vmd driver. mirrors are the operator's own package mirrors (V2V_BM_PACKAGE_MIRRORS). It returns the facts it read, so the driver step knows the kernel, and an
// error that carries a help code for each refusal (a help.Refusals), or the error of the read itself.
func checkBareMetalGuest(ctx context.Context, c BareMetalChecker, p plan.Plan, devs []string, root string, needVMD bool, mirrors []string) (worker.BareMetalFacts, error) {
	g := guestos.OS{System: p.Guest.OSSystem, Version: p.Guest.OSVersion}
	rule, ok := guestos.BareMetalRule(g)
	if !ok {
		return worker.BareMetalFacts{}, help.Errorf("bm-guest-not-proved", g, guestos.BareMetalProved())
	}
	mode := plan.NICSameKernel
	if p.Target.BareMetal != nil {
		mode = p.Target.BareMetal.NICDriverMode()
	}
	pkgs := bareMetalDriverPackages[g.System]
	src := worker.PackageSources{System: g.System, Mirrors: mirrors}
	if convertsBios(p) {
		pkgs = append(append([]string{}, pkgs...), bareMetalUEFIPackages[g.System]...)
		src.AlwaysAsk = true
	}
	facts, err := c.BareMetalCheck(ctx, devs, root, pkgs, src)
	if err != nil {
		return facts, err
	}
	var errs []error
	if facts.EFI == "none" {
		if convertsBios(p) {
			errs = append(errs, uefiConversionRefusals(g, facts)...)
		} else {
			errs = append(errs, help.Errorf("bm-no-efi-partition"))
		}
	}
	if len(facts.FstabDevices) > 0 {
		errs = append(errs, help.Errorf("bm-fstab-device-names", strings.Join(facts.FstabDevices, ", ")))
	}
	if facts.NetToolWhy != "" {
		errs = append(errs, help.Errorf("bm-network-tool-unsupported", facts.NetToolWhy))
	}
	if needVMD && !facts.HasVMD {
		errs = append(errs, help.Errorf("bm-vmd-driver-missing", kernelText(facts.Kernel)))
	}
	if !facts.HasIonic {
		errs = append(errs, nicDriverRefusals(g, rule, mode, facts)...)
	}
	if len(errs) == 0 {
		return facts, nil
	}
	msgs := make(help.Refusals, len(errs))
	for i, e := range errs {
		msgs[i] = help.FromError(e)
	}
	return facts, msgs
}

// nicDriverRefusals says why a guest whose default kernel has no ionic cannot go on, or nothing when the plan lets the
// driver step add it and the guest's own package sources offer what it needs.
func nicDriverRefusals(g guestos.OS, rule guestos.DriverRule, mode string, facts worker.BareMetalFacts) []error {
	pkgs := bareMetalDriverPackages[g.System]
	switch {
	case facts.Kernel == "", len(pkgs) == 0, rule == guestos.InKernel, rule == guestos.Refused,
		rule == guestos.SameKernel && mode == plan.NICRefuse:
		return []error{help.Errorf("bm-nic-driver-missing", g, mode)}
	case rule == guestos.NewerKernel && mode != plan.NICNewerKernel:
		return []error{help.Errorf("bm-nic-driver-needs-newer-kernel", g, mode)}
	}
	var missing []string
	for _, p := range pkgs {
		name := strings.ReplaceAll(p, "{kernel}", facts.Kernel)
		if !facts.PackageAvailable[name] {
			missing = append(missing, strings.ReplaceAll(name, "@", " from a source named "))
		}
	}
	if len(missing) > 0 {
		return []error{help.Errorf("bm-driver-packages-unavailable", facts.Kernel, strings.Join(missing, ", "), sourcesReason(facts))}
	}
	return nil
}

func kernelText(k string) string {
	if k == "" {
		return "none found"
	}
	return k
}

// sourcesReason says why the guest's package sources did not offer the package, naming the hosts that were dropped.
func sourcesReason(f worker.BareMetalFacts) string {
	switch {
	case f.PackagesReason != "":
		return f.PackagesReason
	case len(f.DroppedSources) > 0:
		why := "these sources were not used, because their host is not a mirror of the guest's system or in " + pkgmirror.Setting +
			", or it resolves to an address the worker may not read from: " + strings.Join(f.DroppedSources, ", ")
		for _, d := range f.DroppedSources {
			if d == "mirror+file:" {
				why += "; a mirror+file source is used only when its list file is under /etc/apt and holds an address that passes the same rule, otherwise the guest needs a plain deb line"
				break
			}
		}
		return why
	case f.SourcesKept == 0:
		return "the guest has no http or https package source"
	}
	return "none of the guest's usable sources offers it"
}

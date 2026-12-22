package worker

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/pkgmirror"
)

// DriverCache is the folder on the worker that holds the network card driver packages from the fetch before switchover
// to the install after the final pass (spec 3.7, D125).
const DriverCache = "/scratch/v2v-bm-driver"

// UEFICache is the folder that holds the packages of the BIOS to UEFI conversion (D358). It is not DriverCache, because
// the fetch script empties the cache it is given first, and the driver packages fetched before must stay.
const UEFICache = "/scratch/v2v-bm-uefi"

// The driver step's modes: which packages it may add (plan nicDriver, spec 3.7).
const (
	DriverSameKernel  = "same-kernel"
	DriverNewerKernel = "newer-kernel"
)

// DriverPackage is a package the network card driver step adds to a guest: its name and version, and its file in
// DriverCache.
type DriverPackage struct {
	Name, Version, File string
}

var (
	kernelRE     = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)
	debFileRE    = regexp.MustCompile(`^[A-Za-z0-9.+~%_-]+_[A-Za-z0-9.+~%_-]+\.deb$`)
	debNameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*$`)
	debVersionRE = regexp.MustCompile(`^[A-Za-z0-9.+~:-]+$`)
)

// FetchDriverPackages fetches into DriverCache the packages that give the guest's default kernel (facts.Kernel) its
// network card driver, before switchover: pkgs as BareMetalCheck takes them ({kernel} is the kernel's version, name@word
// a package from the source whose suite has the word), through only the guest's sources that src allows, with apt
// verifying every signature. apt works out what to fetch against the guest's own installed packages, read from the
// copied disks devs (boot disk first) without writing to them. mode is DriverSameKernel or DriverNewerKernel: under
// same-kernel no other kernel version may be fetched; under newer-kernel a newer kernel must be. facts is what
// BareMetalCheck returned; when its kernel has ionic, nothing is fetched and nil is returned.
func (s *Session) FetchDriverPackages(ctx context.Context, devs []string, root string, facts BareMetalFacts, pkgs []string, mode string, src PackageSources) ([]DriverPackage, error) {
	if mode != DriverSameKernel && mode != DriverNewerKernel {
		return nil, fmt.Errorf("unknown driver mode %q", mode)
	}
	if !kernelRE.MatchString(facts.Kernel) {
		return nil, fmt.Errorf("the guest's kernel %q is not a kernel version", facts.Kernel)
	}
	if facts.HasIonic {
		return nil, nil
	}
	return s.fetchPackages(ctx, devs, root, facts, pkgs, mode, DriverCache, src)
}

// FetchUEFIPackages fetches into UEFICache the packages that give a BIOS guest a UEFI boot loader (D358), before
// switchover, as FetchDriverPackages fetches: pkgs are plain package names, and no package of another kernel may come
// with them. It fetches whatever the kernel has.
func (s *Session) FetchUEFIPackages(ctx context.Context, devs []string, root string, facts BareMetalFacts, pkgs []string, src PackageSources) ([]DriverPackage, error) {
	return s.fetchPackages(ctx, devs, root, facts, pkgs, uefiMode, UEFICache, src)
}

// parseUEFIFetch reads the output of bm-driver-fetch.sh in mode uefi: the packages fetched, or, when the guest has every
// package in names installed already (#860), an empty non-nil list.
func parseUEFIFetch(out string, names []string) ([]DriverPackage, error) {
	got, err := parseDriverFetch(out)
	if err == nil || strings.Contains(out, "fetch-failed ") {
		return got, err
	}
	present := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		if w := strings.Fields(l); len(w) == 2 && w[0] == "present" {
			present[w[1]] = true
		}
	}
	for _, n := range names {
		if !present[n] {
			return nil, err
		}
	}
	if len(present) != len(names) {
		return nil, err
	}
	return []DriverPackage{}, nil
}

// uefiMode is the fetch script's mode for the packages of the BIOS to UEFI conversion.
const uefiMode = "uefi"

func (s *Session) fetchPackages(ctx context.Context, devs []string, root string, facts BareMetalFacts, pkgs []string, mode, cache string, src PackageSources) ([]DriverPackage, error) {
	if len(devs) == 0 {
		return nil, fmt.Errorf("no disk to read the guest's packages from")
	}
	for _, d := range devs {
		if !deviceRE.MatchString(d) {
			return nil, fmt.Errorf("unsafe device name %q", d)
		}
	}
	if _, err := RootArgs(root); err != nil {
		return nil, fmt.Errorf("could not fetch the packages: %w", err)
	}
	names := make([]string, len(pkgs))
	for i, p := range pkgs {
		if !packageNameRE.MatchString(p) {
			return nil, fmt.Errorf("unsafe package name %q", p)
		}
		names[i] = strings.ReplaceAll(p, "{kernel}", facts.Kernel)
	}
	if facts.PackagesReason != "" {
		return nil, fmt.Errorf("the guest's package sources could not be read: %s", facts.PackagesReason)
	}
	b64, res, err := s.allowedAptTree(facts, src)
	if err != nil {
		return nil, err
	}
	if res.Kept == 0 {
		return nil, fmt.Errorf("none of the guest's package sources may be used (dropped: %s)", strings.Join(res.Dropped, ", "))
	}
	body, err := mirrorScript("bm-driver-fetch.sh")
	if err != nil {
		return nil, err
	}
	env := map[string]string{"DEVS": devPaths(devs), "ROOT": root, "PKGS": strings.Join(names, " "), "KERNEL": facts.Kernel, "NIC_DRIVER": mode, "CACHE": cache, "KEYS_DIR": pkgmirror.KeysDir, "PINNED_HOSTS": pkgmirror.PinEnv(res.Pins)}
	out, err := s.R.RunInput(ctx, envHeader(env)+body, strings.NewReader(b64))
	if err != nil {
		return nil, fmt.Errorf("could not fetch the packages: %w", err)
	}
	if mode == uefiMode {
		return parseUEFIFetch(out, names)
	}
	return parseDriverFetch(out)
}

// parseDriverFetch reads the output of bm-driver-fetch.sh.
func parseDriverFetch(out string) ([]DriverPackage, error) {
	var got []DriverPackage
	for _, l := range strings.Split(out, "\n") {
		if why, ok := strings.CutPrefix(strings.TrimSpace(l), "fetch-failed "); ok {
			return nil, fmt.Errorf("the driver packages were not fetched: %s", why)
		}
		w := strings.Fields(l)
		if len(w) != 4 || w[0] != "deb" {
			continue
		}
		if !debFileRE.MatchString(w[1]) || !debNameRE.MatchString(w[2]) || !debVersionRE.MatchString(w[3]) {
			return nil, fmt.Errorf("the driver fetch named an unsafe package %q", strings.Join(w[1:], " "))
		}
		got = append(got, DriverPackage{Name: w[2], Version: w[3], File: w[1]})
	}
	if len(got) == 0 {
		return nil, fmt.Errorf("the driver fetch reported no package")
	}
	return got, nil
}

// DriverInstall is the network card driver step after the final pass: the packages fetched into DriverCache before
// switchover, installed in the guest with no network, by fix-guest.sh before guest-fix.sh.
type DriverInstall struct {
	Mode     string // DriverSameKernel or DriverNewerKernel
	Kernel   string // the kernel GRUB boots before the step (BareMetalFacts.Kernel)
	Packages []DriverPackage
}

// driverEnv checks d and returns the variables fix-guest.sh takes for it.
func driverEnv(d DriverInstall) (map[string]string, error) {
	if d.Mode != DriverSameKernel && d.Mode != DriverNewerKernel {
		return nil, fmt.Errorf("unknown driver mode %q", d.Mode)
	}
	if !kernelRE.MatchString(d.Kernel) {
		return nil, fmt.Errorf("the guest's kernel %q is not a kernel version", d.Kernel)
	}
	if len(d.Packages) == 0 {
		return nil, fmt.Errorf("the driver step has no package to install")
	}
	files := make([]string, len(d.Packages))
	for i, p := range d.Packages {
		if !debFileRE.MatchString(p.File) {
			return nil, fmt.Errorf("unsafe package file %q", p.File)
		}
		files[i] = p.File
	}
	body, err := scripts.ReadFile("scripts/bm-driver-install.sh")
	if err != nil {
		return nil, err
	}
	return map[string]string{"DRIVER_DIR": DriverCache, "DRIVER_FILES": strings.Join(files, "\n"), "DRIVER_KERNEL": d.Kernel,
		"DRIVER_MODE": d.Mode, "DRIVER_SCRIPT": string(body)}, nil
}

// driverGuestNewer reads the result of a driver step that stopped because the guest has a newer version of a package than
// the one fetched: VVR_BM_DRIVER=guest-newer:<package> <guest version> <fetched version>.
func driverGuestNewer(out string) (pkg, guest, fetched string, ok bool) {
	for _, l := range strings.Split(out, "\n") {
		v, found := strings.CutPrefix(strings.TrimSpace(l), "VVR_BM_DRIVER=guest-newer:")
		if !found {
			continue
		}
		if f := strings.Fields(v); len(f) == 3 {
			return f[0], f[1], f[2], true
		}
	}
	return "", "", "", false
}

// driverFailure returns why the driver step failed, from fix-guest.sh's output, or an empty string when it reports the
// driver installed.
func driverFailure(out string) string {
	for _, l := range strings.Split(out, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "VVR_BM_DRIVER=")
		if !ok {
			continue
		}
		if why, failed := strings.CutPrefix(v, "failed:"); failed {
			return why
		}
		if strings.HasPrefix(v, "installed:") {
			return ""
		}
		return "the step reported " + v
	}
	return "the step reported nothing"
}

// UEFIInstall is the boot loader step of the conversion of a BIOS guest to UEFI boot (D358): the packages fetched into
// UEFICache before switchover, installed in the guest with no network by fix-guest.sh before guest-fix.sh. A guest that
// already has every boot loader package installed (#860) has none to fetch: AlreadyInstalled is set, Packages is empty, and
// the step only puts the loader on the EFI partition.
type UEFIInstall struct {
	Packages         []DriverPackage
	AlreadyInstalled bool
}

// uefiEnv checks u and returns the variables fix-guest.sh takes for it.
func uefiEnv(u UEFIInstall) (map[string]string, error) {
	if len(u.Packages) == 0 && !u.AlreadyInstalled {
		return nil, fmt.Errorf("the boot loader step has no package to install")
	}
	if len(u.Packages) > 0 && u.AlreadyInstalled {
		return nil, fmt.Errorf("the boot loader step has packages to install and also says the guest has them")
	}
	files := make([]string, len(u.Packages))
	for i, p := range u.Packages {
		if !debFileRE.MatchString(p.File) {
			return nil, fmt.Errorf("unsafe package file %q", p.File)
		}
		files[i] = p.File
	}
	body, err := scripts.ReadFile("scripts/bm-uefi-install.sh")
	if err != nil {
		return nil, err
	}
	env := map[string]string{"UEFI_DIR": UEFICache, "UEFI_FILES": strings.Join(files, "\n"), "UEFI_SCRIPT": string(body)}
	if u.AlreadyInstalled {
		env["UEFI_PRESENT"] = "1"
	}
	return env, nil
}

// uefiFailure returns why the boot loader step failed, from fix-guest.sh's output, or an empty string when it reports the
// loader installed.
func uefiFailure(out string) string {
	for _, l := range strings.Split(out, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "VVR_BM_UEFI=")
		if !ok {
			continue
		}
		if why, failed := strings.CutPrefix(v, "failed:"); failed {
			return why
		}
		if v == "installed" {
			return ""
		}
		return "the step reported " + v
	}
	return "the step reported nothing"
}

// bareMetalLoaderSkipped reports whether guest-fix.sh found no EFI system partition mounted for the fallback loader. It
// is no failure for a guest that is not converted, but one that was converted has just had the partition mounted.
func bareMetalLoaderSkipped(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if why, ok := strings.CutPrefix(strings.TrimSpace(l), "VVR_BM_LOADER=skipped:"); ok {
			return why
		}
	}
	return ""
}

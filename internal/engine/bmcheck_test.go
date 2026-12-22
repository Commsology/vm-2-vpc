package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

type fakeBMChecker struct {
	facts worker.BareMetalFacts
	err   error
	devs  []string
	root  string
	pkgs  []string
	src   worker.PackageSources
	calls int
}

func (f *fakeBMChecker) BareMetalCheck(ctx context.Context, devs []string, root string, pkgs []string, src worker.PackageSources) (worker.BareMetalFacts, error) {
	f.calls++
	f.devs, f.root, f.pkgs, f.src = devs, root, pkgs, src
	return f.facts, f.err
}

func bmGuestPlan(system, version, mode string) plan.Plan {
	return plan.Plan{
		Guest:  plan.Guest{OSSystem: system, OSVersion: version},
		Target: plan.Target{Kind: plan.TargetBareMetal, BareMetal: &plan.BareMetalTarget{NICDriver: mode}},
	}
}

func goodFacts() worker.BareMetalFacts {
	return worker.BareMetalFacts{EFI: "fallback", Kernel: "6.8.0-139-generic", HasIonic: true, HasVMD: true}
}

func codesIn(err error) []string {
	var got []string
	var r help.Refusals
	if errors.As(err, &r) {
		for _, m := range r {
			got = append(got, m.Code)
		}
	}
	return got
}

func wantCodes(t *testing.T, err error, want ...string) {
	t.Helper()
	got := codesIn(err)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("codes %v, want %v (err %v)", got, want, err)
	}
}

func TestAfterFirstCopyChecksPassAGoodGuest(t *testing.T) {
	c := &fakeBMChecker{facts: goodFacts()}
	facts, err := checkBareMetalGuest(context.Background(), c, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb", "sdc"}, "/dev/sda3", false, nil)
	if err != nil || facts.Kernel != "6.8.0-139-generic" {
		t.Fatalf("%+v %v", facts, err)
	}
	if strings.Join(c.devs, ",") != "sdb,sdc" || c.root != "/dev/sda3" {
		t.Errorf("checker was given %v %q", c.devs, c.root)
	}
}

func TestAfterFirstCopyRefusesABiosOnlyDisk(t *testing.T) {
	f := goodFacts()
	f.EFI = "none"
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	wantCodes(t, err, "bm-no-efi-partition")
	f.EFI = "loader" // the tool can place the fallback copy
	if _, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAfterFirstCopyRefusesDeviceNamesInTheFileSystemTable(t *testing.T) {
	f := goodFacts()
	f.FstabDevices = []string{"/dev/vda1", "/dev/vdb1"}
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	wantCodes(t, err, "bm-fstab-device-names")
	if !strings.Contains(err.Error(), "/dev/vda1") || !strings.Contains(err.Error(), "/dev/vdb1") {
		t.Errorf("the message does not name the devices: %v", err)
	}
}

func TestAfterFirstCopyChecksVMDOnlyWhenTheProfileNeedsIt(t *testing.T) {
	f := goodFacts()
	f.HasVMD = false
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", true, nil)
	wantCodes(t, err, "bm-vmd-driver-missing")
	if _, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil); err != nil {
		t.Errorf("vmd was checked although no data disk needs it: %v", err)
	}
}

func TestAfterFirstCopyNICDriver(t *testing.T) {
	missing := goodFacts()
	missing.HasIonic = false
	missing.PackageAvailable = map[string]bool{"linux-modules-extra-6.8.0-139-generic": true, "linux-image-amd64@backports": true}
	for _, c := range []struct {
		name, system, version, mode string
		facts                       func(worker.BareMetalFacts) worker.BareMetalFacts
		want                        []string
	}{
		{"ionic present needs nothing", "ubuntu", "24.04", "refuse", func(f worker.BareMetalFacts) worker.BareMetalFacts { f.HasIonic = true; return f }, nil},
		{"same-kernel package offered", "ubuntu", "24.04", "", nil, nil},
		{"same-kernel allowed by newer-kernel mode", "ubuntu", "24.04", "newer-kernel", nil, nil},
		{"same-kernel refused by the plan", "ubuntu", "24.04", "refuse", nil, []string{"bm-nic-driver-missing"}},
		{"newer kernel not allowed", "debian", "12", "", nil, []string{"bm-nic-driver-needs-newer-kernel"}},
		{"newer kernel allowed and offered", "debian", "12", "newer-kernel", nil, nil},
		{"in-kernel guest whose kernel lacks it", "rhel", "9", "", nil, []string{"bm-nic-driver-missing"}},
		{"no kernel found", "ubuntu", "24.04", "", func(f worker.BareMetalFacts) worker.BareMetalFacts { f.Kernel = ""; return f }, []string{"bm-nic-driver-missing"}},
		{"package not offered", "ubuntu", "24.04", "", func(f worker.BareMetalFacts) worker.BareMetalFacts {
			f.PackageAvailable = map[string]bool{"linux-modules-extra-6.8.0-139-generic": false}
			return f
		}, []string{"bm-driver-packages-unavailable"}},
		{"newer kernel not offered from backports", "debian", "12", "newer-kernel", func(f worker.BareMetalFacts) worker.BareMetalFacts {
			f.PackageAvailable = map[string]bool{"linux-image-amd64@backports": false}
			return f
		}, []string{"bm-driver-packages-unavailable"}},
	} {
		f := missing
		if c.facts != nil {
			f = c.facts(f)
		}
		_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan(c.system, c.version, c.mode), []string{"sdb"}, "", false, nil)
		if got := codesIn(err); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: codes %v, want %v (%v)", c.name, got, c.want, err)
		}
	}
}

func TestAfterFirstCopyAsksForTheGuestsDriverPackages(t *testing.T) {
	for system, want := range map[string]string{"ubuntu": "linux-modules-extra-{kernel}", "debian": "linux-image-amd64@backports"} {
		version := map[string]string{"ubuntu": "24.04", "debian": "12"}[system]
		c := &fakeBMChecker{facts: goodFacts()}
		checkBareMetalGuest(context.Background(), c, bmGuestPlan(system, version, "newer-kernel"), []string{"sdb"}, "", false, nil)
		if strings.Join(c.pkgs, " ") != want {
			t.Errorf("%s: asked for %v, want %s", system, c.pkgs, want)
		}
	}
	c := &fakeBMChecker{facts: goodFacts()}
	checkBareMetalGuest(context.Background(), c, bmGuestPlan("rhel", "9", ""), []string{"sdb"}, "", false, nil)
	if len(c.pkgs) != 0 {
		t.Errorf("a Red Hat guest has no package the tool adds: %v", c.pkgs)
	}
}

func TestAfterFirstCopyReportsEveryRefusalAtOnce(t *testing.T) {
	f := goodFacts()
	f.EFI = "none"
	f.FstabDevices = []string{"/dev/sda1"}
	f.HasVMD = false
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", true, nil)
	wantCodes(t, err, "bm-no-efi-partition", "bm-fstab-device-names", "bm-vmd-driver-missing")
}

func TestAfterFirstCopyPassesAReadFailureOn(t *testing.T) {
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{err: errors.New("guestfish failed")}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	if err == nil || !strings.Contains(err.Error(), "guestfish failed") || len(codesIn(err)) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestAfterFirstCopyRefusesAGuestNoRunHasBooted(t *testing.T) {
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: goodFacts()}, bmGuestPlan("sles", "15", ""), []string{"sdb"}, "", false, nil)
	if err == nil || help.CodeOf(err) != "bm-guest-not-proved" {
		t.Fatalf("%v", err)
	}
}

func TestAfterFirstCopyNamesTheDroppedSourcesAndGivesTheWorkerTheMirrors(t *testing.T) {
	f := goodFacts()
	f.HasIonic = false
	f.PackageAvailable = map[string]bool{"linux-modules-extra-6.8.0-139-generic": false}
	f.DroppedSources = []string{"evil.example", "mirror.corp.example"}
	c := &fakeBMChecker{facts: f}
	_, err := checkBareMetalGuest(context.Background(), c, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, []string{"x.example"})
	wantCodes(t, err, "bm-driver-packages-unavailable")
	for _, want := range []string{"evil.example", "mirror.corp.example", "V2V_BM_PACKAGE_MIRRORS"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q: %v", want, err)
		}
	}
	if c.src.System != "ubuntu" || len(c.src.Mirrors) != 1 || c.src.Mirrors[0] != "x.example" {
		t.Errorf("the worker was given %+v", c.src)
	}
}

func TestAfterFirstCopyGivesTheReasonWhenAptSettingsAreOverTheLimit(t *testing.T) {
	f := goodFacts()
	f.HasIonic = false
	f.PackageAvailable = map[string]bool{"linux-modules-extra-6.8.0-139-generic": false}
	f.PackagesReason = "the guest's apt settings are larger than the limit"
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	wantCodes(t, err, "bm-driver-packages-unavailable")
	if !strings.Contains(err.Error(), "larger than the limit") {
		t.Errorf("%v", err)
	}
}

func TestAfterFirstCopyRefusesAGuestWhoseNetworkToolIsNotHandled(t *testing.T) {
	f := goodFacts()
	f.NetToolWhy = "the guest uses wicked (SLES), which this fix does not write a definition for"
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	wantCodes(t, err, "bm-network-tool-unsupported")
	if !strings.Contains(err.Error(), "wicked") {
		t.Errorf("the message does not give the reason: %v", err)
	}
	f.NetToolWhy, f.NetTool = "", "netplan"
	facts, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	if err != nil || facts.NetTool != "netplan" {
		t.Fatalf("%+v %v", facts, err)
	}
}

func TestAfterFirstCopyTellsHowToFixAMirrorFileSourceThatCannotBeUsed(t *testing.T) {
	f := goodFacts()
	f.HasIonic = false
	f.PackageAvailable = map[string]bool{"linux-modules-extra-6.8.0-139-generic": false}
	f.DroppedSources = []string{"mirror+file:"}
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil)
	wantCodes(t, err, "bm-driver-packages-unavailable")
	if !strings.Contains(err.Error(), "deb line") {
		t.Errorf("message does not say a deb line is needed: %v", err)
	}
}

func convertPlan(system, version string) plan.Plan {
	p := bmGuestPlan(system, version, plan.NICSameKernel)
	p.Guest.Firmware = "bios"
	p.Target.BareMetal.BiosToUEFI = plan.BiosConvert
	return p
}

func biosFacts() worker.BareMetalFacts {
	f := goodFacts()
	f.EFI = "none"
	f.Table = "msdos"
	f.FirstStart = 1 << 20
	f.PackageAvailable = map[string]bool{"grub-efi-amd64": true, "grub-efi-amd64-signed": true, "shim-signed": true}
	return f
}

func convertCodes(t *testing.T, p plan.Plan, f worker.BareMetalFacts) []string {
	t.Helper()
	_, err := checkBareMetalGuest(context.Background(), &fakeBMChecker{facts: f}, p, []string{"sdb"}, "", false, nil)
	return codesIn(err)
}

// With biosToUefi convert, a BIOS-only disk is let through when the tool can convert it (D355, D358).
func TestAfterFirstCopyLetsAConvertibleBiosDiskThrough(t *testing.T) {
	for _, table := range []string{"msdos", "gpt"} {
		f := biosFacts()
		f.Table = table
		if got := convertCodes(t, convertPlan("ubuntu", "24.04"), f); len(got) != 0 {
			t.Errorf("%s: refused: %v", table, got)
		}
	}
	// refuse keeps its code
	p := convertPlan("ubuntu", "24.04")
	p.Target.BareMetal.BiosToUEFI = plan.BiosRefuse
	if got := convertCodes(t, p, biosFacts()); strings.Join(got, ",") != "bm-no-efi-partition" {
		t.Errorf("refuse: %v", got)
	}
}

func TestAfterFirstCopyAsksForTheUEFIPackagesWhenConverting(t *testing.T) {
	c := &fakeBMChecker{facts: biosFacts()}
	if _, err := checkBareMetalGuest(context.Background(), c, convertPlan("ubuntu", "24.04"), []string{"sdb"}, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(c.pkgs, ","), "shim-signed") || !c.src.AlwaysAsk {
		t.Errorf("packages %v, sources %+v", c.pkgs, c.src)
	}
	c = &fakeBMChecker{facts: goodFacts()}
	if _, err := checkBareMetalGuest(context.Background(), c, bmGuestPlan("ubuntu", "24.04", ""), []string{"sdb"}, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(c.pkgs, ","), "shim-signed") || c.src.AlwaysAsk {
		t.Errorf("an EFI guest was asked about the UEFI packages: %v %+v", c.pkgs, c.src)
	}
}

func TestAfterFirstCopyRefusesADiskTheConversionCannotChange(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*worker.BareMetalFacts)
		code   string
	}{
		"unknown table":          {func(f *worker.BareMetalFacts) { f.Table = "" }, "bm-uefi-table-unknown"},
		"first partition at 0":   {func(f *worker.BareMetalFacts) { f.FirstStart = 512 }, "bm-uefi-no-gap"},
		"partuuid on an mbr":     {func(f *worker.BareMetalFacts) { f.PartUUID = true }, "bm-uefi-partuuid"},
		"packages not offered":   {func(f *worker.BareMetalFacts) { f.PackageAvailable["shim-signed"] = false }, "bm-uefi-packages-unavailable"},
		"no package source kept": {func(f *worker.BareMetalFacts) { f.PackageAvailable = map[string]bool{} }, "bm-uefi-packages-unavailable"},
	} {
		f := biosFacts()
		tc.change(&f)
		if got := convertCodes(t, convertPlan("ubuntu", "24.04"), f); strings.Join(got, ",") != tc.code {
			t.Errorf("%s: %v, want %s", name, got, tc.code)
		}
	}
	// a GPT disk keeps its partition identifiers, and its first partition's place is not checked
	f := biosFacts()
	f.Table, f.PartUUID, f.FirstStart = "gpt", true, 512
	if got := convertCodes(t, convertPlan("ubuntu", "24.04"), f); len(got) != 0 {
		t.Errorf("gpt: %v", got)
	}
}

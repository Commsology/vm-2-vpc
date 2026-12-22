package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

var uefiDebs = []worker.DriverPackage{
	{Name: "grub-efi-amd64", Version: "2.12-1", File: "grub-efi-amd64_2.12-1_amd64.deb"},
	{Name: "shim-signed", Version: "1.58", File: "shim-signed_1.58_amd64.deb"},
}

// biosConvertWorld is a world whose guest boots by BIOS and whose plan says biosToUefi: convert. After the guest fixes
// the disk reads as one that boots by EFI, as it does once the boot loader is on the new partition.
func biosConvertWorld(t *testing.T) (*bmWorld, *Engine, plan.Plan) {
	t.Helper()
	w, e := newBMWorld(t)
	p := bmTestPlan()
	p.Guest.Firmware = "bios"
	p.Target.BareMetal.BiosToUEFI = plan.BiosConvert
	w.bw.facts = biosFacts()
	w.bw.uefiPkgs = uefiDebs
	booted := w.bw.facts
	booted.EFI = "fallback"
	w.bw.onFix = func() { w.bw.facts = booted }
	return w, e, p
}

// A BIOS guest is converted: its boot loader packages are fetched before switchover, the first write adds the EFI
// partition, the fixes install the packages, and the disk is read again to see that it boots by EFI (D355, D358, D359).
func TestBareMetalConvertsABiosGuestToUEFIBoot(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	rec, err := e.Move(context.Background(), p, Options{})
	if err != nil {
		t.Fatalf("move: %v (%+v)", err, rec.Outcome)
	}
	if w.count("WriteHead") != 0 || w.count("UEFIHead") != 1 {
		t.Fatalf("the first write: %v", w.calls)
	}
	if len(w.bw.fixes) != 1 || w.bw.fixes[0].UEFI == nil || len(w.bw.fixes[0].UEFI.Packages) != 2 {
		t.Fatalf("fixes %+v", w.bw.fixes)
	}
	if rec.BareMetal == nil || rec.BareMetal.UEFI == nil || len(rec.BareMetal.UEFI.Packages) != 2 {
		t.Fatalf("record %+v", rec.BareMetal)
	}
	mustBefore(t, w.world, "FetchUEFIPackages", "UEFIHead")
	mustBefore(t, w.world, "UEFIHead", "StartInPlace")
	mustBefore(t, w.world, "FixGuest", "DetachDrives")
	// the check after the first copy, the check after the fixes for the driver and the one for the boot loader
	if w.bw.checks < 2 {
		t.Fatalf("BareMetalCheck ran %d times", w.bw.checks)
	}
}

// The fetch asks for the packages the plan's system needs, and a driver fetch for a kernel with no driver does not take
// their place.
func TestBareMetalUEFIPackagesAreFetchedForTheGuestsSystem(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	if _, err := e.Move(context.Background(), p, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.bw.uefiAsked, ","); got != "grub-efi-amd64,grub-efi-amd64-signed,shim-signed" {
		t.Errorf("packages asked for: %q", got)
	}
}

// A guest that already boots by EFI is not changed, whatever the plan's firmware says (a Classic server records none).
func TestBareMetalConvertLeavesAnEFIDiskAlone(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	w.bw.facts = goodFacts()
	w.bw.onFix = nil
	if _, err := e.Move(context.Background(), p, Options{}); err != nil {
		t.Fatal(err)
	}
	if w.count("UEFIHead") != 0 || w.count("FetchUEFIPackages") != 0 || w.count("WriteHead") != 1 {
		t.Fatalf("calls %v", w.calls)
	}
	if len(w.bw.fixes) != 1 || w.bw.fixes[0].UEFI != nil {
		t.Fatalf("fixes %+v", w.bw.fixes)
	}
}

// A BIOS disk with refuse keeps the refusal of the first release, and nothing is fetched or written.
func TestBareMetalRefuseStillRefusesABiosDisk(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	p.Target.BareMetal.BiosToUEFI = plan.BiosRefuse
	_, err := e.Move(context.Background(), p, Options{})
	if got := strings.Join(codesIn(err), ","); got != "bm-no-efi-partition" {
		t.Fatalf("err %v", err)
	}
	if w.count("FetchUEFIPackages") != 0 || w.count("UEFIHead") != 0 || w.count("WriteHead") != 0 {
		t.Fatalf("calls %v", w.calls)
	}
}

func TestBareMetalConvertFailsBeforeAnyWriteWhenThePackagesCannotBeFetched(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	w.bw.uefiErr = errors.New("apt could not read the package lists")
	_, err := e.Move(context.Background(), p, Options{})
	if help.CodeOf(err) != "bm-uefi-fetch-failed" || !strings.Contains(err.Error(), "package lists") {
		t.Fatalf("err %v", err)
	}
	if w.count("UEFIHead") != 0 || w.count("StartInPlace") != 0 {
		t.Fatalf("calls %v", w.calls)
	}
}

// A converted disk that still does not boot by EFI stops the move before the server restarts.
func TestBareMetalConvertFailsWhenTheDiskStillHasNoBootLoader(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	w.bw.onFix = nil
	_, err := e.Move(context.Background(), p, Options{})
	if help.CodeOf(err) != "bm-uefi-not-bootable" {
		t.Fatalf("err %v", err)
	}
	if w.count("RestartBareMetal") != 0 {
		t.Fatalf("the server restarted: %v", w.calls)
	}
}

func TestRecordUEFIRoundTrips(t *testing.T) {
	var rec store.Record
	recordUEFI(&rec, &worker.UEFIInstall{Packages: uefiDebs})
	got := uefiFromRecord(rec)
	if got == nil || len(got.Packages) != 2 || got.Packages[1] != uefiDebs[1] {
		t.Fatalf("%+v", got)
	}
	recordUEFI(&rec, nil)
	if uefiFromRecord(rec) != nil {
		t.Error("the record was not cleared")
	}
}

// A guest that already has the boot loader packages installed has none fetched, and is still converted (#860).
func TestBareMetalConvertWithBootLoaderPackagesAlreadyInTheGuest(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	w.bw.uefiPkgs = []worker.DriverPackage{}
	rec, err := e.Move(context.Background(), p, Options{})
	if err != nil {
		t.Fatalf("move: %v (%+v)", err, rec.Outcome)
	}
	if w.count("UEFIHead") != 1 || len(w.bw.fixes) != 1 || w.bw.fixes[0].UEFI == nil || !w.bw.fixes[0].UEFI.AlreadyInstalled || len(w.bw.fixes[0].UEFI.Packages) != 0 {
		t.Fatalf("calls %v, fixes %+v", w.calls, w.bw.fixes)
	}
	if rec.BareMetal == nil || rec.BareMetal.UEFI == nil || !rec.BareMetal.UEFI.AlreadyInstalled {
		t.Fatalf("record %+v", rec.BareMetal)
	}
	if u := uefiFromRecord(rec); u == nil || !u.AlreadyInstalled {
		t.Fatalf("a resumed move would not know: %+v", u)
	}
}

// A disk whose EFI partition has the wrong type is moved as it is, and the record says so (#513).
func TestBareMetalMoveNotesAnEFIPartitionWhoseTypeIsWrong(t *testing.T) {
	w, e, p := biosConvertWorld(t)
	w.bw.facts = goodFacts()
	w.bw.facts.ESPTypeWrong = true
	w.bw.onFix = nil
	rec, err := e.Move(context.Background(), p, Options{})
	if err != nil {
		t.Fatalf("move: %v (%+v)", err, rec.Outcome)
	}
	if !strings.Contains(strings.Join(rec.Notes, "\n"), "partition type is not the EFI one") || w.count("UEFIHead") != 0 {
		t.Fatalf("notes %v, calls %v", rec.Notes, w.calls)
	}
}

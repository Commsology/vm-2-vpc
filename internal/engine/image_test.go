package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
	"github.com/neil1taylor/vm-2-vpc/internal/worker"
)

const (
	imageTestURL  = "https://s3.eu-de.example/bucket/noble.qcow2?X-Amz-Signature=SECRETSIG123&X-Amz-Expires=3600"
	imageTestBare = "https://s3.eu-de.example/bucket/noble.qcow2"
)

// imageTestPlan is the OVA test plan as one disk image: one disk, the boot disk.
func imageTestPlan() plan.Plan {
	p := ovaTestPlan()
	p.Kind = plan.SourceImage
	p.OVA = nil
	p.Image = &plan.OVA{URL: imageTestURL, SHA256: strings.Repeat("ab", 32), TotalFileBytes: 600 << 20, Format: "qcow2", VirtualBytes: 30 * gib}
	p.Disks = p.Disks[:1]
	p.Disks[0].Name = "noble.qcow2"
	return p
}

func TestAnImageMoveFetchesOneDiskNamingItsFormatThenConverts(t *testing.T) {
	w, ow, e := newOVAWorld(t)
	rec, err := e.Move(context.Background(), imageTestPlan(), Options{ID: "i1"})
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, w.calls)
	}
	if got := strings.Join(stepNames(rec), " "); got != strings.Join(ovaSteps11, " ") {
		t.Fatalf("steps %s", got)
	}
	for _, call := range []string{"Describe", "Prepare", "Finish", "PowerOn", "HostAddresses", "Upload", "StartReader", "Forward"} {
		if w.count(call) != 0 {
			t.Errorf("an image move has no source and no reader, but %s was called", call)
		}
	}
	f := ow.fetched()
	if len(f) != 1 || len(f[0].Disks) != 1 || f[0].Format != "qcow2" || f[0].VirtualBytes != 30*gib || f[0].URL != imageTestURL || f[0].SHA256 != strings.Repeat("ab", 32) {
		t.Fatalf("fetches %+v", f)
	}
	if len(rec.Passes) != 1 || rec.Passes[0].Disk != "noble.qcow2" {
		t.Fatalf("passes %+v", rec.Passes)
	}
	if left := w.vpc.leftovers(); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestAVHDImageIsFetchedAsQemuNamesIt(t *testing.T) {
	_, ow, e := newOVAWorld(t)
	p := imageTestPlan()
	p.Image.Format = "vhd"
	if _, err := e.Move(context.Background(), p, Options{ID: "i1"}); err != nil {
		t.Fatal(err)
	}
	if f := ow.fetched(); len(f) != 1 || f[0].Format != "vpc" {
		t.Fatalf("fetches %+v", f)
	}
}

func TestAnImageLinkThatTheCheckRefusesFailsStepOneAndItsQueryIsInNoRecord(t *testing.T) {
	w, ow, e := newOVAWorld(t)
	ow.statuses = nil
	e.d.ResolveOVA = func(ctx context.Context, rawURL string) (string, error) {
		return "", help.Errorf("ova-url-refused", "https://s3.eu-de.example/bucket/noble.qcow2 for "+rawURL)
	}
	rec, err := e.Move(context.Background(), imageTestPlan(), Options{ID: "i1"})
	if err == nil {
		t.Fatal("the move was not refused")
	}
	for _, s := range rec.Steps {
		assertNoQuery(t, "step "+s.Name, s.Err)
	}
	assertNoQuery(t, "the outcome", rec.Outcome.Error)
	if w.count("CreateWorker") != 0 && len(ow.fetched()) != 0 {
		t.Fatal("something was fetched")
	}
}

func TestACurlErrorThatEchoesAnImageLinkIsRedactedInRecordsAndLogs(t *testing.T) {
	_, ow, e := newOVAWorld(t)
	ow.statuses = []worker.OVAStatus{{Done: true, ExitCode: 4, Tail: "curl: (22) The requested URL returned error: 403 for " + imageTestURL}}
	var logs []string
	rec, err := e.Move(context.Background(), imageTestPlan(), Options{ID: "i1", Log: func(l string) { logs = append(logs, l) }})
	if help.CodeOf(err) != "ova-download-failed" {
		t.Fatalf("err %v", err)
	}
	assertNoQuery(t, "the returned error", err.Error())
	assertNoQuery(t, "the outcome", rec.Outcome.Error)
	assertNoQuery(t, "the log", strings.Join(logs, "\n"))
	if !strings.Contains(rec.Outcome.Error, imageTestBare) {
		t.Fatalf("the error should still name the file: %s", rec.Outcome.Error)
	}
}

func TestAnImageMoveOntoBareMetalWritesTheDriveWholeAndKeepsTheServer(t *testing.T) {
	w, ow, e := newBMOVAWorld(t)
	p := bmOVAPlan()
	p.Kind = plan.SourceImage
	p.OVA = nil
	p.Image = &plan.OVA{URL: imageTestURL, TotalFileBytes: 600 << 20, Format: "raw", VirtualBytes: 30 * gib}
	p.Disks = p.Disks[:1]
	p.Disks[0].Name = "noble.img"
	p.Target.BareMetal.Disks = p.Target.BareMetal.Disks[:1]
	p.Target.BareMetal.Disks[0].Disk = "noble.img"
	rec, err := e.Move(context.Background(), p, Options{})
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, w.calls)
	}
	if got := strings.Join(stepNames(rec), " "); got != bmOVAStepNames {
		t.Fatalf("steps %q", got)
	}
	f := ow.fetched()
	if len(f) != 1 || !f[0].WholeDrive || f[0].Format != "raw" || len(f[0].Disks) != 1 || f[0].Disks[0].Device != "bmd0" {
		t.Fatalf("fetches %+v", f)
	}
}

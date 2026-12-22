package plan

import (
	"strings"
	"testing"
)

// The Classic API does not report a server's firmware (#860): every Classic plan says it could not read it and what the
// move assumes.
func TestClassicPlanSaysItCouldNotReadTheFirmwareAndWhatItAssumes(t *testing.T) {
	for _, src := range []string{SourceClassicVSI, SourceClassicBM} {
		p := goodClassicPlan(src)
		var got string
		for _, w := range p.Warnings() {
			if w.Code == "plan-classic-firmware-assumed" {
				got = w.Message
			}
		}
		if got == "" {
			t.Errorf("%s: no firmware warning", src)
			continue
		}
		for _, want := range []string{p.Classic.Hostname, "does not report", "records BIOS", "target.bareMetal.biosToUefi", "EFI system partition", "left as it is"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in %q", src, want, got)
			}
		}
	}
}

// A plan that is not from Classic carries no such warning.
func TestAPlanNotFromClassicHasNoFirmwareAssumption(t *testing.T) {
	p := goodClassicPlan(SourceClassicVSI)
	p.Classic = nil
	for _, w := range p.Warnings() {
		if w.Code == "plan-classic-firmware-assumed" {
			t.Errorf("warned: %s", w.Message)
		}
	}
}

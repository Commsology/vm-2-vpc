package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func TestStartOVAFetchOfAnImageSendsItsFormatAndSize(t *testing.T) {
	s, r := newSession(func(string) (string, error) { return "started\n", nil })
	f := ovaFetch()
	f.Format, f.VirtualBytes = "vpc", 10<<30
	f.Disks = f.Disks[:1]
	if err := s.StartOVAFetch(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	script := r.scripts[len(r.scripts)-1]
	if !strings.Contains(script, "FORMAT='vpc'") && !strings.Contains(script, `FORMAT="vpc"`) && !strings.Contains(script, "FORMAT=vpc") {
		t.Fatalf("the format was not sent:\n%s", script[:300])
	}
	if !strings.Contains(script, "10737418240") {
		t.Fatalf("the virtual size was not sent:\n%s", script[:400])
	}
}

func TestStartOVAFetchOfAnImageRefusesWhatTheScriptWould(t *testing.T) {
	s, _ := newSession(func(string) (string, error) { return "started\n", nil })
	for name, edit := range map[string]func(*OVAFetch){
		"format not known":  func(f *OVAFetch) { f.Format = "iso" },
		"no size":           func(f *OVAFetch) { f.VirtualBytes = 0 },
		"more than one":     func(f *OVAFetch) { f.Disks = append(f.Disks, OVADisk{Device: "vdc", File: "b.img"}) },
		"format with space": func(f *OVAFetch) { f.Format = "qcow2 -x" },
	} {
		f := ovaFetch()
		f.Format, f.VirtualBytes = "qcow2", 1<<30
		f.Disks = f.Disks[:1]
		edit(&f)
		if err := s.StartOVAFetch(context.Background(), f); err == nil {
			t.Errorf("%s: no refusal", name)
		}
	}
}

func TestOVAStatusExitCodesOfAnImageFetch(t *testing.T) {
	for out, code := range map[string]string{
		"exit 11\nlog the image is 900 bytes by qemu-img and 800 bytes by the plan\n":       "image-size-differs",
		"exit 12\nlog the image is not one the worker will take: it names a backing file\n": "image-unsafe",
	} {
		s, _ := newSession(func(string) (string, error) { return out, nil })
		st, _ := s.OVAStatus(context.Background())
		if help.CodeOf(st.Err()) != code {
			t.Errorf("%q: got %v", out, st.Err())
		}
	}
}

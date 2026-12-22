package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

const imageSigned = "https://s3.eu-de.example/bucket/noble.qcow2?X-Amz-Signature=SECRET123"

func TestPlanSourceImageSendsItsFieldsAndKeepsTheLinkInTheFileOnly(t *testing.T) {
	h := newHarness(t)
	shown := plan.Plan{Kind: plan.SourceImage, Mode: plan.ModeCold, VM: plan.Source{Name: "noble"}, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/noble.qcow2", Format: "qcow2"},
		Target: plan.Target{Region: "eu-de", Name: "noble"}}
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != plan.SourceImage || req.Image != imageSigned || req.ImageFormat != "qcow2" ||
			req.SHA256 != strings.Repeat("ab", 32) || req.IP != "10.1.0.20" || req.Subnet != "sn-1" || req.Profile != "bx2-2x8" || req.Firmware != "efi" ||
			req.StockImage != "ibm-ubuntu-24-04-3-minimal-amd64-2" || req.OVA != "" {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: shown})
	})
	args := []string{"plan", "--source", "image", "--image", imageSigned, "--image-format", "qcow2", "--sha256", strings.Repeat("ab", 32), "--ip", "10.1.0.20",
		"--subnet", "sn-1", "--profile", "bx2-2x8", "--firmware", "efi", "--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2"}
	out := filepath.Join(h.dir, "image.yaml")
	code, text := h.runRaw(append(args, "-o", out)...)
	if code != 0 || strings.Contains(text, "SECRET123") {
		t.Fatalf("exit %d: %s", code, text)
	}
	if got, err := plan.Load(out); err != nil || got.Image == nil || got.Image.URL != imageSigned {
		t.Fatalf("the plan file must keep the link: %+v %v", got.Image, err)
	}
	code, text = h.runRaw(append(args, "-o", "-")...)
	if code != 0 || strings.Contains(text, "SECRET123") || !strings.Contains(text, "ova-url-shown-without-query") || !strings.Contains(text, "noble.qcow2") {
		t.Fatalf("exit %d: %s", code, text)
	}
}

func TestPlanImageOptionsAreRefusedOnTheOtherSourcesAndOtherOptionsOnAnImage(t *testing.T) {
	h := newHarness(t)
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"image on vsphere": {[]string{"plan", "--vm", "app01", "--subnet", "sn-1", "--image", imageSigned}, "plan-image-option-needs-image"},
		"format on ova":    {[]string{"plan", "--source", "ova", "--ova", ovaSigned, "--subnet", "sn-1", "--ip", "10.1.0.20", "--image-format", "raw"}, "plan-image-option-needs-image"},
		"ova on image":     {[]string{"plan", "--source", "image", "--image", imageSigned, "--ova", ovaSigned, "--subnet", "sn-1", "--ip", "10.1.0.20"}, "plan-ova-option-needs-ova"},
		"vm on image":      {[]string{"plan", "--source", "image", "--image", imageSigned, "--vm", "x", "--subnet", "sn-1", "--ip", "10.1.0.20"}, "plan-image-takes-no-option"},
		"warm on image":    {[]string{"plan", "--source", "image", "--image", imageSigned, "--warm", "--subnet", "sn-1", "--ip", "10.1.0.20"}, "plan-image-takes-no-option"},
	} {
		code, out := h.run(tc.args...)
		if code != 2 || !strings.Contains(out, tc.code) || strings.Contains(out, "SECRET123") {
			t.Errorf("%s: exit %d: %s", name, code, out)
		}
	}
	for _, args := range [][]string{
		{"plan", "--source", "image", "--subnet", "sn-1", "--ip", "10.1.0.20"},
		{"plan", "--source", "image", "--image", imageSigned, "--ip", "10.1.0.20"},
	} {
		if code, out := h.run(args...); code == 0 || !strings.Contains(out, "cli-flag-missing") {
			t.Errorf("%v: exit %d: %s", args, code, out)
		}
	}
}

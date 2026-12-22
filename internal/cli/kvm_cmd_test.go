package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

const kvmDomainText = "<domain><name>g1</name><memory>1048576</memory><vcpu>1</vcpu><devices></devices></domain>"

func TestPlanSourceLibvirtSendsTheDescriptionAndKeepsTheLinkInTheFileOnly(t *testing.T) {
	h := newHarness(t)
	cfg := filepath.Join(h.dir, "g1.xml")
	if err := os.WriteFile(cfg, []byte(kvmDomainText), 0o600); err != nil {
		t.Fatal(err)
	}
	shown := plan.Plan{Kind: plan.SourceImage, Mode: plan.ModeCold, VM: plan.Source{Name: "g1"}, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/noble.qcow2", Format: "qcow2"},
		Target: plan.Target{Region: "eu-de", Name: "g1"}}
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != "libvirt" || req.Image != imageSigned || req.KVMConfig != kvmDomainText ||
			req.KVMHost != "" || req.IP != "10.1.0.20" || req.StockImage != "ibm-ubuntu-24-04-3-minimal-amd64-2" {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: shown})
	})
	args := []string{"plan", "--source", "libvirt", "--kvm-config", cfg, "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
		"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2"}
	out := filepath.Join(h.dir, "kvm.yaml")
	code, text := h.runRaw(append(args, "-o", out)...)
	if code != 0 || strings.Contains(text, "SECRET123") {
		t.Fatalf("exit %d: %s", code, text)
	}
	if got, err := plan.Load(out); err != nil || got.Image == nil || got.Image.URL != imageSigned {
		t.Fatalf("the plan file must keep the link: %+v %v", got.Image, err)
	}
	if code, text = h.runRaw(append(args, "-o", "-")...); code != 0 || strings.Contains(text, "SECRET123") {
		t.Fatalf("exit %d: %s", code, text)
	}
}

func TestPlanSourceProxmoxOverSSHSendsTheHostAndTheVM(t *testing.T) {
	h := newHarness(t)
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != "proxmox" || req.KVMHost != "root@pve.example" || req.VM != "100" || !req.StopSource || req.KVMConfig != "" {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: plan.Plan{Kind: plan.SourceImage, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/noble.qcow2"}}})
	})
	code, text := h.runRaw("plan", "--source", "proxmox", "--kvm-host", "root@pve.example", "--vm", "100", "--stop-source", "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
		"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2", "-o", filepath.Join(h.dir, "p.yaml"))
	if code != 0 || strings.Contains(text, "SECRET123") {
		t.Fatalf("exit %d: %s", code, text)
	}
}

func TestPlanKVMOptionsAreRefusedElsewhereAndTheGuestsOwnFactsAreNotAskedFor(t *testing.T) {
	h := newHarness(t)
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"host on vsphere":     {[]string{"plan", "--vm", "app01", "--subnet", "sn-1", "--kvm-host", "u@h"}, "plan-kvm-option-needs-kvm"},
		"config on image":     {[]string{"plan", "--source", "image", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20", "--kvm-config", "x"}, "plan-kvm-option-needs-kvm"},
		"firmware on libvirt": {[]string{"plan", "--source", "libvirt", "--kvm-config", "x", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20", "--firmware", "efi"}, "plan-kvm-takes-no-option"},
		"format on libvirt":   {[]string{"plan", "--source", "libvirt", "--kvm-config", "x", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20", "--image-format", "raw"}, "plan-kvm-takes-no-option"},
		"warm on proxmox":     {[]string{"plan", "--source", "proxmox", "--kvm-config", "x", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20", "--warm"}, "plan-kvm-takes-no-option"},
	} {
		code, out := h.run(tc.args...)
		if code != 2 || !strings.Contains(out, tc.code) || strings.Contains(out, "SECRET123") {
			t.Errorf("%s: exit %d: %s", name, code, out)
		}
	}
	for _, args := range [][]string{
		{"plan", "--source", "libvirt", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20"},
		{"plan", "--source", "libvirt", "--kvm-host", "u@h", "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20"},
		{"plan", "--source", "proxmox", "--kvm-config", "x", "--subnet", "sn-1", "--ip", "10.1.0.20"},
	} {
		if code, out := h.run(args...); code == 0 {
			t.Errorf("%v: exit %d: %s", args, code, out)
		}
	}
}

func TestPlanKVMConfigFileThatIsMissingIsRefusedBeforeAnythingIsSent(t *testing.T) {
	h := newHarness(t)
	h.remote(func(http.ResponseWriter, *http.Request) { t.Error("sent") })
	code, out := h.run("plan", "--source", "libvirt", "--kvm-config", filepath.Join(h.dir, "nope.xml"), "--image", imageSigned, "--subnet", "sn-1", "--ip", "10.1.0.20")
	if code == 0 || strings.Contains(out, "SECRET123") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestPlanSourceVirtualBoxXenAndXenServerSendTheHostAndTheGuest(t *testing.T) {
	for source, vm := range map[string]string{"virtualbox": "vboxguest1", "xen": "xenguest1", "xenserver": "6b9b7a1e-1c2d-4e3f-8a9b-0c1d2e3f4a5b"} {
		h := newHarness(t)
		h.remote(func(w http.ResponseWriter, r *http.Request) {
			var req moves.ProposeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != source || req.KVMHost != "ubuntu@hv.example" || req.VM != vm || req.KVMConfig != "" {
				t.Errorf("%s: %v %+v", source, err, req)
			}
			jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: plan.Plan{Kind: plan.SourceImage, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/disk.qcow2"}}})
		})
		code, text := h.runRaw("plan", "--source", source, "--kvm-host", "ubuntu@hv.example", "--vm", vm, "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
			"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2", "-o", filepath.Join(h.dir, source+".yaml"))
		if code != 0 || strings.Contains(text, "SECRET123") {
			t.Fatalf("%s: exit %d: %s", source, code, text)
		}
	}
}

func TestPlanVirtualBoxXenAndXenServerTakeNoFirmware(t *testing.T) {
	h := newHarness(t)
	for _, source := range []string{"virtualbox", "xen", "xenserver"} {
		code, text := h.run("plan", "--source", source, "--kvm-config", "x", "--firmware", "efi", "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1")
		if code != 2 || !strings.Contains(text, "plan-kvm-takes-no-option") {
			t.Errorf("%s: exit %d: %s", source, code, text)
		}
	}
}

func TestPlanImageFormatIsAcceptedWhereTheDescriptionGivesNone(t *testing.T) {
	for _, source := range []string{"virtualbox", "xenserver"} {
		h := newHarness(t)
		cfg := filepath.Join(h.dir, source+".txt")
		if err := os.WriteFile(cfg, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.remote(func(w http.ResponseWriter, r *http.Request) {
			var req moves.ProposeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ImageFormat != "raw" {
				t.Errorf("%s: %v %+v", source, err, req)
			}
			jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: plan.Plan{Kind: plan.SourceImage, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/disk.raw"}}})
		})
		code, text := h.runRaw("plan", "--source", source, "--kvm-config", cfg, "--image-format", "raw", "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
			"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2", "-o", filepath.Join(h.dir, source+".yaml"))
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", source, code, text)
		}
	}
}

func TestPlanSourcePhysicalSendsTheHostWithNoGuestNameOrDescriptionFile(t *testing.T) {
	h := newHarness(t)
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != "physical" || req.KVMHost != "v2v@boot.example" || req.VM != "" || req.BootDisk != "sda" || req.KVMConfig != "" {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: plan.Plan{Kind: plan.SourceImage, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/disk.raw"}}})
	})
	code, text := h.runRaw("plan", "--source", "physical", "--kvm-host", "v2v@boot.example", "--boot-disk", "sda", "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
		"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2", "-o", filepath.Join(h.dir, "p.yaml"))
	if code != 0 || strings.Contains(text, "SECRET123") {
		t.Fatalf("exit %d: %s", code, text)
	}
}

func TestPlanSourcePhysicalSendsTheSavedDescription(t *testing.T) {
	h := newHarness(t)
	cfg := filepath.Join(h.dir, "machine.json")
	if err := os.WriteFile(cfg, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.remote(func(w http.ResponseWriter, r *http.Request) {
		var req moves.ProposeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source != "physical" || req.KVMConfig != `{"version":1}` {
			t.Errorf("%v %+v", err, req)
		}
		jsonAnswer(w, 201, store.SavedPlan{ID: "p1", Plan: plan.Plan{Kind: plan.SourceImage, Image: &plan.OVA{URL: "https://s3.eu-de.example/bucket/disk.raw"}}})
	})
	code, text := h.runRaw("plan", "--source", "physical", "--kvm-config", cfg, "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1",
		"--stock-image", "ibm-ubuntu-24-04-3-minimal-amd64-2", "-o", filepath.Join(h.dir, "p.yaml"))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, text)
	}
}

func TestPlanPhysicalTakesNoGuestNameStopOrFirmware(t *testing.T) {
	h := newHarness(t)
	for _, extra := range [][]string{{"--vm", "x"}, {"--stop-source"}, {"--allow-turn-off"}, {"--firmware", "efi"}, {"--image-format", "raw"}, {"--warm"}} {
		args := append([]string{"plan", "--source", "physical", "--kvm-host", "v2v@boot.example", "--image", imageSigned, "--ip", "10.1.0.20", "--subnet", "sn-1"}, extra...)
		code, text := h.run(args...)
		if code != 2 || !strings.Contains(text, "plan-physical-takes-no-option") {
			t.Errorf("%v: exit %d: %s", extra, code, text)
		}
	}
}

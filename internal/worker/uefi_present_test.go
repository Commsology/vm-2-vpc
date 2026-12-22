package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var uefiNames = []string{"grub-efi-amd64", "grub-efi-amd64-signed", "shim-signed"}

// A fetch that found every boot loader package already installed (#860) gives no package, and is not an error; a fetch
// that gave no package and did not say so is one.
func TestParseUEFIFetchAcceptsPackagesTheGuestAlreadyHas(t *testing.T) {
	t.Parallel()
	got, err := parseUEFIFetch("present grub-efi-amd64\npresent grub-efi-amd64-signed\npresent shim-signed\n", uefiNames)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	for name, out := range map[string]string{
		"nothing":        "",
		"one short":      "present grub-efi-amd64\npresent shim-signed\n",
		"another name":   "present grub-efi-amd64\npresent grub-efi-amd64-signed\npresent evil\n",
		"failed":         "fetch-failed apt found nothing to add\n",
		"present+failed": "present grub-efi-amd64\nfetch-failed x\n",
	} {
		if _, err := parseUEFIFetch(out, uefiNames); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	got, err = parseUEFIFetch("deb "+grubDeb+" grub-efi-amd64 2.12-1ubuntu7\n", uefiNames)
	if err != nil || len(got) != 1 {
		t.Errorf("fetched packages: %v, %v", got, err)
	}
}

func TestFixGuestRunsTheBootLoaderStepWhenTheGuestAlreadyHasThePackages(t *testing.T) {
	t.Parallel()
	s, r := newSession(func(string) (string, error) { return "VVR_BM_UEFI=installed\n", nil })
	if _, err := s.FixGuest(context.Background(), "vdb", GuestFix{BareMetal: true, UEFI: &UEFIInstall{AlreadyInstalled: true}}); err != nil {
		t.Fatal(err)
	}
	bin, argsFile := fakeVirtCustomize(t)
	writeStub(filepath.Join(bin, "virt-cat"), []byte("#!/bin/sh\nfor a; do last=$a; done\ncase \"$last\" in */bm-uefi.result) echo VVR_BM_UEFI=installed ;; *) exit 1 ;; esac\n"), 0o755)
	cmd := exec.Command("bash", "-c", r.last())
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "V2V_NET_DIR="+t.TempDir()+"/net", "V2V_UEFI_DIR="+driverCache(t))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, _ := os.ReadFile(argsFile)
	args := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	inst := indexOf(args, "UEFI_PRESENT=1 sh /tmp/vvr-bm-uefi.sh")
	fix := indexOf(args, "BARE_METAL=1 RESET_REGISTRATION='' sh /tmp/vvr-guest-fix.sh")
	umount := indexOf(args, "umount /boot/efi || true")
	if inst < 0 || fix < 0 || umount < fix || inst > fix {
		t.Errorf("install %d, guest fixes %d, unmount %d: %v", inst, fix, umount, args)
	}
	for _, a := range args {
		if strings.Contains(a, "/var/cache/v2v-bm-uefi/") && strings.Contains(a, ".deb") {
			t.Errorf("a package was uploaded: %s", a)
		}
	}
}

func TestUEFIInstallWithPackagesAlreadyInGuestInstallsNothingAndKeepsGoing(t *testing.T) {
	t.Parallel()
	have := "FAKE_INSTALLED=grub-efi-amd64=installed\ngrub-efi-amd64-signed=installed\nshim-signed=installed"
	root := uefiGuest(t, nil)
	if err := os.RemoveAll(filepath.Join(root, "var/cache/v2v-bm-uefi")); err != nil {
		t.Fatal(err)
	}
	res, calls := runUEFIInstall(t, root, have, "UEFI_PRESENT=1")
	if res != "VVR_BM_UEFI=installed" {
		t.Fatalf("%q\n%s", res, calls)
	}
	if strings.Contains(calls, "dpkg --refuse-downgrade -i") {
		t.Errorf("dpkg installed something:\n%s", calls)
	}
	if !strings.Contains(calls, "grub-install --target=x86_64-efi") || !strings.Contains(calls, "update-grub") || !strings.Contains(bmFile(root, "etc/fstab"), "/boot/efi vfat") {
		t.Errorf("the loader was not put on the EFI partition:\n%s", calls)
	}
	for name, tc := range map[string][]string{
		"one not installed":  {"FAKE_INSTALLED=grub-efi-amd64=installed\nshim-signed=installed", "UEFI_PRESENT=1"},
		"removed, config":    {"FAKE_INSTALLED=grub-efi-amd64=installed\ngrub-efi-amd64-signed=installed\nshim-signed=config-files", "UEFI_PRESENT=1"},
		"not told to expect": {have},
	} {
		r := uefiGuest(t, nil)
		os.RemoveAll(filepath.Join(r, "var/cache/v2v-bm-uefi"))
		res, _ := runUEFIInstall(t, r, tc...)
		if !strings.HasPrefix(res, "VVR_BM_UEFI=failed:") {
			t.Errorf("%s: %q", name, res)
		}
	}
}

func TestUEFIEnvAcceptsNoPackageOnlyWhenTheGuestHasThemAll(t *testing.T) {
	t.Parallel()
	env, err := uefiEnv(UEFIInstall{AlreadyInstalled: true})
	if err != nil || env["UEFI_PRESENT"] != "1" || env["UEFI_FILES"] != "" || env["UEFI_SCRIPT"] == "" {
		t.Fatalf("%v %v", env, err)
	}
	if _, err := uefiEnv(UEFIInstall{}); err == nil {
		t.Error("an empty step was accepted")
	}
	if _, err := uefiEnv(UEFIInstall{AlreadyInstalled: true, Packages: []DriverPackage{{Name: "x", Version: "1", File: grubDeb}}}); err == nil {
		t.Error("packages with already-installed were accepted")
	}
}

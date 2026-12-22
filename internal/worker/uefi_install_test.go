package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const uefiResult = "var/lib/v2v/bm-uefi.result"

const (
	grubDeb  = "grub-efi-amd64_2.12-1ubuntu7_amd64.deb"
	shim2Deb = "shim-signed_1.58+15.8-0ubuntu1_amd64.deb"
)

// uefiTools adds the tools the conversion script calls to the fake dpkg set: blkid answers a partition's type and UUID from
// FAKE_ESP_DEV, mount and mountpoint keep a marker file, and grub-install writes a shim and GRUB under the EFI folder as
// grub-install with a signed shim does.
func uefiTools(t *testing.T) (bin, log string) {
	t.Helper()
	bin, log = installTools(t)
	for n, body := range map[string]string{
		"blkid": `#!/bin/sh
echo "blkid $*" >> "$FAKE_LOG"
for a; do last=$a; done
[ "$last" = "$FAKE_ESP_DEV" ] || exit 2
case "$*" in *PART_ENTRY_TYPE*) echo C12A7328-F81F-11D2-BA4B-00A0C93EC93B ;; *UUID*) echo ABCD-1234 ;; esac
`,
		"debconf-set-selections": "#!/bin/sh\necho \"debconf $(cat)\" >> \"$FAKE_LOG\"\n",
		"mountpoint":             "#!/bin/sh\n[ -e \"$MOUNTED\" ]\n",
		"mount":                  "#!/bin/sh\necho \"mount $*\" >> \"$FAKE_LOG\"\n[ -z \"$FAKE_MOUNT_FAIL\" ] || exit 1\n: > \"$MOUNTED\"\n",
		"grub-install": `#!/bin/sh
echo "grub-install $*" >> "$FAKE_LOG"
[ -z "$FAKE_GRUB_FAIL" ] || { echo "grub-install: error: $FAKE_GRUB_FAIL" >&2; exit 1; }
[ -e "$MOUNTED" ] || { echo "grub-install: the EFI partition is not mounted" >&2; exit 1; }
id=
for a; do case "$a" in --bootloader-id=*) id=${a#*=} ;; esac; done
mkdir -p "$ROOT/boot/efi/EFI/$id"
echo shim > "$ROOT/boot/efi/EFI/$id/shimx64.efi"
echo grub > "$ROOT/boot/efi/EFI/$id/grubx64.efi"
`,
	} {
		if err := writeStub(filepath.Join(bin, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin, log
}

func uefiGuest(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	debs := map[string]string{
		grubDeb:  "usr/sbin/grub-install g\n",
		shim2Deb: "usr/lib/shim/shimx64.efi.signed s\n",
	}
	for n, c := range debs {
		writeFile(t, root, "var/cache/v2v-bm-uefi/"+n, c)
	}
	writeFile(t, root, "etc/fstab", "UUID=1111 / ext4 defaults 0 1\n")
	writeFile(t, root, "etc/os-release", "NAME=\"Ubuntu\"\nID=ubuntu\n")
	for p, c := range files {
		writeFile(t, root, p, c)
	}
	return root
}

func runUEFIInstall(t *testing.T, root string, env ...string) (result, calls string) {
	t.Helper()
	bin, log := uefiTools(t)
	script, err := scripts.ReadFile("scripts/bm-uefi-install.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", string(script))
	cmd.Env = append(append(os.Environ(), "ROOT="+root, "PATH="+bin+":/usr/bin:/bin", "FAKE_LOG="+log, "ESP_DEV=/dev/sda15", "FAKE_ESP_DEV=/dev/sda15", "FAKE_DPKG_NEEDS_ESP=1",
		"MOUNTED="+filepath.Join(t.TempDir(), "mounted")), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	return strings.TrimSpace(readOr(filepath.Join(root, uefiResult))), readOr(log)
}

func TestUEFIInstallPutsGRUBAndShimOnTheEFIPartitionAndInTheFileSystemTable(t *testing.T) {
	t.Parallel()
	root := uefiGuest(t, nil)
	res, calls := runUEFIInstall(t, root)
	if res != "VVR_BM_UEFI=installed" {
		t.Fatalf("result %q\n%s", res, calls)
	}
	if strings.Count(calls, "dpkg ") != 1 || !strings.Contains(calls, "dpkg --refuse-downgrade -i ") || !strings.Contains(calls, grubDeb) || !strings.Contains(calls, shim2Deb) {
		t.Errorf("the packages go in one dpkg call:\n%s", calls)
	}
	if !strings.Contains(calls, "grub-install --target=x86_64-efi --efi-directory="+root+"/boot/efi --bootloader-id=ubuntu --no-nvram") {
		t.Errorf("grub-install:\n%s", calls)
	}
	if strings.Index(calls, "mount ") < 0 || strings.Index(calls, "mount ") > strings.Index(calls, "dpkg --refuse-downgrade -i") {
		t.Errorf("the EFI partition must be mounted before the packages are installed, because the signed GRUB package's post-install script needs /boot/efi:\n%s", calls)
	}
	if strings.Index(calls, "mount ") < 0 || strings.Index(calls, "mount ") > strings.Index(calls, "grub-install") {
		t.Errorf("the EFI partition must be mounted before grub-install:\n%s", calls)
	}
	if !strings.Contains(bmFile(root, "etc/fstab"), "UUID=ABCD-1234 /boot/efi vfat umask=0077 0 1\n") {
		t.Errorf("fstab:\n%s", bmFile(root, "etc/fstab"))
	}
	if !strings.Contains(calls, "update-grub") {
		t.Errorf("grub.cfg was not made again:\n%s", calls)
	}
	if fileExists(root, "var/cache/v2v-bm-uefi/"+grubDeb) {
		t.Error("the uploaded packages were left in the guest")
	}
}

func TestUEFIInstallRemovesTheBIOSPackageThatConflictsAndKeepsAnExistingFstabLine(t *testing.T) {
	t.Parallel()
	root := uefiGuest(t, map[string]string{"etc/fstab": "UUID=1111 / ext4 defaults 0 1\nUUID=ABCD-1234 /boot/efi vfat umask=0077 0 1\n"})
	res, calls := runUEFIInstall(t, root, "FAKE_INSTALLED=grub-pc=2.12-1ubuntu7")
	if res != "VVR_BM_UEFI=installed" {
		t.Fatalf("%q\n%s", res, calls)
	}
	rm, inst := strings.Index(calls, "dpkg --remove --force-depends grub-pc"), strings.Index(calls, "dpkg --refuse-downgrade -i")
	if rm < 0 || inst < rm {
		t.Errorf("grub-pc must go before the EFI packages come in:\n%s", calls)
	}
	if strings.Count(bmFile(root, "etc/fstab"), "/boot/efi") != 1 {
		t.Errorf("a second /boot/efi line was added:\n%s", bmFile(root, "etc/fstab"))
	}
}

func TestUEFIInstallRemovesTheHelperThatNeedsTheBIOSPackageSoAptStaysUsable(t *testing.T) {
	t.Parallel()
	root := uefiGuest(t, nil)
	res, calls := runUEFIInstall(t, root, "FAKE_INSTALLED=grub-pc=2.06-2ubuntu7.2\ngrub-gfxpayload-lists=0.7")
	if res != "VVR_BM_UEFI=installed" {
		t.Fatalf("%q\n%s", res, calls)
	}
	// grub-gfxpayload-lists depends on grub-pc only; left behind it makes dpkg report a broken dependency and apt refuses every
	// install and upgrade on the converted guest (P-508, second run).
	if !strings.Contains(calls, "dpkg --remove grub-gfxpayload-lists") {
		t.Errorf("grub-gfxpayload-lists was left installed without grub-pc:\n%s", calls)
	}
}

func TestUEFIInstallPointsGRUBsInstallDeviceAtTheEFIPartitionBeforeThePackagesGoIn(t *testing.T) {
	t.Parallel()
	root := uefiGuest(t, nil)
	res, calls := runUEFIInstall(t, root)
	if res != "VVR_BM_UEFI=installed" {
		t.Fatalf("%q\n%s", res, calls)
	}
	// Without it the post-install script of grub-efi-amd64-signed keeps the disk path of the build appliance
	// (/dev/disk/by-id/scsi-0QEMU...), which does not exist on the server, so every later grub upgrade fails (P-508, second run).
	want := "debconf grub-efi-amd64 grub-efi/install_devices multiselect /dev/disk/by-uuid/ABCD-1234"
	i := strings.Index(calls, want)
	if i < 0 || i > strings.Index(calls, "dpkg --refuse-downgrade -i") {
		t.Errorf("the install device was not set by UUID before the packages went in:\n%s", calls)
	}
}

func TestUEFIInstallFailsClearly(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		root func() string
		env  []string
		want string
	}{
		"no packages":       {func() string { return t.TempDir() }, nil, "no package was uploaded"},
		"dpkg fails":        {func() string { return uefiGuest(t, nil) }, []string{"FAKE_DPKG_FAIL=bad archive"}, "dpkg could not install"},
		"no EFI partition":  {func() string { return uefiGuest(t, nil) }, []string{"ESP_DEV=", "FAKE_ESP_DEV=/dev/none"}, "no EFI system partition"},
		"mount fails":       {func() string { return uefiGuest(t, nil) }, []string{"FAKE_MOUNT_FAIL=1"}, "could not be mounted"},
		"grub-install fail": {func() string { return uefiGuest(t, nil) }, []string{"FAKE_GRUB_FAIL=no such file"}, "grub-install failed"},
		"guest is newer":    {func() string { return uefiGuest(t, nil) }, []string{"FAKE_INSTALLED=shim-signed=2:1"}, "newer"},
	} {
		res, _ := runUEFIInstall(t, tc.root(), tc.env...)
		if !strings.HasPrefix(res, "VVR_BM_UEFI=failed:") || !strings.Contains(res, tc.want) {
			t.Errorf("%s: %q, want a failure with %q", name, res, tc.want)
		}
	}
}

func TestUEFIInstallScriptPassesShellcheck(t *testing.T) {
	t.Parallel()
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck is not installed")
	}
	if out, err := exec.Command(sc, "-s", "sh", filepath.Join("scripts", "bm-uefi-install.sh")).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
}

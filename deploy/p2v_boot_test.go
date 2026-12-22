package deploy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The program of the boot image runs here against fake tools. The fakes log every call, one line each, to $FAKE/calls,
// so a test can say in what order the disk was made read-only, mounted and read.

const fakeTool = `#!/usr/bin/env bash
echo "$(basename "$0") $*" >> "$FAKE/calls"
case "$(basename "$0")" in
lsblk) cat "$FAKE/lsblk.json" ;;
blockdev)
  case "$1" in
  --setro) touch "$FAKE/ro-$(basename "$2")" ;;
  --getro) [ -f "$FAKE/ro-$(basename "$2")" ] && [ -z "${FAKE_RO_REFUSED:-}" ] && echo 1 || echo 0 ;;
  --getsize64) wc -c < "$FAKE/dev/$(basename "$2")" | tr -d ' ' ;;
  esac ;;
mount)
  dev="${@: -2:1}"; where="${@: -1}"
  src="$FAKE/root-$(basename "$dev")"
  [ -d "$src" ] || exit 32
  cp -R "$src/." "$where/" ;;
pvs) [ -f "$FAKE/pvs.txt" ] && cat "$FAKE/pvs.txt" ;;
*) ;;
esac
exit 0
`

const fakeBoto = `
import os, hashlib
class _Client:
    def __init__(self, **kw):
        open(os.environ["FAKE"] + "/boto-client", "w").write(repr(sorted(kw.items())))
    def upload_fileobj(self, f, bucket, key, Config=None):
        open(os.environ["FAKE"] + "/calls", "a").write("upload %s %s\n" % (bucket, key))
        n = 0
        while True:
            b = f.read(4096)
            if not b:
                break
            n += len(b)
        open(os.environ["FAKE"] + "/uploaded", "w").write(str(n))
def client(name, **kw):
    return _Client(**kw)
`

const fakeTransfer = "class TransferConfig:\n    def __init__(self, **kw):\n        self.kw = kw\n"

// ubuntuTree is lsblk of a machine whose only disk, sda, holds an Ubuntu system, booted from the USB stick sdb.
const ubuntuTree = `{"blockdevices":[
 {"name":"sda","type":"disk","size":8589934592,"pttype":"gpt","serial":"SERIAL0004","children":[
   {"name":"sda1","type":"part","size":8000000000,"fstype":"ext4","parttype":"0fc63daf-8483-4772-8e79-3d69d8477de4","uuid":"1111-aaaa","label":"cloudimg-rootfs","mountpoints":[null]},
   {"name":"sda15","type":"part","size":100000000,"fstype":"vfat","parttype":"C12A7328-F81F-11D2-BA4B-00A0C93EC93B","uuid":"2222-bbbb","label":"UEFI","mountpoints":[null]}]},
 {"name":"sdb","type":"disk","size":3000000000,"pttype":"gpt","children":[
   {"name":"sdb1","type":"part","size":2900000000,"fstype":"ext4","mountpoints":["/"]}]}
]}`

type p2vRun struct {
	dir  string
	env  []string
	out  string
	err  string
	fail error
}

func newP2V(t *testing.T, lsblk string) *p2vRun {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "bin")
	must(os.MkdirAll(bin, 0o755))
	for _, n := range []string{"lsblk", "blockdev", "mount", "umount", "mdadm", "vgchange", "pvs", "qemu-img"} {
		must(os.WriteFile(filepath.Join(bin, n), []byte(fakeTool), 0o755))
	}
	must(os.MkdirAll(filepath.Join(dir, "py", "boto3", "s3"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "py", "boto3", "__init__.py"), []byte(fakeBoto), 0o644))
	must(os.WriteFile(filepath.Join(dir, "py", "boto3", "s3", "__init__.py"), nil, 0o644))
	must(os.WriteFile(filepath.Join(dir, "py", "boto3", "s3", "transfer.py"), []byte(fakeTransfer), 0o644))
	must(os.WriteFile(filepath.Join(dir, "lsblk.json"), []byte(lsblk), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "dev"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "sys", "firmware", "efi"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "proc"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "proc", "cpuinfo"), []byte("processor\t: 0\nmodel name\t: x\n\nprocessor\t: 1\nmodel name\t: x\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "proc", "meminfo"), []byte("MemTotal:        8001536 kB\nMemFree: 1 kB\n"), 0o644))
	root := filepath.Join(dir, "root-sda1")
	must(os.MkdirAll(filepath.Join(root, "etc"), 0o755))
	must(os.WriteFile(filepath.Join(root, "etc", "os-release"), []byte("NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n"), 0o644))
	must(os.WriteFile(filepath.Join(root, "etc", "hostname"), []byte("p2vlab\n"), 0o644))
	must(os.WriteFile(filepath.Join(root, "etc", "fstab"), []byte("LABEL=cloudimg-rootfs / ext4 defaults 0 1\nLABEL=UEFI /boot/efi vfat umask=0077 0 1\n"), 0o644))
	return &p2vRun{dir: dir, env: append(os.Environ(), "FAKE="+dir, "PATH="+bin+":"+os.Getenv("PATH"), "PYTHONPATH="+filepath.Join(dir, "py"),
		"V2V_P2V_SYS="+filepath.Join(dir, "sys"), "V2V_P2V_PROC="+filepath.Join(dir, "proc"), "V2V_P2V_RUN="+filepath.Join(dir, "run"), "V2V_P2V_DEV="+filepath.Join(dir, "dev"))}
}

func (r *p2vRun) write(t *testing.T, rel, text string) {
	t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *p2vRun) run(t *testing.T, stdin string, args ...string) {
	t.Helper()
	cmd := exec.Command("python3", append([]string{"p2v-boot/v2v-p2v"}, args...)...)
	cmd.Env = r.env
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	r.fail = cmd.Run()
	r.out, r.err = o.String(), e.String()
}

func (r *p2vRun) calls(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(r.dir, "calls"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (r *p2vRun) described(t *testing.T) map[string]any {
	t.Helper()
	if r.fail != nil {
		t.Fatalf("describe failed: %v\n%s", r.fail, r.err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.out), &m); err != nil {
		t.Fatalf("%v: %s", err, r.out)
	}
	return m
}

func TestP2VDescribeReadsAnUbuntuMachine(t *testing.T) {
	r := newP2V(t, ubuntuTree)
	r.run(t, "", "describe")
	m := r.described(t)
	if m["version"] != float64(1) || m["firmware"] != "efi" || m["cpus"] != float64(2) || m["memoryMiB"] != float64(7814) || m["hostname"] != "p2vlab" || m["tpm"] != false {
		t.Fatalf("%v", m)
	}
	disks := m["disks"].([]any)
	if len(disks) != 1 {
		t.Fatalf("the boot medium must not be a disk of the machine: %v", disks)
	}
	d := disks[0].(map[string]any)
	sys := d["system"].(map[string]any)
	if d["name"] != "sda" || d["bytes"] != float64(8589934592) || d["table"] != "gpt" || sys["id"] != "ubuntu" || sys["version"] != "24.04" || sys["family"] != "linux" || len(d["needs"].([]any)) != 0 {
		t.Fatalf("%v", d)
	}
	parts := d["partitions"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["parttype"] != "c12a7328-f81f-11d2-ba4b-00a0c93ec93b" {
		t.Fatalf("partition types are lower case: %v", parts)
	}
	for _, leak := range []string{"SERIAL0004", "1111-aaaa"} {
		if strings.Contains(r.out, leak) {
			t.Errorf("%s is in machine.json: it holds no serial number or identifier the plan does not use", leak)
		}
	}
}

func TestP2VNeverOpensADiskForWriting(t *testing.T) {
	r := newP2V(t, ubuntuTree)
	r.run(t, "", "describe")
	r.described(t)
	calls := r.calls(t)
	firstMount, lastSetro := -1, -1
	for i, c := range calls {
		if strings.HasPrefix(c, "mount ") {
			if firstMount < 0 {
				firstMount = i
			}
			if !strings.Contains(c, "-o ro") {
				t.Errorf("a mount that is not read-only: %s", c)
			}
			if strings.Contains(c, "ext4") && !strings.Contains(c, "noload") {
				t.Errorf("an ext4 mount may replay the journal: %s", c)
			}
		}
		if strings.HasPrefix(c, "blockdev --setro") {
			lastSetro = i
		}
	}
	if firstMount < 0 || lastSetro < 0 || lastSetro > firstMount {
		t.Fatalf("every disk must be read-only before the first mount: %v", calls)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "blockdev --setro") && strings.Contains(c, "sdb") {
			t.Errorf("the boot image's own medium is not a disk of the machine: %s", c)
		}
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "vgchange ") && !strings.Contains(c, "-ay") || strings.HasPrefix(c, "mdadm ") && !strings.Contains(c, "--readonly") {
			t.Errorf("arrays and volume groups are brought up read-only: %s", c)
		}
	}
	// nothing is left mounted
	mounts, umounts := 0, 0
	for _, c := range calls {
		if strings.HasPrefix(c, "mount ") {
			mounts++
		}
		if strings.HasPrefix(c, "umount ") {
			umounts++
		}
	}
	if mounts != umounts {
		t.Errorf("%d mounts and %d unmounts", mounts, umounts)
	}
}

func TestP2VDescribeNamesTheDisksTheSystemNeeds(t *testing.T) {
	two := strings.Replace(ubuntuTree, `{"name":"sdb","type":"disk"`, `{"name":"sdc","type":"disk","size":1073741824,"pttype":"gpt","children":[{"name":"sdc1","type":"part","size":1000000000,"fstype":"ext4","uuid":"3333-cccc","label":"data","mountpoints":[null]}]},
 {"name":"sdb","type":"disk"`, 1)
	r := newP2V(t, two)
	r.write(t, "root-sda1/etc/fstab", "LABEL=cloudimg-rootfs / ext4 defaults 0 1\nUUID=3333-cccc /data ext4 defaults 0 2\nLABEL=UEFI /boot/efi vfat umask=0077 0 1\n")
	r.run(t, "", "describe")
	m := r.described(t)
	if len(m["disks"].([]any)) != 2 {
		t.Fatalf("%v", m["disks"])
	}
	needs := m["disks"].([]any)[0].(map[string]any)["needs"].([]any)
	if len(needs) != 1 || needs[0] != "sdc" {
		t.Fatalf("needs %v", needs)
	}
	// nofail means the system starts without it
	r = newP2V(t, two)
	r.write(t, "root-sda1/etc/fstab", "LABEL=cloudimg-rootfs / ext4 defaults 0 1\nUUID=3333-cccc /data ext4 defaults,nofail 0 2\n")
	r.run(t, "", "describe")
	if needs := r.described(t)["disks"].([]any)[0].(map[string]any)["needs"].([]any); len(needs) != 0 {
		t.Fatalf("a nofail mount is not needed: %v", needs)
	}
}

func TestP2VDescribeListsAVolumeGroupWithTheDisksItLiesOn(t *testing.T) {
	two := strings.Replace(ubuntuTree, `{"name":"sdb","type":"disk"`, `{"name":"sdc","type":"disk","size":1073741824,"pttype":"gpt","children":[{"name":"sdc1","type":"part","size":1000000000,"fstype":"LVM2_member","mountpoints":[null]}]},
 {"name":"sdb","type":"disk"`, 1)
	r := newP2V(t, two)
	r.write(t, "pvs.txt", "  vg0,/dev/sda1\n  vg0,/dev/sdc1\n")
	r.run(t, "", "describe")
	arrays := r.described(t)["arrays"].([]any)
	if len(arrays) != 1 {
		t.Fatalf("%v", arrays)
	}
	a := arrays[0].(map[string]any)
	if a["kind"] != "lvm" || a["name"] != "vg0" || len(a["disks"].([]any)) != 2 {
		t.Fatalf("%v", a)
	}
}

func TestP2VDescribeSeesAWindowsSystem(t *testing.T) {
	win := `{"blockdevices":[{"name":"sda","type":"disk","size":1073741824,"pttype":"gpt","children":[{"name":"sda1","type":"part","size":1000000000,"fstype":"ntfs","parttype":"ebd0a0a2-b9e5-4433-87c0-68b6b72699c7","mountpoints":[null]}]},
 {"name":"sdb","type":"disk","size":3000000000,"children":[{"name":"sdb1","type":"part","size":1,"fstype":"ext4","mountpoints":["/"]}]}]}`
	r := newP2V(t, win)
	if err := os.Remove(filepath.Join(r.dir, "root-sda1", "etc", "os-release")); err != nil {
		t.Fatal(err)
	}
	r.write(t, "root-sda1/Windows/System32/keep", "x")
	r.run(t, "", "describe")
	d := r.described(t)["disks"].([]any)[0].(map[string]any)
	if d["system"].(map[string]any)["family"] != "windows" {
		t.Fatalf("%v", d)
	}
	var ntfs bool
	for _, c := range r.calls(t) {
		ntfs = ntfs || strings.HasPrefix(c, "mount -o ro ")
	}
	if !ntfs {
		t.Fatalf("NTFS is mounted read-only: %v", r.calls(t))
	}
}

func TestP2VExportUploadsTheDiskReadOnlyAndPrintsNoCredential(t *testing.T) {
	r := newP2V(t, ubuntuTree)
	disk := bytes.Repeat([]byte("physical disk "), 1000)
	r.write(t, "dev/sda", string(disk))
	sum := sha256.Sum256(disk)
	const keyID, secret = "KEYID-0001-LAB", "SECRET-0002-LAB"
	r.run(t, keyID+"\n"+secret+"\n", "export", "--disk", "sda", "--endpoint", "https://s3.example", "--bucket", "lab-bucket", "--object", "disk.raw")
	if r.fail != nil {
		t.Fatalf("%v\n%s", r.fail, r.err)
	}
	if !strings.Contains(r.out, hex.EncodeToString(sum[:])) || strings.Contains(r.out+r.err, secret) || strings.Contains(r.out+r.err, keyID) {
		t.Fatalf("out %q err %q", r.out, r.err)
	}
	up, _ := os.ReadFile(filepath.Join(r.dir, "uploaded"))
	if string(up) != "14000" {
		t.Fatalf("uploaded %q", up)
	}
	rec, _ := os.ReadFile(filepath.Join(r.dir, "run", "export.json"))
	var e map[string]any
	if json.Unmarshal(rec, &e) != nil || e["sha256"] != hex.EncodeToString(sum[:]) || e["bytes"] != float64(14000) || e["format"] != "raw" || e["disk"] != "sda" || e["object"] != "disk.raw" {
		t.Fatalf("export record %s", rec)
	}
	if strings.Contains(string(rec), secret) || strings.Contains(string(rec), keyID) || strings.Contains(string(rec), "lab-bucket") {
		t.Fatalf("the record holds a credential or the bucket: %s", rec)
	}
	// the disk was set read-only before the upload read it, and the credentials went only to the client
	var setro, upload = -1, -1
	for i, c := range r.calls(t) {
		if strings.HasPrefix(c, "blockdev --setro") && strings.Contains(c, "sda") {
			setro = i
		}
		if strings.HasPrefix(c, "upload ") {
			upload = i
		}
	}
	if setro < 0 || upload < setro {
		t.Fatalf("calls %v", r.calls(t))
	}
	client, _ := os.ReadFile(filepath.Join(r.dir, "boto-client"))
	if !strings.Contains(string(client), secret) || !strings.Contains(string(client), "https://s3.example") {
		t.Fatalf("client %s", client)
	}
	// the next describe carries the export record
	r.run(t, "", "describe")
	if got := r.described(t)["export"].(map[string]any); got["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("%v", got)
	}
}

func TestP2VExportRefusesTheBootMediumAndAnUnknownDiskAndAnUnprotectedDisk(t *testing.T) {
	for name, args := range map[string][]string{
		"the boot medium": {"--disk", "sdb"}, "a disk that is not there": {"--disk", "sdz"}, "a path": {"--disk", "../etc/passwd"},
	} {
		r := newP2V(t, ubuntuTree)
		r.run(t, "K\nS\n", append([]string{"export", "--endpoint", "https://s3.example", "--bucket", "b", "--object", "o"}, args...)...)
		if r.fail == nil {
			t.Errorf("%s: exported", name)
		}
		if _, err := os.Stat(filepath.Join(r.dir, "uploaded")); err == nil {
			t.Errorf("%s: uploaded", name)
		}
	}
	r := newP2V(t, ubuntuTree)
	r.write(t, "dev/sda", "x")
	r.env = append(r.env, "FAKE_RO_REFUSED=1")
	r.run(t, "K\nS\n", "export", "--disk", "sda", "--endpoint", "https://s3.example", "--bucket", "b", "--object", "o")
	if r.fail == nil || !strings.Contains(r.err, "read-only") {
		t.Fatalf("the kernel refused read-only, and the disk was read anyway: %v %s", r.fail, r.err)
	}
}

func TestP2VBuildScriptsAreValidAndMakeASafeImage(t *testing.T) {
	for _, f := range []string{"build.sh", "v2v-p2v-setup"} {
		if out, err := exec.Command("bash", "-n", "p2v-boot/"+f).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", f, err, out)
		}
	}
	b, err := os.ReadFile("p2v-boot/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{
		"PasswordAuthentication no", "passwd -l v2v", "cloud-init.disabled", "md_mod start_ro=1", "event_activation = 0",
		"sha256sum", "e2label", "tune2fs -U random", "v2v-p2v-boot.qcow2", "sha256sum -c",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("build.sh lacks %q", want)
		}
	}
	for _, bad := range []string{"PasswordAuthentication yes", "PermitRootLogin yes", "chpasswd"} {
		if strings.Contains(text, bad) {
			t.Errorf("build.sh has %q: the image has no password login", bad)
		}
	}
}

func TestP2VBuildScriptRefusesToRunWithoutRootOrAnOutputDirectory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("runs as root")
	}
	out, err := exec.Command("bash", "p2v-boot/build.sh", t.TempDir()).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "run as root") {
		t.Fatalf("%v %s", err, out)
	}
}

func TestP2VBootImageIsInTheBundle(t *testing.T) {
	b, err := os.ReadFile("../tools/bundle.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"p2v-boot/build.sh", "p2v-boot/v2v-p2v", "p2v-boot/v2v-p2v-setup", "p2v-boot/v2v-p2v-setup.service"} {
		if !strings.Contains(string(b), f) {
			t.Errorf("bundle.sh does not carry %s", f)
		}
	}
}

// found in the lab: the image has no /etc/issue.d, so the first-boot step failed after the login key was installed and the
// host key fingerprints never reached the screen
func TestP2VSetupMakesTheFolderOfTheScreenMessageBeforeWritingIt(t *testing.T) {
	b, err := os.ReadFile("p2v-boot/v2v-p2v-setup")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	mk, wr := strings.Index(text, "mkdir -p /etc/issue.d"), strings.Index(text, "> /etc/issue.d/v2v-p2v.issue")
	if mk < 0 || wr < 0 || mk > wr {
		t.Fatalf("mkdir at %d, write at %d", mk, wr)
	}
}

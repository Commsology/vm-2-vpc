package kvm

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func physicalFixture(t *testing.T) map[string]any {
	t.Helper()
	b, err := os.ReadFile("testdata/physical-ubuntu.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func physicalText(t *testing.T, change func(m map[string]any)) string {
	t.Helper()
	m := physicalFixture(t)
	if change != nil {
		change(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func disk0(m map[string]any) map[string]any { return m["disks"].([]any)[0].(map[string]any) }

func TestPhysicalRealDescription(t *testing.T) {
	g, err := ParsePhysical(physicalText(t, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != Physical || g.Name != "p2vlab" || g.CPUs != 2 || g.MemoryMB != 7813 || g.Firmware != "efi" ||
		g.DiskFormat != "raw" || g.DiskSizeBytes != 8589934592 || g.Running || !g.StateKnown || g.SHA256 == "" || g.System != "ubuntu 24.04" {
		t.Fatalf("%+v", g)
	}
}

func TestPhysicalTPMIsRead(t *testing.T) {
	g, err := ParsePhysical(physicalText(t, func(m map[string]any) { m["tpm"] = true }), "")
	if err != nil || !g.TPM {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestPhysicalWithNoExportYet(t *testing.T) {
	g, err := ParsePhysical(physicalText(t, func(m map[string]any) { delete(m, "export") }), "")
	if err != nil || g.DiskFormat != "" || g.SHA256 != "" || g.DiskSizeBytes != 8589934592 {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestPhysicalRefusals(t *testing.T) {
	cases := []struct {
		name, want string
		change     func(m map[string]any)
		disk       string
	}{
		{"windows", "p2v-windows-not-proved", func(m map[string]any) {
			disk0(m)["system"] = map[string]any{"family": "windows", "id": "windows", "version": "10"}
		}, ""},
		{"no system", "p2v-system-unknown", func(m map[string]any) { delete(disk0(m), "system") }, ""},
		{"luks", "kvm-unsupported-device", func(m map[string]any) {
			disk0(m)["partitions"] = append(disk0(m)["partitions"].([]any), map[string]any{"name": "sda2", "fstype": "crypto_LUKS", "parttype": "x"})
		}, ""},
		{"bitlocker", "kvm-unsupported-device", func(m map[string]any) {
			disk0(m)["partitions"] = append(disk0(m)["partitions"].([]any), map[string]any{"name": "sda2", "fstype": "BitLocker", "parttype": "x"})
		}, ""},
		{"efi without esp", "p2v-firmware-mismatch", func(m map[string]any) {
			disk0(m)["partitions"] = []any{map[string]any{"name": "sda1", "fstype": "ext4", "parttype": "0fc63daf-8483-4772-8e79-3d69d8477de4"}}
		}, ""},
		{"efi on a dos table", "p2v-firmware-mismatch", func(m map[string]any) { disk0(m)["table"] = "dos" }, ""},
		{"bios gpt without bios boot partition", "p2v-firmware-mismatch", func(m map[string]any) { m["firmware"] = "bios" }, ""},
		{"no cpus", "p2v-description-invalid", func(m map[string]any) { m["cpus"] = 0 }, ""},
		{"no memory", "p2v-description-invalid", func(m map[string]any) { m["memoryMiB"] = 0 }, ""},
		{"future version", "p2v-description-invalid", func(m map[string]any) { m["version"] = 2 }, ""},
		{"no disks", "kvm-no-disk", func(m map[string]any) { m["disks"] = []any{} }, ""},
		{"array across disks", "p2v-array-spans-disks", func(m map[string]any) {
			m["arrays"] = []any{map[string]any{"name": "md0", "kind": "raid1", "disks": []any{"sda", "sdb"}}}
		}, ""},
		{"disk needed", "p2v-disk-needed", func(m map[string]any) { disk0(m)["needs"] = []any{"sdb"} }, ""},
		{"export of another disk", "p2v-description-invalid", func(m map[string]any) { m["export"].(map[string]any)["disk"] = "sdb" }, ""},
		{"export of another size", "p2v-description-invalid", func(m map[string]any) { m["export"].(map[string]any)["bytes"] = 5 }, ""},
		{"export format unknown", "p2v-description-invalid", func(m map[string]any) { m["export"].(map[string]any)["format"] = "vdi" }, ""},
		{"export checksum malformed", "p2v-description-invalid", func(m map[string]any) { m["export"].(map[string]any)["sha256"] = "abc" }, ""},
	}
	for _, c := range cases {
		_, err := ParsePhysical(physicalText(t, c.change), c.disk)
		t.Run(c.name, func(t *testing.T) { code(t, err, c.want) })
	}
	_, err := ParsePhysical("not json at all", "")
	code(t, err, "p2v-description-invalid")
}

func TestPhysicalBIOSMachineNeedsABIOSBootPartitionOnGPT(t *testing.T) {
	biosGPT := func(m map[string]any) {
		m["firmware"] = "bios"
		disk0(m)["partitions"] = append(disk0(m)["partitions"].([]any), map[string]any{"name": "sda14", "parttype": "21686148-6449-6e6f-744e-656564454649"})
	}
	if g, err := ParsePhysical(physicalText(t, biosGPT), ""); err != nil || g.Firmware != "bios" {
		t.Fatalf("%+v %v", g, err)
	}
	// a DOS table boots a BIOS machine with nothing else
	dos := func(m map[string]any) { m["firmware"] = "bios"; disk0(m)["table"] = "dos" }
	if _, err := ParsePhysical(physicalText(t, dos), ""); err != nil {
		t.Fatal(err)
	}
}

func twoDisks(m map[string]any) {
	second := map[string]any{"name": "sdb", "bytes": 1073741824, "table": "gpt", "partitions": []any{}, "needs": []any{}}
	m["disks"] = append(m["disks"].([]any), second)
}

func TestPhysicalSeveralDisksNeedTheDiskToBeNamed(t *testing.T) {
	_, err := ParsePhysical(physicalText(t, twoDisks), "")
	code(t, err, "p2v-several-disks")
	g, err := ParsePhysical(physicalText(t, twoDisks), "sda")
	if err != nil || len(g.OtherDisks) != 1 || g.OtherDisks[0] != "sdb" {
		t.Fatalf("%+v %v", g, err)
	}
	_, err = ParsePhysical(physicalText(t, twoDisks), "sdz")
	code(t, err, "p2v-description-invalid")
	// a disk the machine's system needs stops the move even when it is named
	need := func(m map[string]any) { twoDisks(m); disk0(m)["needs"] = []any{"sdb"} }
	_, err = ParsePhysical(physicalText(t, need), "sda")
	code(t, err, "p2v-disk-needed")
	// the export must be of the disk that is moved
	exp := func(m map[string]any) { twoDisks(m); m["export"].(map[string]any)["disk"] = "sdb" }
	_, err = ParsePhysical(physicalText(t, exp), "sda")
	code(t, err, "p2v-description-invalid")
}

func TestPhysicalLeavesSecretsAndIdentifiersOut(t *testing.T) {
	// a description that carries what it should not: none of it is kept in what is read
	text := physicalText(t, func(m map[string]any) {
		m["accessKey"], m["secretKey"] = "AKIASECRET0001", "SECRETVALUE0002"
		m["export"].(map[string]any)["url"] = "https://s3.example/disk.raw?X-Amz-Signature=SIGSECRET0003"
		disk0(m)["serial"] = "SERIAL0004"
	})
	g, err := ParsePhysical(text, "")
	if err != nil {
		t.Fatal(err)
	}
	dump := strings.Join([]string{g.Name, g.System, g.SHA256, g.DiskFormat}, " ") + " " + strings.Join(g.OtherDisks, " ")
	for _, s := range []string{"AKIASECRET0001", "SECRETVALUE0002", "SIGSECRET0003", "SERIAL0004"} {
		if strings.Contains(dump, s) {
			t.Errorf("%s kept", s)
		}
	}
	// an error on bad input does not echo the input
	_, err = ParsePhysical(`{"version":"AKIASECRET0001"}`, "")
	if err == nil || strings.Contains(err.Error(), "AKIASECRET0001") {
		t.Fatalf("%v", err)
	}
}

type physicalRunner struct{ ran []string }

func (r *physicalRunner) Run(_ context.Context, cmd string) (string, error) {
	r.ran = append(r.ran, cmd)
	b, _ := os.ReadFile("testdata/physical-ubuntu.json")
	return string(b), nil
}

func TestPhysicalReadRunsOnlyTheDescribeCommand(t *testing.T) {
	r := &physicalRunner{}
	g, err := ReadPhysical(context.Background(), r, "")
	if err != nil || g.Name != "p2vlab" || !g.StateKnown || g.Running {
		t.Fatalf("%+v %v", g, err)
	}
	if len(r.ran) != 1 || !strings.Contains(r.ran[0], "v2v-p2v describe") {
		t.Fatalf("ran %v", r.ran)
	}
}

func TestPhysicalIsAKindAndHasNoStop(t *testing.T) {
	if !IsKind("physical") {
		t.Fatal("not a kind")
	}
	if err := Stop(context.Background(), &physicalRunner{}, Physical, "", false, 0, 0); err == nil {
		t.Fatal("a machine booted from the image cannot be stopped by the tool")
	}
}

// the output of v2v-p2v describe on the lab's stand-in machine: a BIOS machine with three disks, one of which holds the system
func TestPhysicalRealDescribeOutputOfTheLabMachine(t *testing.T) {
	b, err := os.ReadFile("testdata/physical-ubuntu-vpc.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = ParsePhysical(string(b), "")
	code(t, err, "p2v-several-disks")
	g, err := ParsePhysical(string(b), "vdb")
	if err != nil || g.Name != "p2vlab" || g.Firmware != "bios" || g.CPUs != 2 || g.DiskSizeBytes != 10737418240 || g.System != "ubuntu 24.04" || len(g.OtherDisks) != 2 {
		t.Fatalf("%+v %v", g, err)
	}
}

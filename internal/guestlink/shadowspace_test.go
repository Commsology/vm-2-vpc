package guestlink

import (
	"strings"
	"testing"
)

const gib = uint64(1) << 30

func TestVolumesWithRoomForShadowCopiesAreNotRefused(t *testing.T) {
	f := SystemFacts{Volumes: []VolumeSpace{
		{Letter: "C:", SizeBytes: 60 * gib, FreeBytes: 20 * gib},
		{Letter: "D:", SizeBytes: 200 * gib, FreeBytes: 20 * gib}, // exactly 10 percent
	}}
	if errs := ShadowSpaceRefusals(f); len(errs) != 0 {
		t.Fatalf("refusals = %v, want none", errs)
	}
	if errs := ShadowSpaceRefusals(SystemFacts{}); len(errs) != 0 {
		t.Fatalf("no volumes reported: refusals = %v, want none", errs)
	}
}

func TestAVolumeWithTooLittleFreeSpaceIsRefusedByLetterWithOneMessage(t *testing.T) {
	f := SystemFacts{Volumes: []VolumeSpace{
		{Letter: "C:", SizeBytes: 60 * gib, FreeBytes: 2 * gib},   // below 10 percent (6 GiB)
		{Letter: "D:", SizeBytes: 8 * gib, FreeBytes: gib / 2},    // below the 1 GiB floor
		{Letter: "E:", SizeBytes: 100 * gib, FreeBytes: 50 * gib}, // fine
	}}
	errs := ShadowSpaceRefusals(f)
	if got := codesOf(errs); len(got) != 1 || got[0] != "agent-vss-space" {
		t.Fatalf("codes = %v", got)
	}
	msg := errs[0].Error()
	for _, want := range []string{"C:", "D:", "2.0 GiB", "6.0 GiB"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message does not say %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "E:") {
		t.Errorf("the message names a volume with room: %s", msg)
	}
}

func TestAVolumeWithAnUnusableLetterIsStillRefusedWithoutEchoingIt(t *testing.T) {
	errs := ShadowSpaceRefusals(SystemFacts{Volumes: []VolumeSpace{{Letter: "host-1.example\n", SizeBytes: 60 * gib, FreeBytes: 0}}})
	if len(errs) != 1 {
		t.Fatalf("refusals = %v", errs)
	}
	if strings.Contains(errs[0].Error(), "example") {
		t.Errorf("the message echoes the letter text: %v", errs[0])
	}
}

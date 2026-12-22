package guestlink

import (
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

func codesOf(errs []error) []string {
	var out []string
	for _, e := range errs {
		out = append(out, help.CodeOf(e))
	}
	return out
}

func TestNoBitLockerFactsRefuseNothing(t *testing.T) {
	if errs := BitLockerRefusals(SystemFacts{Kernel: "6.8.0"}); len(errs) != 0 {
		t.Fatalf("refusals = %v, want none", errs)
	}
}

func TestAnEncryptedVolumeWithProtectionOnIsRefusedByLetter(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{
		{Letter: "C:", State: BitLockerOn}, {Letter: "E:", State: BitLockerOn}}})
	if got := codesOf(errs); len(got) != 1 || got[0] != "agent-bitlocker-on" {
		t.Fatalf("codes = %v", got)
	}
	if !strings.Contains(errs[0].Error(), "C:, E:") {
		t.Errorf("the message does not name the volumes: %v", errs[0])
	}
}

func TestASuspendedVolumeHasItsOwnRefusal(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{{Letter: "E:", State: BitLockerSuspended}}})
	if got := codesOf(errs); len(got) != 1 || got[0] != "agent-bitlocker-suspended" {
		t.Fatalf("codes = %v", got)
	}
	if !strings.Contains(errs[0].Error(), "E:") {
		t.Errorf("the message does not name the volume: %v", errs[0])
	}
}

func TestBothKindsGiveBothRefusals(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{
		{Letter: "C:", State: BitLockerOn}, {Letter: "E:", State: BitLockerSuspended}}})
	if got := codesOf(errs); len(got) != 2 {
		t.Fatalf("codes = %v, want two", got)
	}
}

func TestAnUnknownStateIsTreatedAsProtectionOn(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{{Letter: "D:", State: "whatever"}}})
	if got := codesOf(errs); len(got) != 1 || got[0] != "agent-bitlocker-on" {
		t.Fatalf("codes = %v", got)
	}
}

func TestAVolumeWithNoLetterIsNamedWithoutOne(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{{Letter: "", State: BitLockerOn}}})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "no drive letter") {
		t.Fatalf("errs = %v", errs)
	}
}

// The facts come from the agent on the server. Text that is not a drive letter must never reach a message.
func TestOnlyADriveLetterIsEverPutInAMessage(t *testing.T) {
	for _, bad := range []string{`C:\; rm -rf /`, "10.0.0.5", "host.example.com", "c:", "CC:", "C", "C:\n"} {
		errs := BitLockerRefusals(SystemFacts{BitLocker: []BitLockerVolume{{Letter: bad, State: BitLockerOn}}})
		if len(errs) != 1 {
			t.Fatalf("%q: errs = %v", bad, errs)
		}
		msg := errs[0].Error()
		if strings.Contains(msg, bad) && bad != "C" {
			t.Errorf("%q reached the message: %s", bad, msg)
		}
		if !strings.Contains(msg, "no drive letter") {
			t.Errorf("%q: want the no-letter wording, got %s", bad, msg)
		}
	}
}

func TestAnUnreadableAnswerIsRefusedAndCarriesNoText(t *testing.T) {
	errs := BitLockerRefusals(SystemFacts{BitLockerUnreadable: true})
	if got := codesOf(errs); len(got) != 1 || got[0] != "agent-bitlocker-unreadable" {
		t.Fatalf("codes = %v", got)
	}
}

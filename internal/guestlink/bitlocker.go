package guestlink

import (
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// The two states of a volume that holds BitLocker-encrypted data, as the Windows agent reports them (D386, D387).
const (
	// BitLockerOn is a volume that is encrypted, or being encrypted or decrypted, with protection on, or whose protection
	// could not be read (a locked volume). Any other state text is read as this one.
	BitLockerOn = "on"
	// BitLockerSuspended is a volume with encrypted data whose protection is off: its key is in the clear on the disk.
	BitLockerSuspended = "suspended"
)

// BitLockerVolume is one volume of the source that holds encrypted data.
type BitLockerVolume struct {
	// Letter is the drive letter and a colon ("C:"), or empty for a volume with no letter.
	Letter string `json:"letter"`
	State  string `json:"state"`
}

// BitLockerRefusals is why the facts refuse the move: a volume with BitLocker data, or facts that could not be read. Only a
// drive letter from the volume list is ever put in a message; any other text the agent sent is dropped.
func BitLockerRefusals(f SystemFacts) []error {
	var on, suspended []string
	for _, v := range f.BitLocker {
		name := letterOrNone(v.Letter)
		if v.State == BitLockerSuspended {
			suspended = append(suspended, name)
		} else {
			on = append(on, name)
		}
	}
	var errs []error
	if len(on) > 0 {
		errs = append(errs, help.Errorf("agent-bitlocker-on", strings.Join(on, ", ")))
	}
	if len(suspended) > 0 {
		errs = append(errs, help.Errorf("agent-bitlocker-suspended", strings.Join(suspended, ", ")))
	}
	if f.BitLockerUnreadable {
		errs = append(errs, help.Errorf("agent-bitlocker-unreadable"))
	}
	return errs
}

func letterOrNone(s string) string {
	if len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] == ':' {
		return s
	}
	return "a volume with no drive letter"
}

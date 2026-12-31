package deps

import (
	"testing"

	"github.com/commsology/vm-2-vpc/internal/nfc"
	"github.com/commsology/vm-2-vpc/internal/vsphere"
)

// TestPinnedVVMLinks makes the build use the pinned VVM packages, so a bad pin fails here.
func TestPinnedVVMLinks(t *testing.T) {
	var (
		_ nfc.Config
		_ vsphere.Area
	)
}

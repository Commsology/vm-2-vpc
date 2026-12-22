package guestlink

import (
	"fmt"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// minShadowFreeBytes is the least free space a volume needs for shadow copies, whatever its size.
const minShadowFreeBytes = uint64(1) << 30

// shadowFreeNeeded is the free space a volume of this size must have for the agent's shadow copies: a tenth of the volume, and
// at least 1 GiB. A shadow copy keeps the old content of every block that changes while it exists, on the volume itself, so a
// busy volume with little room loses its shadow copy and the step is retried. The figure is this tool's own rule, not a limit
// that Windows states.
func shadowFreeNeeded(size uint64) uint64 {
	if need := size / 10; need > minShadowFreeBytes {
		return need
	}
	return minShadowFreeBytes
}

// ShadowSpaceRefusals refuses the move when a volume has less free space than shadowFreeNeeded gives, with one message that
// names each volume by drive letter with its free and needed space.
func ShadowSpaceRefusals(f SystemFacts) []error {
	var parts []string
	for _, v := range f.Volumes {
		if need := shadowFreeNeeded(v.SizeBytes); v.FreeBytes < need {
			parts = append(parts, fmt.Sprintf("%s (%s free, %s needed)", letterOrNone(v.Letter), gibText(v.FreeBytes), gibText(need)))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return []error{help.Errorf("agent-vss-space", strings.Join(parts, ", "))}
}

func gibText(b uint64) string { return fmt.Sprintf("%.1f GiB", float64(b)/float64(uint64(1)<<30)) }

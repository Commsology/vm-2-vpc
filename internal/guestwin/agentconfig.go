package guestwin

import (
	"context"
	"crypto/tls"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestagent"
	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
	"github.com/neil1taylor/vm-2-vpc/internal/guestcutover"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/guesttrack"
)

// bitLockerTimeout is the longest the agent waits for the BitLocker query.
const bitLockerTimeout = 2 * time.Minute

// AgentDeps is what the Windows agent's configuration is made of. The service opens the Tracker and owns it.
type AgentDeps struct {
	Settings guestlink.Settings
	Cert     tls.Certificate
	Tracker  *Tracker
	// Disks lists the physical drives with their volumes (ListDisks on the running system).
	Disks   func() ([]guestcopy.Disk, error)
	Shadows *Shadows
	// BitLocker reads which volumes hold encrypted data (SystemBitLocker on the running system). Nil is read as unreadable.
	BitLocker BitLockerQuerier
	// VolumeSpace reads the size and free space of each volume (SystemVolumeSpace on the running system). Nil reports none.
	VolumeSpace VolumeSpaceQuerier
	Logf        func(format string, a ...any)
}

// AgentConfig is the Windows agent's view of the system (spec 4.2): its disks and their NTFS volumes, the used clusters of a
// volume from the bitmap of a shadow copy, the final pass read through a set of shadow copies, and the service's write tracker.
// The stop of the source fences it with Windows Firewall rules and powers it off with InitiateSystemShutdownEx once the worker
// confirms the final pass (guestcutover.NewWindows).
func AgentConfig(d AgentDeps) guestagent.Config {
	return guestagent.Config{
		Settings:     d.Settings,
		Cert:         d.Cert,
		Disks:        d.Disks,
		Mapper:       d.Shadows.Mapper(),
		FinalSources: d.Shadows.Sources,
		FinalNotes:   d.Shadows.TakeFinalNotes,
		Tracker: func(disks []guesttrack.Disk) guestagent.Tracker {
			at, err := NewAgentTracker(d.Tracker, disks)
			if err != nil {
				d.Logf("the disk write tracker does not cover this plan (%v), so every pass is a compare", err)
				return nil
			}
			return at
		},
		NewCutover: guestcutover.NewWindows,
		// the facts of the check, and the stop's own look before it holds anything: whether a volume is BitLocker encrypted
		System: func() guestlink.SystemFacts {
			ctx, cancel := context.WithTimeout(context.Background(), bitLockerTimeout)
			defer cancel()
			f := BitLockerFacts(ctx, d.BitLocker)
			f.Volumes = volumeSpaceFacts(ctx, d.VolumeSpace)
			return f
		},
	}
}

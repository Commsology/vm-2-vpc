package guestwin

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/guesttrack"
)

// AgentTracker is the service's Tracker as the agent's command loop uses it (guestagent.Tracker). The service owns the
// Tracker and its session, so closing an AgentTracker closes nothing. The agent numbers disks in the plan's order; the
// Tracker numbers them in the order of Config.Disks. The AgentTracker maps one to the other by drive number.
type AgentTracker struct {
	t    *Tracker
	disk []int // plan index to the Tracker's index
}

// NewAgentTracker maps the plan's disks, in plan order, to the Tracker's. A disk that is not a physical drive, that the
// Tracker does not track (one added since the agent started), or that has another size than the Tracker has, is an error: the
// agent then has no tracker and every pass is a compare.
func NewAgentTracker(t *Tracker, disks []guesttrack.Disk) (*AgentTracker, error) {
	a := &AgentTracker{t: t}
	for _, d := range disks {
		n, ok := driveNumber(d.Name)
		if !ok {
			return nil, fmt.Errorf("disk %s is not a physical drive", d.Name)
		}
		found := -1
		for i, k := range t.cfg.Disks {
			if k.Number == n && k.Size == d.Size {
				found = i
			}
		}
		if found < 0 {
			return nil, fmt.Errorf("disk %s of %d bytes is not one the tracker started with", d.Name, d.Size)
		}
		a.disk = append(a.disk, found)
	}
	return a, nil
}

func driveNumber(name string) (uint32, bool) {
	rest, ok := strings.CutPrefix(name, "PhysicalDrive")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(rest, 10, 32)
	return uint32(n), err == nil
}

func (a *AgentTracker) index(i int) (int, error) {
	if i < 0 || i >= len(a.disk) {
		return 0, fmt.Errorf("no tracked disk %d", i)
	}
	return a.disk[i], nil
}

// Pass cuts the generation (Tracker.Pass).
func (a *AgentTracker) Pass(confirmed byte) (guesttrack.Pass, error) {
	p, err := a.t.Pass(confirmed)
	if err != nil {
		return guesttrack.Pass{}, err
	}
	return guesttrack.Pass{Gen: p.Gen, Confirmed: p.Confirmed, ForceCompare: p.ForceCompare}, nil
}

// Changed returns the blocks of plan disk i that the pass must copy.
func (a *AgentTracker) Changed(p guesttrack.Pass, i int) ([]guesttrack.Range, error) {
	k, err := a.index(i)
	if err != nil {
		return nil, err
	}
	return a.t.Changed(Pass{Gen: p.Gen, Confirmed: p.Confirmed}, k)
}

// Dirty is how many bytes of plan disk i are marked for the next pass.
func (a *AgentTracker) Dirty(i int) (uint64, error) {
	k, err := a.index(i)
	if err != nil {
		return 0, err
	}
	return a.t.Dirty(k), nil
}

// Marked says whether the next pass would copy block of plan disk i.
func (a *AgentTracker) Marked(i int, block uint64, confirmed byte) (bool, error) {
	k, err := a.index(i)
	if err != nil {
		return false, err
	}
	return a.t.MarkedSince(k, block, confirmed), nil
}

// CatchUp brings the stamps up to date with the writes that had completed when it was called (Tracker.CatchUp). The compare
// calls it before it blames the tracker for a block it has not marked.
func (a *AgentTracker) CatchUp() error { return a.t.CatchUp() }

// Confirmed is the generation of the last pass the worker confirmed, kept by the service across an agent restart.
func (a *AgentTracker) Confirmed() (byte, error) { return a.t.Confirmed(), nil }

// SetConfirmed keeps the generation of a pass the worker confirmed.
func (a *AgentTracker) SetConfirmed(g byte) error { return a.t.SetConfirmed(g) }

// Close releases nothing: the service owns the Tracker and closes it when the service stops.
func (a *AgentTracker) Close() error { return nil }

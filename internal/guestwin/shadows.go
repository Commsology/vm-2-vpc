package guestwin

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
)

// ShadowMaker makes and deletes shadow copies; *Requester is the real one.
type ShadowMaker interface {
	Create(ctx context.Context, targets []Target, writers bool) ([]ShadowCopy, error)
	Delete(ctx context.Context, copies []ShadowCopy) error
}

// Shadows is the agent's one place that makes shadow copies and reads through them (spec 4.2 items 6 to 8). The first copy and
// each compare take a short-lived copy of one volume, without writers, to read its bitmap. The final pass takes a copy of every
// NTFS volume, each in its own set, and reads the disks through it.
//
// Only NTFS volumes with a drive letter are copied: Diskshadow names a volume by its drive letter in every example of its
// documentation, and the plan says nothing of one without. Any other volume (the boot manager's System Reserved partition, a
// ReFS volume) is read whole from the raw disk, which is correct but not consistent, and a note says so.
type Shadows struct {
	Maker ShadowMaker
	// Mount gives the drive letter root (`C:\`) of a volume GUID path, and false when it has none.
	Mount func(volume string) (string, bool)
	// Bitmap reads the allocation bitmap of the NTFS volume at a shadow copy's device (ReadBitmap).
	Bitmap func(device string) (VolumeBitmap, error)
	// Open opens a shadow copy's device for reading and returns its length and a function that closes it.
	Open func(device string) (r io.ReaderAt, length uint64, closeFn func() error, err error)
	Note func(string)
	// Writers asks VSS for the final set with the system's writers (SQL Server, the registry and others) in the freeze. False,
	// the default, makes a crash-consistent set: the source is fenced and about to be powered off, and a set with writers failed
	// in 6 of 9 stops of the third lab run and left six writers waiting until a restart (#872, D446).
	Writers bool
	// Wait pauses between a failed final copy and its one retry; nil waits for real.
	Wait func(ctx context.Context, d time.Duration)

	mu   sync.Mutex
	held map[string]ShadowCopy // the final set, by volume path in lower case, while it is held
	// finalNotes are lines about the final copy for the stop's report, which the move's log shows; TakeFinalNotes reads them
	finalNotes []string
}

// TakeFinalNotes returns the lines the final copy left for the stop's report, and forgets them.
func (s *Shadows) TakeFinalNotes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.finalNotes
	s.finalNotes = nil
	return n
}

func (s *Shadows) note(format string, a ...any) {
	if s.Note != nil {
		s.Note(fmt.Sprintf(format, a...))
	}
}

// finalCopyRetryWait is the pause before the one retry of the final copy.
const finalCopyRetryWait = 10 * time.Second

func (s *Shadows) wait(ctx context.Context, d time.Duration) {
	if s.Wait != nil {
		s.Wait(ctx, d)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// targets lists the volumes of the disks that can be copied, and says why each other NTFS volume is left out.
func (s *Shadows) targets(disks []guestcopy.Disk) []Target {
	var out []Target
	for _, d := range disks {
		for _, p := range d.Parts {
			if p.FSType != "ntfs" {
				continue
			}
			m, ok := s.Mount(p.Mount)
			if !ok {
				s.note("%s %s: no drive letter, so it is read from the raw disk and not from a shadow copy", d.Name, p.Mount)
				continue
			}
			out = append(out, Target{Mount: m, Volume: p.Mount})
		}
	}
	return out
}

// BitmapOf reads the bitmap of the volume p. While the final set is held it reads that set's copy; otherwise it makes a copy of
// this volume alone, without writers, reads it and deletes it. A volume that cannot be copied gives guestcopy.ErrNoFsmap, so it is
// read whole.
func (s *Shadows) BitmapOf(ctx context.Context, p guestcopy.Partition) (VolumeBitmap, error) {
	s.mu.Lock()
	c, ok := s.held[strings.ToLower(p.Mount)]
	s.mu.Unlock()
	if ok {
		return s.Bitmap(c.Device)
	}
	mount, ok := s.Mount(p.Mount)
	if !ok {
		return VolumeBitmap{}, fmt.Errorf("%w: the volume has no drive letter to copy it by", guestcopy.ErrNoFsmap)
	}
	copies, err := s.Maker.Create(ctx, []Target{{Mount: mount, Volume: p.Mount}}, false)
	if err != nil {
		return VolumeBitmap{}, err
	}
	v, readErr := s.Bitmap(copies[0].Device)
	if err := s.Maker.Delete(context.WithoutCancel(ctx), copies); err != nil {
		return VolumeBitmap{}, fmt.Errorf("the shadow copy made to read a bitmap could not be deleted: %w", err)
	}
	return v, readErr
}

// Mapper is the guestcopy.FSMapper of the Windows agent: used clusters from a shadow copy's bitmap.
func (s *Shadows) Mapper() ShadowMapper {
	return ShadowMapper{Volume: func(p guestcopy.Partition) (VolumeBitmap, error) { return s.BitmapOf(context.Background(), p) }}
}

// finalCopies makes the final copy of the targets, each in its own Diskshadow set, one after another. Windows failed the copy of D:
// (2 GB) in 8 of 52 sets of C:, D: and E: made together, always at D:'s copy, with Diskshadow exit 4 and VSS event 12289, and in
// none of 24 sets of fewer volumes (sixth lab run of #534, #872). The source is fenced and about to be powered off, so the
// volumes need not be copied at the same instant. Each volume gets one retry of its own after a short wait, with the same request
// (never a mode that truncates logs); a cancel is not retried. When one volume fails twice the copies made so far are deleted.
func (s *Shadows) finalCopies(ctx context.Context, targets []Target) ([]ShadowCopy, error) {
	var copies []ShadowCopy
	for _, t := range targets {
		c, err := s.Maker.Create(ctx, []Target{t}, s.Writers)
		if err != nil && ctx.Err() == nil {
			s.note("the final shadow copy of %s failed (%v); asking once more in %s", t.Mount, err, finalCopyRetryWait)
			first, _, _ := strings.Cut(err.Error(), "\n")
			s.wait(ctx, finalCopyRetryWait)
			c, err = s.Maker.Create(ctx, []Target{t}, s.Writers)
			if err != nil {
				err = fmt.Errorf("the final shadow copy of %s (asked for twice, %s apart, and failed both times): %w", t.Mount, finalCopyRetryWait, err)
			} else {
				s.mu.Lock()
				s.finalNotes = append(s.finalNotes, fmt.Sprintf("the final shadow copy of %s failed (%s) and was asked for once more after %s; the second try worked", t.Mount, first, finalCopyRetryWait))
				s.mu.Unlock()
			}
		} else if err != nil {
			err = fmt.Errorf("the final shadow copy of %s: %w", t.Mount, err)
		}
		if err != nil {
			if len(copies) > 0 {
				if derr := s.Maker.Delete(context.WithoutCancel(ctx), copies); derr != nil {
					err = fmt.Errorf("%w (and the copies already made could not be deleted, the next start deletes them: %v)", err, derr)
				}
			}
			return nil, err
		}
		copies = append(copies, c...)
	}
	return copies, nil
}

// Sources makes the final set and returns, for each disk, a reader that serves each copied volume from its shadow copy and the
// rest from the raw disk, and a function that closes the readers and deletes the set. The set is made first and the tracker cuts
// after (guestagent.Config.FinalSources), so a write that reached a copied volume before the copy is in the pass. If nothing can
// be copied the raw disks are returned and nothing is made.
func (s *Shadows) Sources(ctx context.Context, disks []guestcopy.Disk, raw []io.ReaderAt) ([]io.ReaderAt, func(), error) {
	s.mu.Lock()
	s.finalNotes = nil
	s.mu.Unlock()
	targets := s.targets(disks)
	if len(targets) == 0 {
		s.note("no volume can be copied, so the final pass reads the raw disks")
		return raw, func() {}, nil
	}
	copies, err := s.finalCopies(ctx, targets)
	if err != nil {
		return nil, nil, err
	}
	var closers []func() error
	cleanup := func() {
		for _, c := range closers {
			_ = c()
		}
		s.mu.Lock()
		s.held = nil
		s.mu.Unlock()
		if err := s.Maker.Delete(context.WithoutCancel(ctx), copies); err != nil {
			s.note("the final shadow copies could not be deleted, the next start deletes them: %v", err)
		}
	}
	byVolume := map[string]ShadowCopy{}
	for _, c := range copies {
		byVolume[strings.ToLower(c.Volume)] = c
	}
	out := make([]io.ReaderAt, len(disks))
	for i, d := range disks {
		o := &Overlay{Raw: raw[i]}
		for _, p := range d.Parts {
			c, ok := byVolume[strings.ToLower(p.Mount)]
			if !ok || p.FSType != "ntfs" {
				continue
			}
			r, length, closeFn, err := s.Open(c.Device)
			if err != nil {
				cleanup()
				return nil, nil, fmt.Errorf("open the shadow copy of %s: %w", p.Mount, err)
			}
			closers = append(closers, closeFn)
			o.Vols = append(o.Vols, Vol{Start: p.Start, Length: min(length, p.Length), R: r})
		}
		out[i] = o
	}
	s.mu.Lock()
	s.held = byVolume
	s.mu.Unlock()
	return out, cleanup, nil
}

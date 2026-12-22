package guestcopy

import (
	"errors"
	"fmt"
	"strings"
)

// Announced says, for each filesystem the first copy or a compare lists, which way its regions were found: the list of used
// blocks, or a read of the whole partition after the list was refused. Without it the log of a move cannot show which one
// ran (#693).
type Announced struct {
	Inner FSMapper
	// Step names what is listing: "first copy" or "compare".
	Step string
	// Say writes one line to the log.
	Say func(line string)
}

// Used implements FSMapper. The answer is Inner's, unchanged.
func (a Announced) Used(p Partition) ([]Extent, error) {
	used, err := a.Inner.Used(p)
	switch {
	case err == nil && p.FSType == "ext4":
		a.say(p, "used-block list (kernel list and bitmaps agree)")
	case err == nil:
		a.say(p, "used-block list (kernel list only, "+p.FSType+" has no second check)")
	case errors.Is(err, ErrNoFsmap):
		a.say(p, "whole partition read ("+strings.TrimPrefix(err.Error(), ErrNoFsmap.Error()+": ")+")")
	}
	return used, err
}

// Handles implements PartitionMapper: Announced lists what its inner mapper lists.
func (a Announced) Handles(p Partition) bool { return mappable(a.Inner, p) }

func (a Announced) say(p Partition, how string) {
	a.Say(fmt.Sprintf("%s: %s (%s): %s", a.Step, p.Mount, p.FSType, how))
}

// Recorder remembers what Inner said for each partition it was asked about, so the used blocks the first copy read can be
// listed again, as they were, once the copy is done (#941).
type Recorder struct {
	Inner FSMapper
	seen  map[uint64]recorded
}

type recorded struct {
	used []Extent
	err  error
}

// NewRecorder returns a Recorder over inner.
func NewRecorder(inner FSMapper) *Recorder {
	return &Recorder{Inner: inner, seen: map[uint64]recorded{}}
}

// Used implements FSMapper. The answer is Inner's, unchanged.
func (r *Recorder) Used(p Partition) ([]Extent, error) {
	used, err := r.Inner.Used(p)
	r.seen[p.Start] = recorded{used, err}
	return used, err
}

// Handles implements PartitionMapper: Recorder lists what its inner mapper lists.
func (r *Recorder) Handles(p Partition) bool { return mappable(r.Inner, p) }

// Replay is an FSMapper that answers with what Recorder was told, and says the partition cannot be listed for one it never saw.
func (r *Recorder) Replay() FSMapper { return replay{r} }

type replay struct{ r *Recorder }

func (p replay) Used(part Partition) ([]Extent, error) {
	if s, ok := p.r.seen[part.Start]; ok {
		return s.used, s.err
	}
	return nil, noFsmap("the partition was not listed")
}

func (p replay) Handles(part Partition) bool { return mappable(p.r.Inner, part) }

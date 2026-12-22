package guestagent

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcompare"
	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

// progressEvery is the shortest wait between two progress reports of a first copy.
const progressEvery = time.Second

// trackerState is what a disk's report says about how its changes are found.
func (st *state) trackerState(disk int) string {
	switch {
	case st.tracker == nil:
		return guestlink.TrackerCompare
	case st.untrusted[uint8(disk)]:
		return guestlink.TrackerUntrusted
	}
	return guestlink.TrackerTracking
}

// firstCopy copies every disk of the guest, used blocks first (spec 8.3), and starts the tracker before it reads anything.
// Progress goes to the worker as the sender gets each window confirmed.
func (a *Agent) firstCopy(ctx context.Context, cmd guestlink.Command, send func(guestlink.Update)) (guestlink.Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := a.ensure(ctx, cmd.Planned, true)
	if err != nil {
		return guestlink.Report{}, err
	}
	start := a.now()
	covered := make([]uint64, len(st.disks))
	var cmu sync.Mutex
	var last time.Time
	report := func() guestlink.Report {
		rep := guestlink.Report{Pass: 1}
		for i, c := range covered {
			rep.Bytes += c
			z := st.sender.ZeroStats(uint8(i))
			rep.Disks = append(rep.Disks, guestlink.DiskReport{Disk: i, BytesCopied: c, Pass: 1, Tracker: st.trackerState(i), ZeroRanges: z.Ranges, ZeroBytes: z.Bytes})
		}
		return rep
	}
	a.progress = func(disk uint8, offset uint64) {
		cmu.Lock()
		defer cmu.Unlock()
		covered[disk] = offset
		if now := a.now(); now.Sub(last) >= progressEvery {
			last = now
			send(guestlink.Update{Report: report()})
		}
	}
	defer func() { a.progress = nil }()
	raw, err := a.cfg.Disks()
	if err != nil {
		return guestlink.Report{}, err
	}
	read := guestcopy.NewRecorder(a.announced("first copy"))
	if err := guestcopy.FirstCopy(ctx, st.sender, raw, cmd.Planned, read); err != nil {
		return guestlink.Report{}, err
	}
	st.readThrough = make([][]guestcopy.Extent, len(st.disks))
	for i, d := range st.disks {
		if used, err := guestcopy.UsedExtents(d.Size, d.Parts, read.Replay()); err == nil {
			st.readThrough[i] = used
		}
	}
	st.final.Seq = 1
	cmu.Lock()
	defer cmu.Unlock()
	for i, d := range st.disks {
		covered[i] = d.Size
	}
	rep := report()
	rep.Took = a.now().Sub(start)
	a.addDirty(st, &rep)
	return rep, nil
}

// pass sends what changed since the last confirmed pass (spec 7.1 step 1). On an agent that started with a new tracker after the
// first copy it sends nothing and says so, because the tracker cannot say what changed while the server was down (D461).
func (a *Agent) pass(ctx context.Context, cmd guestlink.Command) (guestlink.Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := a.ensure(ctx, cmd.Planned, false)
	if err != nil {
		return guestlink.Report{}, err
	}
	if st.trackerLost {
		st.trackerLost = false
		return guestlink.Report{Pass: st.final.Seq, TrackerLost: true}, nil
	}
	return a.runPass(ctx, st)
}

// runPass is one pass, ordinary or final, with what the tracker still holds marked afterwards. The caller holds a.mu.
func (a *Agent) runPass(ctx context.Context, st *state) (guestlink.Report, error) {
	rep, err := st.final.Run(ctx)
	if err != nil {
		return rep, err
	}
	a.addDirty(st, &rep)
	return rep, nil
}

// addDirty says what the next pass will send: what the tracker marks since this pass raised the generation. Without a tracker,
// or on a disk it missed a write on, the next pass compares the whole disk and sends what differs, which is not known before
// it runs, so the bytes this pass sent stand in for it.
func (a *Agent) addDirty(st *state, rep *guestlink.Report) {
	for i := range rep.Disks {
		d := &rep.Disks[i]
		switch {
		case st.tracker == nil || st.untrusted[uint8(d.Disk)]:
			d.BytesDirty = d.BytesCopied
		default:
			if n, err := st.tracker.Dirty(d.Disk); err == nil {
				d.BytesDirty = n
			}
		}
	}
}

// compare hashes every block of every disk and sends the blocks the worker's hashes say differ (spec 5). It also checks the
// tracker (D33, D254): a block that differs, lies in a written region and was never marked means the tracker missed a write,
// and that disk is marked untrusted, so every later pass on it is a compare. The written regions are the blocks in use of the
// mounted filesystems and everything outside them, which a first copy reads too (D272). A disk already untrusted, and a system
// with no tracker, have nothing left to check. A resync compare (cmd.Resync, the first one after a lost worker was replaced)
// checks nothing either: what differs there is what the lost worker had not received, not a write the tracker missed (#883).
func (a *Agent) compare(ctx context.Context, cmd guestlink.Command) (guestlink.Report, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := a.ensure(ctx, cmd.Planned, false)
	if err != nil {
		return guestlink.Report{}, err
	}
	start := a.now()
	rep := guestlink.Report{Pass: st.final.Seq}
	for i, d := range st.disks {
		opt := guestcompare.Options{}
		var check *selfCheck
		// A compare reads and sends the regions a first copy reads: the free space of a filesystem holds what deleted files left,
		// which the first copy sent as zeros and nothing reads (#644). Regions that cannot be listed leave the whole disk.
		written, werr := guestcopy.UsedExtents(d.Size, d.Parts, a.announced("compare"))
		if werr == nil {
			opt.Only = written
		}
		if st.tracker != nil && !st.untrusted[uint8(i)] && !cmd.Resync {
			if werr != nil {
				return guestlink.Report{}, fmt.Errorf("disk %s: the regions written could not be listed: %w", d.Name, werr)
			}
			check = &selfCheck{st: st}
			opt.Tracker, opt.Written = check, written
			// Space the file system gave out since the disk was last read whole can differ from the copy with no write to mark: it
			// reads as zeros through the file and holds old bytes on the disk (fallocate, #941). It is compared and sent, but a
			// difference there is not a missed write.
			if i < len(st.readThrough) && st.readThrough[i] != nil {
				opt.Written = guestcopy.Intersect(written, st.readThrough[i])
			}
		}
		res, err := guestcompare.Compare(ctx, st.sender, st.srcs[i], d.Size, uint8(i), opt)
		if err != nil {
			return guestlink.Report{}, err
		}
		if res.Unchecked > 0 {
			a.logf("disk %s: %d blocks in space given out since the disk was last read whole differed and were sent; the tracker is not blamed for them, because space given out and never written differs without a write (#941)", d.Name, res.Unchecked)
		}
		if werr == nil {
			for len(st.readThrough) < len(st.disks) {
				st.readThrough = append(st.readThrough, nil)
			}
			st.readThrough[i] = written
		}
		if check != nil && check.err != nil {
			return guestlink.Report{}, fmt.Errorf("disk %s: the tracker could not be read: %w", d.Name, check.err)
		}
		if res.TrackerErr != nil {
			return guestlink.Report{}, fmt.Errorf("disk %s: the tracker could not catch up with the writes: %w", d.Name, res.TrackerErr)
		}
		if res.CaughtUp > 0 {
			a.logf("disk %s: %d blocks differed before the tracker had been told of the writes (their events were on the way) and were marked once it caught up; %d are still unmarked", d.Name, res.CaughtUp, res.UnmarkedCount)
		}
		if res.Untrusted {
			a.logf("disk %s: %d blocks differed that the tracker never marked, first %v: every pass on it is now a compare", d.Name, res.UnmarkedCount, res.Unmarked)
		}
		rep.Bytes += res.Sent
		dr := guestlink.DiskReport{Disk: i, BytesCopied: res.Sent, Sent: res.Sent, Pass: st.final.Seq, Tracker: st.trackerState(i), Unmarked: res.UnmarkedCount}
		if len(res.Unmarked) > 0 {
			dr.FirstUnmarked = res.Unmarked[0]
		}
		rep.Disks = append(rep.Disks, dr)
	}
	if err := st.sender.Deliver(ctx, nil); err != nil {
		return guestlink.Report{}, err
	}
	st.trackerLost = false // every disk was compared, so what the new tracker never marked was found
	rep.Took = a.now().Sub(start)
	a.addDirty(st, &rep)
	return rep, nil
}

// selfCheck is the compare's view of the tracker: whether a block is marked, and the way to say the tracker missed one.
type selfCheck struct {
	st  *state
	err error // the first time the tracker could not be read
}

func (c *selfCheck) Marked(disk uint8, block uint64) bool {
	ok, err := c.st.tracker.Marked(int(disk), block, c.st.final.Confirmed)
	if err != nil {
		// a tracker that cannot be read must not be blamed for a write it may have marked; the compare fails with the error
		if c.err == nil {
			c.err = err
		}
		return true
	}
	return ok
}

// CatchUp asks a tracker that learns of writes late (the Windows one) to read the events of the writes that have completed.
// A tracker that marks at once, as the kernel's programs do on Linux, has nothing to catch up on.
func (c *selfCheck) CatchUp() error {
	if cu, ok := c.st.tracker.(interface{ CatchUp() error }); ok {
		return cu.CatchUp()
	}
	return nil
}

func (c *selfCheck) MarkUntrusted(disk uint8) {
	if c.st.untrusted == nil {
		c.st.untrusted = map[uint8]bool{}
	}
	c.st.untrusted[disk] = true
}

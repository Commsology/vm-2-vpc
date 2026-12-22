package guestwin

import (
	"context"
	"crypto/tls"
	"io"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestcopy"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/guesttrack"
)

func agentDeps(t *testing.T, r *rig) AgentDeps {
	f := newShadows()
	return AgentDeps{
		Settings: guestlink.Settings{WorkerAddr: "10.0.0.9:7000"},
		Cert:     tls.Certificate{},
		Tracker:  r.open(),
		Disks:    func() ([]guestcopy.Disk, error) { return shadowDisks(), nil },
		Shadows:  f.s,
		Logf:     func(string, ...any) {},
	}
}

func TestTheWindowsAgentConfigListsDisksMapsNTFSFromShadowCopiesAndTracksWrites(t *testing.T) {
	r := newRig(t)
	cfg := AgentConfig(agentDeps(t, r))
	if cfg.Disks == nil || cfg.Mapper == nil || cfg.FinalSources == nil || cfg.Tracker == nil || cfg.NewCutover == nil {
		t.Fatalf("a field of the config is not set: %+v", cfg)
	}
	d, err := cfg.Disks()
	if err != nil || len(d) != 2 {
		t.Fatalf("%v %v", d, err)
	}
	h, ok := cfg.Mapper.(guestcopy.PartitionMapper)
	if !ok || !h.Handles(guestcopy.Partition{FSType: "ntfs", Mount: "v"}) || h.Handles(guestcopy.Partition{FSType: "ext4", Mount: "/"}) {
		t.Fatal("the mapper must claim NTFS volumes, or UsedExtents would skip them and read every volume whole")
	}
	tr := cfg.Tracker([]guesttrack.Disk{{Name: DiskName(0), Size: 10 * blk}})
	if tr == nil {
		t.Fatal("a plan whose disks the service tracks gets a tracker")
	}
}

func TestAPlanDiskTheServiceDoesNotTrackGivesNoTrackerSoEveryPassIsACompare(t *testing.T) {
	r := newRig(t)
	var logged string
	deps := agentDeps(t, r)
	deps.Logf = func(f string, a ...any) { logged = f }
	cfg := AgentConfig(deps)
	if tr := cfg.Tracker([]guesttrack.Disk{{Name: DiskName(7), Size: 10 * blk}}); tr != nil {
		t.Fatal("a nil *AgentTracker inside the interface would be called and crash; the answer must be a nil interface")
	}
	if !strings.Contains(logged, "compare") {
		t.Fatalf("the reason must be logged: %q", logged)
	}
}

func TestTheWindowsAgentCannotStopTheSourceYet(t *testing.T) {
	r := newRig(t)
	cfg := AgentConfig(agentDeps(t, r))
	c, err := cfg.NewCutover(nil, []string{"10.0.0.9"})
	if err != nil {
		t.Fatal(err)
	}
	rep := c.Stop(context.Background(), guestlink.StopSettings{Fence: true, Quiesce: true, WatchdogSeconds: 60}, nil)
	if !rep.Abandoned || rep.Final {
		t.Fatalf("%+v", rep)
	}
}

func TestTheFinalSourcesOfTheConfigAreTheShadowCopiesOfTheAgent(t *testing.T) {
	r := newRig(t)
	deps := agentDeps(t, r)
	cfg := AgentConfig(deps)
	raw := []io.ReaderAt{strings.NewReader(""), strings.NewReader("")}
	_, release, err := cfg.FinalSources(context.Background(), shadowDisks(), raw)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestTheWindowsAgentConfigAnswersTheSystemCheckWithBitLockerFacts(t *testing.T) {
	r := newRig(t)
	deps := agentDeps(t, r)
	deps.BitLocker = fakeBitLocker{out: []byte(`[{"DriveLetter":"E:","ConversionStatus":1,"ProtectionStatus":0,"EncryptionMethod":6}]`)}
	cfg := AgentConfig(deps)
	if cfg.System == nil {
		t.Fatal("the agent cannot answer a check: the engine would refuse every Windows move for that")
	}
	f := cfg.System()
	if len(f.BitLocker) != 1 || f.BitLocker[0].Letter != "E:" || f.BitLocker[0].State != guestlink.BitLockerSuspended {
		t.Fatalf("facts %+v", f)
	}
}

func TestTheWindowsAgentWithNoBitLockerReaderRefusesRatherThanGuess(t *testing.T) {
	r := newRig(t)
	cfg := AgentConfig(agentDeps(t, r))
	if f := cfg.System(); !f.BitLockerUnreadable {
		t.Fatalf("facts %+v", f)
	}
}

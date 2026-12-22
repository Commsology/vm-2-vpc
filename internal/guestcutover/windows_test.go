package guestcutover

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
)

func newWindowsRig() (*rig, *Cutover) {
	r := &rig{}
	return r, NewWindowsWith(rigFinal{r}, []string{"10.1.0.4"}, rigFence{r}, rigPower{r})
}

func TestAWindowsStopFencesRunsTheFinalPassAndPowersOffAndFreezesNothing(t *testing.T) {
	r, c := newWindowsRig()
	rep := c.Stop(context.Background(), guestlink.StopSettings{Fence: true, Quiesce: true, WatchdogSeconds: 60}, nil)
	if !rep.Final || rep.Abandoned || rep.Error != "" {
		t.Fatalf("%+v", rep)
	}
	if got, want := r.seen(), []string{"fence-on 10.1.0.4", "final-pass", "power-off"}; !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

func TestAWindowsStopWithoutTheFenceSettingDoesNotFence(t *testing.T) {
	r, c := newWindowsRig()
	rep := c.Stop(context.Background(), guestlink.StopSettings{Quiesce: true, WatchdogSeconds: 60}, nil)
	if !rep.Final {
		t.Fatalf("%+v", rep)
	}
	if got, want := r.seen(), []string{"final-pass", "power-off"}; !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

func TestAWindowsStopWhoseFenceFailsIsAbandonedAndNothingIsSentOrPoweredOff(t *testing.T) {
	r, c := newWindowsRig()
	r.fenceErr = errors.New("a firewall rule of the fence could not be made")
	rep := c.Stop(context.Background(), guestlink.StopSettings{Fence: true, WatchdogSeconds: 60}, nil)
	if !rep.Abandoned || rep.Final {
		t.Fatalf("%+v", rep)
	}
	if got := r.seen(); slices.Contains(got, "final-pass") || slices.Contains(got, "power-off") {
		t.Fatalf("calls %v", got)
	}
	if Quiet() {
		t.Fatal("the agent was left quiet")
	}
}

func TestAWindowsStopWhoseFinalPassFailsRemovesTheFenceAndDoesNotPowerOff(t *testing.T) {
	r, c := newWindowsRig()
	r.finalErr = errors.New("the worker went away")
	rep := c.Stop(context.Background(), guestlink.StopSettings{Fence: true, WatchdogSeconds: 60}, nil)
	if !rep.Abandoned || rep.Final {
		t.Fatalf("%+v", rep)
	}
	if got, want := r.seen(), []string{"fence-on 10.1.0.4", "final-pass", "fence-off"}; !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

func TestAWindowsPowerOffThatFailsIsReportedAndTheFenceStaysUp(t *testing.T) {
	r, c := newWindowsRig()
	r.powerErr = errors.New("the shutdown could not be started")
	rep := c.Stop(context.Background(), guestlink.StopSettings{Fence: true, WatchdogSeconds: 60}, nil)
	if !rep.Final || rep.Error == "" {
		t.Fatalf("%+v", rep)
	}
	if slices.Contains(r.seen(), "fence-off") {
		t.Fatalf("a confirmed stop must not lift its fence: %v", r.seen())
	}
}

func TestAWindowsCutoverAnswersARelease(t *testing.T) {
	_, c := newWindowsRig()
	rep := c.Handle(context.Background(), guestlink.Command{Op: guestlink.OpRelease}, nil)
	if rep.Final {
		t.Fatalf("%+v", rep)
	}
}

func TestNewWindowsUsesTheNetshFenceAndTheSystemShutdown(t *testing.T) {
	c, err := NewWindows(rigFinal{&rig{}}, []string{"10.1.0.4"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.cfg.Fence.(NetshFence); !ok {
		t.Fatalf("fence %T", c.cfg.Fence)
	}
	if _, ok := c.cfg.Power.(WinPower); !ok {
		t.Fatalf("power %T", c.cfg.Power)
	}
	if !slices.Equal(c.cfg.Allow, []string{"10.1.0.4"}) {
		t.Fatalf("allow %v", c.cfg.Allow)
	}
}

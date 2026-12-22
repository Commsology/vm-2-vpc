package guestcutover

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

type fakeShutdown struct {
	calls     []string
	privErr   error
	shutErr   error
	force     bool
	reboot    bool
	timeout   uint32
	reason    uint32
	shutdowns int
}

func (f *fakeShutdown) EnableShutdownPrivilege() error {
	f.calls = append(f.calls, "privilege")
	return f.privErr
}

func (f *fakeShutdown) Shutdown(force, reboot bool, timeout, reason uint32) error {
	f.calls = append(f.calls, "shutdown")
	f.force, f.reboot, f.timeout, f.reason = force, reboot, timeout, reason
	return f.shutErr
}

func TestWinPowerEnablesThePrivilegeThenShutsDownForcedWithNoRestartAndNoDelay(t *testing.T) {
	f := &fakeShutdown{}
	if err := (WinPower{API: f}).PowerOff(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"privilege", "shutdown"}) {
		t.Fatalf("%v", f.calls)
	}
	if !f.force || f.reboot || f.timeout != 0 {
		t.Fatalf("force %v reboot %v timeout %d", f.force, f.reboot, f.timeout)
	}
	// planned: the event log records an expected shutdown, not an unexpected one
	if f.reason != 0x80000000 {
		t.Fatalf("reason %#x", f.reason)
	}
}

func TestWinPowerThatCannotGetThePrivilegeDoesNotAskForAShutdown(t *testing.T) {
	f := &fakeShutdown{privErr: errors.New("Access is denied. on host WIN-ABC")}
	err := (WinPower{API: f}).PowerOff()
	if err == nil || slices.Contains(f.calls, "shutdown") {
		t.Fatalf("%v %v", err, f.calls)
	}
	if strings.Contains(err.Error(), "WIN-ABC") || strings.Contains(err.Error(), "Access") {
		t.Fatalf("host text in the error: %v", err)
	}
}

func TestWinPowerThatIsRefusedTheShutdownSaysSoWithoutHostText(t *testing.T) {
	f := &fakeShutdown{shutErr: errors.New("another user is logged on to WIN-ABC")}
	err := (WinPower{API: f}).PowerOff()
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "WIN-ABC") {
		t.Fatalf("host text in the error: %v", err)
	}
}

func TestWindowsErrorCarriesTheCodeAndNoText(t *testing.T) {
	if got := windowsCodeError("initiate the shutdown", 1115).Error(); got != "initiate the shutdown failed (Windows error 1115)" {
		t.Fatal(got)
	}
}

func TestWinPowerKeepsTheWindowsErrorNumberOfARefusedShutdown(t *testing.T) {
	f := &fakeShutdown{shutErr: windowsCodeError("initiate the shutdown", 1115)}
	err := (WinPower{API: f}).PowerOff()
	if err == nil || !strings.Contains(err.Error(), "Windows error 1115") {
		t.Fatalf("%v", err)
	}
}

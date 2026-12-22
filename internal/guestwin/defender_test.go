package guestwin

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestinstall"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

type fakeGuard struct {
	detections []string
	exists     bool
	running    bool
	err        error
	asked      []string
	exclusions map[string]bool
	order      []string
	waits      int
	rig        *installRig
}

func (g *fakeGuard) Detections(path string, since time.Time) ([]string, error) {
	g.asked = append(g.asked, path)
	return g.detections, g.err
}
func (g *fakeGuard) AddExclusion(path string) error {
	if g.exclusions == nil {
		g.exclusions = map[string]bool{}
	}
	g.exclusions[path] = true
	g.order = append(g.order, "exclude")
	return g.err
}
func (g *fakeGuard) RemoveExclusion(path string) error            { delete(g.exclusions, path); return nil }
func (g *fakeGuard) ServiceState(name string) (bool, bool, error) { return g.exists, g.running, nil }

func guardedRig(g *fakeGuard) *installRig {
	r := newInstallRig()
	g.exists, g.running = true, true
	g.rig = r
	r.o.Guard = g
	r.o.Wait = func(time.Duration) { g.waits++ }
	return r
}

func TestInstallChecksAfterTheStartThatTheFileTheServiceAndDefenderAreFine(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(r.o.Dir, BinaryName); len(g.asked) == 0 || g.asked[0] != want {
		t.Fatalf("Defender was asked about %v, want %s", g.asked, want)
	}
	if g.waits == 0 {
		t.Error("the check did not wait for Defender, which scans after the write")
	}
}

func TestInstallFailsNamingDefenderAndBothFixesWhenTheFileWasRemoved(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	r.o.Wait = func(time.Duration) { delete(r.fs.files, filepath.Join(r.o.Dir, BinaryName)) } // quarantine while we wait
	_, err := Install(r.o)
	checkDefenderError(t, err, "missing")
}

func TestInstallFailsWhenDefenderLoggedADetectionForTheFile(t *testing.T) {
	_, err := Install(guardedRig(&fakeGuard{detections: []string{"1117 Trojan:Win32/Bearfoos.A!ml"}}).o)
	checkDefenderError(t, err, "1117")
}

func TestInstallFailsWhenTheServiceIsGone(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	r.o.Wait = func(time.Duration) { g.exists, g.running = false, false }
	_, err := Install(r.o)
	checkDefenderError(t, err, "service")
}

func TestInstallFailsTheSameWayWhenWindowsRefusesTheWriteAsAVirus(t *testing.T) {
	r := guardedRig(&fakeGuard{})
	r.fs.writeErr = &blockErr{syscall.Errno(225)}
	_, err := Install(r.o)
	checkDefenderError(t, err, "")
}

type blockErr struct{ e error }

func (b *blockErr) Error() string {
	return "write: Operation did not complete successfully because the file contains a virus or potentially unwanted software."
}
func (b *blockErr) Unwrap() error { return b.e }

func checkDefenderError(t *testing.T, err error, cause string) {
	t.Helper()
	if err == nil || help.CodeOf(err) != "agent-removed-by-defender" {
		t.Fatalf("err = %v, want code agent-removed-by-defender", err)
	}
	for _, want := range []string{"Defender", "signed", "exclusion", `C:\ProgramData\v2v-guest`, cause} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q: %v", want, err)
		}
	}
}

func TestAnInstallWithNoGuardIsUnchanged(t *testing.T) {
	if _, err := Install(newInstallRig().o); err != nil {
		t.Fatal(err)
	}
}

func TestParseDefenderEventsKeepsOnlyLinesThatNameTheFile(t *testing.T) {
	out := "1116|Trojan:Win32/X|file:_C:\\ProgramData\\v2v-guest\\v2v-guest.exe\n1117|Trojan:Win32/Y|file:_C:\\Other\\a.exe\n\n"
	got := parseDetections(out, `C:\ProgramData\v2v-guest\v2v-guest.exe`)
	if len(got) != 1 || !strings.HasPrefix(got[0], "1116") {
		t.Fatalf("got %v", got)
	}
}

func TestDefenderScriptReadsEvents1116And1117SinceATimeAndToleratesNone(t *testing.T) {
	s := detectionScript(time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	for _, want := range []string{"Microsoft-Windows-Windows Defender/Operational", "1116,1117", "SilentlyContinue", "2026-12-21T10:00:00"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
}

func TestBlockedByDefenderRecognisesTheWindowsErrorsAndText(t *testing.T) {
	for _, e := range []error{syscall.Errno(225), syscall.Errno(226), errors.New("the file contains a virus or potentially unwanted software")} {
		if !BlockedByDefender(e) {
			t.Errorf("%v not recognised", e)
		}
	}
	if BlockedByDefender(errors.New("access denied")) || BlockedByDefender(nil) {
		t.Error("recognised something else")
	}
}

func TestInstallAddsNoExclusionUnlessAskedTo(t *testing.T) {
	g := &fakeGuard{}
	if _, err := Install(guardedRig(g).o); err != nil {
		t.Fatal(err)
	}
	if len(g.exclusions) != 0 {
		t.Fatalf("an exclusion was added without the option: %v", g.exclusions)
	}
}

func TestInstallWithTheOptionExcludesTheFolderBeforeTheFileIsWrittenAndSaysSo(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	r.o.DefenderExclusion = true
	var said []string
	r.o.Say = func(format string, a ...any) { said = append(said, fmt.Sprintf(format, a...)) }
	r.fs.beforeWrite = func() {
		if !g.exclusions[binOf(r)] {
			t.Error("the file was written before the agent's file was excluded")
		}
	}
	l, err := Install(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if !g.exclusions[binOf(r)] || len(g.exclusions) != 1 {
		t.Fatalf("exclusions %v", g.exclusions)
	}
	if len(said) == 0 || !strings.Contains(strings.Join(said, "\n"), binOf(r)) || !strings.Contains(strings.Join(said, "\n"), "exclusion") {
		t.Errorf("the install did not say what it changes: %v", said)
	}
	if !slices.Contains(l.Objects, guestinstall.Object{Kind: KindExclusion, Path: binOf(r)}) {
		t.Errorf("ledger %v", l.Objects)
	}
}

func TestUninstallRemovesTheExclusionTheInstallAdded(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	r.o.DefenderExclusion = true
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if len(g.exclusions) != 0 {
		t.Fatalf("the exclusion stayed: %v", g.exclusions)
	}
}

func TestUninstallLeavesAnExclusionTheAgentDidNotAdd(t *testing.T) {
	r0 := newInstallRig()
	g := &fakeGuard{exclusions: map[string]bool{binOf(r0): true}}
	r := guardedRig(g)
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if !g.exclusions[binOf(r)] {
		t.Fatal("uninstall removed an exclusion it did not add")
	}
}

func TestALedgerCannotNameAnotherFolderForTheExclusion(t *testing.T) {
	r := guardedRig(&fakeGuard{})
	err := r.o.validate(guestinstall.Ledger{Objects: []guestinstall.Object{{Kind: KindExclusion, Path: `C:\Windows`}}})
	if err == nil {
		t.Fatal("a forged ledger could make uninstall remove the exclusion of another path")
	}
}

func TestOptionWithoutAGuardIsRefused(t *testing.T) {
	r := newInstallRig()
	r.o.DefenderExclusion = true
	if _, err := Install(r.o); err == nil {
		t.Fatal("no way to add the exclusion, yet the install went on")
	}
}

func binOf(r *installRig) string { return filepath.Join(r.o.Dir, BinaryName) }

func TestTheExclusionIsOnlyAddedAfterTheFolderIsCheckedAsWritableBySystemAndAdministratorsOnly(t *testing.T) {
	g := &fakeGuard{}
	r := guardedRig(g)
	r.o.DefenderExclusion = true
	r.fs.untrustedAfterMkdir = errors.New("the folder is owned by someone else")
	_, err := Install(r.o)
	if err == nil || !strings.Contains(err.Error(), "someone else") {
		t.Fatalf("err = %v", err)
	}
	if len(g.exclusions) != 0 {
		t.Fatalf("an exclusion was added for a folder that failed the check: %v", g.exclusions)
	}
}

func TestTheExclusionNamesOneFileNotAFolderOrAWildcard(t *testing.T) {
	s := exclusionScript("Add", `C:\ProgramData\v2v-guest\v2v-guest.exe`)
	if strings.Contains(s, "*") || !strings.HasSuffix(s, `v2v-guest.exe'`) {
		t.Errorf("script %s", s)
	}
}

package guestwin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/guestinstall"
)

type fakeFS struct {
	dirs, files map[string]bool
	data        map[string][]byte
	restricted  []string
	inUse       map[string]bool // files that are a running program
	deferred    []string
	untrusted   error // what CheckFolder says about an existing folder
	// untrustedAfterMkdir is what CheckFolder says about a folder this fake made, as when its access list is not as asked
	untrustedAfterMkdir error
	mkdirs              int
	beforeWrite         func()
	writeErr            error // what WriteFile says, as when Defender refuses the write
}

func newFS() *fakeFS {
	return &fakeFS{dirs: map[string]bool{}, files: map[string]bool{}, data: map[string][]byte{}, inUse: map[string]bool{}}
}

func (f *fakeFS) Exists(p string) (bool, error) { return f.dirs[p] || f.files[p], nil }
func (f *fakeFS) CheckFolder(p string) error {
	if f.untrusted != nil {
		return f.untrusted
	}
	return f.untrustedAfterMkdir
}
func (f *fakeFS) MkdirNew(p string) error {
	f.mkdirs++
	if f.dirs[p] {
		return fmt.Errorf("mkdir %s: %w", p, os.ErrExist)
	}
	f.dirs[p] = true
	f.restricted = append(f.restricted, p)
	return nil
}
func (f *fakeFS) WriteFile(p string, b []byte) error {
	if f.beforeWrite != nil && strings.HasSuffix(p, BinaryName) {
		f.beforeWrite()
	}
	if f.writeErr != nil && strings.HasSuffix(p, BinaryName) {
		return f.writeErr
	}
	if f.inUse[p] {
		return ErrInUse
	}
	f.files[p], f.data[p] = true, b
	return nil
}
func (f *fakeFS) ReadFile(p string) ([]byte, error) {
	if !f.files[p] {
		return nil, fmt.Errorf("read %s: %w", p, os.ErrNotExist)
	}
	return f.data[p], nil
}
func (f *fakeFS) Remove(p string) error {
	if f.inUse[p] {
		return ErrInUse
	}
	delete(f.files, p)
	return nil
}
func (f *fakeFS) RemoveAll(p string) error {
	for q := range f.files {
		if strings.HasPrefix(q, p) && f.inUse[q] {
			return ErrInUse
		}
	}
	for q := range f.files {
		if strings.HasPrefix(q, p) {
			delete(f.files, q)
		}
	}
	delete(f.dirs, p)
	return nil
}
func (f *fakeFS) RemoveAfterExit(paths ...string) error {
	f.deferred = append(f.deferred, paths...)
	for _, p := range paths {
		delete(f.files, p)
		delete(f.dirs, p)
		for q := range f.files {
			if strings.HasPrefix(q, p) {
				delete(f.files, q)
			}
		}
	}
	return nil
}

type fakeServices struct {
	created map[string]string // name to program
	args    map[string][]string
	running map[string]bool
	policy  map[string]RecoveryPolicy
	// forget makes the service manager keep no recovery settings, as a manager that ignored them would
	forget bool
	// creates and stops count the calls; onStop runs when a service is stopped
	creates, stops int
	onStop         func()
}

func (s *fakeServices) SetRecovery(name string, p RecoveryPolicy) error {
	if s.policy == nil {
		s.policy = map[string]RecoveryPolicy{}
	}
	if !s.forget {
		s.policy[name] = p
	}
	return nil
}
func (s *fakeServices) Recovery(name string) (RecoveryPolicy, error) { return s.policy[name], nil }

func (s *fakeServices) Create(name, display, exe string, args ...string) error {
	s.creates++
	if _, ok := s.created[name]; ok {
		return errors.New("the service already exists")
	}
	s.created[name], s.args[name] = exe, args
	return nil
}
func (s *fakeServices) Start(name string) error { s.running[name] = true; return nil }
func (s *fakeServices) Stop(name string) error {
	s.stops++
	delete(s.running, name)
	if s.onStop != nil {
		s.onStop()
	}
	return nil
}
func (s *fakeServices) Delete(name string) error {
	delete(s.created, name)
	return nil
}

// fakeJournals are the USN journals of the volumes: a volume with no entry has none.
type fakeJournals struct {
	active map[string]bool
	made   []string
}

func (j *fakeJournals) Volumes() ([]string, error) {
	return []string{"C:", "E:"}, nil
}
func (j *fakeJournals) Active(v string) (bool, error) { return j.active[v], nil }
func (j *fakeJournals) Create(v string) error {
	j.active[v] = true
	j.made = append(j.made, v)
	return nil
}
func (j *fakeJournals) Delete(v string) error { delete(j.active, v); return nil }

type fakeFence struct {
	offs int
	err  error
}

func (f *fakeFence) Off() error { f.offs++; return f.err }

type installRig struct {
	fence *fakeFence
	fs    *fakeFS
	svc   *fakeServices
	sess  *fakeSession
	jr    *fakeJournals
	o     Options
}

func newInstallRig() *installRig {
	r := &installRig{fs: newFS(), svc: &fakeServices{created: map[string]string{}, args: map[string][]string{}, running: map[string]bool{}}}
	r.sess = &fakeSession{src: &fakeSource{files: map[string][]Event{}}}
	r.jr = &fakeJournals{active: map[string]bool{"C:": true}} // C: had a journal before the agent came; E: had none
	r.fence = &fakeFence{}
	r.o = Options{
		Fence: r.fence,
		Dir:   `C:\ProgramData\v2v-guest`, Binary: []byte("per-move file"), Services: r.svc, FS: r.fs, Session: r.sess, Journals: r.jr,
		IsAdmin: func() bool { return true },
		Version: func() (uint32, uint32, uint32) { return 10, 0, 17763 },
	}
	return r
}

// everything lists what exists on the fake machine, one line each.
func (r *installRig) everything() []string {
	var out []string
	for p := range r.fs.dirs {
		out = append(out, "dir "+p)
	}
	for p := range r.fs.files {
		out = append(out, "file "+p)
	}
	for n := range r.svc.created {
		out = append(out, "service "+n)
	}
	if r.sess.running {
		out = append(out, "etw-session "+SessionName)
	}
	for _, v := range r.jr.made {
		if r.jr.active[v] {
			out = append(out, "usn-journal "+v)
		}
	}
	sort.Strings(out)
	return out
}

func TestInstallMakesTheDataFolderTheProgramAndTheServiceAndStartsIt(t *testing.T) {
	r := newInstallRig()
	l, err := Install(r.o)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(r.o.Dir, BinaryName)
	if !r.fs.dirs[r.o.Dir] || string(r.fs.data[bin]) != "per-move file" {
		t.Fatalf("folder or program missing: %v", r.everything())
	}
	if !slices.Contains(r.fs.restricted, r.o.Dir) {
		t.Fatal("the data folder was not restricted to SYSTEM and Administrators")
	}
	if r.svc.created[ServiceName] != bin || !slices.Equal(r.svc.args[ServiceName], []string{"run"}) || !r.svc.running[ServiceName] {
		t.Fatalf("service %v %v running %v", r.svc.created, r.svc.args, r.svc.running)
	}
	if len(l.Objects) != 4 {
		t.Fatalf("ledger %v", l.Objects)
	}
}

func TestInstallRefusesAnyoneButAnAdministratorAndChangesNothing(t *testing.T) {
	r := newInstallRig()
	r.o.IsAdmin = func() bool { return false }
	if _, err := Install(r.o); err == nil || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("err = %v", err)
	}
	if len(r.everything()) != 0 {
		t.Fatalf("a refused install left %v", r.everything())
	}
}

func TestInstallRefusesADataFolderThatExistsAndWasNotMadeByTheAgent(t *testing.T) {
	r := newInstallRig()
	r.fs.dirs[r.o.Dir] = true // anyone can make a folder under ProgramData, and would own it
	if _, err := Install(r.o); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v", err)
	}
	if len(r.svc.created) != 0 || len(r.fs.restricted) != 0 || len(r.fs.files) != 0 {
		t.Fatal("a refused install changed something")
	}
}

// A removed agent leaves its program file until the next restart (Windows cannot delete the file of the program that removes it, #910).
// Installing over that leftover would have the pending delete remove the new program at the next restart, so the install refuses,
// before it changes anything, and says to restart the server first.
func TestInstallOverTheLeftoverOfARemovedAgentSaysToRestartTheServerFirst(t *testing.T) {
	r := newInstallRig()
	r.fs.dirs[r.o.Dir] = true
	bin := filepath.Join(r.o.Dir, BinaryName)
	r.fs.files[bin], r.fs.data[bin] = true, []byte("old program")
	_, err := Install(r.o)
	if err == nil || !strings.Contains(err.Error(), "restart the server") || !strings.Contains(err.Error(), BinaryName) {
		t.Fatalf("err = %v", err)
	}
	if len(r.svc.created) != 0 || len(r.fs.restricted) != 0 || string(r.fs.data[bin]) != "old program" {
		t.Fatalf("a refused install changed something: %v", r.everything())
	}
}

func TestOnlyTheJournalsTheAgentMadeAreInTheLedgerAndRemoved(t *testing.T) {
	r := newInstallRig()
	_, _ = Install(r.o)
	if err := EnsureJournals(r.o); err != nil {
		t.Fatal(err)
	}
	if err := EnsureJournals(r.o); err != nil { // a second start makes nothing more
		t.Fatal(err)
	}
	l, _ := r.o.load()
	var journals []string
	for _, o := range l.Objects {
		if o.Kind == KindJournal {
			journals = append(journals, o.Path)
		}
	}
	if !slices.Equal(journals, []string{"E:"}) || !slices.Equal(r.jr.made, []string{"E:"}) {
		t.Fatalf("ledger %v, made %v: C: had a journal before the agent, so it is not the agent's to delete", journals, r.jr.made)
	}
	if _, err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if r.jr.active["E:"] || !r.jr.active["C:"] {
		t.Fatalf("journals after uninstall %v", r.jr.active)
	}
}

func TestInstallRefusesWindowsOlderThanServer2016AndChangesNothing(t *testing.T) {
	r := newInstallRig()
	r.o.Version = func() (uint32, uint32, uint32) { return 6, 3, 9600 }
	if _, err := Install(r.o); err == nil || !strings.Contains(err.Error(), "Windows Server 2016") {
		t.Fatalf("err = %v", err)
	}
	if len(r.everything()) != 0 {
		t.Fatalf("a refused install left %v", r.everything())
	}
}

// The ledger test of spec 8.2: everything that exists on the machine after install and after the service has started its
// session is in the ledger, and uninstall leaves nothing.
func TestUninstallRemovesEveryObjectInstallCreatedAndTheSessionTheServiceStarted(t *testing.T) {
	r := newInstallRig()
	l, err := Install(r.o)
	if err != nil {
		t.Fatal(err)
	}
	r.sess.running = true                       // the service starts the session when it runs
	if err := EnsureJournals(r.o); err != nil { // and makes a journal where a volume has none
		t.Fatal(err)
	}
	l, _ = r.o.load()
	r.fs.files[filepath.Join(r.o.Dir, EtwDir, "v2v-etw-000001.etl")] = true
	r.fs.files[filepath.Join(r.o.Dir, StateFile)] = true

	var ledger []string
	for _, o := range l.Objects {
		ledger = append(ledger, o.Kind+" "+o.Path)
	}
	for _, line := range r.everything() {
		kind, path, _ := strings.Cut(line, " ")
		covered := slices.Contains(ledger, line) || kind == "file" && strings.HasPrefix(path, r.o.Dir) // a folder is removed with its files
		if !covered {
			t.Errorf("%q is on the machine and not in the ledger %v", line, ledger)
		}
	}

	removed, err := Uninstall(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if rest := r.everything(); len(rest) != 0 {
		t.Fatalf("uninstall left %v", rest)
	}
	if r.sess.stops != 1 || r.svc.running[ServiceName] {
		t.Fatalf("session stops %d, service running %v", r.sess.stops, r.svc.running)
	}
	if len(removed) != len(l.Objects) {
		t.Fatalf("removed %v of %v", removed, l.Objects)
	}
}

func TestUninstallStopsTheSessionBeforeItRemovesTheFolderThatHoldsItsFile(t *testing.T) {
	r := newInstallRig()
	l, _ := Install(r.o)
	kinds := []string{}
	for _, o := range l.Objects {
		kinds = append(kinds, o.Kind)
	}
	if !(slices.Index(kinds, "etw-session") > slices.Index(kinds, "dir") && slices.Index(kinds, "service") > slices.Index(kinds, "file")) {
		t.Fatalf("ledger order %v: later objects are removed first", kinds)
	}
}

func TestARunningProgramIsRemovedAfterItExitsAndTheFolderWithIt(t *testing.T) {
	r := newInstallRig()
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(r.o.Dir, BinaryName)
	r.fs.inUse[bin] = true // uninstall runs from the installed program
	removed, err := Uninstall(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if rest := r.everything(); len(rest) != 0 {
		t.Fatalf("left %v", rest)
	}
	if !slices.Equal(r.fs.deferred, []string{bin, r.o.Dir}) {
		t.Fatalf("deferred %v", r.fs.deferred)
	}
	var late []string
	for _, x := range removed {
		if x.AfterExit {
			late = append(late, x.Path)
		}
	}
	if !slices.Equal(late, []string{r.o.Dir, bin}) && !slices.Equal(late, []string{bin, r.o.Dir}) {
		t.Fatalf("the report must say which removals wait for the exit: %v", removed)
	}
}

func TestUninstallWithNoLedgerDoesNothing(t *testing.T) {
	r := newInstallRig()
	removed, err := Uninstall(r.o)
	if err != nil || len(removed) != 0 {
		t.Fatalf("%v %v", removed, err)
	}
}

func TestUninstallRefusesAnyoneButAnAdministrator(t *testing.T) {
	r := newInstallRig()
	_, _ = Install(r.o)
	r.o.IsAdmin = func() bool { return false }
	if _, err := Uninstall(r.o); err == nil {
		t.Fatal("want an error")
	}
}

func TestAnObjectOfAnUnknownKindIsAnError(t *testing.T) {
	r := newInstallRig()
	_, _ = Install(r.o)
	if err := record(r.o, guestinstall.Object{Kind: "registry", Path: "HKLM"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(r.o); err == nil || !strings.Contains(err.Error(), "registry") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheServiceRestartsAfterItsProcessIsKilledWithGrowingPausesAndAgainAfterAFailureExit(t *testing.T) {
	r := newInstallRig()
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	p := r.svc.policy[ServiceName]
	want := []time.Duration{2 * time.Second, 10 * time.Second, time.Minute}
	if !slices.Equal(p.Restart, want) {
		t.Fatalf("restart after %v, want %v: the SCM repeats the last action for every later failure (cited), so a crash loop is a restart a minute, not every two seconds", p.Restart, want)
	}
	if p.ResetSeconds != 86400 {
		t.Fatalf("the failure count resets after %d s", p.ResetSeconds)
	}
	if !p.OnNonCrash {
		t.Fatal("Execute returns an error exit for a move file it cannot use or a tracker it cannot open: that is a stop with a non-zero exit code, which only restarts when the flag is set (cited, SERVICE_FAILURE_ACTIONS_FLAG)")
	}
}

func TestInstallFailsWhenTheServiceManagerDidNotKeepTheRecoveryActions(t *testing.T) {
	r := newInstallRig()
	r.svc.forget = true
	_, err := Install(r.o)
	if err == nil || !strings.Contains(err.Error(), "recovery") {
		t.Fatalf("an agent that cannot restart itself must say so at install, not at the first crash: %v", err)
	}
	if r.svc.running[ServiceName] {
		t.Fatal("the service was started without its recovery actions")
	}
}

func TestUninstallRemovesTheFenceFirstSoANeverStartedStopCannotLeaveTheServerBlocked(t *testing.T) {
	r := newInstallRig()
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if r.fence.offs != 1 {
		t.Fatalf("the fence was removed %d times", r.fence.offs)
	}
}

func TestUninstallRemovesTheFenceEvenWhenThereIsNoLedger(t *testing.T) {
	r := newInstallRig()
	if _, err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if r.fence.offs != 1 {
		t.Fatalf("the fence was removed %d times", r.fence.offs)
	}
}

func TestUninstallThatCannotRemoveTheFenceRemovesNothingElseAndSaysSo(t *testing.T) {
	r := newInstallRig()
	_, _ = Install(r.o)
	before := r.everything()
	r.fence.err = errors.New("a firewall rule of the fence could not be removed")
	_, err := Uninstall(r.o)
	if err == nil || !strings.Contains(err.Error(), "fence") {
		t.Fatalf("%v", err)
	}
	if !slices.Equal(before, r.everything()) {
		t.Fatalf("uninstall removed things while the fence was up: %v", r.everything())
	}
}

func TestUninstallWithNoWayToRemoveTheFenceIsAnError(t *testing.T) {
	r := newInstallRig()
	_, _ = Install(r.o)
	r.o.Fence = nil
	if _, err := Uninstall(r.o); err == nil {
		t.Fatal("want an error")
	}
}

func TestClearFenceRemovesItAndReportsAFailureInTheLog(t *testing.T) {
	f := &fakeFence{}
	var lines []string
	logf := func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	ClearFence(f, logf)
	if f.offs != 1 || len(lines) != 0 {
		t.Fatalf("%d %v", f.offs, lines)
	}
	f.err = errors.New("a firewall rule of the fence could not be removed")
	ClearFence(f, logf)
	if len(lines) != 1 || !strings.Contains(lines[0], "fence") {
		t.Fatalf("%v", lines)
	}
}

// #867: a move whose worker was replaced has a new per-move file, and the agent that runs on the server must run with it.
func TestInstallOverAnInstalledAgentReplacesTheRunningProgramAndStartsTheServiceAgain(t *testing.T) {
	r := newInstallRig()
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(r.o.Dir, BinaryName)
	r.fs.inUse[bin] = true // the service runs the program, so Windows will not replace it
	r.svc.onStop = func() { delete(r.fs.inUse, bin) }
	r.o.Binary = []byte("new per-move file")
	l, err := Install(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.fs.data[bin]) != "new per-move file" {
		t.Fatalf("the program on the server is still %q", r.fs.data[bin])
	}
	if r.svc.stops != 1 || !r.svc.running[ServiceName] {
		t.Fatalf("the service was stopped %d times and running is %v: it must be stopped, then started with the new file", r.svc.stops, r.svc.running[ServiceName])
	}
	if r.svc.creates != 1 {
		t.Fatalf("the service was made %d times", r.svc.creates)
	}
	if len(l.Objects) != 4 {
		t.Fatalf("ledger %v", l.Objects)
	}
}

func TestFirstInstallDoesNotStopAnything(t *testing.T) {
	r := newInstallRig()
	if _, err := Install(r.o); err != nil {
		t.Fatal(err)
	}
	if r.svc.stops != 0 {
		t.Fatalf("stops %d", r.svc.stops)
	}
}

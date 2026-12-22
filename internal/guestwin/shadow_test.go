package guestwin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type call struct {
	name string
	args []string
}

// fakeSystem answers the programs the requester runs. list is what Win32_ShadowCopy holds now, as the JSON PowerShell
// prints; a diskshadow run changes it with onShadow.
type fakeSystem struct {
	t        *testing.T
	calls    []call
	list     string
	scripts  []string
	raw      [][]byte // the script files as Diskshadow reads them
	onShadow func(script string, f *fakeSystem) error
	// writers are the answers of `vssadmin list writers`, one for each call; the last is repeated, and none means no writer
	writers []string
	// output is what Diskshadow prints when it is not the default line
	output []byte
}

func (f *fakeSystem) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, call{name, args})
	switch {
	case strings.Contains(strings.ToLower(name), "vssadmin"):
		if len(f.writers) == 0 {
			return nil, nil
		}
		a := f.writers[0]
		if len(f.writers) > 1 {
			f.writers = f.writers[1:]
		}
		return []byte(a), nil
	case strings.Contains(strings.ToLower(name), "powershell"):
		return []byte(f.list), nil
	case strings.Contains(strings.ToLower(name), "diskshadow"):
		for i, a := range args {
			if (a == "/s" || a == "-s") && i+1 < len(args) {
				b, err := os.ReadFile(args[i+1])
				if err != nil {
					f.t.Fatal(err)
				}
				f.raw = append(f.raw, b)
				script := strings.ReplaceAll(string(b), "\r\n", "\n") // Diskshadow reads CRLF; the tests compare the lines
				f.scripts = append(f.scripts, script)
				out := []byte("diskshadow output")
				if f.output != nil {
					out = f.output
				}
				if f.onShadow != nil {
					return out, f.onShadow(script, f)
				}
			}
		}
		return []byte("diskshadow output"), nil
	}
	f.t.Fatalf("unexpected program %s", name)
	return nil, nil
}

const existing = `{"ID":"{old}","SetID":"{oldset}","DeviceObject":"\\\\?\\GLOBALROOT\\Device\\HarddiskVolumeShadowCopy1","VolumeName":"\\\\?\\Volume{aaa}\\"}`

func newRequester(t *testing.T, f *fakeSystem) *Requester {
	f.t = t
	return &Requester{Run: f.run, Dir: t.TempDir(), Sleep: func(context.Context, time.Duration) {}}
}

func TestParseShadowCopiesReadsOneObjectAnArrayOrNothing(t *testing.T) {
	one, err := ParseShadowCopies([]byte(existing))
	if err != nil || len(one) != 1 || one[0].ID != "{old}" || one[0].Volume != `\\?\Volume{aaa}\` || one[0].Device != `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy1` || one[0].Set != "{oldset}" {
		t.Fatalf("%+v %v", one, err)
	}
	two, err := ParseShadowCopies([]byte("[" + existing + "," + existing + "]"))
	if err != nil || len(two) != 2 {
		t.Fatalf("%+v %v", two, err)
	}
	none, err := ParseShadowCopies([]byte("  \r\n"))
	if err != nil || len(none) != 0 {
		t.Fatalf("a machine with no shadow copies prints nothing: %+v %v", none, err)
	}
	if _, err := ParseShadowCopies([]byte("not json")); err == nil {
		t.Fatal("output that is not JSON was accepted")
	}
}

func TestTheScriptIsACopyBackupWithOrWithoutWritersAndNeverAFullBackup(t *testing.T) {
	with := ShadowScript([]string{`C:\`, `E:\`}, true)
	if with != "set context persistent\nadd volume C:\nadd volume E:\ncreate\n" {
		t.Fatalf("%q", with)
	}
	without := ShadowScript([]string{`C:\`}, false)
	if without != "set context persistent nowriters\nadd volume C:\ncreate\n" {
		t.Fatalf("%q", without)
	}
	for _, s := range []string{with, without} {
		if strings.Contains(s, "begin backup") {
			t.Fatal("begin backup starts a full backup, which marks writers' files as backed up; the default is a copy backup")
		}
	}
}

func TestCreateMakesOneSetAndFindsTheNewCopyOfEachVolume(t *testing.T) {
	f := &fakeSystem{list: existing}
	f.onShadow = func(script string, f *fakeSystem) error {
		f.list = "[" + existing + `,{"ID":"{n1}","SetID":"{s}","DeviceObject":"\\\\?\\GLOBALROOT\\Device\\HarddiskVolumeShadowCopy7","VolumeName":"\\\\?\\Volume{ccc}\\"},` +
			`{"ID":"{n2}","SetID":"{s}","DeviceObject":"\\\\?\\GLOBALROOT\\Device\\HarddiskVolumeShadowCopy8","VolumeName":"\\\\?\\Volume{eee}\\"}]`
		return nil
	}
	r := newRequester(t, f)
	got, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}, {Mount: `E:\`, Volume: `\\?\Volume{eee}\`}}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []ShadowCopy{
		{ID: "{n1}", Set: "{s}", Device: `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy7`, Volume: `\\?\Volume{ccc}\`},
		{ID: "{n2}", Set: "{s}", Device: `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy8`, Volume: `\\?\Volume{eee}\`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if len(f.scripts) != 1 || f.scripts[0] != ShadowScript([]string{`C:\`, `E:\`}, true) {
		t.Fatalf("%q", f.scripts)
	}
	if ids, _ := r.Recorded(); !reflect.DeepEqual(ids, []string{"{n1}", "{n2}"}) {
		t.Fatalf("what the agent made must be recorded, so that a restart can delete it: %v", ids)
	}
}

func TestCreateDeletesWhatItMadeWhenAVolumeHasNoNewCopy(t *testing.T) {
	f := &fakeSystem{list: existing}
	f.onShadow = func(script string, f *fakeSystem) error {
		if strings.Contains(script, "delete shadows") {
			f.list = existing
			return nil
		}
		f.list = "[" + existing + `,{"ID":"{n1}","SetID":"{s}","DeviceObject":"d","VolumeName":"\\\\?\\Volume{ccc}\\"}]`
		return nil
	}
	r := newRequester(t, f)
	_, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}, {Mount: `E:\`, Volume: `\\?\Volume{eee}\`}}, false)
	if err == nil || !strings.Contains(err.Error(), `\\?\Volume{eee}\`) {
		t.Fatalf("a missing copy must be named: %v", err)
	}
	last := f.scripts[len(f.scripts)-1]
	if last != "delete shadows id {n1}\n" {
		t.Fatalf("the copy that was made must be deleted, and only that one: %q", last)
	}
}

func TestCreateReportsADiskshadowFailureWithItsOutputAndDeletesAnyNewCopy(t *testing.T) {
	f := &fakeSystem{list: existing}
	f.onShadow = func(script string, f *fakeSystem) error {
		if !strings.Contains(script, "delete") {
			f.list = "[" + existing + `,{"ID":"{n1}","SetID":"{s}","DeviceObject":"d","VolumeName":"\\\\?\\Volume{ccc}\\"}]`
			return errors.New("exit status 1")
		}
		f.list = existing
		return nil
	}
	r := newRequester(t, f)
	_, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}}, true)
	if err == nil || !strings.Contains(err.Error(), "diskshadow output") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("%v", err)
	}
	if len(f.scripts) != 2 || f.scripts[1] != "delete shadows id {n1}\n" {
		t.Fatalf("%q", f.scripts)
	}
}

func TestCreateRefusesNothingToCopy(t *testing.T) {
	r := newRequester(t, &fakeSystem{})
	if _, err := r.Create(context.Background(), nil, false); err == nil {
		t.Fatal("a shadow copy of no volume was run")
	}
}

// Diskshadow drops the last character of a line that ends in a bare LF ("nowriters" is read as "nowriter" and refused), found on
// Windows Server 2022 in #863.
func TestTheScriptFileHasWindowsLineEndings(t *testing.T) {
	f := &fakeSystem{list: existing}
	f.onShadow = func(script string, f *fakeSystem) error { f.list = existing; return nil }
	r := newRequester(t, f)
	if err := r.Delete(context.Background(), []ShadowCopy{{ID: "{n1}"}}); err != nil {
		t.Fatal(err)
	}
	if len(f.raw) != 1 || string(f.raw[0]) != "delete shadows id {n1}\r\n" {
		t.Fatalf("%q", f.raw)
	}
}

func TestDeleteNamesEachCopyByIDAndNeverDeletesAll(t *testing.T) {
	f := &fakeSystem{list: existing}
	f.onShadow = func(script string, f *fakeSystem) error { f.list = existing; return nil } // the copies are gone afterwards
	r := newRequester(t, f)
	if err := r.record([]string{"{n1}", "{n2}"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(context.Background(), []ShadowCopy{{ID: "{n1}"}, {ID: "{n2}"}}); err != nil {
		t.Fatal(err)
	}
	if f.scripts[0] != "delete shadows id {n1}\ndelete shadows id {n2}\n" || strings.Contains(f.scripts[0], "all") {
		t.Fatalf("%q", f.scripts[0])
	}
	if ids, _ := r.Recorded(); len(ids) != 0 {
		t.Fatalf("deleted copies must leave the record: %v", ids)
	}
}

func TestDeleteSaysSoWhenACopyIsStillThere(t *testing.T) {
	f := &fakeSystem{list: existing + ""}
	f.list = `[` + existing + `,{"ID":"{n1}","SetID":"s","DeviceObject":"d","VolumeName":"v"}]`
	r := newRequester(t, f)
	if err := r.Delete(context.Background(), []ShadowCopy{{ID: "{n1}"}}); err == nil || !strings.Contains(err.Error(), "{n1}") {
		t.Fatalf("a copy that is still listed after its delete must be an error: %v", err)
	}
}

func TestCleanupDeletesOnlyWhatThisAgentRecordedAndLeavesTheCustomersCopies(t *testing.T) {
	f := &fakeSystem{}
	f.list = `[` + existing + `,{"ID":"{mine}","SetID":"s","DeviceObject":"d","VolumeName":"v"}]`
	f.onShadow = func(script string, f *fakeSystem) error { f.list = existing; return nil }
	r := newRequester(t, f)
	if err := r.record([]string{"{mine}", "{gone}"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.scripts) != 1 || f.scripts[0] != "delete shadows id {mine}\n" {
		t.Fatalf("a recorded copy that no longer exists is not asked for, and no other copy is: %q", f.scripts)
	}
	if ids, _ := r.Recorded(); len(ids) != 0 {
		t.Fatal(ids)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, ShadowRecordFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func writersState(name, state string) string {
	return "Writer name: '" + name + "'\n   Writer Id: {1}\n   State: " + state + "\n   Last error: No error\n\n"
}

func oneCopy(f *fakeSystem) {
	f.onShadow = func(script string, f *fakeSystem) error {
		f.list = "[" + existing + `,{"ID":"{n1}","SetID":"{s}","DeviceObject":"d","VolumeName":"\\\\?\\Volume{ccc}\\"}]`
		return nil
	}
}

func vssadminCalls(f *fakeSystem) int {
	n := 0
	for _, c := range f.calls {
		if strings.Contains(strings.ToLower(c.name), "vssadmin") {
			n++
		}
	}
	return n
}

// #872: a copy made with writers left six writers waiting for completion, and the next copy with writers failed with exit 4.
func TestACopyWithWritersWaitsForEveryWriterToBeStableBeforeAndAfter(t *testing.T) {
	f := &fakeSystem{list: existing, writers: []string{
		writersState("System Writer", "[1] Stable") + writersState("WMI Writer", "[5] Waiting for completion"),
		writersState("System Writer", "[1] Stable") + writersState("WMI Writer", "[1] Stable"),
	}}
	oneCopy(f)
	r := newRequester(t, f)
	sleeps := 0
	r.Sleep = func(context.Context, time.Duration) { sleeps++ }
	if _, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}}, true); err != nil {
		t.Fatal(err)
	}
	before, after, seenCopy := 0, 0, false
	for _, c := range f.calls {
		switch name := strings.ToLower(c.name); {
		case strings.Contains(name, "diskshadow"):
			seenCopy = true
		case strings.Contains(name, "vssadmin") && !seenCopy:
			before++
		case strings.Contains(name, "vssadmin"):
			after++
		}
	}
	if before != 2 || sleeps != 1 {
		t.Fatalf("the copy must start only after a stable answer: %d looks before it, %d waits", before, sleeps)
	}
	if after < 1 {
		t.Fatal("the writers must be checked after the copy too")
	}
}

func TestACopyWithoutWritersNeverLooksAtTheWriters(t *testing.T) {
	f := &fakeSystem{list: existing, writers: []string{writersState("WMI Writer", "[5] Waiting for completion")}}
	oneCopy(f)
	r := newRequester(t, f)
	if _, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}}, false); err != nil {
		t.Fatal(err)
	}
	if n := vssadminCalls(f); n != 0 {
		t.Fatalf("vssadmin was run %d times", n)
	}
}

func TestWritersThatNeverSettleAreReportedByNameAndTheCopyStillRuns(t *testing.T) {
	f := &fakeSystem{list: existing, writers: []string{writersState("WMI Writer", "[5] Waiting for completion")}}
	oneCopy(f)
	r := newRequester(t, f)
	var notes []string
	r.Note = func(s string) { notes = append(notes, s) }
	sleeps := 0
	r.Sleep = func(context.Context, time.Duration) { sleeps++ }
	if _, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}}, true); err != nil {
		t.Fatalf("a writer that stays unstable must not stop the copy: %v", err)
	}
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "WMI Writer") || !strings.Contains(strings.Join(notes, " "), "[5]") {
		t.Fatalf("notes %v", notes)
	}
	if sleeps == 0 || sleeps > 100 {
		t.Fatalf("slept %d times: the wait must be bounded", sleeps)
	}
}

func TestADiskshadowFailureKeepsTheStartOfItsOutputWhereTheCauseIs(t *testing.T) {
	long := "ERROR: the cause is named on the first line\n" + strings.Repeat("progress line\n", 400) + "the last line says only that it failed"
	f := &fakeSystem{list: existing, output: []byte(long)}
	f.onShadow = func(script string, f *fakeSystem) error { return errors.New("exit status 4") }
	r := newRequester(t, f)
	_, err := r.Create(context.Background(), []Target{{Mount: `C:\`, Volume: `\\?\Volume{ccc}\`}}, false)
	if err == nil || !strings.Contains(err.Error(), "the cause is named on the first line") || !strings.Contains(err.Error(), "the last line says only that it failed") {
		t.Fatalf("%v", err)
	}
	if len(err.Error()) > 4096 {
		t.Fatalf("the error is %d bytes", len(err.Error()))
	}
}

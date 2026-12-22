package guestwin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The shadow copy requester. Windows has one documented way to ask VSS for a shadow copy from outside a program of its own
// that links the VSS API: Diskshadow (cited, Microsoft Learn, "Diskshadow": "a tool that exposes the functionality offered by
// the volume shadow copy service"). The agent writes a Diskshadow script, runs it, and finds the copies it made by listing
// Win32_ShadowCopy before and after (cited, "Win32_ShadowCopy class": ID, SetID, DeviceObject, VolumeName). Both exist on
// Windows Server only (the class says "Minimum supported client: None supported"), which is the agent's target.
//
// The script is a copy backup. Cited: "At a minimum, only add and create are necessary to create a shadow copy. However, this
// forfeits the context and option settings, will be a copy backup", and "begin backup: Starts a full backup session. This
// command overrides the default copy backup setting." So the script never says begin backup. A full backup would mark writers'
// files as backed up and truncate their logs (VSS_BT_FULL: "Each file's backup history will be updated"), where
// VSS_BT_COPY leaves the backup history alone.

// ShadowRecordFile is the file in the data folder that lists the shadow copies the agent made and has not deleted.
const ShadowRecordFile = "shadows.json"

// Runner runs a program to its end and returns what it printed.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner is the Runner of the running system.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Target is a volume to copy: where it is mounted for Diskshadow (a drive letter, `C:\`) and its volume GUID path, which
// Win32_ShadowCopy names it by.
type Target struct{ Mount, Volume string }

// ShadowCopy is one shadow copy: its ID, the ID of its set, the device name to read it through, and the volume it copies.
type ShadowCopy struct{ ID, Set, Device, Volume string }

// Requester makes and deletes shadow copies. Dir is the data folder, which holds the script and the record.
type Requester struct {
	Run Runner
	Dir string
	// Sleep waits between two looks at the writers; nil sleeps for real. Note logs a line; nil logs nothing.
	Sleep func(ctx context.Context, d time.Duration)
	Note  func(string)
}

// listCommand lists every shadow copy on the system as JSON. A machine with none prints nothing.
var listCommand = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
	"Get-CimInstance -ClassName Win32_ShadowCopy | Select-Object ID,SetID,DeviceObject,VolumeName | ConvertTo-Json -Compress"}

// ParseShadowCopies reads the JSON the list command prints: one object, an array, or nothing.
func ParseShadowCopies(b []byte) ([]ShadowCopy, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, nil
	}
	type item struct{ ID, SetID, DeviceObject, VolumeName string }
	var items []item
	if b[0] == '[' {
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, fmt.Errorf("the list of shadow copies is not JSON: %w", err)
		}
	} else {
		var one item
		if err := json.Unmarshal(b, &one); err != nil {
			return nil, fmt.Errorf("the list of shadow copies is not JSON: %w", err)
		}
		items = []item{one}
	}
	out := make([]ShadowCopy, len(items))
	for i, it := range items {
		out[i] = ShadowCopy{ID: it.ID, Set: it.SetID, Device: it.DeviceObject, Volume: it.VolumeName}
	}
	return out, nil
}

// ShadowScript is the Diskshadow script that makes one shadow copy set of the mounts. The context is persistent, so the copies
// outlive Diskshadow; with writers they are made with the system's VSS writers (SQL Server, the registry and others) in the
// freeze, without, they are crash-consistent (cited, set context). There is no begin backup, so it is a copy backup.
func ShadowScript(mounts []string, writers bool) string {
	var b strings.Builder
	b.WriteString("set context persistent")
	if !writers {
		b.WriteString(" nowriters")
	}
	b.WriteString("\n")
	for _, m := range mounts {
		fmt.Fprintf(&b, "add volume %s\n", strings.TrimSuffix(m, `\`))
	}
	b.WriteString("create\n")
	return b.String()
}

// deleteScript deletes the copies by ID. It never says "all": the machine's own shadow copies are not the agent's to delete.
func deleteScript(ids []string) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "delete shadows id %s\n", id)
	}
	return b.String()
}

func (r *Requester) list(ctx context.Context) ([]ShadowCopy, error) {
	out, err := r.Run(ctx, "powershell.exe", listCommand...)
	if err != nil {
		return nil, fmt.Errorf("list shadow copies: %w: %s", err, tail(out))
	}
	return ParseShadowCopies(out)
}

// diskshadow runs a script and returns an error that carries the last of its output.
func (r *Requester) diskshadow(ctx context.Context, script string) error {
	path := filepath.Join(r.Dir, "shadow.dsh")
	// Diskshadow reads a line that ends in a bare LF with its last letter cut off ("nowriters" becomes "nowriter"), so the file has CRLF (#863)
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(script, "\n", "\r\n")), 0o600); err != nil {
		return err
	}
	out, err := r.Run(ctx, "diskshadow.exe", "/s", path)
	if err != nil {
		return fmt.Errorf("diskshadow: %w: %s", err, tail(out))
	}
	return nil
}

// tail is the output as it goes into an error. A long output keeps its first 1 KiB as well as its last 2 KiB: Diskshadow names
// the cause near the start and ends with a general line, and a copy of only the end hid the cause of exit 4 in #872.
func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 3072 {
		s = s[:1024] + "\n...\n" + s[len(s)-2048:]
	}
	return s
}

// writersWait and writersPoll bound how long a copy with writers waits for every VSS writer to be Stable, and how often it looks.
const (
	writersWait = 60 * time.Second
	writersPoll = 2 * time.Second
)

var writerState = regexp.MustCompile(`(?m)^\s*State:\s*\[(\d+)\]`)
var writerName = regexp.MustCompile(`(?m)^\s*Writer name:\s*'(.*)'`)

// unstableWriters lists, by name and state, every writer that `vssadmin list writers` shows in a state other than [1] Stable.
// Windows keeps a writer out of Stable after a copy that was never ended, which the next copy with writers does not tolerate.
func unstableWriters(out []byte) []string {
	var bad []string
	for _, block := range strings.Split(string(out), "Writer name:") {
		st := writerState.FindStringSubmatch(block)
		if st == nil || st[1] == "1" {
			continue
		}
		name := strings.TrimSpace(strings.SplitN(block, "\n", 2)[0])
		name = strings.Trim(name, "'")
		bad = append(bad, name+" ["+st[1]+"]")
	}
	return bad
}

// settle waits until every writer is Stable, for at most writersWait. Writers that are still not Stable then are noted by name and
// the copy goes on: it may still work, and the failure of one carries Diskshadow's own output. A vssadmin that fails is not an
// error: it only means the wait cannot be made.
func (r *Requester) settle(ctx context.Context, when string) {
	var bad []string
	for waited := time.Duration(0); ; waited += writersPoll {
		out, err := r.Run(ctx, "vssadmin.exe", "list", "writers")
		if err != nil {
			return
		}
		if bad = unstableWriters(out); len(bad) == 0 || waited >= writersWait || ctx.Err() != nil {
			break
		}
		if r.Sleep != nil {
			r.Sleep(ctx, writersPoll)
		} else {
			select {
			case <-ctx.Done():
			case <-time.After(writersPoll):
			}
		}
	}
	if len(bad) > 0 && r.Note != nil {
		r.Note(fmt.Sprintf("these VSS writers were not Stable %s: %s", when, strings.Join(bad, ", ")))
	}
}

// Create makes one shadow copy set of the targets and returns the copy of each, in the order given. A failure deletes every
// copy that the run made, so that nothing is left holding the volume's difference area. The copies are recorded before they
// are returned.
func (r *Requester) Create(ctx context.Context, targets []Target, writers bool) ([]ShadowCopy, error) {
	if len(targets) == 0 {
		return nil, errors.New("no volume to copy")
	}
	before, err := r.list(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, c := range before {
		known[c.ID] = true
	}
	mounts := make([]string, len(targets))
	for i, t := range targets {
		mounts[i] = t.Mount
	}
	if writers {
		r.settle(ctx, "before the copy")
	}
	runErr := r.diskshadow(ctx, ShadowScript(mounts, writers))
	after, listErr := r.list(ctx)
	var made []ShadowCopy
	for _, c := range after {
		if !known[c.ID] {
			made = append(made, c)
		}
	}
	fail := func(err error) ([]ShadowCopy, error) {
		if len(made) > 0 {
			if derr := r.Delete(context.WithoutCancel(ctx), made); derr != nil {
				err = fmt.Errorf("%w (and the copies it made could not be deleted: %v)", err, derr)
			}
		}
		return nil, err
	}
	if runErr != nil {
		return fail(runErr)
	}
	if listErr != nil {
		return fail(listErr)
	}
	var out []ShadowCopy
	for _, t := range targets {
		i := slices.IndexFunc(made, func(c ShadowCopy) bool { return strings.EqualFold(c.Volume, t.Volume) })
		if i < 0 {
			return fail(fmt.Errorf("Diskshadow ran but made no shadow copy of %s", t.Volume))
		}
		out = append(out, made[i])
	}
	ids := make([]string, len(made))
	for i, c := range made {
		ids[i] = c.ID
	}
	if err := r.record(ids); err != nil {
		return fail(err)
	}
	if writers {
		r.settle(ctx, "after the copy")
	}
	return out, nil
}

// Delete deletes the copies by ID and checks that none is listed afterwards. It removes them from the record.
func (r *Requester) Delete(ctx context.Context, copies []ShadowCopy) error {
	if len(copies) == 0 {
		return nil
	}
	ids := make([]string, len(copies))
	for i, c := range copies {
		ids[i] = c.ID
	}
	runErr := r.diskshadow(ctx, deleteScript(ids))
	left, err := r.list(ctx)
	if err != nil {
		return err
	}
	var still []string
	for _, c := range left {
		if slices.Contains(ids, c.ID) {
			still = append(still, c.ID)
		}
	}
	if len(still) > 0 {
		if runErr != nil {
			return fmt.Errorf("shadow copies %v are still there: %w", still, runErr)
		}
		return fmt.Errorf("shadow copies %v are still there after their delete", still)
	}
	return r.forget(ids)
}

// Recorded lists the IDs of the shadow copies the agent made and has not deleted.
func (r *Requester) Recorded() ([]string, error) {
	b, err := os.ReadFile(filepath.Join(r.Dir, ShadowRecordFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	return ids, json.Unmarshal(b, &ids)
}

func (r *Requester) record(ids []string) error {
	have, err := r.Recorded()
	if err != nil {
		return err
	}
	return r.write(append(have, ids...))
}

func (r *Requester) forget(ids []string) error {
	have, err := r.Recorded()
	if err != nil {
		return err
	}
	return r.write(slices.DeleteFunc(have, func(id string) bool { return slices.Contains(ids, id) }))
}

func (r *Requester) write(ids []string) error {
	if len(ids) == 0 {
		err := os.Remove(filepath.Join(r.Dir, ShadowRecordFile))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, _ := json.Marshal(ids)
	tmp := filepath.Join(r.Dir, ShadowRecordFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(r.Dir, ShadowRecordFile))
}

// Cleanup deletes the shadow copies the record lists that still exist: those an earlier run made and did not delete (a crash,
// a stop that was abandoned). It never touches a copy that is not in the record.
func (r *Requester) Cleanup(ctx context.Context) error {
	ids, err := r.Recorded()
	if err != nil || len(ids) == 0 {
		return err
	}
	now, err := r.list(ctx)
	if err != nil {
		return err
	}
	var mine []ShadowCopy
	for _, c := range now {
		if slices.Contains(ids, c.ID) {
			mine = append(mine, c)
		}
	}
	if len(mine) == 0 {
		return r.write(nil)
	}
	if err := r.Delete(ctx, mine); err != nil {
		return err
	}
	return r.write(nil)
}

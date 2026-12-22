package guestwin

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/help"
)

// Guard reads what Windows Defender and the service manager say about the agent after an install.
type Guard interface {
	// Detections lists Defender events 1116 and 1117 (detected, action taken) logged since the time that name the file, one
	// line each; none is not an error.
	Detections(path string, since time.Time) ([]string, error)
	// ServiceState says whether the service exists and runs.
	ServiceState(name string) (exists, running bool, err error)
	// AddExclusion and RemoveExclusion change Defender's list of excluded folders. Only the opt-in install option and uninstall call them.
	AddExclusion(path string) error
	RemoveExclusion(path string) error
}

// defenderSettle is how long the check waits, in total, for Defender to scan the file the install wrote: its real-time scan
// can act some seconds after the write, which is how a quarantine looked in the lab (#865).
const defenderSettle = 10 * time.Second

// BlockedByDefender says whether err is Windows refusing a file as malware: ERROR_VIRUS_INFECTED (225), ERROR_VIRUS_DELETED
// (226) or the text Windows gives for them, "the file contains a virus or potentially unwanted software".
func BlockedByDefender(err error) bool {
	var n syscall.Errno
	if errors.As(err, &n) && (n == 225 || n == 226) {
		return true
	}
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "contains a virus or potentially unwanted software")
}

func removedByDefender(dir, cause string) error {
	return help.Errorf("agent-removed-by-defender", filepath.Join(dir, BinaryName), cause)
}

// checkSurvived runs after the service started, in the install of a push over WinRM and of a customer's own install alike. It
// waits for Defender, then fails the install, naming Defender, when the agent's file is gone, its service is gone or stopped,
// or Defender logged a detection of the file since the install began.
func checkSurvived(o Options, since time.Time) error {
	if o.Guard == nil {
		return nil
	}
	wait := o.Wait
	if wait == nil {
		wait = time.Sleep
	}
	bin := filepath.Join(o.Dir, BinaryName)
	wait(defenderSettle)
	if present, err := o.FS.Exists(bin); err == nil && !present {
		return removedByDefender(o.Dir, "the agent's file is missing")
	}
	if exists, running, err := o.Guard.ServiceState(ServiceName); err == nil && (!exists || !running) {
		return removedByDefender(o.Dir, "the agent's service is gone or not running")
	}
	if found, err := o.Guard.Detections(bin, since); err == nil && len(found) > 0 {
		return removedByDefender(o.Dir, "Defender logged "+strings.Join(found, "; "))
	}
	return nil
}

// detectionScript reads Defender's operational log; a log with no such event is not an error.
func detectionScript(since time.Time) string {
	return `$ErrorActionPreference='SilentlyContinue'; Get-WinEvent -FilterHashtable @{LogName='Microsoft-Windows-Windows Defender/Operational'; Id=1116,1117; StartTime=[datetime]'` +
		since.UTC().Format("2006-01-02T15:04:05") + `'} | ForEach-Object { $m=$_.Message; $t=if ($m -match 'Name: (\S+)') { $Matches[1] } else { '' }; $p=if ($m -match 'Path: (.+)') { $Matches[1].Trim() } else { '' }; "$($_.Id)|$t|$p" }`
}

// parseDetections keeps the lines of detectionScript's output that name path.
func parseDetections(out, path string) []string {
	var found []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && strings.Contains(strings.ToLower(line), strings.ToLower(path)) {
			found = append(found, strings.ReplaceAll(line, "|", " "))
		}
	}
	return found
}

// PowerShellGuard is the Guard for the running system. Run runs one PowerShell script and returns its output.
type PowerShellGuard struct {
	Run   func(script string) (string, error)
	State func(name string) (bool, bool, error)
}

func (g PowerShellGuard) Detections(path string, since time.Time) ([]string, error) {
	out, err := g.Run(detectionScript(since))
	if err != nil {
		return nil, fmt.Errorf("read Defender's log: %w", err)
	}
	return parseDetections(out, path), nil
}

// exclusionScript is what the install option and uninstall run; the path is always the data folder, a fixed string with no quote.
func exclusionScript(verb, path string) string {
	return fmt.Sprintf("$ErrorActionPreference='Stop'; %s-MpPreference -ExclusionPath '%s'", verb, path)
}

func (g PowerShellGuard) AddExclusion(path string) error {
	if _, err := g.Run(exclusionScript("Add", path)); err != nil {
		return fmt.Errorf("add the Defender exclusion for %s (Tamper Protection or a managed policy can refuse it): %w", path, err)
	}
	return nil
}

func (g PowerShellGuard) RemoveExclusion(path string) error {
	if _, err := g.Run(exclusionScript("Remove", path)); err != nil {
		return fmt.Errorf("remove the Defender exclusion for %s: %w", path, err)
	}
	return nil
}

func (g PowerShellGuard) ServiceState(name string) (bool, bool, error) { return g.State(name) }

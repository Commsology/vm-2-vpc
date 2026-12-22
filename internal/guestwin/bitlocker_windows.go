//go:build windows

package guestwin

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// powerShellQuerier runs BitLockerScript with the system's Windows PowerShell. The script is a fixed text passed as one
// argument; no part of a plan, a worker message or a volume is put into it. Like the other calls into Windows it is checked
// by building for Windows and in the lab (the lab plan's BitLocker rows).
type powerShellQuerier struct{}

// SystemBitLocker is the BitLocker query on the running system.
func SystemBitLocker() BitLockerQuerier { return powerShellQuerier{} }

func (powerShellQuerier) Query(ctx context.Context) ([]byte, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	cmd := exec.CommandContext(ctx, filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", BitLockerScript)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("PowerShell did not succeed")
	}
	return out.Bytes(), nil
}

// SystemVolumeSpace is the volume space query on the running system.
func SystemVolumeSpace() VolumeSpaceQuerier { return volumeSpaceQuerier{} }

type volumeSpaceQuerier struct{}

func (volumeSpaceQuerier) Query(ctx context.Context) ([]byte, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	cmd := exec.CommandContext(ctx, filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", VolumeSpaceScript)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("PowerShell did not succeed")
	}
	return out.Bytes(), nil
}

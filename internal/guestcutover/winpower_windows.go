package guestcutover

import (
	"errors"

	"golang.org/x/sys/windows"
)

// systemShutdown is the real ShutdownAPI. Like the other calls into Windows it is checked by building for Windows and in the lab.
type systemShutdown struct{}

func (systemShutdown) EnableShutdownPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return asCode("open the agent's token", err)
	}
	defer token.Close()
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeShutdownPrivilege"), &luid); err != nil {
		return asCode("look up the shutdown privilege", err)
	}
	p := windows.Tokenprivileges{PrivilegeCount: 1}
	p.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	if err := windows.AdjustTokenPrivileges(token, false, &p, 0, nil, nil); err != nil {
		return asCode("enable the shutdown privilege", err)
	}
	// AdjustTokenPrivileges succeeds when it set only some of the privileges; the last error says which
	if err := windows.GetLastError(); err != nil {
		return asCode("enable the shutdown privilege", err)
	}
	return nil
}

func (systemShutdown) Shutdown(force, reboot bool, timeout, reason uint32) error {
	if err := windows.InitiateSystemShutdownEx(nil, nil, timeout, force, reboot, reason); err != nil {
		return asCode("initiate the shutdown", err)
	}
	return nil
}

func asCode(op string, err error) error {
	var e windows.Errno
	if errors.As(err, &e) {
		return windowsCodeError(op, uint32(e))
	}
	return windowsCodeError(op, 0)
}

package guestcutover

import (
	"errors"
	"fmt"
)

// shutdownReasonPlanned is SHTDN_REASON_FLAG_PLANNED with the major and minor reason "other" (both zero): Windows records the
// shutdown as expected, so the next start does not show the unexpected-shutdown screen.
const shutdownReasonPlanned uint32 = 0x80000000

// ShutdownAPI is the two calls into Windows that a power-off makes.
type ShutdownAPI interface {
	// EnableShutdownPrivilege turns on SeShutdownPrivilege in the agent's token: a service has it, switched off.
	EnableShutdownPrivilege() error
	// Shutdown is InitiateSystemShutdownEx for this machine, with no message.
	Shutdown(forceAppsClosed, reboot bool, timeoutSeconds, reason uint32) error
}

// WinPower is the power-off of a Windows source (spec D379): InitiateSystemShutdownEx, forced, no restart, no delay. Windows
// closes the programs and flushes its caches before it powers off; the call has no variant that skips the flush. It runs only
// after the worker has confirmed the final pass. Its errors carry a code and no text from the host.
type WinPower struct{ API ShutdownAPI }

// PowerOff starts the shutdown and returns; the machine goes down after it.
func (p WinPower) PowerOff() error {
	if err := p.API.EnableShutdownPrivilege(); err != nil {
		return fmt.Errorf("the agent could not get the right to shut the server down: %w", scrub(err))
	}
	if err := p.API.Shutdown(true, false, 0, shutdownReasonPlanned); err != nil {
		return fmt.Errorf("the shutdown could not be started: %w", scrub(err))
	}
	return nil
}

// scrub keeps only a Windows error number from an error, never its text, which a host and its language make.
func scrub(err error) error {
	var c interface{ Code() uint32 }
	if errors.As(err, &c) {
		return fmt.Errorf("Windows error %d", c.Code())
	}
	return errors.New("no further detail")
}

type codeError struct {
	op   string
	code uint32
}

func (e codeError) Error() string { return fmt.Sprintf("%s failed (Windows error %d)", e.op, e.code) }
func (e codeError) Code() uint32  { return e.code }

func windowsCodeError(op string, code uint32) error { return codeError{op, code} }

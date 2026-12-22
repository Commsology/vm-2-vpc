//go:build !windows

package guestcutover

import "errors"

// systemShutdown has no Windows to ask here.
type systemShutdown struct{}

func (systemShutdown) EnableShutdownPrivilege() error { return errors.New("this is not Windows") }
func (systemShutdown) Shutdown(bool, bool, uint32, uint32) error {
	return errors.New("this is not Windows")
}

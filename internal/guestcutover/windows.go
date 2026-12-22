package guestcutover

// NewWindows is the Cutover of the Windows agent: a Windows Firewall fence, no freeze, the final pass read from shadow copies
// (guestagent.Config.FinalSources), and InitiateSystemShutdownEx after the worker confirms (spec D378, D379).
func NewWindows(final Final, allow []string) (*Cutover, error) {
	return NewWindowsWith(final, allow, NetshFence{Run: RunNetsh}, WinPower{API: systemShutdown{}}), nil
}

// NewWindowsWith is NewWindows with the fence and the power-off given, for a test.
func NewWindowsWith(final Final, allow []string, fence Fence, power Power) *Cutover {
	return New(Config{Fence: fence, Freezer: noFreezer{}, Power: power, Final: final, Hook: RunHook, Allow: allow})
}

// noFreezer freezes nothing: Windows has no freeze of a file system. The consistent image is a shadow copy.
type noFreezer struct{}

func (noFreezer) Mounts() ([]Mount, []Skipped, error) { return nil, nil, nil }
func (noFreezer) Freeze(Mount) error                  { return nil }
func (noFreezer) Thaw(Mount) error                    { return nil }

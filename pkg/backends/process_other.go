//go:build !windows

package backends

// ProcessRunning is Windows-only; other platforms report "not running" so
// callers can fall through to their own launch path.
func ProcessRunning([]string) (bool, error) { return false, nil }

// StopProcesses is Windows-only; other platforms have nothing to close here.
func StopProcesses([]string) error { return nil }

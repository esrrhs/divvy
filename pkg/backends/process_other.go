//go:build !windows && !darwin

package backends

// ProcessRunning has no implementation on this platform; it reports
// "not running" so callers can fall through to their own launch path.
func ProcessRunning([]string) (bool, error) { return false, nil }

// StopProcesses has nothing to close on this platform.
func StopProcesses([]string) error { return nil }

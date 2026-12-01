//go:build !windows

package backends

// ProbeDesktopAccess has nothing to inspect off Windows; GUI and native
// dialogs are also Windows-only, so the session is treated as unknown and
// does not block a turn.
func ProbeDesktopAccess() DesktopAccess {
	return DesktopAccess{State: AccessUnknown}
}

// EnsureWindowAccessible is a no-op off Windows.
func EnsureWindowAccessible(int64) error { return nil }

// RestoreWindowsByProcess is a no-op off Windows.
func RestoreWindowsByProcess([]string) error { return nil }

// NativeDialogChrome has no native windows to scan off Windows.
func NativeDialogChrome([]string) string { return "" }

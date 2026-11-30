//go:build !windows

package cdp

func appRunning([]string) (bool, error) { return false, nil }

func stopAppProcesses([]string) error { return nil }

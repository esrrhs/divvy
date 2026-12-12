//go:build darwin

package gui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHwndRoundTrip(t *testing.T) {
	cases := [][2]int{{501, 1}, {777, 3}, {99998, 12}}
	for _, c := range cases {
		hwnd := encodeHwnd(c[0], c[1])
		pid, idx := decodeHwnd(hwnd)
		if pid != c[0] || idx != c[1] {
			t.Fatalf("round trip of (%d,%d) gave (%d,%d)", c[0], c[1], pid, idx)
		}
	}
}

func TestLaunchProgramUsesOpenForMacApp(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "Example.app")
	path := filepath.Join(bundle, "Contents", "MacOS", "Example")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	program, args := launchProgram(path)
	if program != "/usr/bin/open" || len(args) != 2 || args[0] != "-a" || args[1] != bundle {
		t.Fatalf("launchProgram(%q) = %q %q", path, program, args)
	}
}

func TestLaunchProgramKeepsStandaloneExecutable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standalone")
	program, args := launchProgram(path)
	if program != path || len(args) != 0 {
		t.Fatalf("launchProgram(%q) = %q %q", path, program, args)
	}
}

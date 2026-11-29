//go:build windows

package gui

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// TestManualQoderDump is an opt-in smoke test for the real PowerShell/UIA
// path. It never sends input; it only verifies that a running agent window
// can be found and read. Enable with:
//
//	DIVVY_TEST_GUI_DUMP=1 go test ./pkg/backends/gui -run TestManualQoderDump -v
func TestManualQoderDump(t *testing.T) {
	if os.Getenv("DIVVY_TEST_GUI_DUMP") != "1" {
		t.Skip("set DIVVY_TEST_GUI_DUMP=1 to probe the real desktop")
	}
	auto, err := newAutomation()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := auto.Available(ctx); err != nil {
		t.Fatal(err)
	}
	wins, err := auto.ListWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var target Window
	for _, w := range wins {
		if strings.Contains(strings.ToLower(w.Title), "qoder") || strings.Contains(strings.ToLower(w.Process), "qoder") {
			target = w
			break
		}
	}
	if target.Hwnd == 0 {
		t.Skip("no Qoder window found; open the app to run this probe")
	}
	snap, err := auto.Dump(ctx, target.Hwnd)
	if err != nil {
		t.Fatal(err)
	}
	flat := snap.Flatten()
	if len(flat) == 0 {
		t.Fatalf("dump returned no text for %q (pid=%d hwnd=%d)", target.Title, target.PID, target.Hwnd)
	}
	if strings.ContainsRune(flat, '\uFFFD') {
		t.Fatalf("dump contains U+FFFD replacement chars; the PowerShell transport lost its encoding")
	}
	cjk := 0
	for _, r := range flat {
		if r >= 0x4E00 && r <= 0x9FFF {
			cjk++
		}
	}
	focusable := 0
	for _, e := range snap.Edits {
		if e.Focusable && e.Enabled {
			focusable++
		}
	}
	t.Logf("window=%q pid=%d texts=%d chars=%d cjk=%d edits=%d focusable=%d buttons=%d",
		target.Title, target.PID, len(snap.Texts), len(flat), cjk, len(snap.Edits), focusable, len(snap.Buttons))
	if focusable == 0 {
		t.Log("warning: no focusable edit/document control; the click fallback may be needed")
	}
}

// TestManualLaunchBackend proves on-demand launch: if the named app has no
// window, the driver starts its configured executable and waits for one.
// Never point this at an app the user is actively using (Qoder here).
//
//	DIVVY_TEST_LAUNCH=trae go test ./pkg/backends/gui -run TestManualLaunchBackend -v
func TestManualLaunchBackend(t *testing.T) {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("DIVVY_TEST_LAUNCH")))
	if name == "" {
		t.Skip("set DIVVY_TEST_LAUNCH=<profile> to test on-demand launch")
	}
	var profile backends.Profile
	found := false
	for _, p := range backends.DefaultProfiles() {
		if p.Name == name {
			profile, found = p, true
			break
		}
	}
	if !found {
		t.Fatalf("unknown profile %q", name)
	}
	auto, err := newAutomation()
	if err != nil {
		t.Fatal(err)
	}
	d, err := newDriver(profile, auto)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	if win, ok := d.findWindow(ctx); ok {
		t.Skipf("%s already has a window (%q, pid=%d); close it to test launch", name, win.Title, win.PID)
	}
	win, err := d.ensureWindow(ctx)
	if err != nil {
		t.Fatalf("launch %s: %v", name, err)
	}
	t.Logf("launched %s: title=%q process=%q pid=%d hwnd=%d", name, win.Title, win.Process, win.PID, win.Hwnd)

	// Clean up only the instance this test started.
	out, kerr := exec.Command("taskkill", "/PID", strconv.Itoa(win.PID), "/T", "/F").CombinedOutput()
	if kerr != nil {
		t.Logf("taskkill pid %d: %v (%s)", win.PID, kerr, strings.TrimSpace(string(out)))
	}
}

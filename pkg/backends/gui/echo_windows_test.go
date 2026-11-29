//go:build windows

package gui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// TestManualEchoWindowSend exercises the real input path end to end: it
// launches a disposable WinForms window with a text box and a label, then
// makes the driver focus the box, paste a prompt, press Enter, and read back
// the label the form sets. It overwrites the clipboard, so it is opt-in:
//
//	DIVVY_TEST_GUI_SEND=1 go test ./pkg/backends/gui -run TestManualEchoWindowSend -v
func TestManualEchoWindowSend(t *testing.T) {
	if os.Getenv("DIVVY_TEST_GUI_SEND") != "1" {
		t.Skip("set DIVVY_TEST_GUI_SEND=1 to drive a disposable test window")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "echo.ps1")
	const body = `
Add-Type -AssemblyName PresentationFramework
Add-Type -AssemblyName PresentationCore
Add-Type -AssemblyName WindowsBase
$window = New-Object System.Windows.Window
$window.Title = 'DivvyEchoTest'
$window.Width = 620
$window.Height = 320
$stack = New-Object System.Windows.Controls.StackPanel
$label = New-Object System.Windows.Controls.TextBlock
$label.Text = 'ready'
$label.Height = 24
$box = New-Object System.Windows.Controls.TextBox
$box.Height = 220
$box.AcceptsReturn = $false
$button = New-Object System.Windows.Controls.Button
$button.Content = 'Send'
$button.Width = 90
$button.Height = 30
$button.Add_Click({
  $label.Text = $label.Text + ' | echo:' + $box.Text
  $box.Text = ''
})
$box.Add_KeyDown({
  param($sender, $event)
  if ($event.Key -eq [System.Windows.Input.Key]::Enter) {
    $label.Text = $label.Text + ' | echo:' + $box.Text
    $box.Text = ''
    $event.Handled = $true
  }
})
[void]$stack.Children.Add($label)
[void]$stack.Children.Add($box)
[void]$stack.Children.Add($button)
$window.Content = $stack
[void]$window.ShowDialog()
`
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-File", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	profile := backends.Profile{
		Name:        "echo",
		Kind:        "gui",
		WindowTitle: `^DivvyEchoTest$`,
		Input:       backends.InputProfile{Strategy: "auto"},
		Timing: backends.TimingProfile{
			PollMillis:     400,
			SettleSeconds:  2,
			MinWaitSeconds: 1,
			TimeoutSeconds: 40,
		},
	}.Normalize()
	auto, err := newAutomation()
	if err != nil {
		t.Fatal(err)
	}
	d, err := newDriver(profile, auto)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Wait for the form to appear before starting the turn.
	deadline := time.Now().Add(20 * time.Second)
	for {
		wins, _ := auto.ListWindows(ctx)
		found := false
		for _, w := range wins {
			if w.Title == "DivvyEchoTest" {
				found = true
				break
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("test window did not appear")
		}
		time.Sleep(300 * time.Millisecond)
	}

	reply, err := d.Turn(ctx, backends.Request{Prompt: "hello from divvy"}, nil)
	if err != nil {
		t.Fatalf("turn: %v (reply=%q)", err, reply.Text)
	}
	if !strings.Contains(reply.Text, "echo:hello from divvy") {
		t.Fatalf("reply = %q", reply.Text)
	}

	// Optional: force the keyboard fallback (no matching send button):
	// focus, paste, Enter. This steals the foreground window, so it is a
	// separate opt-in — run it only when nobody is using the desktop.
	if os.Getenv("DIVVY_TEST_GUI_FOREGROUND") == "1" {
		keyboardProfile := profile
		keyboardProfile.Input.SendButton = `^definitely-not-a-button$`
		d2, err := newDriver(keyboardProfile, auto)
		if err != nil {
			t.Fatal(err)
		}
		reply2, err := d2.Turn(ctx, backends.Request{Prompt: "second prompt via keyboard"}, nil)
		if err != nil {
			t.Fatalf("keyboard turn: %v (reply=%q)", err, reply2.Text)
		}
		if !strings.Contains(reply2.Text, "echo:second prompt via keyboard") {
			t.Fatalf("keyboard reply = %q", reply2.Text)
		}
	}
}

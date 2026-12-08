package gui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestGUISetupPermissionHardError(t *testing.T) {
	oldPause, oldPick := setupPause, pickFolder
	setupPause = func(time.Duration) {}
	pickFolder = func(context.Context, string) error { return nil }
	t.Cleanup(func() { setupPause, pickFolder = oldPause, oldPick })

	auto := &fakeAuto{
		wins: []Window{baseWindow()},
		snaps: []Snapshot{{
			Title:   "Fake App",
			Texts:   stringList{"composer"},
			Buttons: stringList{"默认权限"},
		}},
		clickOK: map[string]bool{
			`^(权限|自动运行)$`: true,
			`^完全访问$`:      true,
		},
	}
	d := newTestDriver(t, auto)
	d.profile.Setup = &backends.SetupProfile{
		PermissionButtonText: `^(权限|自动运行)$`,
		PermissionFull:       `^完全访问$`,
	}
	s := &guiSurface{driver: d, win: baseWindow()}
	err := s.runSetup(context.Background(), backends.Request{
		ConversationID: "c1",
		WorkDir:        t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "权限") {
		t.Fatalf("want permission hard error, got %v", err)
	}
}

func TestGUISetupWorkspaceFailureIsWarningOnly(t *testing.T) {
	oldPause, oldPick := setupPause, pickFolder
	setupPause = func(time.Duration) {}
	pickFolder = func(context.Context, string) error { return errors.New("picker boom") }
	t.Cleanup(func() { setupPause, pickFolder = oldPause, oldPick })

	dir := t.TempDir()
	base := workspaceBase(dir)
	auto := &fakeAuto{
		wins: []Window{baseWindow()},
		snaps: []Snapshot{{
			Title:   "Fake App",
			Texts:   stringList{"ready"},
			Buttons: stringList{"打开文件夹", "完全访问"},
		}},
		clickOK: map[string]bool{
			`^(打开文件夹|Open Folder)$`: true,
			`^完全访问$`:                true,
		},
	}
	d := newTestDriver(t, auto)
	d.profile.Setup = &backends.SetupProfile{
		WorkspaceButtonText: `^(打开文件夹|Open Folder)$`,
		PermissionFull:      `^完全访问$`,
	}
	s := &guiSurface{driver: d, win: baseWindow()}
	err := s.runSetup(context.Background(), backends.Request{
		ConversationID: "c1",
		WorkDir:        dir,
	})
	if err != nil {
		t.Fatalf("workspace failure must not fail the turn: %v", err)
	}
	if len(auto.clicks) == 0 {
		t.Fatal("expected workspace button click attempt")
	}
	// Permission already matched via "完全访问" button text in dump.
	_ = base
}

func TestGUISetupAppliesWorkspaceAndPermission(t *testing.T) {
	oldPause, oldPick := setupPause, pickFolder
	setupPause = func(time.Duration) {}
	picked := ""
	pickFolder = func(_ context.Context, workdir string) error {
		picked = workdir
		return nil
	}
	t.Cleanup(func() { setupPause, pickFolder = oldPause, oldPick })

	dir := t.TempDir()
	base := workspaceBase(dir)
	auto := &fakeAuto{
		wins: []Window{baseWindow()},
		clickOK: map[string]bool{
			`^新对话$`:   true,
			`^打开文件夹$`: true,
			`^权限$`:    true,
			`^完全访问$`:  true,
		},
	}
	// First dumps: before workspace (no base), after open, after pick (with base), permission checks.
	auto.setSnaps(
		Snapshot{Title: "Fake", Texts: stringList{"home"}, Buttons: stringList{"新对话", "打开文件夹", "权限"}},
		Snapshot{Title: "Fake", Texts: stringList{"menu"}, Buttons: stringList{"打开文件夹"}},
		Snapshot{Title: "Fake — " + base, Texts: stringList{"project " + base}, Buttons: stringList{"权限", "默认权限"}},
		Snapshot{Title: "Fake — " + base, Texts: stringList{"project " + base}, Buttons: stringList{"权限", "默认权限"}},
		Snapshot{Title: "Fake — " + base, Texts: stringList{"project " + base}, Buttons: stringList{"完全访问"}},
	)
	d := newTestDriver(t, auto)
	d.profile.Setup = &backends.SetupProfile{
		NewTaskText:          `^新对话$`,
		WorkspaceButtonText:  `^打开文件夹$`,
		PermissionButtonText: `^权限$`,
		PermissionFull:       `^完全访问$`,
	}
	s := &guiSurface{driver: d, win: baseWindow()}
	if err := s.runSetup(context.Background(), backends.Request{
		ConversationID: "c-setup",
		WorkDir:        dir,
	}); err != nil {
		t.Fatal(err)
	}
	if picked != dir {
		t.Fatalf("picked %q, want %q", picked, dir)
	}
	joined := strings.Join(auto.clicks, " | ")
	for _, want := range []string{`^新对话$`, `^打开文件夹$`, `^权限$`, `^完全访问$`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("clicks %q missing %s", joined, want)
		}
	}
	// Second call for same conversation should skip fresh workspace/new-task.
	auto.clicks = nil
	auto.setSnaps(Snapshot{Title: "Fake — " + base, Texts: stringList{base}, Buttons: stringList{"完全访问"}})
	if err := s.runSetup(context.Background(), backends.Request{
		ConversationID: "c-setup",
		WorkDir:        dir,
	}); err != nil {
		t.Fatal(err)
	}
	if len(auto.clicks) != 0 {
		t.Fatalf("same session should not reopen workspace, clicks=%v", auto.clicks)
	}
}

func TestQoderDefaultProfileHasSetup(t *testing.T) {
	var found *backends.SetupProfile
	for _, p := range backends.DefaultProfiles() {
		if p.Name == "qoder" {
			found = p.Setup
			break
		}
	}
	if found == nil {
		t.Fatal("qoder setup missing")
	}
	if found.WorkspaceButtonText == "" || found.PermissionFull == "" {
		t.Fatalf("qoder setup incomplete: %+v", found)
	}
}

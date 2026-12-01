package backends

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestDesktopAccessBlocksAndErr(t *testing.T) {
	if (DesktopAccess{State: AccessActive}).Blocks() {
		t.Fatal("active must not block")
	}
	if (DesktopAccess{State: AccessUnknown}).Blocks() {
		t.Fatal("unknown must not block")
	}
	if err := (DesktopAccess{State: AccessActive}).Err(); err != nil {
		t.Fatalf("active err = %v", err)
	}
	locked := DesktopAccess{State: AccessLocked, Message: "会话已锁定"}
	if !locked.Blocks() {
		t.Fatal("locked must block")
	}
	err := locked.Err()
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "会话已锁定") {
		t.Fatalf("err = %v", err)
	}
	disc := DesktopAccess{State: AccessDisconnected}
	if !disc.Blocks() {
		t.Fatal("disconnected must block")
	}
	if err := disc.Err(); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "没有已登录") {
		t.Fatalf("disconnected err = %v", err)
	}
}

func TestCheckDesktopAccessUsesProbe(t *testing.T) {
	orig := inspectDesktop
	t.Cleanup(func() { inspectDesktop = orig })
	inspectDesktop = func() DesktopAccess {
		return DesktopAccess{State: AccessLocked, Message: "locked-for-test"}
	}
	err := CheckDesktopAccess()
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "locked-for-test") {
		t.Fatalf("err = %v", err)
	}
	inspectDesktop = func() DesktopAccess { return DesktopAccess{State: AccessActive} }
	if err := CheckDesktopAccess(); err != nil {
		t.Fatalf("active: %v", err)
	}
}

func TestFormatDialogChromeAndJoin(t *testing.T) {
	got := FormatDialogChrome([]NativeDialog{
		{Title: "额度已用完", Class: "#32770", Texts: []string{"本月额度不足"}, Buttons: []string{"确定", ""}},
		{Title: "  ", Texts: nil},
	})
	if !strings.Contains(got, "额度已用完") || !strings.Contains(got, "本月额度不足") || !strings.Contains(got, "确定") {
		t.Fatalf("chrome = %q", got)
	}
	if strings.Contains(got, "#32770") {
		t.Fatalf("class name should be skipped: %q", got)
	}
	if JoinChrome("", " a ", "b") != "a\nb" {
		t.Fatalf("join = %q", JoinChrome("", " a ", "b"))
	}
}

func TestMinimizedWindowError(t *testing.T) {
	err := MinimizedWindowError("qoder")
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "最小化") || !strings.Contains(err.Error(), "qoder") {
		t.Fatalf("err = %v", err)
	}
}

func TestNativeDialogChromeNoopOffWindowsWhenEmpty(t *testing.T) {
	// On every platform an empty process list yields no chrome.
	if got := NativeDialogChrome(nil); got != "" {
		t.Fatalf("empty names chrome = %q", got)
	}
}

func TestDesktopAccessStubsOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows stubs are not used on Windows")
	}
	acc := ProbeDesktopAccess()
	if acc.State != AccessUnknown {
		t.Fatalf("state = %q", acc.State)
	}
	if acc.Blocks() || acc.Err() != nil {
		t.Fatalf("unknown must not block: %+v err=%v", acc, acc.Err())
	}
	if err := CheckDesktopAccess(); err != nil {
		t.Fatalf("linux probe must not refuse a turn: %v", err)
	}
	if err := EnsureWindowAccessible(42); err != nil {
		t.Fatalf("EnsureWindowAccessible = %v", err)
	}
	if err := RestoreWindowsByProcess([]string{"Qoder", "WorkBuddy"}); err != nil {
		t.Fatalf("RestoreWindowsByProcess = %v", err)
	}
	if got := NativeDialogChrome([]string{"Qoder"}); got != "" {
		t.Fatalf("NativeDialogChrome = %q", got)
	}
	if got := ScanNativeDialogs([]string{"Qoder"}); got != "" {
		t.Fatalf("ScanNativeDialogs = %q", got)
	}
}

func TestLockedAndDisconnectedDefaultMessages(t *testing.T) {
	locked := DesktopAccess{State: AccessLocked}.Err()
	if locked == nil || !strings.Contains(locked.Error(), "已锁定") || !strings.Contains(locked.Error(), "不会尝试注入") {
		t.Fatalf("locked default = %v", locked)
	}
	disc := DesktopAccess{State: AccessDisconnected}.Err()
	if disc == nil || !strings.Contains(disc.Error(), "没有已登录") {
		t.Fatalf("disconnected default = %v", disc)
	}
}

func TestScanNativeDialogsSeam(t *testing.T) {
	orig := ScanNativeDialogs
	t.Cleanup(func() { ScanNativeDialogs = orig })
	ScanNativeDialogs = func(names []string) string {
		if len(names) != 1 || names[0] != "qoder" {
			t.Fatalf("names = %v", names)
		}
		return FormatDialogChrome([]NativeDialog{{Title: "额度已用完"}})
	}
	got := ScanNativeDialogs([]string{"qoder"})
	if !strings.Contains(got, "额度已用完") {
		t.Fatalf("scan = %q", got)
	}
}

func TestMinimizedWindowErrorDefaultName(t *testing.T) {
	err := MinimizedWindowError("  ")
	if !strings.Contains(err.Error(), "目标应用") {
		t.Fatalf("err = %v", err)
	}
}

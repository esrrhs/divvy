package backends

import (
	"fmt"
	"strings"
)

// Desktop session states that decide whether a window can be operated.
const (
	AccessActive       = "active"
	AccessLocked       = "locked"
	AccessDisconnected = "disconnected"
	AccessUnknown      = "unknown"
)

// DesktopAccess is the current interactive-desktop situation. Locked and
// disconnected sessions cannot be driven; a minimized window may be restored.
type DesktopAccess struct {
	State   string
	Message string
}

// Blocks reports that the session cannot be operated safely.
func (a DesktopAccess) Blocks() bool {
	return a.State == AccessLocked || a.State == AccessDisconnected
}

// Err returns a user-facing ErrUnavailable when the session blocks access.
func (a DesktopAccess) Err() error {
	if !a.Blocks() {
		return nil
	}
	msg := strings.TrimSpace(a.Message)
	if msg == "" {
		switch a.State {
		case AccessLocked:
			msg = "当前 Windows 会话已锁定，divvy 不能读取或操作应用窗口。请解锁后再试；锁屏期间不会尝试注入按键或还原窗口。"
		case AccessDisconnected:
			msg = "当前没有已登录的交互会话，divvy 不能操作应用窗口。请登录后再试。"
		default:
			msg = "当前桌面不可操作。"
		}
	}
	return fmt.Errorf("%w：%s", ErrUnavailable, msg)
}

// inspectDesktop is the session probe used by RunTurn. Tests may replace it.
var inspectDesktop = ProbeDesktopAccess

// CheckDesktopAccess probes the interactive session and returns a clear
// error when the desktop is locked or the user is not logged in.
func CheckDesktopAccess() error {
	return inspectDesktop().Err()
}

// NativeDialog is one owned/top-level dialog belonging to a target app,
// typically a quota or license prompt that does not appear in the main
// chat tree.
type NativeDialog struct {
	Title   string
	Class   string
	Texts   []string
	Buttons []string
}

// FormatDialogChrome joins dialog titles, static text and button labels
// into the chrome string used by quota matchers.
func FormatDialogChrome(dialogs []NativeDialog) string {
	if len(dialogs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, d := range dialogs {
		for _, part := range append([]string{d.Title, d.Class}, append(append([]string{}, d.Texts...), d.Buttons...)...) {
			part = strings.TrimSpace(part)
			if part == "" || strings.EqualFold(part, "#32770") {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part)
		}
	}
	return b.String()
}

// JoinChrome concatenates non-empty chrome fragments.
func JoinChrome(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p)
	}
	return b.String()
}

// MinimizedWindowError explains that a target window is minimized and
// could not be restored.
func MinimizedWindowError(name string) error {
	if strings.TrimSpace(name) == "" {
		name = "目标应用"
	}
	return fmt.Errorf("%w：%s 的窗口处于最小化（或已缩到托盘），无法读取界面。divvy 已尝试还原，但仍未成功；请先还原窗口后再试。锁屏或未登录时不会尝试还原。", ErrUnavailable, name)
}

// ScanNativeDialogs is the process-owned dialog scanner used by surfaces.
// Tests may replace it with a stub; production uses NativeDialogChrome.
var ScanNativeDialogs = NativeDialogChrome

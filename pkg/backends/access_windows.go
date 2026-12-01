//go:build windows

package backends

import (
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	desktopReadObjects = 0x0001
	uoiName            = 2
	swRestore          = 9
	gwOwner            = 4
	wtsConnectState    = 8
	wtsCurrentSession  = 0xFFFFFFFF
	wtsActive          = 0
	wtsConnected       = 1
	wtsDisconnected    = 4
	wtsIdle            = 5
	wtsListen          = 6
	wtsReset           = 7
	wtsDown            = 8
	wtsInit            = 9
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modWtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")

	procOpenInputDesktop          = modUser32.NewProc("OpenInputDesktop")
	procCloseDesktop              = modUser32.NewProc("CloseDesktop")
	procGetUserObjectInformationW = modUser32.NewProc("GetUserObjectInformationW")
	procIsIconic                  = modUser32.NewProc("IsIconic")
	procIsWindowVisible           = modUser32.NewProc("IsWindowVisible")
	procIsWindow                  = modUser32.NewProc("IsWindow")
	procShowWindow                = modUser32.NewProc("ShowWindow")
	procGetWindow                 = modUser32.NewProc("GetWindow")
	procEnumWindows               = modUser32.NewProc("EnumWindows")
	procEnumChildWindows          = modUser32.NewProc("EnumChildWindows")
	procGetWindowTextW            = modUser32.NewProc("GetWindowTextW")
	procGetClassNameW             = modUser32.NewProc("GetClassNameW")
	procGetWindowThreadProcessId  = modUser32.NewProc("GetWindowThreadProcessId")

	procWTSQuerySessionInformationW = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = modWtsapi32.NewProc("WTSFreeMemory")
)

// ProbeDesktopAccess inspects the interactive desktop and terminal session.
// A locked or logged-out session is reported clearly and is not bypassed.
func ProbeDesktopAccess() DesktopAccess {
	if acc := probeInputDesktop(); acc.Blocks() {
		return acc
	}
	if acc := probeWTSConnectState(); acc.Blocks() {
		return acc
	}
	return DesktopAccess{State: AccessActive}
}

func probeInputDesktop() DesktopAccess {
	h, _, callErr := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return DesktopAccess{
			State: AccessLocked,
			Message: "无法打开当前输入桌面（" + callErr.Error() +
				"）。会话可能已锁定或未登录，divvy 不能操作应用窗口。请解锁并登录后再试；锁屏期间不会尝试注入按键或还原窗口。",
		}
	}
	defer func() { _, _, _ = procCloseDesktop.Call(h) }()

	buf := make([]uint16, 256)
	var needed uint32
	r, _, _ := procGetUserObjectInformationW.Call(
		h, uoiName,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 {
		return DesktopAccess{State: AccessUnknown}
	}
	name := strings.TrimSpace(windows.UTF16ToString(buf))
	if name == "" || strings.EqualFold(name, "Default") {
		return DesktopAccess{State: AccessActive}
	}
	return DesktopAccess{
		State: AccessLocked,
		Message: "当前输入桌面是 " + name +
			"，而不是交互桌面 Default。会话可能已锁定或显示登录界面，divvy 不能操作应用窗口。请解锁后再试；锁屏期间不会尝试注入按键或还原窗口。",
	}
}

func probeWTSConnectState() DesktopAccess {
	var buf *uint32
	var bytesRet uint32
	r, _, _ := procWTSQuerySessionInformationW.Call(
		0,
		uintptr(uint32(wtsCurrentSession)),
		uintptr(wtsConnectState),
		uintptr(unsafe.Pointer(&buf)),
		uintptr(unsafe.Pointer(&bytesRet)),
	)
	if r == 0 || buf == nil {
		return DesktopAccess{State: AccessActive}
	}
	defer func() { _, _, _ = procWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf))) }()
	state := *buf
	switch state {
	case wtsActive, wtsConnected, wtsIdle:
		return DesktopAccess{State: AccessActive}
	case wtsDisconnected, wtsListen, wtsReset, wtsDown, wtsInit:
		return DesktopAccess{
			State:   AccessDisconnected,
			Message: "当前没有已登录的交互会话（会话已断开或尚未登录），divvy 不能操作应用窗口。请登录后再试。",
		}
	default:
		return DesktopAccess{State: AccessActive}
	}
}

// EnsureWindowAccessible restores a minimized window when possible. It does
// not try to bypass a locked or logged-out session.
func EnsureWindowAccessible(hwnd int64) error {
	return ensureWindowAccessible(hwnd, "")
}

func ensureWindowAccessible(hwnd int64, name string) error {
	if hwnd == 0 {
		return nil
	}
	if err := CheckDesktopAccess(); err != nil {
		return err
	}
	h := uintptr(hwnd)
	if isWin, _, _ := procIsWindow.Call(h); isWin == 0 {
		return MinimizedWindowError(name)
	}
	iconic, _, _ := procIsIconic.Call(h)
	if iconic == 0 {
		return nil
	}
	_, _, _ = procShowWindow.Call(h, swRestore)
	iconic, _, _ = procIsIconic.Call(h)
	if iconic != 0 {
		return MinimizedWindowError(name)
	}
	return nil
}

// RestoreWindowsByProcess restores minimized top-level windows of the named
// processes. It is a no-op when none are found.
func RestoreWindowsByProcess(processNames []string) error {
	hwnds := listProcessWindows(processNames)
	var first error
	label := strings.Join(processNames, "/")
	for _, hwnd := range hwnds {
		if err := ensureWindowAccessible(hwnd, label); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// NativeDialogChrome returns titles and control text from owned dialogs of
// the named processes, so quota prompts that never appear in the page DOM
// can still trip the shared fallback path.
func NativeDialogChrome(processNames []string) string {
	return FormatDialogChrome(listProcessDialogs(processNames))
}

type foundWindow struct {
	hwnd  int64
	pid   uint32
	title string
	class string
	owner int64
}

var enumMu sync.Mutex

func listProcessWindows(processNames []string) []int64 {
	var out []int64
	for _, w := range enumProcessWindows(processNames) {
		out = append(out, w.hwnd)
	}
	return out
}

func listProcessDialogs(processNames []string) []NativeDialog {
	wins := enumProcessWindows(processNames)
	if len(wins) == 0 {
		return nil
	}
	main := map[int64]bool{}
	for _, w := range wins {
		if w.owner == 0 && !strings.EqualFold(w.class, "#32770") {
			main[w.hwnd] = true
		}
	}
	var dialogs []NativeDialog
	for _, w := range wins {
		if main[w.hwnd] {
			continue
		}
		if w.owner == 0 && !strings.EqualFold(w.class, "#32770") {
			continue
		}
		d := NativeDialog{Title: w.title, Class: w.class, Texts: childWindowTexts(uintptr(w.hwnd))}
		if strings.TrimSpace(FormatDialogChrome([]NativeDialog{d})) == "" {
			continue
		}
		dialogs = append(dialogs, d)
	}
	return dialogs
}

func enumProcessWindows(processNames []string) []foundWindow {
	want := processNameSet(processNames)
	if len(want) == 0 {
		return nil
	}
	enumMu.Lock()
	defer enumMu.Unlock()
	var out []foundWindow
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 || !want[processBaseName(pid)] {
			return 1
		}
		owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
		out = append(out, foundWindow{
			hwnd:  int64(hwnd),
			pid:   pid,
			title: windowText(hwnd),
			class: className(hwnd),
			owner: int64(owner),
		})
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
	return out
}

func childWindowTexts(hwnd uintptr) []string {
	var texts []string
	cb := syscall.NewCallback(func(child, _ uintptr) uintptr {
		if t := windowText(child); t != "" {
			texts = append(texts, t)
		}
		if len(texts) >= 32 {
			return 0
		}
		return 1
	})
	_, _, _ = procEnumChildWindows.Call(hwnd, cb, 0)
	return texts
}

func windowText(hwnd uintptr) string {
	buf := make([]uint16, 512)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func className(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func processNameSet(names []string) map[string]bool {
	want := map[string]bool{}
	for _, n := range names {
		n = normalizeProcessName(n)
		if n != "" {
			want[n] = true
		}
	}
	return want
}

func normalizeProcessName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimSuffix(name, ".exe")
	return name
}

func processBaseName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var size uint32 = 260
	buf := make([]uint16, size)
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return normalizeProcessName(filepath.Base(windows.UTF16ToString(buf)))
}

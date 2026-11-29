//go:build windows

package desktop

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

// Run opens a native WebView2 window and blocks until it is closed. The
// existing loopback server and React UI are reused; no browser process is
// launched.
func Run(ctx context.Context, url, dataDir, title string, debug bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	SetAppID("esrrhs.divvy")

	dataPath := filepath.Join(dataDir, "webview2")
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		return fmt.Errorf("创建 WebView2 数据目录失败：%w", err)
	}
	if !debug {
		debug = strings.TrimSpace(os.Getenv("DIVVY_WEBVIEW_DEBUG")) == "1"
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     debug,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  title,
			Width:  1280,
			Height: 820,
			Center: true,
			IconId: 1,
		},
	})
	if w == nil {
		return fmt.Errorf("无法创建桌面窗口：请确认已安装 Microsoft Edge WebView2 Runtime")
	}
	defer w.Destroy()
	w.SetSize(960, 640, webview2.HintMin)

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			w.Terminate()
		case <-done:
		}
	}()
	w.Navigate(url)
	w.Run()
	close(done)
	return nil
}

// ShowError displays a native error box. In a windowsgui build stderr is not
// visible, so startup failures must be reported this way. When a console is
// attached the caller already has stderr, so skip the modal box.
func ShowError(title, message string) {
	if hwnd, _, _ := procGetConsoleWindow.Call(); hwnd != 0 {
		return
	}
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(message)
	procMessageBoxW.Call(0,
		uintptr(unsafe.Pointer(m)),
		uintptr(unsafe.Pointer(t)),
		0x00000010, // MB_ICONERROR
	)
}

var (
	procMessageBoxW      = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")
	procGetConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
)

// SetAppID gives the process a stable taskbar identity so pinned/running
// buttons group together across rebuilds.
func SetAppID(id string) {
	p, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return
	}
	_, _, _ = procSetAppID.Call(uintptr(unsafe.Pointer(p)))
}

// ActivateExisting brings a running divvy window to the foreground. It is
// called by a second launch before creating any server/window, which avoids
// two instances fighting over the WebView2 data directory.
func ActivateExisting(title string) bool {
	class, _ := windows.UTF16PtrFromString("webview")
	t, _ := windows.UTF16PtrFromString(title)
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(t)))
	if h == 0 {
		h, _, _ = procFindWindowW.Call(0, uintptr(unsafe.Pointer(t)))
	}
	if h == 0 {
		return false
	}
	hwnd := windows.Handle(h)
	_, _, _ = procShowWindow.Call(uintptr(hwnd), 9) // SW_RESTORE
	// SwitchToThisWindow bypasses the Windows foreground lock that makes a
	// plain SetForegroundWindow silently fail for a background process.
	_, _, _ = procSwitchToThisWindow.Call(uintptr(hwnd), 1)
	fg, _, _ := procGetForegroundWindow.Call()
	if fg != h {
		var pid uint32
		fgThread, _, _ := procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
		myThread, _, _ := procGetCurrentThreadId.Call()
		if fgThread != 0 {
			_, _, _ = procAttachThreadInput.Call(myThread, fgThread, 1)
		}
		_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
		_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
		if fgThread != 0 {
			_, _, _ = procAttachThreadInput.Call(myThread, fgThread, 0)
		}
	} else {
		_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	}
	return true
}

// WaitActivateExisting polls for a window that a just-started first instance
// is still creating. It returns false after timeout.
func WaitActivateExisting(title string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if ActivateExisting(title) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// AcquireSingleInstance holds a named mutex for one data directory. The
// returned release function must be called when the process starts normally.
func AcquireSingleInstance(dataDir string) (release func(), already bool, err error) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.ToLower(filepath.Clean(dataDir))))
	name := fmt.Sprintf("Local\\divvy-%x", h.Sum64())
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	handle, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if handle == 0 {
		return nil, false, callErr
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		_ = windows.CloseHandle(windows.Handle(handle))
		return nil, true, nil
	}
	return func() { _ = windows.CloseHandle(windows.Handle(handle)) }, false, nil
}

var (
	procSetAppID                 = windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")
	procFindWindowW              = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowW")
	procShowWindow               = windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow")
	procSetForegroundWindow      = windows.NewLazySystemDLL("user32.dll").NewProc("SetForegroundWindow")
	procGetForegroundWindow      = windows.NewLazySystemDLL("user32.dll").NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = windows.NewLazySystemDLL("user32.dll").NewProc("AttachThreadInput")
	procBringWindowToTop         = windows.NewLazySystemDLL("user32.dll").NewProc("BringWindowToTop")
	procSwitchToThisWindow       = windows.NewLazySystemDLL("user32.dll").NewProc("SwitchToThisWindow")
	procGetCurrentThreadId       = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentThreadId")
	procCreateMutexW             = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateMutexW")
)

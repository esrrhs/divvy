//go:build windows

package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

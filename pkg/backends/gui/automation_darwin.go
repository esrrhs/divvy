//go:build darwin

package gui

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/esrrhs/divvy/pkg/backends"
)

//go:embed ax.js
var axScript string

// axAutomation talks to the macOS Accessibility API through System Events
// (JXA via osascript), keeping divvy free of CGO dependencies just like the
// PowerShell/UIA bridge on Windows. It implements the window operations the
// one-click check-in needs; driving a full conversation (text tree dump,
// typing, submit) is still Windows-only.
type axAutomation struct {
	once sync.Once
	path string
	err  error
}

func newAutomation() (automation, error) { return &axAutomation{}, nil }

// macOS has no HWND; windows are addressed as pid*1000 + 1-based index.
func encodeHwnd(pid, index int) int64 { return int64(pid)*1000 + int64(index) }
func decodeHwnd(hwnd int64) (pid, index int) {
	return int(hwnd / 1000), int(hwnd % 1000)
}

func (a *axAutomation) scriptPath() (string, error) {
	a.once.Do(func() {
		f, err := os.CreateTemp("", "divvy-ax-*.js")
		if err != nil {
			a.err = err
			return
		}
		name := f.Name()
		if _, err := f.WriteString(axScript); err != nil {
			_ = f.Close()
			_ = os.Remove(name)
			a.err = err
			return
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(name)
			a.err = err
			return
		}
		a.path = name
	})
	if a.err != nil {
		return "", fmt.Errorf("prepare ax script: %w", a.err)
	}
	return a.path, nil
}

func (a *axAutomation) run(ctx context.Context, action string, args ...string) ([]byte, error) {
	script, err := a.scriptPath()
	if err != nil {
		return nil, err
	}
	full := append([]string{"-l", "JavaScript", script, action}, args...)
	cmd := exec.CommandContext(ctx, "osascript", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("ax %s: %v: %s", action, err, backends.Summarize(msg, 400))
	}
	return bytes.TrimSpace(stdout.Bytes()), nil
}

func (a *axAutomation) Available(ctx context.Context) error {
	if _, err := exec.LookPath("osascript"); err != nil {
		return fmt.Errorf("%w: 未找到 osascript；macOS GUI 驱动依赖系统自带的脚本桥", backends.ErrUnavailable)
	}
	out, err := a.run(ctx, "trusted")
	if err != nil {
		return fmt.Errorf("%w: 无法检查辅助功能权限：%v", backends.ErrUnavailable, err)
	}
	var res struct {
		Trusted bool `json:"trusted"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("parse trusted result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.Trusted {
		return fmt.Errorf("%w: 需要辅助功能权限：请在系统设置中允许 divvy、启动它的终端或 osascript，然后重试", backends.ErrUnavailable)
	}
	return nil
}

func (a *axAutomation) ListWindows(ctx context.Context) ([]Window, error) {
	out, err := a.run(ctx, "list")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	var wins []Window
	if err := json.Unmarshal(out, &wins); err != nil {
		return nil, fmt.Errorf("parse window list: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	return wins, nil
}

func (a *axAutomation) Restore(ctx context.Context, hwnd int64) error {
	pid, idx := decodeHwnd(hwnd)
	if pid <= 0 || idx <= 0 {
		return fmt.Errorf("invalid window handle %d", hwnd)
	}
	_, err := a.run(ctx, "restore", strconv.Itoa(pid), strconv.Itoa(idx))
	return err
}

func (a *axAutomation) ClickName(ctx context.Context, hwnd int64, namePattern string) (bool, error) {
	pid, idx := decodeHwnd(hwnd)
	if pid <= 0 || idx <= 0 {
		return false, fmt.Errorf("invalid window handle %d", hwnd)
	}
	out, err := a.run(ctx, "click-name", strconv.Itoa(pid), strconv.Itoa(idx), namePattern)
	if err != nil {
		return false, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return false, fmt.Errorf("parse click-name result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	return res.OK, nil
}

// ContentCount reports how many accessibility elements the window exposes;
// a shell that failed to render its UI leaves an almost empty tree.
func (a *axAutomation) ContentCount(ctx context.Context, hwnd int64) (int, error) {
	pid, idx := decodeHwnd(hwnd)
	if pid <= 0 || idx <= 0 {
		return -1, fmt.Errorf("invalid window handle %d", hwnd)
	}
	out, err := a.run(ctx, "count", strconv.Itoa(pid), strconv.Itoa(idx))
	if err != nil {
		return -1, err
	}
	var res struct {
		N int `json:"n"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return -1, fmt.Errorf("parse count result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	return res.N, nil
}

var errMacConversationUnsupported = fmt.Errorf("%w: macOS 的 GUI 驱动目前仅支持一键签到；对话驱动（读取文本树/输入/发送）暂只支持 Windows", backends.ErrUnavailable)

func (a *axAutomation) Dump(context.Context, int64) (*Snapshot, error) {
	return nil, errMacConversationUnsupported
}

func (a *axAutomation) Type(context.Context, int64, string, backends.InputProfile) error {
	return errMacConversationUnsupported
}

func (a *axAutomation) Submit(context.Context, int64, backends.InputProfile) (bool, error) {
	return false, errMacConversationUnsupported
}

func (a *axAutomation) SetEdit(context.Context, int64, string, string) (bool, error) {
	return false, errMacConversationUnsupported
}

// ClickXY presses a point expressed as offsets from the window's left and
// bottom edges, for self-drawn apps with no accessibility controls.
func (a *axAutomation) ClickXY(ctx context.Context, hwnd int64, fromLeft, fromBottom float64) (bool, error) {
	pid, idx := decodeHwnd(hwnd)
	if pid <= 0 || idx <= 0 {
		return false, fmt.Errorf("invalid window handle %d", hwnd)
	}
	out, err := a.run(ctx, "click-xy", strconv.Itoa(pid), strconv.Itoa(idx),
		strconv.FormatFloat(fromLeft, 'f', -1, 64), strconv.FormatFloat(fromBottom, 'f', -1, 64))
	if err != nil {
		return false, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return false, fmt.Errorf("parse click-xy result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return false, fmt.Errorf("click-xy: %s", res.Reason)
	}
	return true, nil
}

// Screenshot captures the window's screen rectangle as PNG for check-in
// evidence. macOS GUI apps here expose no text tree, so the picture is the
// only proof of what the window showed.
func (a *axAutomation) Screenshot(ctx context.Context, hwnd int64) ([]byte, error) {
	pid, idx := decodeHwnd(hwnd)
	if pid <= 0 || idx <= 0 {
		return nil, fmt.Errorf("invalid window handle %d", hwnd)
	}
	out, err := a.run(ctx, "bounds", strconv.Itoa(pid), strconv.Itoa(idx))
	if err != nil {
		return nil, err
	}
	var b struct {
		OK     bool    `json:"ok"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		W      float64 `json:"w"`
		H      float64 `json:"h"`
		Reason string  `json:"reason"`
	}
	if err := json.Unmarshal(out, &b); err != nil {
		return nil, fmt.Errorf("parse bounds result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !b.OK || b.W <= 0 || b.H <= 0 {
		return nil, fmt.Errorf("window bounds unavailable: %s", b.Reason)
	}
	f, err := os.CreateTemp("", "divvy-shot-*.png")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	_ = f.Close()
	defer os.Remove(name)
	rect := fmt.Sprintf("%d,%d,%d,%d", int(b.X), int(b.Y), int(b.W), int(b.H))
	cmd := exec.CommandContext(ctx, "screencapture", "-x", "-R", rect, name)
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("screencapture: %w", err)
	}
	return os.ReadFile(name)
}

// OCR captures the window and asks macOS Vision to recognize its visible
// labels. It is the macOS counterpart to Windows UI Automation OCR and lets
// WorkBuddy's no-accessible-tree reward card use the shared visual check-in.
func (a *axAutomation) OCR(ctx context.Context, hwnd int64) (ocrResult, error) {
	png, err := a.Screenshot(ctx, hwnd)
	if err != nil {
		return ocrResult{}, err
	}
	f, err := os.CreateTemp("", "divvy-ocr-*.png")
	if err != nil {
		return ocrResult{}, err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(png); err != nil {
		_ = f.Close()
		return ocrResult{}, err
	}
	if err := f.Close(); err != nil {
		return ocrResult{}, err
	}
	out, err := a.run(ctx, "ocr", name)
	if err != nil {
		return ocrResult{}, err
	}
	var res ocrResult
	if err := json.Unmarshal(out, &res); err != nil {
		return ocrResult{}, fmt.Errorf("parse ocr result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if res.Width <= 0 || res.Height <= 0 {
		return ocrResult{}, fmt.Errorf("ocr result has invalid image size %dx%d", res.Width, res.Height)
	}
	return res, nil
}

//go:build windows

package gui

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/esrrhs/divvy/pkg/backends"
)

//go:embed uia.ps1
var uiaScript string

// psAutomation talks to Windows UI Automation through a small PowerShell
// helper. PowerShell is present on every supported Windows install; using it
// keeps divvy free of CGO/com DLL dependencies.
type psAutomation struct {
	once sync.Once
	path string
	err  error
}

func newAutomation() (automation, error) { return &psAutomation{}, nil }

func (a *psAutomation) Available(context.Context) error {
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		return fmt.Errorf("%w: 未找到 powershell.exe；GUI 驱动依赖 Windows 自带的 UI Automation", backends.ErrUnavailable)
	}
	return nil
}

func (a *psAutomation) scriptPath() (string, error) {
	a.once.Do(func() {
		f, err := os.CreateTemp("", "divvy-uia-*.ps1")
		if err != nil {
			a.err = err
			return
		}
		name := f.Name()
		if _, err := f.WriteString(uiaScript); err != nil {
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
		return "", fmt.Errorf("prepare uia script: %w", a.err)
	}
	return a.path, nil
}

func (a *psAutomation) run(ctx context.Context, action string, args ...string) ([]byte, error) {
	script, err := a.scriptPath()
	if err != nil {
		return nil, err
	}
	full := append([]string{
		"-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass",
		"-File", script, "-Action", action,
	}, args...)
	cmd := exec.CommandContext(ctx, "powershell.exe", full...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("uia %s: %v: %s", action, err, backends.Summarize(msg, 400))
	}
	out := bytes.TrimSpace(stdout.Bytes())
	out = bytes.TrimPrefix(out, []byte{0xEF, 0xBB, 0xBF})
	// The PowerShell helper emits Base64(UTF-8(JSON)) so redirected stdout
	// cannot mangle non-ASCII UI text. Accept raw JSON too, for older script
	// copies and simpler debugging runs.
	if decoded, derr := base64.StdEncoding.DecodeString(string(out)); derr == nil && len(decoded) > 0 {
		decoded = bytes.TrimSpace(decoded)
		if len(decoded) > 0 && (decoded[0] == '{' || decoded[0] == '[') {
			return decoded, nil
		}
	}
	return out, nil
}

func (a *psAutomation) ListWindows(ctx context.Context) ([]Window, error) {
	out, err := a.run(ctx, "list")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	var wins []Window
	if err := json.Unmarshal(out, &wins); err != nil {
		var one Window
		if err2 := json.Unmarshal(out, &one); err2 != nil {
			return nil, fmt.Errorf("parse window list: %v (%s)", err, backends.Summarize(string(out), 200))
		}
		wins = []Window{one}
	}
	return wins, nil
}

func (a *psAutomation) Dump(ctx context.Context, hwnd int64) (*Snapshot, error) {
	out, err := a.run(ctx, "dump", "-Hwnd", strconv.FormatInt(hwnd, 10))
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(out, &snap); err != nil {
		return nil, fmt.Errorf("parse uia dump: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	snap.Hwnd = hwnd
	return &snap, nil
}

func (a *psAutomation) Type(ctx context.Context, hwnd int64, text string, in backends.InputProfile) error {
	f, err := os.CreateTemp("", "divvy-prompt-*.txt")
	if err != nil {
		return err
	}
	name := f.Name()
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	defer os.Remove(name)

	args := []string{
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-TextFile", name,
		"-Strategy", in.Strategy,
		"-AutomationId", in.AutomationID,
		"-NameRegex", in.NameRegex,
	}
	if in.ClickX > 0 && in.ClickY > 0 {
		args = append(args,
			"-ClickX", strconv.FormatFloat(in.ClickX, 'f', 4, 64),
			"-ClickY", strconv.FormatFloat(in.ClickY, 'f', 4, 64),
		)
	}
	out, err := a.run(ctx, "type", args...)
	if err != nil {
		return err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("parse type result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		reason := strings.TrimSpace(res.Reason)
		if reason == "" {
			reason = "窗口没有接受输入（可能被其他窗口抢了焦点）"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func (a *psAutomation) Submit(ctx context.Context, hwnd int64, in backends.InputProfile) (bool, error) {
	args := []string{
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-Strategy", in.Strategy,
		"-AutomationId", in.AutomationID,
		"-NameRegex", in.NameRegex,
		"-SubmitKeys", in.SubmitKeys,
		"-SendButtonRegex", in.SendButton,
	}
	if in.ClickX > 0 && in.ClickY > 0 {
		args = append(args,
			"-ClickX", strconv.FormatFloat(in.ClickX, 'f', 4, 64),
			"-ClickY", strconv.FormatFloat(in.ClickY, 'f', 4, 64),
		)
	}
	out, err := a.run(ctx, "submit", args...)
	if err != nil {
		return false, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return false, fmt.Errorf("parse submit result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		reason := strings.TrimSpace(res.Reason)
		if reason == "" {
			reason = "发送失败（窗口可能不在前台）"
		}
		return false, fmt.Errorf("%s", reason)
	}
	return true, nil
}

func (a *psAutomation) Restore(_ context.Context, hwnd int64) error {
	return backends.EnsureWindowAccessible(hwnd)
}

func (a *psAutomation) ClickName(ctx context.Context, hwnd int64, namePattern string) (bool, error) {
	label, err := a.ClickNameLabel(ctx, hwnd, namePattern)
	return label != "", err
}

// ClickNameLabel invokes the named control and returns its name. The label is
// the evidence a check-in click actually reached a real control.
func (a *psAutomation) ClickNameLabel(ctx context.Context, hwnd int64, namePattern string) (string, error) {
	out, err := a.run(ctx, "click-name",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-NameRegex", namePattern)
	if err != nil {
		return "", err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return "", fmt.Errorf("parse click-name result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return "", nil
	}
	return strings.TrimSpace(res.Name), nil
}

// ClickXY presses a point given as offsets from the window's left and bottom
// edges, for self-drawn apps that expose no accessibility controls.
func (a *psAutomation) ClickXY(ctx context.Context, hwnd int64, fromLeft, fromBottom float64) (bool, error) {
	out, err := a.run(ctx, "click-xy",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-FromLeft", strconv.FormatFloat(fromLeft, 'f', -1, 64),
		"-FromBottom", strconv.FormatFloat(fromBottom, 'f', -1, 64))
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

// Poke posts a background mouse click to the window at a point given as
// offsets from its left and bottom edges. It does not need foreground focus
// and is used to make apps that defer their daily bubble until a user gesture
// (豆包工作) reveal the check-in card.
func (a *psAutomation) Poke(ctx context.Context, hwnd int64, fromLeft, fromBottom float64) (bool, error) {
	out, err := a.run(ctx, "poke",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-FromLeft", strconv.FormatFloat(fromLeft, 'f', -1, 64),
		"-FromBottom", strconv.FormatFloat(fromBottom, 'f', -1, 64))
	if err != nil {
		return false, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return false, fmt.Errorf("parse poke result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return false, fmt.Errorf("poke: %s", res.Reason)
	}
	return true, nil
}

// Screenshot captures the window as PNG through PrintWindow with
// PW_RENDERFULLCONTENT, which works for the Chromium surfaces the GUI driver
// targets even when another window is in front.
func (a *psAutomation) Screenshot(ctx context.Context, hwnd int64) ([]byte, error) {
	f, err := os.CreateTemp("", "divvy-checkin-*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	_ = f.Close()
	defer func() { _ = os.Remove(path) }()
	out, err := a.run(ctx, "screenshot",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-OutFile", path)
	if err != nil {
		return nil, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("parse screenshot result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return nil, fmt.Errorf("screenshot: %s", res.Reason)
	}
	return os.ReadFile(path)
}

// OCR captures the window and reads it with the Windows OCR engine. The image
// is zoomed before recognition: a 10px button caption is dropped as noise at
// 1x and comes back as a clean line at 3x.
func (a *psAutomation) OCR(ctx context.Context, hwnd int64) (ocrResult, error) {
	out, err := a.run(ctx, "ocr",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-Scale", "3")
	if err != nil {
		return ocrResult{}, err
	}
	var res struct {
		OK     bool      `json:"ok"`
		Reason string    `json:"reason"`
		Width  int       `json:"width"`
		Height int       `json:"height"`
		Lines  []OCRLine `json:"lines"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return ocrResult{}, fmt.Errorf("parse ocr result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return ocrResult{}, fmt.Errorf("ocr: %s", res.Reason)
	}
	return ocrResult{Width: res.Width, Height: res.Height, Lines: res.Lines}, nil
}

func (a *psAutomation) SetEdit(ctx context.Context, hwnd int64, namePattern, value string) (bool, error) {
	f, err := os.CreateTemp("", "divvy-edit-*.txt")
	if err != nil {
		return false, err
	}
	name := f.Name()
	if _, err := f.WriteString(value); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return false, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return false, err
	}
	defer os.Remove(name)
	out, err := a.run(ctx, "set-edit",
		"-Hwnd", strconv.FormatInt(hwnd, 10),
		"-NameRegex", namePattern,
		"-TextFile", name)
	if err != nil {
		return false, err
	}
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return false, fmt.Errorf("parse set-edit result: %v (%s)", err, backends.Summarize(string(out), 200))
	}
	if !res.OK {
		return false, nil
	}
	return true, nil
}

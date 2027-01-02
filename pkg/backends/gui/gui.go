// Package gui drives a chat-style agent desktop application through its own
// window: it pastes the prompt into the app, presses Enter, watches the UI
// Automation text tree until the app settles, and reads the reply back.
//
// It is deliberately a *driver of the app*, not a client of the app's API:
// divvy owns the upper conversation and hands it over a compact brief when
// the underlying app changes.
package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Window is one top-level app window found by the platform layer.
type Window struct {
	PID       int    `json:"pid"`
	Hwnd      int64  `json:"hwnd"`
	Title     string `json:"title"`
	Process   string `json:"process"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Minimized bool   `json:"minimized,omitempty"`
	Visible   bool   `json:"visible,omitempty"`
}

// Control is one editable control found in the window.
type Control struct {
	AutomationID string  `json:"automation_id"`
	Name         string  `json:"name"`
	X            float64 `json:"x"`
	Y            float64 `json:"y"`
	W            float64 `json:"w"`
	H            float64 `json:"h"`
	Focusable    bool    `json:"focusable"`
	Enabled      bool    `json:"enabled"`
}

// Snapshot is one reading of the window's visible text.
type Snapshot struct {
	Hwnd    int64          `json:"hwnd"`
	Title   string         `json:"title"`
	Texts   stringList     `json:"texts"`
	Edits   []Control      `json:"edits"`
	Buttons stringList     `json:"buttons"`
	Dialogs []NativeDialog `json:"dialogs,omitempty"`
}

// NativeDialog is a process-owned dialog captured alongside the main window.
type NativeDialog = backends.NativeDialog

// Flatten renders the visible transcript as one string. Editable fields are
// excluded on purpose: the composer still holds (part of) the prompt and
// must not look like assistant output.
func (s *Snapshot) Flatten() string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	prev := ""
	for _, t := range s.Texts {
		t = strings.TrimSpace(t)
		if t == "" || t == prev {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(t)
		prev = t
	}
	out := b.String()
	const capBytes = 256 * 1024
	if len(out) > capBytes {
		out = out[len(out)-capBytes:]
	}
	return out
}

// Chrome returns window title, button labels and owned-dialog text used
// for quota detection, including prompts that only appear in a native dialog.
func (s *Snapshot) Chrome() string {
	if s == nil {
		return ""
	}
	return backends.JoinChrome(s.Title, strings.Join(s.Buttons, "\n"), backends.FormatDialogChrome(s.Dialogs))
}

// automation is the platform hook: list windows, dump the UIA tree, and
// deliver a prompt. It is an interface so the settle/diff logic is testable
// without a real desktop.
type automation interface {
	Available(ctx context.Context) error
	ListWindows(ctx context.Context) ([]Window, error)
	Dump(ctx context.Context, hwnd int64) (*Snapshot, error)
	Type(ctx context.Context, hwnd int64, text string, in backends.InputProfile) error
	Submit(ctx context.Context, hwnd int64, in backends.InputProfile) (bool, error)
	// Restore brings a minimized window back when the session is interactive.
	Restore(ctx context.Context, hwnd int64) error
	// ClickName invokes a visible control whose Name matches namePattern.
	ClickName(ctx context.Context, hwnd int64, namePattern string) (bool, error)
	// SetEdit writes value into the first editable control matching namePattern
	// (AutomationId or Name). Empty namePattern targets the focused/first edit.
	SetEdit(ctx context.Context, hwnd int64, namePattern, value string) (bool, error)
}

// labelClicker is the optional part of automation that reports which control
// it invoked; check-in uses the label as evidence.
type labelClicker interface {
	ClickNameLabel(ctx context.Context, hwnd int64, namePattern string) (string, error)
}

// windowShotter is the optional part of automation that captures a window as
// PNG for check-in evidence.
type windowShotter interface {
	Screenshot(ctx context.Context, hwnd int64) ([]byte, error)
}

// xyClicker is the optional part of automation that presses a point given as
// offsets from the window's left and bottom edges, for self-drawn apps that
// expose no accessibility controls to match by name.
type xyClicker interface {
	ClickXY(ctx context.Context, hwnd int64, fromLeft, fromBottom float64) (bool, error)
}

// windowPoker is the optional part of automation that posts a background click
// to the window without changing focus, used to wake apps whose check-in card
// only mounts after a pointer gesture.
type windowPoker interface {
	Poke(ctx context.Context, hwnd int64, fromLeft, fromBottom float64) (bool, error)
}

// Driver implements backends.Driver for one GUI app.
type Driver struct {
	profile backends.Profile
	auto    automation

	titleRe *regexp.Regexp
	quota   *backends.Matcher
	busy    *backends.Matcher

	turnMu sync.Mutex
	// log is the check-in run's logger; nil outside a check-in.
	log *slog.Logger

	stateMu       sync.Mutex
	threadKey     string
	lastConv      string
	sessionConv   string
	sessionWindow string
}

// New builds a driver for a profile. The platform layer is selected at build
// time; on non-Windows systems the driver is constructible but unavailable.
func New(p backends.Profile) (backends.Driver, error) {
	p = p.Normalize()
	auto, err := newAutomation()
	if err != nil {
		return nil, err
	}
	return newDriver(p, auto)
}

func newDriver(p backends.Profile, auto automation) (*Driver, error) {
	p = p.Normalize()
	d := &Driver{profile: p, auto: auto}
	if strings.TrimSpace(p.WindowTitle) != "" {
		re, err := regexp.Compile(p.WindowTitle)
		if err != nil {
			return nil, fmt.Errorf("backend %s: window_title: %w", p.Name, err)
		}
		d.titleRe = re
	}
	quota, err := backends.NewMatcher(p.Quota.Patterns)
	if err != nil {
		return nil, fmt.Errorf("backend %s: quota patterns: %w", p.Name, err)
	}
	busy, err := backends.NewMatcher(p.BusyPatterns)
	if err != nil {
		return nil, fmt.Errorf("backend %s: busy patterns: %w", p.Name, err)
	}
	d.quota, d.busy = quota, busy
	return d, nil
}

// Name implements backends.Driver.
func (d *Driver) Name() string { return d.profile.Name }

// Available implements backends.Driver.
func (d *Driver) Available(ctx context.Context) error {
	return d.auto.Available(ctx)
}

// Turn implements backends.Driver.
func (d *Driver) Turn(ctx context.Context, req backends.Request, onUpdate func(backends.Update)) (backends.Reply, error) {
	d.turnMu.Lock()
	defer d.turnMu.Unlock()
	if err := d.Available(ctx); err != nil {
		return backends.Reply{Backend: d.profile.Name}, err
	}
	return backends.RunTurn(ctx, d.profile, d.quota, &guiSurface{driver: d}, req, onUpdate)
}

// ensureWindow finds the app window, launching the app if it is configured
// and currently missing.
func (d *Driver) ensureWindow(ctx context.Context) (Window, error) {
	if win, ok := d.findWindow(ctx); ok {
		return win, nil
	}
	launched, launchErr := d.launch()
	if launchErr != nil {
		return Window{}, launchErr
	}
	if launched {
		deadline := time.Now().Add(time.Duration(d.profile.Timing.LaunchWaitSeconds) * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return Window{}, ctx.Err()
			case <-time.After(time.Second):
			}
			if win, ok := d.findWindow(ctx); ok {
				return win, nil
			}
		}
	}
	return Window{}, fmt.Errorf("%w: 没有找到 %s 的窗口；请先打开它，或在 backends.json 里配置 process_names / window_title / launch", backends.ErrUnavailable, d.profile.Name)
}

func (d *Driver) findWindow(ctx context.Context) (Window, bool) {
	wins, err := d.auto.ListWindows(ctx)
	if err != nil {
		return Window{}, false
	}
	best := Window{}
	bestScore := -1
	requireProcess := len(d.profile.ProcessNames) > 0
	for _, w := range wins {
		if w.Hwnd == 0 {
			continue
		}
		processMatch := false
		for _, name := range d.profile.ProcessNames {
			if sameProcessName(name, w.Process) {
				processMatch = true
				break
			}
		}
		// A title alone is not an identity: Trae names its window after the
		// conversation, so a chat titled "修复豆包签到" matched 豆包工作's
		// 豆包 regex and was mistaken for the Doubao window. When the profile
		// names the app's process, only that process may own the window.
		if requireProcess && !processMatch {
			continue
		}
		titleMatch := d.titleRe != nil && d.titleRe.MatchString(w.Title)
		if !processMatch && !titleMatch {
			continue
		}
		score := 0
		if processMatch {
			score += 100
		}
		if titleMatch {
			score += 50
		}
		// Bias towards the biggest window: the chat surface is normally the
		// main window, not a small settings dialog.
		score += w.Width * w.Height / 100000
		if score > bestScore {
			best, bestScore = w, score
		}
	}
	return best, bestScore >= 0
}

// sameProcessName compares image names ignoring case and a trailing .exe, so
// a profile listing "DoubaoWork.exe" still matches the "DoubaoWork" process
// name reported by the window enumerator.
func sameProcessName(configured, actual string) bool {
	trim := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimSuffix(strings.ToLower(s), ".exe")
		return s
	}
	return trim(configured) != "" && trim(configured) == trim(actual)
}

// launch starts the first configured executable that exists. It returns
// (false, nil) when nothing could be launched and (false, err) with a
// user-facing explanation when configurations were tried and failed.
func (d *Driver) launch() (bool, error) {
	if len(d.profile.Launch) == 0 {
		return false, nil
	}
	var tried []string
	for _, raw := range d.profile.Launch {
		path := backends.ExpandPath(raw)
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			tried = append(tried, path)
			continue
		}
		program, args := launchProgram(path)
		cmd := exec.Command(program, args...)
		cmd.Dir = filepath.Dir(path)
		cmd.Env = backends.LaunchEnv()
		if err := cmd.Start(); err != nil {
			tried = append(tried, fmt.Sprintf("%s (%v)", path, err))
			continue
		}
		// The child outlives divvy; do not wait on it.
		go func() { _ = cmd.Wait() }()
		return true, nil
	}
	if len(tried) > 0 {
		return false, fmt.Errorf("%w: 尝试启动 %s 失败：%s", backends.ErrUnavailable, d.profile.Name, strings.Join(tried, "; "))
	}
	return false, nil
}

func windowKey(w Window) string {
	return fmt.Sprintf("%d:%d", w.PID, w.Hwnd)
}

// ExtractDelta returns the part of after that is new relative to before.
// Agent UIs append output, so the common case is a prefix; a longest common
// prefix fallback covers UIs that re-render earlier nodes.
func ExtractDelta(before, after string) string {
	before = strings.ReplaceAll(before, "\r\n", "\n")
	after = strings.ReplaceAll(after, "\r\n", "\n")
	if after == "" || after == before {
		return ""
	}
	if before == "" {
		return strings.TrimSpace(after)
	}
	if strings.HasPrefix(after, before) {
		return strings.TrimSpace(after[len(before):])
	}
	n := commonPrefixLen(before, after)
	if n == 0 {
		// Wholesale replacement (e.g. the app cleared the view). Returning
		// the full text risks duplicating the entire history; return only
		// the tail that does not overlap the old text.
		return strings.TrimSpace(commonSuffixDelta(before, after))
	}
	return strings.TrimSpace(after[n:])
}

func commonPrefixLen(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

func commonSuffixDelta(before, after string) string {
	// Find the longest suffix of after that is not a suffix-prefix overlap of
	// before: enough to avoid echoing the whole transcript.
	limit := len(before)
	if len(after) < limit {
		limit = len(after)
	}
	overlap := 0
	for i := limit; i > 0; i-- {
		if strings.HasSuffix(before, after[:i]) {
			overlap = i
			break
		}
	}
	if overlap > 0 && overlap < len(after) {
		return after[overlap:]
	}
	if overlap == len(after) {
		return ""
	}
	return after
}

// StripEcho removes the prompt that chat UIs repeat as the user's message
// before the assistant answer.
func StripEcho(delta, prompt string) string {
	delta = strings.TrimSpace(delta)
	prompt = strings.TrimSpace(prompt)
	if delta == "" || prompt == "" {
		return delta
	}
	if strings.HasPrefix(delta, prompt) {
		rest := strings.TrimSpace(delta[len(prompt):])
		return strings.TrimSpace(strings.TrimLeft(rest, ".… \t"))
	}
	// UIs often collapse whitespace or truncate long prompts. Compare the
	// first line of the prompt against the start of the delta.
	first := prompt
	if i := strings.IndexByte(first, '\n'); i > 0 {
		first = first[:i]
	}
	first = strings.TrimSpace(first)
	if len(first) >= 8 {
		cp := commonPrefixLen(delta, first)
		if cp >= 8 {
			rest := delta[cp:]
			trimmed := strings.TrimLeft(rest, ".… \t")
			if strings.HasPrefix(trimmed, "\n") {
				return strings.TrimSpace(trimmed)
			}
		}
	}
	return delta
}

// stringList tolerates PowerShell serializing a one-element array as a bare
// string (ConvertTo-Json does this for some pipelines).
type stringList []string

// UnmarshalJSON implements json.Unmarshaler.
func (s *stringList) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "null" || trimmed == "" {
		*s = nil
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var one string
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		*s = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

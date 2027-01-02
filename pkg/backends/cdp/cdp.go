// Package cdp drives an Electron/CEF agent app through the Chrome DevTools
// Protocol. It exists for apps whose renderer hides its accessibility tree
// from UI Automation (WorkBuddy). The app must be launched with
// --remote-debugging-port=<port>; the driver launches configured executables
// with those args when no target is found.
package cdp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Target is one devtools page from /json/list.
type Target struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type assistantSnap struct {
	Count int    `json:"count"`
	Last  string `json:"last"`
}

type chromeSnap struct {
	Buttons []string `json:"buttons"`
}

// loopState is one reading of the chat page used by the repeated-prompt loop:
// whether the app is still generating, plus the newest assistant block for
// change detection.
type loopState struct {
	Busy           bool   `json:"busy"`
	AssistantCount int    `json:"assistantCount"`
	AssistantText  string `json:"assistantText"`
}

// clickHit is the control a pattern matched: its label and its center in
// viewport coordinates (for a real-mouse retry when a DOM click is ignored by
// a web component).
type clickHit struct {
	Label string  `json:"label"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	// Real marks controls that ignore a synthetic DOM click and need a real
	// mouse press/release at their center (antd dropdown menu items).
	Real bool `json:"real,omitempty"`
}

// carouselDot is one indicator of a floating card carousel, in viewport
// coordinates.
type carouselDot struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// page is the DOM surface the driver needs; tests use a fake.
type page interface {
	Assistant(ctx context.Context) (assistantSnap, error)
	Chrome(ctx context.Context) (chromeSnap, error)
	ComposerReady(ctx context.Context) (bool, error)
	ComposerText(ctx context.Context) (string, error)
	FocusComposer(ctx context.Context) error
	SelectAllComposer(ctx context.Context) error
	InsertText(ctx context.Context, text string) error
	ClickSend(ctx context.Context) (bool, error)
	Click(ctx context.Context, selector string) (bool, error)
	PressKey(ctx context.Context, key string) error
	Body(ctx context.Context) (string, error)
	RichReply(ctx context.Context, rootSel, widgetSel string) (string, error)
	ClickText(ctx context.Context, pattern string) (bool, error)
	// ClickTextHit clicks and reports the matched control (empty label when
	// nothing matched), so callers can tell a real click from a silent no-op.
	ClickTextHit(ctx context.Context, pattern string) (clickHit, error)
	// ClickAt dispatches a real mouse click at viewport coordinates. It is
	// the fallback for controls that ignore a synthetic DOM click.
	ClickAt(ctx context.Context, x, y float64) error
	// ScanText lists visible control labels matching a pattern.
	ScanText(ctx context.Context, pattern string, limit int) ([]string, error)
	// DismissOverlay closes a modal/promo layer that covers the window and
	// would swallow clicks meant for the page below it (MiniMax shows an
	// "更新已来" dialog after an app update). It returns the close control's
	// label, or "" when no such overlay is present.
	DismissOverlay(ctx context.Context) (string, error)
	// Dots locates the indicator dots of a floating card carousel. The cards
	// behind them differ (daily reward vs. promo), so the check-in needs a
	// way to flip through them.
	Dots(ctx context.Context) ([]carouselDot, error)
	// Screenshot captures the visible page as PNG (check-in evidence).
	Screenshot(ctx context.Context) ([]byte, error)
	// LoopState reports whether the app is generating and the newest
	// assistant block, for the repeated-prompt loop.
	LoopState(ctx context.Context) (loopState, error)
	TextMatch(ctx context.Context, pattern string) (string, error)
	VisibleText(ctx context.Context, selector string) (string, error)
	FillInput(ctx context.Context, selector, text string) (bool, error)
	EditorInsert(ctx context.Context, selector, text string) (bool, error)
	Close() error
}

// Driver implements backends.Driver for a CDP-controlled app.
type Driver struct {
	profile backends.Profile
	titleRe *regexp.Regexp
	urlRe   *regexp.Regexp
	quota   *backends.Matcher
	busy    *backends.Matcher

	mu            sync.Mutex
	threadKey     string
	sessionConv   string
	sessionTarget string
	log           *slog.Logger

	// launchMu guards lastExit, the reason the most recent launch ended. A
	// bare "exited immediately" cannot be acted on; the exit status tells
	// whether the app rejected the debug switch (9) or was denied access (5).
	launchMu sync.Mutex
	lastExit *launchExit

	// connect is a test seam; New installs the real CDP connector.
	connect func(ctx context.Context) (page, string, error)
	// loop holds the timing knobs of the repeated-prompt loop.
	loop loopConfig
}

type loopConfig struct {
	pollInterval     time.Duration
	idleStable       time.Duration
	startTimeout     time.Duration
	minCycleInterval time.Duration
}

// launchExit records how a launched app process ended.
type launchExit struct {
	Path   string
	PID    int
	Err    error
	Exited time.Time
}

// New builds the driver.
func New(p backends.Profile) (backends.Driver, error) {
	p = p.Normalize()
	if p.CDP.Port <= 0 {
		return nil, fmt.Errorf("backend %s: cdp.port is required", p.Name)
	}
	d := &Driver{profile: p}
	if strings.TrimSpace(p.WindowTitle) != "" {
		re, err := regexp.Compile(p.WindowTitle)
		if err != nil {
			return nil, fmt.Errorf("backend %s: window_title: %w", p.Name, err)
		}
		d.titleRe = re
	}
	if strings.TrimSpace(p.CDP.TargetURL) != "" {
		re, err := regexp.Compile(p.CDP.TargetURL)
		if err != nil {
			return nil, fmt.Errorf("backend %s: cdp.target_url: %w", p.Name, err)
		}
		d.urlRe = re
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
	d.connect = d.connectReal
	d.loop = loopConfig{
		pollInterval:     2 * time.Second,
		idleStable:       6 * time.Second,
		startTimeout:     60 * time.Second,
		minCycleInterval: 10 * time.Second,
	}
	return d, nil
}

// Name implements backends.Driver.
func (d *Driver) Name() string { return d.profile.Name }

// Available implements backends.Driver. The app may be started on demand, so
// readiness here means "this driver can run on this machine".
func (d *Driver) Available(context.Context) error { return nil }

// Turn implements backends.Driver.
func (d *Driver) Turn(ctx context.Context, req backends.Request, onUpdate func(backends.Update)) (backends.Reply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = req.Log
	return backends.RunTurn(ctx, d.profile, d.quota, &cdpSurface{driver: d, log: req.Log}, req, onUpdate)
}

// waitComposer handles the window between "devtools port is up" and "the
// renderer finished painting the chat UI": a freshly launched Electron app
// exposes a target long before the composer exists.
func (d *Driver) waitComposer(ctx context.Context, pg page) error {
	timeout := time.Duration(d.profile.Timing.LaunchWaitSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, err := pg.ComposerReady(ctx)
		if err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w：%s 的页面已连接，但输入框在 %s 内没有出现", backends.ErrUnavailable, d.profile.Name, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ---------------------------------------------------------------------------
// Real connector

func (d *Driver) connectReal(ctx context.Context) (page, string, error) {
	if list, lerr := d.listTargets(ctx); lerr == nil {
		target, perr := d.pickTarget(list)
		if perr != nil {
			return nil, "", fmt.Errorf("%w: %v", backends.ErrUnavailable, perr)
		}
		return d.dial(ctx, target)
	}
	running, runningErr := backends.ProcessRunning(d.profile.ProcessNames)
	if runningErr == nil && running {
		if !d.profile.CDP.RestartIfRunning {
			return nil, "", fmt.Errorf("%w：%s 已在运行，但没有开启调试端口 %d；请退出它让 divvy 重新启动，或在 profile 设置 restart_if_running",
				backends.ErrUnavailable, d.profile.Name, d.profile.CDP.Port)
		}
		if d.log != nil {
			d.log.Info("cdp restarting running app", "profile", d.profile.Name, "port", d.profile.CDP.Port)
		}
		if err := backends.StopProcesses(d.profile.ProcessNames); err != nil {
			return nil, "", fmt.Errorf("%w：关闭正在运行的 %s 失败：%v", backends.ErrUnavailable, d.profile.Name, err)
		}
		time.Sleep(1200 * time.Millisecond)
	}
	launched, lerr := d.launch()
	if lerr != nil {
		return nil, "", lerr
	}
	if !launched {
		return nil, "", fmt.Errorf("%w：%s 未运行，也没有可用的启动路径；请用 --remote-debugging-port=%d 启动它，或在 backends.json 配置 launch",
			backends.ErrUnavailable, d.profile.Name, d.profile.CDP.Port)
	}
	deadline := time.Now().Add(time.Duration(d.profile.Timing.LaunchWaitSeconds) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(time.Second):
		}
		if target, err := d.findTarget(ctx); err == nil {
			return d.dial(ctx, target)
		}
	}
	return nil, "", fmt.Errorf("%w：已尝试启动 %s，但调试端口 %d 没有出现。若应用已在运行，请先退出它，让 divvy 带 --remote-debugging-port=%d 重新拉起",
		backends.ErrUnavailable, d.profile.Name, d.profile.CDP.Port, d.profile.CDP.Port)
}

func (d *Driver) findTarget(ctx context.Context) (Target, error) {
	list, err := d.listTargets(ctx)
	if err != nil {
		return Target{}, err
	}
	return d.pickTarget(list)
}

func (d *Driver) pickTarget(list []Target) (Target, error) {
	var fallback *Target
	for i := range list {
		t := list[i]
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		if d.urlRe != nil {
			if d.urlRe.MatchString(t.URL) {
				return t, nil
			}
			continue
		}
		if d.titleRe != nil && (d.titleRe.MatchString(t.Title) || d.titleRe.MatchString(t.URL)) {
			return t, nil
		}
		if fallback == nil {
			fallback = &t
		}
	}
	if d.urlRe != nil {
		return Target{}, fmt.Errorf("调试端口 %d 上没有匹配 %q 的页面", d.profile.CDP.Port, d.profile.CDP.TargetURL)
	}
	if d.titleRe != nil {
		if fallback == nil {
			return Target{}, fmt.Errorf("调试端口 %d 上没有页面", d.profile.CDP.Port)
		}
		return Target{}, fmt.Errorf("调试端口 %d 上没有匹配 %q 的页面（找到 %q）", d.profile.CDP.Port, d.profile.WindowTitle, fallback.Title)
	}
	if fallback == nil {
		return Target{}, fmt.Errorf("调试端口 %d 上没有页面", d.profile.CDP.Port)
	}
	return *fallback, nil
}

func (d *Driver) listTargets(ctx context.Context) ([]Target, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/list", d.profile.CDP.Port)
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("devtools list status %d", resp.StatusCode)
	}
	var list []Target
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

func (d *Driver) dial(ctx context.Context, t Target) (page, string, error) {
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, t.WebSocketDebuggerURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, "", fmt.Errorf("%w: 连接调试页面失败：%v", backends.ErrUnavailable, err)
	}
	p := newWSPage(conn, d.profile.CDP)
	if err := p.enable(ctx); err != nil {
		_ = p.Close()
		return nil, "", err
	}
	return p, t.ID, nil
}

func (d *Driver) launch() (bool, error) {
	return d.launchWith(d.profile.LaunchArgs)
}

// launchWith starts the first configured executable that exists, with the
// given extra arguments. Check-in uses it without arguments as a fallback
// for apps whose launcher rejects Chromium switches.
func (d *Driver) launchWith(args []string) (bool, error) {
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
		cmd := exec.Command(path, args...)
		cmd.Dir = filepath.Dir(path)
		cmd.Env = backends.LaunchEnv()
		if err := cmd.Start(); err != nil {
			tried = append(tried, fmt.Sprintf("%s (%v)", path, err))
			continue
		}
		pid := cmd.Process.Pid
		startedAt := time.Now()
		// Keep the exit reason: "the app exited at once" is useless without
		// knowing whether it rejected the switch (exit 9) or crashed.
		go func() {
			werr := cmd.Wait()
			d.launchMu.Lock()
			d.lastExit = &launchExit{Path: path, PID: pid, Err: werr, Exited: time.Now()}
			d.launchMu.Unlock()
			if d.log != nil {
				d.log.Info("launched app exited", "profile", d.profile.Name, "path", path,
					"pid", pid, "after", time.Since(startedAt).Round(100*time.Millisecond).String(),
					"error", werr)
			}
		}()
		return true, nil
	}
	if len(tried) > 0 {
		return false, fmt.Errorf("%w：尝试启动 %s 失败：%s", backends.ErrUnavailable, d.profile.Name, strings.Join(tried, "; "))
	}
	return false, nil
}

// extractDelta returns the part of after that is new relative to before
// (whole-page fallback when no assistant selector is configured).
func extractDelta(before, after string) string {
	before = strings.ReplaceAll(before, "\r\n", "\n")
	after = strings.ReplaceAll(after, "\r\n", "\n")
	if after == before {
		return ""
	}
	if before == "" {
		return strings.TrimSpace(after)
	}
	if strings.HasPrefix(after, before) {
		return strings.TrimSpace(after[len(before):])
	}
	n := 0
	limit := len(before)
	if len(after) < limit {
		limit = len(after)
	}
	for n < limit && before[n] == after[n] {
		n++
	}
	if n == 0 {
		return strings.TrimSpace(after)
	}
	return strings.TrimSpace(after[n:])
}

// ---------------------------------------------------------------------------
// WebSocket + CDP transport

type wsPage struct {
	conn        *websocket.Conn
	composer    string
	send        string
	assistant   string
	replyRoot   string
	replyWidget string

	writeMu sync.Mutex
	pendMu  sync.Mutex
	next    int64
	pending map[int64]chan rpcResult
	closed  chan struct{}
	once    sync.Once
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

func newWSPage(conn *websocket.Conn, cfg backends.CDPProfile) *wsPage {
	p := &wsPage{
		conn:        conn,
		composer:    cfg.Composer,
		send:        cfg.SendButton,
		assistant:   cfg.Assistant,
		replyRoot:   cfg.ReplyRoot,
		replyWidget: cfg.ReplyWidget,
		pending:     map[int64]chan rpcResult{},
		closed:      make(chan struct{}),
	}
	go p.readLoop()
	return p
}

func (p *wsPage) readLoop() {
	defer p.shutdown()
	for {
		_, data, err := p.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil || msg.ID == 0 {
			continue
		}
		p.pendMu.Lock()
		ch := p.pending[msg.ID]
		delete(p.pending, msg.ID)
		p.pendMu.Unlock()
		if ch == nil {
			continue
		}
		if msg.Error != nil {
			ch <- rpcResult{err: fmt.Errorf("cdp %d: %s", msg.Error.Code, msg.Error.Message)}
		} else {
			ch <- rpcResult{result: msg.Result}
		}
	}
}

func (p *wsPage) shutdown() {
	p.once.Do(func() {
		close(p.closed)
		_ = p.conn.Close()
	})
}

// callTimeout bounds one devtools round trip when the caller sets no
// deadline. A renderer that is busy streaming a long answer schedules
// Runtime.evaluate late, so a few seconds is not enough: the turn runner would
// see every poll fail and mistake "slow" for "unavailable".
const callTimeout = 30 * time.Second

func (p *wsPage) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	p.pendMu.Lock()
	p.next++
	id := p.next
	ch := make(chan rpcResult, 1)
	p.pending[id] = ch
	p.pendMu.Unlock()

	payload, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	p.writeMu.Lock()
	err = p.conn.WriteMessage(websocket.TextMessage, payload)
	p.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		p.pendMu.Lock()
		delete(p.pending, id)
		p.pendMu.Unlock()
		return nil, ctx.Err()
	case <-p.closed:
		return nil, errors.New("devtools connection closed")
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		return res.result, nil
	}
}

func (p *wsPage) enable(ctx context.Context) error {
	_, err := p.call(ctx, "Runtime.enable", map[string]any{})
	return err
}

func (p *wsPage) eval(ctx context.Context, expr string) (json.RawMessage, error) {
	res, err := p.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, err
	}
	if out.ExceptionDetails != nil {
		return nil, fmt.Errorf("cdp eval: %s", out.ExceptionDetails.Text)
	}
	return out.Result.Value, nil
}

func q(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (p *wsPage) Assistant(ctx context.Context) (assistantSnap, error) {
	var expr string
	if strings.TrimSpace(p.replyRoot) != "" {
		expr = fmt.Sprintf(`(() => {
  const roots = [...document.querySelectorAll(%s)].filter(e => e.offsetParent !== null);
  const root = roots.length ? roots[roots.length - 1] : null;
  if (!root) return { count: 0, last: '' };
  const els = [...root.querySelectorAll(%s)].filter(e => e.offsetParent !== null);
  const vals = els.map(e => (e.innerText || '').trim()).filter(Boolean);
  let last = vals.join('\n\n');
  if (!last) last = (root.innerText || '').trim();
  return { count: roots.length, last };
})()`, q(p.replyRoot), q(p.assistant))
	} else {
		expr = fmt.Sprintf(`(() => {
  const els = [...document.querySelectorAll(%s)].filter(e => e.offsetParent !== null);
  const vals = els.map(e => (e.innerText || '').trim()).filter(Boolean);
  return { count: vals.length, last: vals.length ? vals[vals.length - 1] : '' };
})()`, q(p.assistant))
	}
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return assistantSnap{}, err
	}
	var snap assistantSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return assistantSnap{}, err
	}
	return snap, nil
}

// visibleJS marks an element as genuinely on screen. offsetParent is not
// enough: fixed-position widgets (WorkBuddy's daily-reward bubble floats at
// the window edge) report a null offsetParent even while fully visible.
const visibleJS = `const __vis = el => { try {
  if (!el || !el.isConnected) return false;
  const s = getComputedStyle(el);
  if (!s || s.visibility === 'hidden' || s.display === 'none' || s.opacity === '0') return false;
  const r = el.getBoundingClientRect();
  if (r.width < 2 || r.height < 2) return false;
  return r.bottom > 0 && r.right > 0;
} catch (e) { return false; } };`

// rootsJS collects the document plus every open shadow root: WorkBuddy
// renders its daily check-in bubble (and other chrome widgets) inside web
// components, where a plain document.querySelectorAll cannot see it.
const rootsJS = `const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    for (const el of roots[i].querySelectorAll('*')) {
      if (el.shadowRoot) roots.push(el.shadowRoot);
    }
  }`

const clickableSel = `'button,[role="button"],a,li,div,span'`

// labelJS resolves the text used to match a control. Icon buttons (MiniMax's
// 用量 chip is 32x32 with only an aria-label) carry their text in
// aria-label/title, not innerText, and were invisible to the old matcher.
const labelJS = `const __label = el => { try {
  const t = (el.innerText || '').trim();
  if (t) return t;
  const a = (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('alt') || '')).trim();
  return a || '';
} catch (e) { return ''; } };`

func (p *wsPage) ClickText(ctx context.Context, pattern string) (bool, error) {
	hit, err := p.ClickTextHit(ctx, pattern)
	return hit.Label != "", err
}

// ClickTextHit clicks the last visible control whose whole label matches the
// pattern and reports it. An empty label means nothing matched, which lets
// callers report "no check-in entry" instead of silently claiming success.
func (p *wsPage) ClickTextHit(ctx context.Context, pattern string) (clickHit, error) {
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  %s
  const re = new RegExp(%s);
  const visible = roots.flatMap(r => [...r.querySelectorAll(%s)])
    .filter(e => __vis(e) && __label(e).length <= 160 && re.test(__label(e)));
  const preferred = visible.filter(e => e.tagName === 'BUTTON' || e.getAttribute('role') === 'button');
  const target = preferred.length ? preferred[preferred.length - 1] : visible[visible.length - 1];
  if (!target) return null;
  const label = __label(target);
  try { target.scrollIntoView({ block: 'center' }); } catch (e) {}
  const real = !!target.closest('li.ant-dropdown-menu-item,[role="menuitem"]');
  if (!real) target.click();
  const r = target.getBoundingClientRect();
  return { label: label, x: r.left + r.width / 2, y: r.top + r.height / 2, real: real };
} catch (err) { return null; } })()`, visibleJS, rootsJS, labelJS, q(pattern), clickableSel)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return clickHit{}, err
	}
	var hit *clickHit
	if err := json.Unmarshal(raw, &hit); err != nil {
		return clickHit{}, err
	}
	if hit == nil {
		return clickHit{}, nil
	}
	hit.Label = strings.TrimSpace(hit.Label)
	if hit.Real {
		if err := p.ClickAt(ctx, hit.X, hit.Y); err != nil {
			return clickHit{}, err
		}
	}
	return *hit, nil
}

// ClickAt dispatches a real mouse press/release at viewport coordinates: web
// components that only react to pointer events ignore element.click().
func (p *wsPage) ClickAt(ctx context.Context, x, y float64) error {
	press := map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1, "buttons": 1}
	release := map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1, "buttons": 0}
	if _, err := p.call(ctx, "Input.dispatchMouseEvent", press); err != nil {
		return err
	}
	_, err := p.call(ctx, "Input.dispatchMouseEvent", release)
	return err
}

// ScanText lists visible control labels matching pattern. Labels are capped
// at 30 chars and sorted shortest-first: a card or sidebar container whose
// innerText merely mentions the word is not useful diagnostics, while a
// button labelled exactly 签到 is.
func (p *wsPage) ScanText(ctx context.Context, pattern string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 6
	}
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  %s
  const re = new RegExp(%s);
  const out = [];
  for (const r of roots) {
    for (const e of r.querySelectorAll(%s)) {
      if (!__vis(e)) continue;
      const t = __label(e);
      if (!t || t.length > 30 || !re.test(t)) continue;
      if (out.indexOf(t) >= 0) continue;
      out.push(t);
    }
  }
  out.sort((a, b) => a.length - b.length);
  return out.slice(0, %d);
} catch (err) { return []; } })()`, visibleJS, rootsJS, labelJS, q(pattern), clickableSel, limit)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return nil, err
	}
	var labels []string
	if err := json.Unmarshal(raw, &labels); err != nil {
		return nil, err
	}
	return labels, nil
}

// DismissOverlay presses the close control of a modal layer that covers most
// of the viewport. The check-in steps click through the app's own menus, and a
// full-screen promo/update dialog intercepts those real mouse clicks even
// though the underlying DOM is still present. Only close controls that sit
// inside a large fixed/absolute overlay are considered: the always-visible
// "升级套餐" pill and the native titlebar button are not blockers and must not
// be pressed.
func (p *wsPage) DismissOverlay(ctx context.Context) (string, error) {
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  %s
  const vw = innerWidth || 0, vh = innerHeight || 0;
  if (!vw || !vh) return null;
  const closeRe = /^(关闭|close|dismiss|×|✕|✖|x)$/i;
  const inOverlay = el => {
    let n = el;
    for (let i = 0; i < 10 && n; i++) {
      const cs = getComputedStyle(n);
      if (cs && (cs.position === 'fixed' || cs.position === 'absolute')) {
        const r = n.getBoundingClientRect();
        if (r.width >= vw * 0.4 && r.height >= vh * 0.4) return true;
      }
      n = n.parentElement || (n.getRootNode && n.getRootNode().host);
    }
    return false;
  };
  const hits = roots.flatMap(r => [...r.querySelectorAll('button,[role="button"],a,div,span')])
    .filter(e => {
      if (!__vis(e)) return false;
      const label = __label(e).trim();
      const cls = typeof e.className === 'string' ? e.className : '';
      const named = closeRe.test(label) || /(^|[-_ ])(close|dismiss)([-_ ]|$)/i.test(cls);
      if (!named) return false;
      const b = e.getBoundingClientRect();
      if (b.width < 8 || b.height < 8 || b.width > 80 || b.height > 80) return false;
      return inOverlay(e);
    });
  if (!hits.length) return null;
  const target = hits[hits.length - 1];
  const label = __label(target).trim() || '关闭';
  const r = target.getBoundingClientRect();
  return { label: label, x: r.left + r.width / 2, y: r.top + r.height / 2 };
} catch (err) { return null; } })()`, visibleJS, rootsJS, labelJS)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return "", err
	}
	var hit *clickHit
	if err := json.Unmarshal(raw, &hit); err != nil {
		return "", err
	}
	if hit == nil || strings.TrimSpace(hit.Label) == "" {
		return "", nil
	}
	if err := p.ClickAt(ctx, hit.X, hit.Y); err != nil {
		return "", err
	}
	return strings.TrimSpace(hit.Label), nil
}

// Dots finds the indicator dots of a floating card carousel: tiny, roughly
// square elements sitting inside a fixed-position overlay. WorkBuddy keeps
// its daily reward on one card of a four-card bubble and reopens on whichever
// card was shown last, so "card on screen is a promo" is the normal case
// rather than a missing reward.
//
// Scroller dots (the 精选案例 carousel inside the page) are excluded by
// requiring a fixed-position ancestor, and a lone small element (a decorative
// icon inside the card, a close button) is excluded by requiring a row of
// equally sized siblings at the same height: pressing the card's body would
// navigate to the promo page and lose the bubble.
func (p *wsPage) Dots(ctx context.Context) ([]carouselDot, error) {
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  const cands = [];
  for (const r of roots) {
    for (const el of r.querySelectorAll('*')) {
      if (!__vis(el)) continue;
      const b = el.getBoundingClientRect();
      if (b.width < 3 || b.width > 18 || b.height < 3 || b.height > 18) continue;
      if (Math.abs(b.width - b.height) > 4) continue;
      let n = el, fixed = false;
      while (n) {
        const cs = getComputedStyle(n);
        if (cs && cs.position === 'fixed') { fixed = true; break; }
        n = n.parentElement || (n.getRootNode && n.getRootNode().host);
        if (n === document.documentElement) break;
      }
      if (!fixed) continue;
      const parent = el.parentElement || (el.getRootNode && el.getRootNode().host);
      if (!parent) continue;
      cands.push({ parent: parent, w: b.width, h: b.height, x: b.left + b.width / 2, y: b.top + b.height / 2 });
    }
  }
  // Keep only rows: a parent holding three or more same-sized siblings at the
  // same height. That is what an indicator strip looks like, and it is what
  // keeps a random icon from being pressed.
  const groups = new Map();
  for (const c of cands) {
    const row = groups.get(c.parent) || [];
    row.push(c);
    groups.set(c.parent, row);
  }
  const dots = [];
  for (const row of groups.values()) {
    const same = row.filter(c => Math.abs(c.y - row[0].y) < 4 && Math.abs(c.w - row[0].w) < 3);
    if (same.length < 2) continue;
    same.sort((a, b) => a.x - b.x);
    for (const c of same) dots.push({ x: c.x, y: c.y });
  }
  dots.sort((a, b) => (Math.abs(a.y - b.y) < 6 ? a.x - b.x : a.y - b.y));
  return dots.slice(0, 8);
} catch (err) { return []; } })()`, visibleJS, rootsJS)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return nil, err
	}
	var dots []carouselDot
	if err := json.Unmarshal(raw, &dots); err != nil {
		return nil, err
	}
	return dots, nil
}

// Screenshot captures the visible page as PNG: the evidence attached to a
// check-in result.
func (p *wsPage) Screenshot(ctx context.Context) ([]byte, error) {
	res, err := p.call(ctx, "Page.captureScreenshot", map[string]any{
		"format":      "png",
		"fromSurface": true,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, err
	}
	if out.Data == "" {
		return nil, errors.New("cdp screenshot: empty data")
	}
	png, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil, fmt.Errorf("decode screenshot: %w", err)
	}
	return png, nil
}

// LoopState reads the generation status and newest assistant block. DuMate
// renders a 停止 button while the assistant is running and marks each
// assistant message with data-message-role="assistant" plus a block id.
func (p *wsPage) LoopState(ctx context.Context) (loopState, error) {
	expr := fmt.Sprintf(`(() => { try {
  %s
  const stopSel = 'button[class*="stopButton"], button[title="停止"], [aria-label="停止"]';
  const busy = [...document.querySelectorAll(stopSel)].some(__vis) ||
    [...document.querySelectorAll('[aria-label="发送中"], [class*="sendSpinner"]')].some(__vis);
  const blocks = [...document.querySelectorAll('[data-message-role="assistant"][data-assistant-block-id]')].filter(__vis);
  const last = blocks.length ? blocks[blocks.length - 1] : null;
  const text = last ? (last.innerText || '').trim() : '';
  return { busy: busy, assistantCount: blocks.length, assistantText: text.slice(0, 4000) };
} catch (err) { return { busy: false, assistantCount: 0, assistantText: '' }; } })()`, visibleJS)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return loopState{}, err
	}
	var s loopState
	if err := json.Unmarshal(raw, &s); err != nil {
		return loopState{}, err
	}
	return s, nil
}

func (p *wsPage) TextMatch(ctx context.Context, pattern string) (string, error) {
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  %s
  const re = new RegExp(%s);
  let best = '';
  for (const r of roots) {
    for (const e of r.querySelectorAll(%s)) {
      if (!__vis(e)) continue;
      const t = __label(e);
      if (!t || t.length > 160 || !re.test(t)) continue;
      if (!best || t.length < best.length) best = t;
    }
  }
  return best;
} catch (err) { return ''; } })()`, visibleJS, rootsJS, labelJS, q(pattern), clickableSel)
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func (p *wsPage) EditorInsert(ctx context.Context, selector, text string) (bool, error) {
	expr := fmt.Sprintf(`(() => { try {
  const el = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null);
  if (!el) return false;
  el.focus();
  const fk = Object.keys(el).find(k => k.includes('Fiber'));
  const fiber = fk ? el[fk] : null;
  const props = fiber && fiber.memoizedProps;
  const editor = props && props.children && props.children.props && props.children.props.node;
  if (!editor || typeof editor.insertText !== 'function') return false;
  function firstText(nodes, base) {
    for (let i = 0; i < nodes.length; i++) {
      const n = nodes[i];
      if (typeof n.text === 'string') return { path: [...base, i], offset: 0 };
      if (n.children) { const r = firstText(n.children, [...base, i]); if (r) return r; }
    }
    return null;
  }
  function lastText(nodes, base) {
    for (let i = nodes.length - 1; i >= 0; i--) {
      const n = nodes[i];
      if (typeof n.text === 'string') return { path: [...base, i], offset: n.text.length };
      if (n.children) { const r = lastText(n.children, [...base, i]); if (r) return r; }
    }
    return null;
  }
  const start = firstText(editor.children, []);
  const end = lastText(editor.children, []);
  if (!start || !end) return false;
  editor.selection = { anchor: start, focus: end };
  editor.deleteFragment();
  editor.selection = { anchor: start, focus: start };
  editor.insertText(%s);
  return true;
} catch (err) { return false; } })()`, q(selector), q(text))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (p *wsPage) FillInput(ctx context.Context, selector, text string) (bool, error) {
	expr := fmt.Sprintf(`(() => { try {
  const el = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null);
  if (!el) return false;
  el.focus();
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
  setter.call(el, %s);
  el.dispatchEvent(new Event('input', { bubbles: true }));
  el.dispatchEvent(new Event('change', { bubbles: true }));
  return true;
} catch (err) { return false; } })()`, q(selector), q(text))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (p *wsPage) VisibleText(ctx context.Context, selector string) (string, error) {
	expr := fmt.Sprintf(`(() => {
  const els = [...document.querySelectorAll(%s)].filter(e => e.offsetParent !== null);
  return els.map(e => (e.innerText || '').trim()).filter(Boolean).join('
');
})()`, q(selector))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

// RichReply returns the newest assistant message as HTML. When widgetSel is
// set, each matching widget (for example a Mermaid iframe) is scrolled into
// view, captured as PNG, inlined as a data URL, and the original scroll
// positions are restored. The HTML is sanitized by the UI before rendering.
func (p *wsPage) RichReply(ctx context.Context, rootSel, widgetSel string) (string, error) {
	rootSel = strings.TrimSpace(rootSel)
	if rootSel == "" {
		return "", nil
	}
	widgetSel = strings.TrimSpace(widgetSel)
	widgetsExpr := "[]"
	if widgetSel != "" {
		widgetsExpr = fmt.Sprintf("[...root.querySelectorAll(%s)].filter(e => e.offsetParent !== null)", q(widgetSel))
	}
	expr := fmt.Sprintf(`(() => { try {
  const root = [...document.querySelectorAll(%s)].filter(e => e.offsetParent !== null).pop();
  if (!root) return { html: '', count: 0 };
  const clone = root.cloneNode(true);
  clone.querySelectorAll('script,style,button,.cr-collapse,.conversation-finished-footer').forEach(n => n.remove());
  const widgets = %s;
  const cloneWidgets = %s === '' ? [] : [...clone.querySelectorAll(%s)];
  const scrollers = [];
  for (let parent = root.parentElement; parent; parent = parent.parentElement) {
    if (parent.scrollHeight > parent.clientHeight + 2) scrollers.push({ el: parent, top: parent.scrollTop });
  }
  window.__divvyRich = { widgets: widgets, scrollers: scrollers };
  for (let i = 0; i < widgets.length; i++) {
    const cw = cloneWidgets[i];
    if (!cw) continue;
    const card = cw.closest('.cr-widget-card') || cw;
    const ph = document.createElement('div');
    ph.setAttribute('data-divvy-widget', String(i));
    card.replaceWith(ph);
  }
  return { html: clone.innerHTML, count: widgets.length };
} catch (err) { return { html: '', count: 0, error: String(err) }; } })()`,
		q(rootSel), widgetsExpr, q(widgetSel), q(widgetSel))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return "", err
	}
	var snap struct {
		HTML  string `json:"html"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return "", err
	}
	html := snap.HTML
	if html == "" {
		return "", nil
	}
	restore := func() {
		rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = p.eval(rctx, `(() => { const r = window.__divvyRich; if (!r) return true; for (const s of r.scrollers) { s.el.scrollTop = s.top; } delete window.__divvyRich; return true; })()`)
	}
	defer restore()

	for i := 0; i < snap.Count; i++ {
		rectExpr := fmt.Sprintf(`(async () => {
  const r = window.__divvyRich;
  const w = r && r.widgets[%d];
  if (!w) return null;
  w.scrollIntoView({ block: 'center' });
  await new Promise(resolve => setTimeout(resolve, 180));
  const b = w.getBoundingClientRect();
  return { x: b.x, y: b.y, w: b.width, h: b.height };
})()`, i)
		rectRaw, rerr := p.eval(ctx, rectExpr)
		marker := fmt.Sprintf(`<div data-divvy-widget="%d"></div>`, i)
		if rerr != nil {
			html = strings.ReplaceAll(html, marker, `<div class="divvy-widget divvy-widget--missing">图示未能捕获</div>`)
			continue
		}
		var rect struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
			W float64 `json:"w"`
			H float64 `json:"h"`
		}
		if err := json.Unmarshal(rectRaw, &rect); err != nil || rect.W < 2 || rect.H < 2 {
			html = strings.ReplaceAll(html, marker, `<div class="divvy-widget divvy-widget--missing">图示未能捕获</div>`)
			continue
		}
		shotRaw, serr := p.call(ctx, "Page.captureScreenshot", map[string]any{
			"format":      "png",
			"fromSurface": true,
			"clip": map[string]any{
				"x": rect.X, "y": rect.Y, "width": rect.W, "height": rect.H, "scale": 1,
			},
		})
		if serr != nil {
			html = strings.ReplaceAll(html, marker, `<div class="divvy-widget divvy-widget--missing">图示未能捕获</div>`)
			continue
		}
		var shot struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(shotRaw, &shot)
		if shot.Data == "" || len(shot.Data) > 4<<20 {
			html = strings.ReplaceAll(html, marker, `<div class="divvy-widget divvy-widget--missing">图示未能捕获</div>`)
			continue
		}
		img := `<div class="divvy-widget"><img alt="应用内图示" src="data:image/png;base64,` + shot.Data + `" /></div>`
		html = strings.ReplaceAll(html, marker, img)
	}
	return html, nil
}

func (p *wsPage) Chrome(ctx context.Context) (chromeSnap, error) {
	expr := `(() => {
  const buttons = [...document.querySelectorAll('button')].filter(b => b.offsetParent !== null)
    .map(b => (b.getAttribute('aria-label') || b.title || b.innerText || '').trim())
    .filter(Boolean).slice(0, 100);
  return { buttons };
})()`
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return chromeSnap{}, err
	}
	var snap chromeSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return chromeSnap{}, err
	}
	return snap, nil
}

func (p *wsPage) Click(ctx context.Context, selector string) (bool, error) {
	// Same visibility rule as the label matcher: fixed-position chrome
	// (sidebars, floating bubbles) has a null offsetParent, and panels are
	// often portalled into a shadow root.
	expr := fmt.Sprintf(`(() => { try {
  %s
  %s
  const hit = roots.flatMap(r => [...r.querySelectorAll(%s)])
    .filter(e => __vis(e) && !e.disabled && e.getAttribute('aria-disabled') !== 'true');
  if (!hit.length) return false;
  const b = hit[hit.length - 1];
  try { b.scrollIntoView({ block: 'center' }); } catch (e) {}
  b.click();
  return true;
} catch (err) { return false; } })()`, visibleJS, rootsJS, q(selector))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (p *wsPage) PressKey(ctx context.Context, key string) error {
	params := map[string]any{"type": "keyDown", "key": key, "code": key}
	if key == "Enter" {
		params["windowsVirtualKeyCode"] = 13
		params["nativeVirtualKeyCode"] = 13
	}
	if _, err := p.call(ctx, "Input.dispatchKeyEvent", params); err != nil {
		return err
	}
	params["type"] = "keyUp"
	_, err := p.call(ctx, "Input.dispatchKeyEvent", params)
	return err
}

func (p *wsPage) Body(ctx context.Context) (string, error) {
	raw, err := p.eval(ctx, `document.body ? (document.body.innerText || '') : ''`)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func (p *wsPage) ComposerReady(ctx context.Context) (bool, error) {
	expr := fmt.Sprintf(`(() => {
  return [...document.querySelectorAll(%s)].some(e => e.offsetParent !== null);
})()`, q(p.composer))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (p *wsPage) ComposerText(ctx context.Context) (string, error) {
	// Slate (WorkBuddy) renders the placeholder as a real node inside the
	// contenteditable. Strip placeholder nodes and zero-width chars so an
	// "empty with placeholder" editor is not mistaken for a draft.
	expr := fmt.Sprintf(`(() => {
  const el = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null);
  if (!el) return '';
  const clone = el.cloneNode(true);
  clone.querySelectorAll('[data-slate-placeholder], [data-placeholder]').forEach(n => n.remove());
  return (clone.textContent || '').replace(/[\u200b\ufeff]/g, '').trim();
})()`, q(p.composer))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func (p *wsPage) FocusComposer(ctx context.Context) error {
	expr := fmt.Sprintf(`(() => {
  const el = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null);
  if (!el) return false;
  el.focus();
  return true;
})()`, q(p.composer))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil || !ok {
		return errors.New("composer not found")
	}
	return nil
}

func (p *wsPage) SelectAllComposer(ctx context.Context) error {
	expr := fmt.Sprintf(`(() => {
  const el = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null);
  if (!el) return false;
  el.focus();
  const sel = window.getSelection();
  sel.removeAllRanges();
  const range = document.createRange();
  range.selectNodeContents(el);
  sel.addRange(range);
  return true;
})()`, q(p.composer))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil || !ok {
		return errors.New("composer not found")
	}
	return nil
}

func (p *wsPage) InsertText(ctx context.Context, text string) error {
	_, err := p.call(ctx, "Input.insertText", map[string]any{"text": text})
	return err
}

func (p *wsPage) ClickSend(ctx context.Context) (bool, error) {
	expr := fmt.Sprintf(`(() => {
  const b = [...document.querySelectorAll(%s)].find(e => e.offsetParent !== null && !e.disabled);
  if (!b) return false;
  b.click();
  return true;
})()`, q(p.send))
	raw, err := p.eval(ctx, expr)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(raw, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

func (p *wsPage) Close() error {
	p.shutdown()
	return nil
}

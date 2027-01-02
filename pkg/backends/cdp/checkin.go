package cdp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/esrrhs/divvy/pkg/backends"
	"github.com/esrrhs/divvy/pkg/backends/gui"
)

const (
	// checkinClickWait is how long the page is polled for a check-in entry.
	// Daily-reward bubbles often mount seconds after the composer, so this is
	// deliberately longer than the old 8s budget.
	checkinClickWait = 20 * time.Second
	// checkinVerifyWait bounds the "did the app confirm it" check. It has to
	// outlast an in-flight claim: WorkBuddy shows "领取中…" for several
	// seconds before the balance moves.
	checkinVerifyWait = 12 * time.Second
	// checkinClaimGrace is the minimum time the app stays open after a click,
	// so a claim request that is still in flight when divvy closes the app is
	// not aborted half-way.
	checkinClaimGrace = 8 * time.Second
	// checkinStepRetry is how long one configured step keeps looking for its
	// control before the chain gives up on it. Trae's account footer mounts
	// half a minute after the page appears (a 登录 placeholder shows first),
	// so a short budget abandons the whole entrance chain.
	checkinStepRetry = 45 * time.Second
	// checkinSuccessHint matches explicit credit-arrival copy/toasts. A new
	// match (or a balance increase) is the proof attached to the result; the
	// button disappearing alone does not count.
	checkinSuccessHint = backends.CheckinSuccessHint
	// checkinNearHint finds controls the app does show when the exact
	// check-in entry is missing, so the failure explains itself.
	checkinNearHint = backends.CheckinNearHint
	// checkinMaxClicks bounds retries: two-step entries (bubble → 立即领取)
	// need a second press, but a stuck button must not be machine-gunned.
	checkinMaxClicks = 3
	// checkinPortGrace is how long a launched app may stay alive without its
	// devtools port before the check-in stops waiting for it. An app that
	// accepts the switch opens the port within seconds of starting, well
	// before its window paints, so a process alive this long with no port
	// has refused the switch; the window fallback takes over from there.
	checkinPortGrace = 30 * time.Second
)

// Checkin opens the app, lets its daily check-in happen (clicking a visible
// 签到/领取 control when the page has one), proves what happened with a
// screenshot plus a before/after check, then closes what it launched.
//
// An app that is already running is never closed: when divvy can reach its
// devtools page the check-in control is clicked there, otherwise the app is
// skipped. This keeps a window the user may be working in untouched.
func (d *Driver) Checkin(ctx context.Context, req backends.CheckinRequest) (res backends.CheckinResult, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = req.Log

	running, rerr := backends.ProcessRunning(d.profile.ProcessNames)
	if rerr != nil && d.log != nil {
		// A failed snapshot looks exactly like "not running" to the flow
		// below, which then launches a second instance that dies on the app's
		// single-instance lock. Never swallow this.
		d.log.Warn("checkin process scan failed", "profile", d.profile.Name, "error", rerr)
	}
	// The log is the only thing left after the window closes, so every
	// decision point records what it saw: which port, whether the app was
	// already running, and which pages the devtools port offered.
	d.logInfo("checkin begin", "profile", d.profile.Name, "port", d.profile.CDP.Port,
		"running", running, "close_running", req.CloseRunning,
		"steps", strings.Join(d.profile.Checkin.Steps, " > "))
	var livePage page
	if list, lerr := d.listTargets(ctx); lerr == nil {
		d.logInfo("checkin devtools pages", "profile", d.profile.Name, "pages", strings.Join(targetURLs(list), " | "))
		if target, perr := d.pickCheckinTarget(list); perr == nil {
			if pg, _, derr := d.dial(ctx, target); derr == nil {
				livePage = pg
				d.logInfo("checkin attached", "profile", d.profile.Name, "page", target.URL, "title", target.Title)
			} else {
				d.logInfo("checkin dial failed", "profile", d.profile.Name, "page", target.URL, "error", derr)
			}
		} else {
			d.logInfo("checkin no usable page", "profile", d.profile.Name, "error", perr)
		}
	} else {
		d.logInfo("checkin devtools unreachable", "profile", d.profile.Name,
			"port", d.profile.CDP.Port, "error", lerr)
	}
	restarted := false
	if req.CloseRunning && (livePage != nil || running) {
		if livePage != nil {
			_ = livePage.Close()
			livePage = nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		// Wait for the single-instance lock to be released before launching,
		// otherwise the new process forwards to the dying instance and exits.
		_ = backends.WaitGone(d.profile.ProcessNames, 12*time.Second)
		running = false
		restarted = true
	}
	if livePage != nil {
		res.Already = true
		d.applyCheckin(ctx, livePage, &res)
		res.Note = "已在运行，" + res.Detail
		_ = livePage.Close()
		return res, nil
	}
	if running {
		return backends.CheckinResult{Already: true, Unreachable: true, Note: "已在运行且未开调试端口，跳过；勾选“已运行也关闭”可重启后签到"}, nil
	}

	launched, lerr := d.launch()
	if lerr != nil {
		return res, lerr
	}
	if !launched {
		return res, fmt.Errorf("%w：%s 没有可用的启动路径，请在 backends.json 配置 launch", backends.ErrUnavailable, d.profile.Name)
	}
	res.Launched = true
	defer func() {
		// The check-in already happened at this point, so a slow close is
		// reported as a note instead of failing the whole item.
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			res.Note = backends.AppendNote(res.Note, "应用未能关闭："+cerr.Error())
		}
	}()

	wait := req.Wait
	if wait <= 0 {
		wait = time.Duration(d.profile.Timing.LaunchWaitSeconds) * time.Second
		if wait < 45*time.Second {
			wait = 45 * time.Second
		}
	}
	probe := wait
	// Cold starts on a loaded machine can take a minute; the cap only exists
	// so a launcher that rejects the debug switch is not waited for forever.
	if probe > 45*time.Second {
		probe = 45 * time.Second
	}
	pg := d.waitForPage(ctx, probe)
	if pg == nil {
		// The instance we just closed can still hold the app's single-instance
		// lock for a moment: the new process then forwards its arguments to
		// the dying instance and exits, which used to be reported as
		// "the app rejects the debug switch". Only a vanished process is
		// relaunched; a live one simply refused the port (WorkBuddy 5.14.2)
		// and waiting for it to exit only delays the window fallback.
		if alive, _ := backends.ProcessRunning(d.profile.ProcessNames); !alive && d.relaunchWhenGone(ctx) {
			pg = d.waitForPage(ctx, probe)
		}
	}
	if pg == nil {
		return d.checkinWithoutPage(ctx, req, res, restarted, probe)
	}
	defer func() { _ = pg.Close() }()

	d.applyCheckin(ctx, pg, &res)
	if restarted {
		res.Note = "已关闭原实例，" + res.Note
	}
	hold := req.Hold
	if hold <= 0 {
		hold = time.Duration(d.profile.Checkin.HoldSeconds) * time.Second
	}
	if res.Clicked && hold < checkinClaimGrace {
		hold = checkinClaimGrace
	}
	if !sleepCtx(ctx, hold) {
		return res, ctx.Err()
	}
	return res, nil
}

// applyCheckin opens the daily panel, clicks the entry, records the proof
// (label, confirmation and a screenshot) on res and fills res.Note with what
// actually happened.
//
// Apps put the entry behind a menu (Trae: profile menu → 每日签到; MiniMax:
// 积分 → 签到得 N), so the configured steps are walked first. A missing entry
// is reported as such: the old code called every launch a successful check-in,
// which made the feature lie.
func (d *Driver) applyCheckin(ctx context.Context, pg page, res *backends.CheckinResult) {
	defer func() {
		// One line holds the whole verdict: what was clicked, whether the app
		// confirmed it, and the full detail (including the list of nearby
		// controls when the entry was missing). The UI truncates detail; the
		// log does not, so a failed check-in can be diagnosed afterwards.
		d.logInfo("checkin outcome", "profile", d.profile.Name, "clicked", res.ClickedLabel,
			"verified", res.Verified, "already", res.Already, "detail", res.Detail)
	}()
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if done := d.alreadyDone(ctx, pg); done != "" {
		res.Already = true
		res.Verified = true
		res.Detail = "今日已签到（页面显示「" + backends.Summarize(done, 40) + "」），无需重复"
		d.attachEvidence(ctx, pg, res)
		res.Note = res.Detail
		return
	}
	stepNote := d.dismissBlocker(ctx, pg)
	stepNote = joinNote(stepNote, d.openCheckinPanel(ctx, pg, pattern))
	if d.profile.Checkin.Carousel && !d.entryVisible(ctx, pg, pattern) {
		// The bubble may be parked on a promo card. Flip through the cards
		// before calling the entry missing: on WorkBuddy the reward shares a
		// four-card bubble with 「成长计划做任务赢好礼 → 立即前往」.
		stepNote = joinNote(stepNote, d.walkCarousel(ctx, pg, pattern))
	}
	if done := d.alreadyDone(ctx, pg); done != "" {
		res.Already = true
		res.Verified = true
		res.Detail = "今日已签到（页面显示「" + backends.Summarize(done, 40) + "」），无需重复"
		if stepNote != "" {
			res.Detail = stepNote + "，" + res.Detail
		}
		d.attachEvidence(ctx, pg, res)
		res.Note = res.Detail
		return
	}
	label, detail, verified := d.clickAndVerify(ctx, pg)
	res.Clicked = label != ""
	res.ClickedLabel = label
	res.Verified = verified
	if stepNote != "" {
		detail = stepNote + "，" + detail
	}
	res.Detail = detail
	d.attachEvidence(ctx, pg, res)
	if label != "" {
		d.logInfo("checkin clicked", "label", label, "verified", verified)
	}
	res.Note = detail
}

// attachEvidence stores a screenshot of what the page looked like when the
// check-in was decided; it is the proof the UI shows next to the status.
func (d *Driver) attachEvidence(ctx context.Context, pg page, res *backends.CheckinResult) {
	if png, serr := pg.Screenshot(ctx); serr == nil {
		res.Evidence = png
	} else if d.log != nil {
		d.log.Warn("checkin screenshot failed", "profile", d.profile.Name, "error", serr)
	}
}

// alreadyDone reports the copy that says today's reward is already claimed.
func (d *Driver) alreadyDone(ctx context.Context, pg page) string {
	pattern := d.profile.Checkin.Done
	if strings.TrimSpace(pattern) == "" {
		pattern = backends.CheckinDoneHint
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return ""
	}
	phrase, err := pg.TextMatch(ctx, pattern)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(phrase)
}

// openCheckinPanel presses the configured steps until the entry shows up. A
// step is skipped when the entry is already visible, so apps that open their
// daily panel on launch (MiniMax) are never toggled shut.
func (d *Driver) openCheckinPanel(ctx context.Context, pg page, pattern string) string {
	if pg == nil || pattern == "" {
		return ""
	}
	var notes []string
	for _, raw := range d.profile.Checkin.Steps {
		if d.entryVisible(ctx, pg, pattern) {
			break
		}
		step := strings.TrimSpace(raw)
		if step == "" {
			continue
		}
		if note := d.dismissBlocker(ctx, pg); note != "" {
			notes = append(notes, note)
		}
		label, ok := d.clickStep(ctx, pg, step)
		if !ok {
			continue
		}
		if sel, isCSS := strings.CutPrefix(step, "css="); isCSS {
			notes = append(notes, "打开「"+strings.TrimSpace(sel)+"」")
		} else {
			notes = append(notes, "点击「"+label+"」")
		}
		if !d.waitEntry(ctx, pg, pattern, 5*time.Second) {
			d.logInfo("checkin step opened nothing", "profile", d.profile.Name, "step", step)
		}
	}
	return strings.Join(notes, " → ")
}

// dismissBlocker closes a modal layer that would intercept the real mouse
// clicks used to walk the app's menus (MiniMax's post-update "更新已来"
// dialog). A missing overlay is the normal case and returns "".
func (d *Driver) dismissBlocker(ctx context.Context, pg page) string {
	if pg == nil {
		return ""
	}
	label, err := pg.DismissOverlay(ctx)
	if err != nil {
		d.logInfo("checkin overlay probe failed", "profile", d.profile.Name, "error", err)
		return ""
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	d.logInfo("checkin overlay dismissed", "profile", d.profile.Name, "label", label)
	if !sleepCtx(ctx, 600*time.Millisecond) {
		return ""
	}
	return "关闭弹窗「" + label + "」"
}

// walkCarousel presses the indicator dots of a floating card carousel until
// the check-in entry shows up, and names the card that had it. A carousel
// with no reachable entry returns no note: the caller still reports "entry
// not found", which is true either way.
func (d *Driver) walkCarousel(ctx context.Context, pg page, pattern string) string {
	dots, err := pg.Dots(ctx)
	if err != nil {
		d.logInfo("checkin carousel unreadable", "profile", d.profile.Name, "error", err)
		return ""
	}
	d.logInfo("checkin carousel cards", "profile", d.profile.Name, "dots", len(dots))
	if len(dots) == 0 {
		return ""
	}
	for i, dot := range dots {
		if err := pg.ClickAt(ctx, dot.X, dot.Y); err != nil {
			d.logInfo("checkin carousel click failed", "profile", d.profile.Name, "index", i+1, "error", err)
			continue
		}
		if d.waitEntry(ctx, pg, pattern, 2500*time.Millisecond) {
			d.logInfo("checkin carousel card", "profile", d.profile.Name, "index", i+1)
			return fmt.Sprintf("轮播翻到第 %d 张卡片", i+1)
		}
	}
	d.logInfo("checkin carousel no entry", "profile", d.profile.Name)
	return ""
}

// joinNote appends a note to an existing one without leaving a dangling arrow.
func joinNote(existing, add string) string {
	add = strings.TrimSpace(add)
	switch {
	case add == "":
		return existing
	case strings.TrimSpace(existing) == "":
		return add
	}
	return existing + " → " + add
}

// clickStep presses one configured step, polling for the control first: a
// freshly launched app mounts its account footer (Trae) or reward layer a few
// seconds after the page appears, so one immediate attempt misses it and the
// whole chain of steps is abandoned.
func (d *Driver) clickStep(ctx context.Context, pg page, step string) (string, bool) {
	deadline := time.Now().Add(checkinStepRetry)
	var lastErr error
	for {
		if sel, isCSS := strings.CutPrefix(step, "css="); isCSS {
			sel = strings.TrimSpace(sel)
			clicked, err := pg.Click(ctx, sel)
			if err == nil && clicked {
				d.logInfo("checkin step clicked", "profile", d.profile.Name, "selector", sel)
				return sel, true
			}
			lastErr = err
		} else {
			hit, err := pg.ClickTextHit(ctx, step)
			if err == nil && hit.Label != "" {
				d.logInfo("checkin step clicked", "profile", d.profile.Name, "text", step, "label", hit.Label)
				return hit.Label, true
			}
			lastErr = err
		}
		if !time.Now().Before(deadline) || !sleepCtx(ctx, 1000*time.Millisecond) {
			d.logInfo("checkin step missed", "profile", d.profile.Name, "step", step, "error", lastErr)
			return "", false
		}
	}
}

// entryVisible reports whether the check-in entry is on screen right now.
func (d *Driver) entryVisible(ctx context.Context, pg page, pattern string) bool {
	text, err := pg.TextMatch(ctx, pattern)
	return err == nil && strings.TrimSpace(text) != ""
}

// waitEntry polls for the entry until timeout (true when it showed up).
func (d *Driver) waitEntry(ctx context.Context, pg page, pattern string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if d.entryVisible(ctx, pg, pattern) {
			return true
		}
		if !sleepCtx(ctx, 400*time.Millisecond) {
			return false
		}
	}
	return false
}

func (d *Driver) logInfo(msg string, args ...any) {
	if d.log != nil {
		d.log.Info(msg, args...)
	}
}

// launchExitHint renders the last launch's exit status so a failed check-in
// says why the app did not stay open, not just that it vanished.
func (d *Driver) launchExitHint() string {
	d.launchMu.Lock()
	last := d.lastExit
	d.launchMu.Unlock()
	if last == nil || last.Err == nil {
		return "（进程没有留下窗口；该应用可能不接受调试参数）"
	}
	status := last.Err.Error()
	hint := "（应用可能不接受调试参数）"
	if strings.Contains(status, "exit status 5") {
		hint = "（退出码 5＝访问被拒；常见原因是应用以管理员身份运行、或被安全软件拦截）"
	} else if strings.Contains(status, "exit status 9") {
		hint = "（退出码 9＝启动参数被拒绝）"
	}
	return "，" + status + hint
}

// nearControls keeps only labels short enough to be a control. A sidebar
// entry such as "一键签到失败问题排查" matches 签到 too, and used to fill the
// failure message with task titles that have nothing to do with the reward.
func nearControls(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, raw := range labels {
		label := strings.TrimSpace(raw)
		if label == "" || utf8.RuneCountInString(label) > 8 {
			continue
		}
		if strings.ContainsAny(label, "\r\n") {
			continue
		}
		out = append(out, label)
		if len(out) == 5 {
			break
		}
	}
	return out
}

// waitForPage polls for a dialable devtools page. It stops early once the
// launched process is gone: a launcher that rejected the debug switch exits
// immediately, and there is no point waiting out the whole budget. It also
// stops once the app has been up for checkinPortGrace without a port: an app
// that accepts the switch opens it within seconds of starting, so a live
// process with no port has refused it (WorkBuddy 5.14.2 strips the switch
// from its production build) and the window fallback should take over.
func (d *Driver) waitForPage(ctx context.Context, budget time.Duration) page {
	launchedAt := time.Now()
	deadline := launchedAt.Add(budget)
	var aliveSince time.Time
	for time.Now().Before(deadline) {
		if target, ferr := d.findCheckinTarget(ctx); ferr == nil {
			if p, _, derr := d.dial(ctx, target); derr == nil {
				return p
			}
		}
		alive, aerr := backends.ProcessRunning(d.profile.ProcessNames)
		if time.Since(launchedAt) > 6*time.Second && !alive {
			if d.log != nil {
				d.log.Warn("checkin launched process is gone", "profile", d.profile.Name,
					"after", time.Since(launchedAt).Round(time.Second).String(), "error", aerr)
			}
			return nil
		}
		if alive && aliveSince.IsZero() {
			aliveSince = time.Now()
		}
		if alive && time.Since(aliveSince) > checkinPortGrace {
			if d.log != nil {
				d.log.Info("checkin port never opened", "profile", d.profile.Name,
					"port", d.profile.CDP.Port, "alive", time.Since(aliveSince).Round(time.Second).String())
			}
			return nil
		}
		if !sleepCtx(ctx, 1200*time.Millisecond) {
			return nil
		}
	}
	return nil
}

// relaunchWhenGone waits for the app to be really gone, then launches it once
// more with the debug arguments. Electron apps hold a single-instance lock
// that outlives the process by a moment, so a relaunch right after taskkill
// used to die at once and look like "this app rejects the debug switch".
func (d *Driver) relaunchWhenGone(ctx context.Context) bool {
	if !backends.WaitGone(d.profile.ProcessNames, 15*time.Second) {
		return false
	}
	if !sleepCtx(ctx, 1500*time.Millisecond) {
		return false
	}
	ok, err := d.launch()
	if err != nil || !ok {
		return false
	}
	if d.log != nil {
		d.log.Info("checkin relaunched after the previous instance exited", "profile", d.profile.Name)
	}
	return true
}

// targetURLs renders the devtools page list for the log, so a run where the
// app's window never appeared still records which pages did exist.
func targetURLs(list []Target) []string {
	out := make([]string, 0, len(list))
	for _, t := range list {
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		label := t.URL
		if t.Title != "" {
			label += " (" + t.Title + ")"
		}
		out = append(out, label)
	}
	return out
}

// findCheckinTarget looks for any page that can host the daily check-in.
func (d *Driver) findCheckinTarget(ctx context.Context) (Target, error) {
	list, err := d.listTargets(ctx)
	if err != nil {
		return Target{}, err
	}
	return d.pickCheckinTarget(list)
}

// pickCheckinTarget prefers the chat page but accepts any other page of the
// app. The daily entry lives in the app's main window, while TargetURL often
// points at a sub-page (solo-lite.html, a workspace view) that is not open
// yet right after launch; insisting on it made the check-in miss the window.
func (d *Driver) pickCheckinTarget(list []Target) (Target, error) {
	var urlHit, titleHit, fallback *Target
	for i := range list {
		t := list[i]
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		if strings.HasPrefix(t.URL, "devtools://") || strings.HasPrefix(t.URL, "chrome-extension://") {
			continue
		}
		if d.urlRe != nil && d.urlRe.MatchString(t.URL) {
			if urlHit == nil {
				urlHit = &t
			}
			if d.titleRe == nil || d.titleRe.MatchString(t.Title) || d.titleRe.MatchString(t.URL) {
				return t, nil
			}
			continue
		}
		if d.titleRe != nil && (d.titleRe.MatchString(t.Title) || d.titleRe.MatchString(t.URL)) && titleHit == nil {
			titleHit = &t
		}
		if fallback == nil {
			fallback = &t
		}
	}
	switch {
	case urlHit != nil:
		return *urlHit, nil
	case titleHit != nil:
		return *titleHit, nil
	case fallback != nil:
		return *fallback, nil
	}
	return Target{}, fmt.Errorf("调试端口 %d 上没有可用页面", d.profile.CDP.Port)
}

// clickAndVerify polls for the check-in control, clicks it, then requires
// actual credit-change proof: a newly appeared credit-arrival/success message
// or a balance increase. The entry disappearing alone is never enough. Both a
// label and a detail line are returned so the UI can show what was clicked and
// whether the app confirmed it.
func (d *Driver) clickAndVerify(ctx context.Context, pg page) (label, detail string, verified bool) {
	clickWait := checkinClickWait
	if secs := d.profile.Checkin.WaitSeconds; secs > 0 {
		clickWait = time.Duration(secs) * time.Second
	}
	return d.clickAndVerifyWithin(ctx, pg, clickWait, checkinVerifyWait)
}

// proofLabels snapshots the short visible labels that already match the
// credit-proof pattern before a click, so static reward descriptions such as
// "领积分+500" cannot be mistaken for newly arrived credits.
func (d *Driver) proofLabels(ctx context.Context, pg page) map[string]bool {
	labels := map[string]bool{}
	if pg == nil {
		return labels
	}
	got, err := pg.ScanText(ctx, checkinSuccessHint, 20)
	if err != nil {
		return labels
	}
	for _, label := range got {
		if label = strings.TrimSpace(label); label != "" {
			labels[label] = true
		}
	}
	return labels
}

// checkinBalance reads the current numeric credit balance when the profile
// declares how to find it.
func (d *Driver) checkinBalance(ctx context.Context, pg page) (int64, bool) {
	if pg == nil || strings.TrimSpace(d.profile.Checkin.BalancePattern) == "" {
		return 0, false
	}
	body, err := pg.Body(ctx)
	if err != nil {
		return 0, false
	}
	return backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, body)
}

func (d *Driver) clickAndVerifyWithin(ctx context.Context, pg page, clickWait, verifyWait time.Duration) (label, detail string, verified bool) {
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if pattern == "" || pg == nil {
		return "", "未配置签到入口（checkin.pattern 为空）", false
	}
	beforeProof := map[string]bool{}
	var beforeBalance int64
	hasBalance := false
	deadline := time.Now().Add(clickWait)
	var lastErr error
	clicks := 0
	var labelHit string
	for {
		var hit clickHit
		for time.Now().Before(deadline) {
			// Snapshot the proof labels and balance right before each click:
			// the card may mount while we poll, and static copy such as
			// "领积分+500" must be recorded as pre-existing, not as new proof.
			beforeProof = d.proofLabels(ctx, pg)
			beforeBalance, hasBalance = d.checkinBalance(ctx, pg)
			got, err := pg.ClickTextHit(ctx, pattern)
			if err != nil {
				lastErr = err
			} else if got.Label != "" {
				hit = got
				break
			}
			if !sleepCtx(ctx, 1200*time.Millisecond) {
				return "", "签到被中断", false
			}
		}
		if hit.Label == "" {
			if clicks == 0 {
				detail = "未找到签到入口"
				var near []string
				if got, nerr := pg.ScanText(ctx, checkinNearHint, 8); nerr == nil {
					near = nearControls(got)
				}
				if len(near) > 0 {
					detail += "；页面上相近的控件：" + strings.Join(near, "、")
				} else if lastErr != nil {
					detail += "（读取页面失败：" + backends.Summarize(lastErr.Error(), 120) + "）"
				}
				// Log a page-text snippet: when an app renders its reward card
				// in canvas or an iframe, the text is the only evidence of what
				// the window was actually showing.
				pageText := ""
				if body, berr := pg.Body(ctx); berr == nil {
					pageText = body
				}
				d.logInfo("checkin entry not found", "profile", d.profile.Name,
					"pattern", pattern, "near", strings.Join(near, "、"),
					"text", backends.Summarize(pageText, 1200))
				return "", detail, false
			}
			break
		}
		clicks++
		labelHit = hit.Label
		if landed := d.confirmed(ctx, pg, verifyWait/2, beforeProof, beforeBalance, hasBalance); landed != "" {
			return labelHit, "已点击「" + labelHit + "」" + landed, true
		}
		// Web components sometimes ignore element.click(); dispatch a real
		// mouse click at the control's center before retrying.
		if err := pg.ClickAt(ctx, hit.X, hit.Y); err == nil {
			if landed := d.confirmed(ctx, pg, verifyWait/2, beforeProof, beforeBalance, hasBalance); landed != "" {
				return labelHit, "已点击「" + labelHit + "」（真实鼠标）" + landed, true
			}
		}
		// Two-step entries (bubble → 立即领取) need one more press.
		if clicks >= checkinMaxClicks || !time.Now().Before(deadline) {
			break
		}
		if !sleepCtx(ctx, time.Second) {
			break
		}
	}
	return labelHit, "已点击「" + labelHit + "」，但未检测到积分到账证据，未确认成功", false
}

// confirmed waits for actual credit-change proof: either a new credit-arrival
// / success message that was not visible before the click, or a numeric
// balance increase. Entry disappearance and bare "已领取/已签到" status chips
// are not proof. It returns the phrase describing the proof, or "".
func (d *Driver) confirmed(ctx context.Context, pg page, wait time.Duration, beforeProof map[string]bool, beforeBalance int64, hasBalance bool) string {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if hasBalance {
			if after, ok := d.checkinBalance(ctx, pg); ok && after > beforeBalance {
				return fmt.Sprintf("，积分余额 %d → %d", beforeBalance, after)
			}
		}
		if got, err := pg.ScanText(ctx, checkinSuccessHint, 20); err == nil {
			for _, label := range got {
				label = strings.TrimSpace(label)
				if label != "" && !beforeProof[label] {
					return "，出现确认：「" + backends.Summarize(label, 60) + "」"
				}
			}
		}
		if msg, err := pg.TextMatch(ctx, checkinSuccessHint); err == nil {
			msg = strings.TrimSpace(msg)
			if msg != "" && !beforeProof[msg] {
				return "，出现确认：「" + backends.Summarize(msg, 60) + "」"
			}
		}
		// "领取中…" means the claim is still in flight; keep waiting for the
		// actual arrival proof instead of calling it confirmed.
		if pending, err := pg.TextMatch(ctx, backends.CheckinPendingHint); err == nil && pending != "" {
			if !sleepCtx(ctx, 700*time.Millisecond) {
				break
			}
			continue
		}
		if !sleepCtx(ctx, 700*time.Millisecond) {
			break
		}
	}
	return ""
}

// checkinWithoutPage handles apps the debug protocol cannot reach. WorkBuddy
// 5.14.2 strips every debug switch from its production build, so "no page" no
// longer means "cannot check in": the window is there and the daily entry is
// a label on it, read with OCR and pressed by position. Only when the window
// cannot be read at all does the run fall back to keeping the app open long
// enough to record the daily check-in and leaving the closing to the caller's
// deferred StopProcesses.
func (d *Driver) checkinWithoutPage(ctx context.Context, req backends.CheckinRequest, res backends.CheckinResult, restarted bool, windowWait time.Duration) (backends.CheckinResult, error) {
	alive, _ := backends.ProcessRunning(d.profile.ProcessNames)
	if !alive {
		ok, err := d.launchWith(nil)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, fmt.Errorf("%w：%s 没有可用的启动路径", backends.ErrUnavailable, d.profile.Name)
		}
		if !sleepCtx(ctx, 3*time.Second) {
			return res, ctx.Err()
		}
		alive, _ = backends.ProcessRunning(d.profile.ProcessNames)
		if !alive {
			return res, fmt.Errorf("%w：启动 %s 后进程立即退出%s", backends.ErrUnavailable, d.profile.Name, d.launchExitHint())
		}
		res.Detail = "已按普通方式启动，未能连接调试页面，无法确认签到"
	} else {
		res.Detail = "已启动应用，未能连接调试页面，无法确认签到"
	}
	if vres, verr := gui.VisualCheckin(ctx, d.profile, req, res, windowWait); verr == nil {
		res = vres
	} else {
		if !errors.Is(verr, gui.ErrVisualUnsupported) && d.log != nil {
			d.log.Info("checkin visual fallback unavailable", "profile", d.profile.Name, "error", verr)
		}
		res.Note = res.Detail
		if d.log != nil {
			d.log.Info("checkin without debug page", "profile", d.profile.Name)
		}
	}
	if restarted {
		res.Note = "已关闭原实例，" + res.Note
	}
	hold := time.Duration(d.profile.Checkin.HoldSeconds) * time.Second
	if hold < 12*time.Second {
		hold = 12 * time.Second
	}
	if !sleepCtx(ctx, hold) {
		return res, ctx.Err()
	}
	return res, nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

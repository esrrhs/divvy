package gui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

const (
	// guiClickWait bounds how long the window is polled for a check-in entry.
	guiClickWait = 18 * time.Second
	// guiVerifyWait bounds the "did the app confirm it" check.
	guiVerifyWait = 8 * time.Second
)

// Checkin opens the app, lets its daily check-in happen (clicking a visible
// 签到/领取 button when one is found), proves what happened with the clicked
// label plus before/after window state and a screenshot, then closes what it
// launched.
//
// An app that is already open is normally left open: the check-in button is
// pressed in the existing window instead, so the user's session survives.
// With CloseRunning the existing instance is closed first and the check-in
// runs on a fresh launch, which also works for apps whose daily reward is
// only granted at startup.
func (d *Driver) Checkin(ctx context.Context, req backends.CheckinRequest) (res backends.CheckinResult, err error) {
	d.turnMu.Lock()
	defer d.turnMu.Unlock()
	d.log = req.Log
	d.logInfo("checkin begin", "profile", d.profile.Name, "kind", "gui",
		"close_running", req.CloseRunning, "steps", strings.Join(d.profile.Checkin.Steps, " > "))

	restarted := false
	if win, ok := d.findWindow(ctx); ok {
		d.logInfo("checkin window found", "profile", d.profile.Name, "title", win.Title,
			"hwnd", win.Hwnd, "minimized", win.Minimized)
		if !req.CloseRunning {
			res.Already = true
			if win.Minimized {
				_ = d.auto.Restore(ctx, win.Hwnd)
			}
			d.applyCheckin(ctx, win.Hwnd, &res)
			res.Note = "已在运行，" + res.Detail
			return res, nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		_ = backends.WaitGone(d.profile.ProcessNames, 12*time.Second)
		restarted = true
	} else if running, _ := backends.ProcessRunning(d.profile.ProcessNames); running {
		d.logInfo("checkin no window", "profile", d.profile.Name, "reason", "进程在运行但没有可枚举的窗口")
		if !req.CloseRunning {
			return backends.CheckinResult{Already: true, Unreachable: true, Note: "进程在运行但找不到窗口，跳过"}, nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		_ = backends.WaitGone(d.profile.ProcessNames, 12*time.Second)
		restarted = true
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
	deadline := time.Now().Add(wait)
	var win Window
	for {
		if w, ok := d.findWindow(ctx); ok {
			win = w
			break
		}
		if time.Now().After(deadline) {
			return res, fmt.Errorf("%w：启动 %s 后 %s 内没有出现窗口", backends.ErrUnavailable, d.profile.Name, wait)
		}
		if !sleepCtx(ctx, time.Second) {
			return res, ctx.Err()
		}
	}
	if win.Minimized {
		_ = d.auto.Restore(ctx, win.Hwnd)
	}
	if d.profile.Checkin.Visual {
		// Self-drawn apps expose no accessibility tree; locate the entry by
		// OCR text instead of the UIA snapshot.
		d.applyVisualCheckin(ctx, win.Hwnd, &res)
	} else {
		// The frame can appear before the web content paints (Electron splash);
		// searching for the check-in control at that moment finds nothing. A
		// window whose accessibility tree never fills up did not render at all
		// (macOS hands an unrendered Electron window an empty tree), and clicking
		// around it would only report a hollow success. Coordinate-driven apps
		// expose no tree at all; their retry loop waits for the card instead.
		if _, _, isXY := d.coordinateStep(); !isXY {
			if !d.waitContent(ctx, win.Hwnd, 25*time.Second) {
				return res, fmt.Errorf("%s 的窗口一直没有渲染出内容（读不到任何控件），未做签到", d.profile.Name)
			}
		}
		d.applyCheckin(ctx, win.Hwnd, &res)
	}
	if restarted {
		res.Note = "已关闭原实例，" + res.Note
	}
	hold := req.Hold
	if hold <= 0 {
		hold = time.Duration(d.profile.Checkin.HoldSeconds) * time.Second
	}
	if !sleepCtx(ctx, hold) {
		return res, ctx.Err()
	}
	return res, nil
}

// waitContent waits until the window exposes any control, so the check-in does
// not look for a button in a window that is still painting. It reports whether
// content ever showed up.
func (d *Driver) waitContent(ctx context.Context, hwnd int64, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if snap, err := d.auto.Dump(ctx, hwnd); err == nil && (len(snap.Texts) > 0 || len(snap.Buttons) > 0) {
			return true
		}
		if !sleepCtx(ctx, 800*time.Millisecond) {
			return false
		}
	}
	return false
}

// applyCheckin opens the daily panel, clicks the entry, records the proof on
// res and fills res.Note with what actually happened.
func (d *Driver) applyCheckin(ctx context.Context, hwnd int64, res *backends.CheckinResult) {
	defer func() {
		// Keep the untruncated verdict in the log: the UI shortens it, and a
		// failed check-in has to be diagnosable afterwards.
		d.logInfo("checkin outcome", "profile", d.profile.Name, "clicked", res.ClickedLabel,
			"verified", res.Verified, "already", res.Already, "detail", res.Detail)
	}()
	if fromLeft, fromBottom, ok := d.coordinateStep(); ok {
		d.applyXYCheckin(ctx, hwnd, fromLeft, fromBottom, res)
		return
	}
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if done := d.alreadyDone(ctx, hwnd); done != "" {
		res.Already = true
		res.Verified = true
		res.Detail = "今日已签到（窗口显示「" + backends.Summarize(done, 40) + "」），无需重复"
		d.attachEvidence(ctx, hwnd, res)
		res.Note = res.Detail
		return
	}
	stepNote := d.openCheckinPanel(ctx, hwnd, pattern)
	if done := d.alreadyDone(ctx, hwnd); done != "" {
		res.Already = true
		res.Verified = true
		res.Detail = "今日已签到（窗口显示「" + backends.Summarize(done, 40) + "」），无需重复"
		if stepNote != "" {
			res.Detail = stepNote + "，" + res.Detail
		}
		d.attachEvidence(ctx, hwnd, res)
		res.Note = res.Detail
		return
	}
	label, detail, verified := d.clickAndVerify(ctx, hwnd)
	res.Clicked = label != ""
	res.ClickedLabel = label
	res.Verified = verified
	if stepNote != "" {
		detail = stepNote + "，" + detail
	}
	res.Detail = detail
	d.attachEvidence(ctx, hwnd, res)
	res.Note = detail
}

func (d *Driver) attachEvidence(ctx context.Context, hwnd int64, res *backends.CheckinResult) {
	if shotter, ok := d.auto.(windowShotter); ok {
		if png, err := shotter.Screenshot(ctx, hwnd); err == nil {
			res.Evidence = png
		}
	}
}

// alreadyDone reports the copy that says today's reward is already claimed.
func (d *Driver) alreadyDone(ctx context.Context, hwnd int64) string {
	pattern := strings.TrimSpace(d.profile.Checkin.Done)
	if pattern == "" {
		pattern = backends.CheckinDoneHint
	}
	snap, err := d.auto.Dump(ctx, hwnd)
	if err != nil {
		return ""
	}
	return snapshotTextMatch(snap, pattern)
}

// openCheckinPanel presses the configured steps until the entry shows up.
func (d *Driver) openCheckinPanel(ctx context.Context, hwnd int64, pattern string) string {
	if pattern == "" || hwnd == 0 || len(d.profile.Checkin.Steps) == 0 {
		return ""
	}
	entryRe, err := regexp.Compile(pattern)
	if err != nil {
		return ""
	}
	var notes []string
	for _, step := range d.profile.Checkin.Steps {
		step = strings.TrimSpace(step)
		if step == "" || strings.HasPrefix(step, "css=") {
			// GUI automation matches accessibility names only.
			continue
		}
		if d.entryVisible(ctx, hwnd, entryRe) {
			break
		}
		hit, cerr := d.auto.ClickName(ctx, hwnd, step)
		if cerr != nil || !hit {
			d.logInfo("checkin step missed", "profile", d.profile.Name, "name", step, "error", cerr)
			continue
		}
		notes = append(notes, "点击「"+step+"」")
		if !d.waitEntry(ctx, hwnd, entryRe, 4*time.Second) {
			d.logInfo("checkin step opened nothing", "profile", d.profile.Name, "step", step)
		}
	}
	return strings.Join(notes, " → ")
}

func (d *Driver) entryVisible(ctx context.Context, hwnd int64, re *regexp.Regexp) bool {
	snap, err := d.auto.Dump(ctx, hwnd)
	return err == nil && snapshotHasButton(snap, re)
}

func (d *Driver) waitEntry(ctx context.Context, hwnd int64, re *regexp.Regexp, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if d.entryVisible(ctx, hwnd, re) {
			return true
		}
		if !sleepCtx(ctx, 400*time.Millisecond) {
			return false
		}
	}
	return false
}

// clickAndVerify polls for the button, invokes it, then requires actual
// credit-change proof: a new credit-arrival/success message or a balance
// increase. The button disappearing alone is not enough.
func (d *Driver) clickAndVerify(ctx context.Context, hwnd int64) (label, detail string, verified bool) {
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if pattern == "" || hwnd == 0 {
		return "", "未配置签到入口（checkin.pattern 为空）", false
	}
	re, rerr := regexp.Compile(pattern)
	if rerr != nil {
		return "", "签到入口正则无效：" + rerr.Error(), false
	}
	beforeProof := map[string]bool{}
	beforeBalance, hasBalance := int64(0), false
	deadline := time.Now().Add(guiClickWaitFor(d.profile))
	var clickErr error
	for time.Now().Before(deadline) {
		// Snapshot proof labels and balance right before each click so static
		// copy present on the card is never mistaken for new credit proof.
		if snap, err := d.auto.Dump(ctx, hwnd); err == nil {
			beforeProof = snapshotProofLabels(snap, backends.CheckinSuccessHint)
			beforeBalance, hasBalance = backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, snapshotAllText(snap))
		}
		if lc, ok := d.auto.(labelClicker); ok {
			got, err := lc.ClickNameLabel(ctx, hwnd, pattern)
			if err != nil {
				clickErr = err
			} else if got != "" {
				label = got
				break
			}
		} else if okc, err := d.auto.ClickName(ctx, hwnd, pattern); err != nil {
			clickErr = err
		} else if okc {
			label = "签到"
			break
		}
		if !sleepCtx(ctx, 1200*time.Millisecond) {
			return "", "签到被中断", false
		}
	}
	if label == "" {
		detail = "未找到签到入口"
		if near := d.nearLabels(ctx, hwnd); len(near) > 0 {
			detail += "；窗口里相近的控件：" + strings.Join(near, "、")
		} else if clickErr != nil {
			detail += "（读取窗口失败：" + backends.Summarize(clickErr.Error(), 120) + "）"
		}
		return "", detail, false
	}
	verifyDeadline := time.Now().Add(guiVerifyWait)
	entryGone := false
	for time.Now().Before(verifyDeadline) {
		if snap, err := d.auto.Dump(ctx, hwnd); err == nil {
			entryGone = !snapshotHasButton(snap, re)
			if hasBalance {
				if after, ok := backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, snapshotAllText(snap)); ok && after > beforeBalance {
					return label, fmt.Sprintf("已点击「%s」，积分余额 %d → %d", label, beforeBalance, after), true
				}
			}
			if confirmed := snapshotNewProof(snap, backends.CheckinSuccessHint, beforeProof); confirmed != "" {
				return label, "已点击「" + label + "」，出现确认：「" + backends.Summarize(confirmed, 60) + "」", true
			}
		}
		if !sleepCtx(ctx, 700*time.Millisecond) {
			break
		}
	}
	if entryGone {
		return label, "已点击「" + label + "」，入口已消失，但未检测到积分到账证据，未确认成功", false
	}
	return label, "已点击「" + label + "」，但未检测到积分到账证据，未确认成功", false
}

// guiClickWaitFor honors the per-profile poll window when one is configured.
func guiClickWaitFor(p backends.Profile) time.Duration {
	if secs := p.Checkin.WaitSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return guiClickWait
}

// nearLabels lists controls related to the daily check-in, used only when the
// exact entry is missing so the result explains itself.
func (d *Driver) nearLabels(ctx context.Context, hwnd int64) []string {
	snap, err := d.auto.Dump(ctx, hwnd)
	if err != nil {
		return nil
	}
	hint, err := regexp.Compile(backends.CheckinNearHint)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, name := range snap.Buttons {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] || !hint.MatchString(name) {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func snapshotHasButton(snap *Snapshot, re *regexp.Regexp) bool {
	for _, name := range snap.Buttons {
		if re.MatchString(strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func snapshotTextMatch(snap *Snapshot, pattern string) string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ""
	}
	for _, text := range snap.Texts {
		text = strings.TrimSpace(text)
		if text != "" && re.MatchString(text) {
			return text
		}
	}
	return ""
}

func snapshotProofLabels(snap *Snapshot, pattern string) map[string]bool {
	out := map[string]bool{}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return out
	}
	for _, text := range snap.Texts {
		if text = strings.TrimSpace(text); text != "" && re.MatchString(text) {
			out[text] = true
		}
	}
	return out
}

func snapshotNewProof(snap *Snapshot, pattern string, before map[string]bool) string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ""
	}
	for _, text := range snap.Texts {
		if text = strings.TrimSpace(text); text != "" && re.MatchString(text) && !before[text] {
			return text
		}
	}
	return ""
}

func snapshotAllText(snap *Snapshot) string {
	return strings.Join(snap.Texts, "\n")
}

// logInfo writes one check-in trace line; it is a no-op outside a run.
func (d *Driver) logInfo(msg string, args ...any) {
	if d.log != nil {
		d.log.Info(msg, args...)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

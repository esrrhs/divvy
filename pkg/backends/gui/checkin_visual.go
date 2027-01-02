package gui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/esrrhs/divvy/pkg/backends"
)

const (
	// ocrPoll is the pause between two window reads while the entry has not
	// shown up. A capture plus one recognition pass already takes about two
	// seconds, so the loop is mostly paced by the engine.
	ocrPoll = time.Second
	// visualMaxClicks bounds retries of the on-screen entry: a carousel may
	// rotate the card away between the read and the click, but a stuck label
	// must not be pressed endlessly.
	visualMaxClicks = 3
)

// ErrVisualUnsupported reports that the platform cannot read windows as text.
var ErrVisualUnsupported = errors.New("该平台不支持 OCR 签到")

// OCRLine is one text line the OCR engine read from a window capture, with
// its box in capture pixels.
type OCRLine struct {
	Text string `json:"text"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

// ocrResult is one window read: the capture size and the lines found in it.
type ocrResult struct {
	Width, Height int
	Lines         []OCRLine
}

// ocrReader is the optional part of automation that reads a window as text.
type ocrReader interface {
	OCR(ctx context.Context, hwnd int64) (ocrResult, error)
}

// VisualCheckin performs the daily check-in on the app's window by reading
// it with OCR instead of the DOM or the accessibility tree. It is the
// fallback for CDP apps that refuse the debug switch: WorkBuddy 5.14.2 strips
// --remote-debugging-port from its production build and shows UI Automation an
// empty shell, so the only surface still readable is the pixels. res carries
// what the caller already did (Launched) and receives the verdict.
func VisualCheckin(ctx context.Context, p backends.Profile, req backends.CheckinRequest,
	res backends.CheckinResult, windowWait time.Duration) (backends.CheckinResult, error) {
	auto, err := newAutomation()
	if err != nil {
		return res, err
	}
	d, err := newDriver(p, auto)
	if err != nil {
		return res, err
	}
	d.log = req.Log
	if _, ok := d.auto.(ocrReader); !ok {
		return res, ErrVisualUnsupported
	}
	deadline := time.Now().Add(windowWait)
	var win Window
	for {
		if w, found := d.findWindow(ctx); found {
			win = w
			break
		}
		if !time.Now().Before(deadline) {
			return res, fmt.Errorf("%w：启动 %s 后 %s 内没有出现窗口", backends.ErrUnavailable, p.Name, windowWait)
		}
		if !sleepCtx(ctx, time.Second) {
			return res, ctx.Err()
		}
	}
	if win.Minimized {
		_ = d.auto.Restore(ctx, win.Hwnd)
	}
	d.logInfo("checkin window found", "profile", d.profile.Name, "mode", "ocr",
		"title", win.Title, "hwnd", win.Hwnd, "minimized", win.Minimized)
	d.applyVisualCheckin(ctx, win.Hwnd, &res)
	return res, nil
}

// applyVisualCheckin polls window reads until the check-in entry shows up,
// presses it at its screen position and proves the claim with a follow-up
// read: newly appeared credit-arrival copy or a numeric balance increase. The
// entry disappearing alone is never proof. The same pattern and done hints as
// the CDP flow are matched against the recognized text.
func (d *Driver) applyVisualCheckin(ctx context.Context, hwnd int64, res *backends.CheckinResult) {
	defer func() {
		// One line holds the whole verdict; the UI truncates detail, the log
		// does not, so a failed check-in can be diagnosed afterwards.
		d.logInfo("checkin outcome", "profile", d.profile.Name, "mode", "ocr",
			"clicked", res.ClickedLabel, "verified", res.Verified, "already", res.Already, "detail", res.Detail)
	}()
	reader, ok := d.auto.(ocrReader)
	if !ok {
		res.Detail = ErrVisualUnsupported.Error()
		res.Note = res.Detail
		return
	}
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	entryRe, err := regexp.Compile(compactCJK(pattern))
	if pattern == "" || err != nil {
		res.Detail = "未配置签到入口（checkin.pattern 为空或无效）"
		res.Note = res.Detail
		return
	}
	doneRe := regexp.MustCompile(compactCJK(donePattern(d.profile.Checkin.Done)))
	successRe := regexp.MustCompile(compactCJK(backends.CheckinSuccessHint))
	pendingRe := regexp.MustCompile(compactCJK(backends.CheckinPendingHint))

	deadline := time.Now().Add(guiClickWaitFor(d.profile))
	// Self-drawn apps may defer mounting their daily card until the window
	// receives a pointer gesture; a background poke wakes it without focus.
	var poker windowPoker
	var winW, winH int
	if d.profile.Checkin.Visual {
		poker, _ = d.auto.(windowPoker)
		if poker != nil {
			winW, winH = d.windowSize(ctx, hwnd)
		}
	}
	var lastPoke time.Time
	clicks, lines := 0, 0
	entryGoneNoProof := false
	for {
		got, rerr := reader.OCR(ctx, hwnd)
		if rerr != nil {
			d.logInfo("checkin ocr failed", "profile", d.profile.Name, "error", rerr)
			if !sleepCtx(ctx, ocrPoll) {
				break
			}
			if !time.Now().Before(deadline) {
				break
			}
			continue
		}
		lines = len(got.Lines)
		if phrase := ocrMatch(got.Lines, doneRe); phrase != nil {
			res.Already = true
			res.Verified = true
			res.Detail = "今日已签到（窗口显示「" + backends.Summarize(compactCJK(phrase.Text), 40) + "」），无需重复"
			d.attachEvidence(ctx, hwnd, res)
			res.Note = res.Detail
			return
		}
		hit := ocrMatch(got.Lines, entryRe)
		if hit == nil {
			if poker != nil && winW > 0 && winH > 0 && time.Now().Before(deadline) &&
				(lastPoke.IsZero() || time.Since(lastPoke) >= 8*time.Second) {
				lastPoke = time.Now()
				if ok, err := poker.Poke(ctx, hwnd, float64(winW)*0.92, float64(winH)*0.88); err != nil {
					d.logInfo("checkin visual poke failed", "profile", d.profile.Name, "error", err)
				} else if ok {
					d.logInfo("checkin visual poked", "profile", d.profile.Name)
					if !sleepCtx(ctx, 900*time.Millisecond) || !time.Now().Before(deadline) {
						break
					}
					continue
				}
			}
			if !time.Now().Before(deadline) || !sleepCtx(ctx, ocrPoll) {
				break
			}
			continue
		}
		d.logInfo("checkin ocr entry", "profile", d.profile.Name, "label", compactCJK(hit.Text),
			"box", fmt.Sprintf("%d,%d %dx%d", hit.X, hit.Y, hit.W, hit.H))
		beforeProof := ocrProofLabels(got.Lines, successRe)
		beforeBalance, hasBalance := backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, ocrText(got.Lines))
		if !d.clickOCRLine(ctx, hwnd, got, *hit) {
			if !sleepCtx(ctx, ocrPoll) {
				break
			}
			continue
		}
		clicks++
		res.Clicked = true
		res.ClickedLabel = compactCJK(hit.Text)
		landed, entryGone := d.visualConfirmed(ctx, hwnd, reader, entryRe, successRe, pendingRe, beforeProof, beforeBalance, hasBalance)
		if landed != "" {
			res.Verified = true
			res.Detail = "已点击「" + res.ClickedLabel + "」" + landed
			d.attachEvidence(ctx, hwnd, res)
			res.Note = res.Detail
			return
		}
		if entryGone {
			entryGoneNoProof = true
			break
		}
		if clicks >= visualMaxClicks || !time.Now().Before(deadline) {
			break
		}
	}
	if res.Clicked {
		if entryGoneNoProof {
			res.Detail = "已点击「" + res.ClickedLabel + "」，入口已消失，但未检测到积分到账证据，未确认成功"
		} else {
			res.Detail = "已点击「" + res.ClickedLabel + "」，但未检测到积分到账证据，未确认成功"
		}
	} else {
		res.Detail = "未找到签到入口"
		if lines > 0 {
			res.Detail += fmt.Sprintf("（已识别 %d 行文字，无一匹配 %s）", lines, pattern)
		}
	}
	d.attachEvidence(ctx, hwnd, res)
	res.Note = res.Detail
}

// visualConfirmed waits for actual credit-change proof that the OCR reads:
// a new credit-arrival/success line that was not on screen before the click
// (领取成功, 今日礼包已到账, 获得 N Credits, +N ✓, ...), or a numeric balance
// increase. Entry disappearance and bare claimed-state chips are not proof.
// The returned bool reports whether the entry vanished during the wait.
func (d *Driver) visualConfirmed(ctx context.Context, hwnd int64, reader ocrReader,
	entryRe, successRe, pendingRe *regexp.Regexp, beforeProof map[string]bool,
	beforeBalance int64, hasBalance bool) (string, bool) {
	deadline := time.Now().Add(guiVerifyWait)
	entryGone := false
	for time.Now().Before(deadline) {
		got, err := reader.OCR(ctx, hwnd)
		if err != nil {
			d.logInfo("checkin ocr failed", "profile", d.profile.Name, "error", err)
			if !sleepCtx(ctx, 700*time.Millisecond) {
				break
			}
			continue
		}
		if hasBalance {
			if after, ok := backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, ocrText(got.Lines)); ok && after > beforeBalance {
				return fmt.Sprintf("，积分余额 %d → %d", beforeBalance, after), entryGone
			}
		}
		if msg := ocrNewProof(got.Lines, successRe, beforeProof); msg != "" {
			return "，出现确认：「" + backends.Summarize(msg, 60) + "」", entryGone
		}
		if pending := ocrMatch(got.Lines, pendingRe); pending != nil {
			if !sleepCtx(ctx, 700*time.Millisecond) {
				break
			}
			continue
		}
		if ocrMatch(got.Lines, entryRe) == nil {
			entryGone = true
		}
		if !sleepCtx(ctx, 700*time.Millisecond) {
			break
		}
	}
	return "", entryGone
}

// ocrText joins recognized lines for balance extraction.
func ocrText(lines []OCRLine) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

// ocrProofLabels snapshots the recognized proof labels present before the
// click, so static reward copy cannot be mistaken for newly arrived credits.
func ocrProofLabels(lines []OCRLine, successRe *regexp.Regexp) map[string]bool {
	out := map[string]bool{}
	for _, line := range lines {
		if t := compactCJK(line.Text); t != "" && successRe.MatchString(t) {
			out[t] = true
		}
	}
	return out
}

// ocrNewProof returns the first recognized credit proof line that was not
// present before the click.
func ocrNewProof(lines []OCRLine, successRe *regexp.Regexp, before map[string]bool) string {
	for _, line := range lines {
		if t := compactCJK(line.Text); t != "" && successRe.MatchString(t) && !before[t] {
			return t
		}
	}
	return ""
}

// clickOCRLine presses the center of a recognized label. Boxes are in capture
// pixels; ClickXY takes points from the window's left and bottom edges.
func (d *Driver) clickOCRLine(ctx context.Context, hwnd int64, got ocrResult, hit OCRLine) bool {
	xc, ok := d.auto.(xyClicker)
	if !ok {
		return false
	}
	winW, winH := d.windowSize(ctx, hwnd)
	if winW <= 0 || winH <= 0 || got.Width <= 0 || got.Height <= 0 {
		d.logInfo("checkin ocr geometry unknown", "profile", d.profile.Name,
			"capture", fmt.Sprintf("%dx%d", got.Width, got.Height), "window", fmt.Sprintf("%dx%d", winW, winH))
		return false
	}
	fromLeft, fromBottom := ocrClickPoint(got.Width, got.Height, winW, winH, hit)
	clicked, err := xc.ClickXY(ctx, hwnd, fromLeft, fromBottom)
	if err != nil || !clicked {
		d.logInfo("checkin ocr click failed", "profile", d.profile.Name,
			"at", fmt.Sprintf("%.0f,%.0f", fromLeft, fromBottom), "error", err)
		return false
	}
	return true
}

// ocrClickPoint maps the center of a capture-pixel box into the offsets
// ClickXY expects. A HiDPI capture is wider than the window's point size, so
// the capture-to-window ratio scales the point back.
func ocrClickPoint(imgW, imgH, winW, winH int, hit OCRLine) (fromLeft, fromBottom float64) {
	scale := float64(imgW) / float64(winW)
	cx := float64(hit.X) + float64(hit.W)/2
	cy := float64(hit.Y) + float64(hit.H)/2
	return cx / scale, float64(winH) - cy/scale
}

// ocrMatch returns the first line whose compacted text matches re, or nil.
func ocrMatch(lines []OCRLine, re *regexp.Regexp) *OCRLine {
	for i := range lines {
		if re.MatchString(compactCJK(lines[i].Text)) {
			return &lines[i]
		}
	}
	return nil
}

// donePattern is the per-profile "already claimed" pattern or the shared one.
func donePattern(configured string) string {
	if strings.TrimSpace(configured) == "" {
		return backends.CheckinDoneHint
	}
	return configured
}

// compactCJK drops the spaces the OCR engine inserts between CJK glyphs
// ("立 即 领 取" → "立即领取"), in the recognized text and in the pattern that
// looks for it. Latin words keep their spaces and a `\s` in a pattern is left
// alone, because it is not whitespace.
func compactCJK(s string) string {
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	for i, r := range runes {
		if unicode.IsSpace(r) && len(out) > 0 && isCJK(out[len(out)-1]) && isCJK(nextRune(runes[i:])) {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

// nextRune is the first non-blank rune after a space being dropped.
func nextRune(rest []rune) rune {
	for _, r := range rest[1:] {
		if !unicode.IsSpace(r) {
			return r
		}
	}
	return 0
}

// isCJK covers the scripts and fullwidth punctuation the engine splits apart.
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}

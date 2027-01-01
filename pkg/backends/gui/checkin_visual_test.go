package gui

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// fakeVisualAuto reads scripted window captures and records coordinate clicks.
// The last frame repeats, like a window that stopped changing.
type fakeVisualAuto struct {
	*fakeAuto
	frames []ocrResult
	idx    int
	xy     [][2]float64
}

func (f *fakeVisualAuto) OCR(context.Context, int64) (ocrResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.frames) == 0 {
		return ocrResult{Width: 1200, Height: 800}, nil
	}
	i := f.idx
	if i >= len(f.frames)-1 {
		i = len(f.frames) - 1
	}
	if f.idx < len(f.frames)-1 {
		f.idx++
	}
	return f.frames[i], nil
}

func (f *fakeVisualAuto) ClickXY(_ context.Context, _ int64, fromLeft, fromBottom float64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.xy = append(f.xy, [2]float64{fromLeft, fromBottom})
	return true, nil
}

func visualProfile() backends.Profile {
	return backends.Profile{
		Name:         "workbuddy",
		WindowTitle:  `(?i)work\s*buddy`,
		ProcessNames: []string{"WorkBuddy-app"},
		Checkin: backends.CheckinProfile{
			Enabled:     true,
			Pattern:     `^(立即领取|领取奖励|签到)$`,
			WaitSeconds: 2,
		},
	}
}

// The engine splits CJK captions into one glyph per word: "立 即 领 取"
// must match the same pattern as "立即领取", while Latin text and regex
// escapes keep their spaces.
func TestCompactCJK(t *testing.T) {
	cases := map[string]string{
		"立 即 领 取":                "立即领取",
		"Buddy 加 油 站":            "Buddy 加油站",
		"每日可领 100 积分":            "每日可领 100 积分",
		"New Task":               "New Task",
		"^(签到得\\s*\\d|立 即 领 取)$": "^(签到得\\s*\\d|立即领取)$",
		"已 领 取 ， 明 天 再 来":        "已领取，明天再来",
	}
	for in, want := range cases {
		if got := compactCJK(in); got != want {
			t.Errorf("compactCJK(%q) = %q, want %q", in, got, want)
		}
	}
}

// A HiDPI capture is wider than the window's point size; the click point is
// the label center scaled back and counted from the bottom edge.
func TestOCRClickPointMapsCaptureToWindow(t *testing.T) {
	hit := OCRLine{Text: "立即领取", X: 200, Y: 713, W: 30, H: 12}
	left, bottom := ocrClickPoint(1200, 800, 1200, 800, hit)
	if left != 215 || bottom != 800-719 {
		t.Fatalf("1x point = %v,%v want 215,%d", left, bottom, 800-719)
	}
	left, bottom = ocrClickPoint(2400, 1600, 1200, 800, hit)
	if left != 107.5 || bottom != 800-359.5 {
		t.Fatalf("2x point = %v,%v want 107.5,%v", left, bottom, 800-359.5)
	}
}

func TestOCRMatchPicksWholeLabelOnly(t *testing.T) {
	re := mustRe(`^(立即领取|签到)$`)
	lines := []OCRLine{{Text: "立 即"}, {Text: "Buddy 加 油 站"}, {Text: "立 即 领 取"}}
	hit := ocrMatch(lines, re)
	if hit == nil || hit.Text != "立 即 领 取" {
		t.Fatalf("ocrMatch = %+v, want the 立即领取 line", hit)
	}
	if ocrMatch(lines[:2], re) != nil {
		t.Fatal("a partial label must not match")
	}
}

func mustRe(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

// The entry is read, pressed at its center and confirmed by a success toast.
func TestVisualCheckinClicksRecognizedLabel(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "领 取 成 功"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)
	if !res.Clicked || res.ClickedLabel != "立即领取" || !res.Verified {
		t.Fatalf("result = clicked=%v label=%q verified=%v detail=%q", res.Clicked, res.ClickedLabel, res.Verified, res.Detail)
	}
	if !strings.Contains(res.Detail, "出现确认：「领取成功」") || res.Note != res.Detail {
		t.Fatalf("detail/note = %q / %q", res.Detail, res.Note)
	}
	if len(auto.xy) != 1 || auto.xy[0] != [2]float64{215, 81} {
		t.Fatalf("clicks = %v, want one press at 215,81", auto.xy)
	}
}

// The reward shares a carousel with promo cards: reads without the entry are
// skipped until the card rotates in.
func TestVisualCheckinWaitsForHiddenEntry(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "新 年 限 时 双 重 礼"}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "已 领 取"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)
	if len(auto.xy) != 1 || !res.Verified {
		t.Fatalf("clicks=%v verified=%v detail=%q", auto.xy, res.Verified, res.Detail)
	}
}

// WorkBuddy's reward is one slide in a carousel. The macOS accessibility tree
// exposes the tiny Buddy加油站 selector, while the claim button on the card is
// only visible to OCR; the visual flow must press the selector first.
func TestVisualCheckinOpensCoordinateCarouselStep(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "成长计划做任务赢好礼"}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "领 取 成 功"}}},
	}}
	p := visualProfile()
	p.Checkin.Steps = []string{"xy=29,73"}
	d, err := newDriver(p, auto)
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)

	if !res.Verified || !res.Clicked || len(auto.xy) != 2 {
		t.Fatalf("result = clicked=%v verified=%v clicks=%v detail=%q", res.Clicked, res.Verified, auto.xy, res.Detail)
	}
	if auto.xy[0] != [2]float64{29, 73} {
		t.Fatalf("carousel step click = %v", auto.xy[0])
	}
	if !strings.Contains(res.Detail, "签到轮播卡") || !strings.Contains(res.Detail, "领取成功") {
		t.Fatalf("detail = %q", res.Detail)
	}
}

// A page that already shows the claimed state is left alone: pressing the
// label again would only reopen the reward card.
func TestVisualCheckinAlreadyDone(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取"}, {Text: "今 日 已 领 取"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)
	if res.Clicked || !res.Already || !res.Verified || len(auto.xy) != 0 {
		t.Fatalf("result = clicked=%v already=%v verified=%v clicks=%v", res.Clicked, res.Already, res.Verified, auto.xy)
	}
	if !strings.Contains(res.Detail, "今日已签到") {
		t.Fatalf("detail = %q", res.Detail)
	}
}

// The entry vanishing after the press is the second proof signal, as in the
// CDP flow: a toast can be gone before the next two-second read.
func TestVisualCheckinEntryGoneCountsAsConfirmed(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "Buddy 加 油 站"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)
	if !res.Verified || !strings.Contains(res.Detail, "入口已消失") {
		t.Fatalf("verified=%v detail=%q", res.Verified, res.Detail)
	}
}

// A label that survives the press is retried a bounded number of times and
// reported unverified; the cancelled context keeps the test short.
func TestVisualCheckinUnverifiedWhenEntryStays(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	var res backends.CheckinResult
	d.applyVisualCheckin(ctx, 7, &res)
	if res.Verified || !res.Clicked || !strings.Contains(res.Detail, "未检测到确认提示") {
		t.Fatalf("verified=%v clicked=%v detail=%q", res.Verified, res.Clicked, res.Detail)
	}
	if len(auto.xy) != visualMaxClicks {
		t.Fatalf("clicks = %d, want the bounded %d", len(auto.xy), visualMaxClicks)
	}
}

func TestVisualCheckinDoesNotRepeatPendingClaim(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "立 即 领 取", X: 200, Y: 713, W: 30, H: 12}}},
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "领 取 中 …"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	var res backends.CheckinResult
	d.applyVisualCheckin(ctx, 7, &res)

	if res.Verified || len(auto.xy) != 1 {
		t.Fatalf("verified=%v clicks=%v detail=%q", res.Verified, auto.xy, res.Detail)
	}
	if !strings.Contains(res.Detail, "领取处理中") {
		t.Fatalf("detail = %q", res.Detail)
	}
}

// Nothing recognizable on screen: the result says so and keeps the evidence.
func TestVisualCheckinReportsMissingEntry(t *testing.T) {
	auto := &fakeVisualAuto{fakeAuto: &fakeAuto{
		wins: []Window{{Hwnd: 7, Title: "WorkBuddy", Process: "WorkBuddy-app", Width: 1200, Height: 800, Visible: true}},
	}, frames: []ocrResult{
		{Width: 1200, Height: 800, Lines: []OCRLine{{Text: "编 辑"}, {Text: "窗 口"}}},
	}}
	d, err := newDriver(visualProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	var res backends.CheckinResult
	d.applyVisualCheckin(ctx, 7, &res)
	if res.Clicked || res.Verified || len(auto.xy) != 0 {
		t.Fatalf("result = clicked=%v verified=%v clicks=%v", res.Clicked, res.Verified, auto.xy)
	}
	if !strings.Contains(res.Detail, "未找到签到入口") || !strings.Contains(res.Detail, "已识别 2 行") {
		t.Fatalf("detail = %q", res.Detail)
	}
}

// Without an OCR reader the flow says so instead of pretending.
func TestVisualCheckinUnsupportedPlatform(t *testing.T) {
	d, err := newDriver(visualProfile(), &fakeAuto{})
	if err != nil {
		t.Fatal(err)
	}
	var res backends.CheckinResult
	d.applyVisualCheckin(context.Background(), 7, &res)
	if res.Detail != ErrVisualUnsupported.Error() || res.Note != res.Detail || res.Clicked {
		t.Fatalf("result = %+v", res)
	}
}

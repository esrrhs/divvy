package cdp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

func checkinProfile() backends.Profile {
	p := testProfile("")
	p.Name = "checkin"
	p.Checkin = backends.CheckinProfile{Pattern: `^(立即领取|签到)$`, HoldSeconds: 1}
	return p.Normalize()
}

func newCheckinDriver(t *testing.T, pg page) *Driver {
	t.Helper()
	d := newFakeDriver(t, checkinProfile(), pg)
	return d
}

// A disappearing entry is not proof of a credit change: every app must show
// newly arrived credit/success copy (or a balance increase) to verify.
func TestCheckinEntryDisappearsWithoutCreditProofIsNotVerified(t *testing.T) {
	pg := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{`^(立即领取|签到)$`: ""},
		shot:        []byte{1, 2, 3},
	}
	d := newCheckinDriver(t, pg)

	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, time.Second, time.Second)
	if label != "立即领取" || verified {
		t.Fatalf("entry gone alone must not verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
	if !strings.Contains(detail, "未检测到积分到账") {
		t.Fatalf("detail should explain the missing credit proof: %q", detail)
	}
}

// A card's static reward copy ("领积分+500") is already on screen before the
// click, so it must not be mistaken for newly arrived credits.
func TestCheckinStaticCreditCopyIsNotNewProof(t *testing.T) {
	p := checkinProfile()
	pg := &fakePage{
		clickLabels: []string{"立即签到"},
		scanLabels:  []string{"双端签到领积分+500"},
		textMatches: map[string]string{
			`^(立即领取|签到)$`:               "",
			backends.CheckinSuccessHint: "双端签到领积分+500",
		},
	}
	d := newFakeDriver(t, p, pg)
	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, 100*time.Millisecond, 200*time.Millisecond)
	if label == "" || verified {
		t.Fatalf("static card copy must not verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
	if !strings.Contains(detail, "未检测到积分到账") {
		t.Fatalf("detail should explain the missing credit proof: %q", detail)
	}
}

// A numeric balance increase is actual credit-change evidence.
func TestCheckinBalanceIncreaseVerifies(t *testing.T) {
	p := checkinProfile()
	p.Checkin.BalancePattern = `积分\s*\d+\s*[+＋]\s*([\d,，]+)`
	pg := &fakePage{
		clickLabels: []string{"立即签到"},
		body:        []string{"积分 0 + 11,000", "积分 0 + 11,400"},
	}
	d := newFakeDriver(t, p, pg)
	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, 100*time.Millisecond, 500*time.Millisecond)
	if label != "立即签到" || !verified || !strings.Contains(detail, "积分余额 11000 → 11400") {
		t.Fatalf("balance increase must verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
}

// Explicit credit arrival or a numeric balance increase verifies every app.
func TestCheckinRequiresCreditProof(t *testing.T) {
	p := checkinProfile()

	pg := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{`^(立即领取|签到)$`: ""},
	}
	d := newFakeDriver(t, p, pg)
	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, 100*time.Millisecond, 200*time.Millisecond)
	if label != "立即领取" || verified {
		t.Fatalf("entry gone alone must not verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
	if !strings.Contains(detail, "未检测到积分到账") {
		t.Fatalf("detail should explain the missing credit proof: %q", detail)
	}

	pg2 := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{
			`^(立即领取|签到)$`:               "",
			backends.CheckinSuccessHint: "今日礼包已到账",
		},
	}
	d2 := newFakeDriver(t, p, pg2)
	label, detail, verified = d2.clickAndVerifyWithin(context.Background(), pg2, 100*time.Millisecond, 200*time.Millisecond)
	if label != "立即领取" || !verified || !strings.Contains(detail, "今日礼包已到账") {
		t.Fatalf("credit arrival must verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
}

// A click that the app never confirms must not be reported as success.
func TestCheckinUnverifiedWhenEntryStays(t *testing.T) {
	pg := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{`^(立即领取|签到)$`: "立即领取"},
	}
	d := newCheckinDriver(t, pg)

	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, time.Second, time.Second)
	if label != "立即领取" || verified {
		t.Fatalf("label=%q verified=%v detail=%q", label, verified, detail)
	}
	if !strings.Contains(detail, "未检测到积分到账") {
		t.Fatalf("detail should say the click was not confirmed: %q", detail)
	}
}

// An in-flight claim ("领取中…") is not proof: the entry changed shape while
// the app is still submitting, and closing the app at that moment aborts the
// claim. It must read as "not yet confirmed", not as "入口已消失".
func TestCheckinPendingClaimIsNotConfirmation(t *testing.T) {
	pg := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{
			`^(立即领取|签到)$`:               "",
			backends.CheckinPendingHint: "领取中…",
		},
	}
	d := newCheckinDriver(t, pg)

	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, time.Second, time.Second)
	if label != "立即领取" || verified {
		t.Fatalf("pending claim must not verify: label=%q verified=%v detail=%q", label, verified, detail)
	}
	if strings.Contains(detail, "入口已消失") {
		t.Fatalf("pending claim must not be read as a disappeared entry: %q", detail)
	}
}

// No entry at all is a warn, and the near misses are reported so the failure
// explains itself.
func TestCheckinWithoutEntryReportsNearControls(t *testing.T) {
	pg := &fakePage{scanLabels: []string{"签到有礼", "每日任务"}}
	d := newCheckinDriver(t, pg)

	label, detail, verified := d.clickAndVerifyWithin(context.Background(), pg, 100*time.Millisecond, time.Second)
	if label != "" || verified {
		t.Fatalf("no entry must not be a click: label=%q verified=%v", label, verified)
	}
	if !strings.Contains(detail, "未找到签到入口") || !strings.Contains(detail, "签到有礼") {
		t.Fatalf("detail should list near controls: %q", detail)
	}
}

// The full Checkin flow attaches the screenshot and reports ok only when the
// click was confirmed.
func TestCheckinFlowAttachesEvidence(t *testing.T) {
	pg := &fakePage{
		clickLabels: []string{"立即领取"},
		textMatches: map[string]string{
			`^(立即领取|签到)$`:               "立即领取",
			backends.CheckinSuccessHint: "领取成功",
		},
		shot: []byte{0x89, 0x50, 0x4e, 0x47},
	}
	p := checkinProfile()
	d := newFakeDriver(t, p, pg)

	// No debug page discovery, no processes: exercise the already-running
	// branch by handing the driver a live page directly.
	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)
	if !res.Clicked || !res.Verified {
		t.Fatalf("clicked=%v verified=%v detail=%q", res.Clicked, res.Verified, res.Detail)
	}
	if len(res.Evidence) != 4 {
		t.Fatalf("evidence not attached: %v", res.Evidence)
	}
	if !strings.Contains(res.Note, "领取成功") {
		t.Fatalf("note should name the confirmation: %q", res.Note)
	}
}

// stagedPage answers the DOM probes from an explicit visibility map so the
// panel-opening steps can be tested without a real app.
type stagedPage struct {
	*fakePage
	visible   map[string]bool
	clicks    []string
	blocked   bool
	dismissed int
}

func (s *stagedPage) DismissOverlay(context.Context) (string, error) {
	if !s.blocked {
		return "", nil
	}
	s.blocked = false
	s.dismissed++
	return "关闭", nil
}

func (s *stagedPage) TextMatch(_ context.Context, pattern string) (string, error) {
	if pattern == backends.CheckinSuccessHint && s.visible[pattern] {
		return "签到成功，积分 +100", nil
	}
	if s.visible[pattern] {
		return pattern, nil
	}
	return "", nil
}

func (s *stagedPage) Click(_ context.Context, selector string) (bool, error) {
	s.clicks = append(s.clicks, "css:"+selector)
	if s.blocked {
		return false, nil
	}
	if selector == `button[class*="accountTrigger"]` {
		s.visible[`^每日签到$`] = true
	}
	return true, nil
}

func (s *stagedPage) ClickTextHit(_ context.Context, pattern string) (clickHit, error) {
	s.clicks = append(s.clicks, "text:"+pattern)
	if s.blocked {
		return clickHit{}, nil
	}
	switch pattern {
	case `^每日签到$`:
		s.visible[traceEntryPattern] = true
		return clickHit{Label: "每日签到"}, nil
	case traceEntryPattern:
		delete(s.visible, pattern)
		s.visible[backends.CheckinSuccessHint] = true
		return clickHit{Label: "签到"}, nil
	}
	return clickHit{}, nil
}

const traceEntryPattern = `^签到(\s*签到)?$`

// Trae keeps the entry behind the profile menu: the steps must be pressed
// before the click, and the result must name them so the user sees the path.
func TestCheckinWalksPanelSteps(t *testing.T) {
	pg := &stagedPage{
		fakePage: &fakePage{shot: []byte{7}},
		visible:  map[string]bool{},
	}
	p := testProfile("")
	p.Name = "trae"
	p.Checkin = backends.CheckinProfile{
		Steps:   []string{`css=button[class*="accountTrigger"]`, `^每日签到$`},
		Pattern: traceEntryPattern,
		Done:    `(已领取)`,
	}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if !res.Clicked || res.ClickedLabel != "签到" || !res.Verified {
		t.Fatalf("clicked=%v label=%q verified=%v detail=%q", res.Clicked, res.ClickedLabel, res.Verified, res.Detail)
	}
	if !strings.Contains(res.Detail, "每日签到") {
		t.Fatalf("detail should name the panel path: %q", res.Detail)
	}
	if len(pg.clicks) < 3 || !strings.HasPrefix(pg.clicks[0], "css:") {
		t.Fatalf("steps were not pressed in order: %v", pg.clicks)
	}
}

// A modal overlay intercepts the real mouse clicks the menu steps rely on
// (MiniMax shows a post-update dialog). It must be closed before the steps,
// and the detail must name that it happened.
func TestCheckinDismissesBlockingOverlayBeforeSteps(t *testing.T) {
	pg := &stagedPage{
		fakePage: &fakePage{shot: []byte{7}},
		visible:  map[string]bool{},
		blocked:  true,
	}
	p := testProfile("")
	p.Name = "minimax"
	p.Checkin = backends.CheckinProfile{
		Steps:   []string{`css=[data-testid="sidebar-user-menu-trigger"]`, `^每日签到$`},
		Pattern: traceEntryPattern,
	}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if !res.Clicked || !res.Verified {
		t.Fatalf("clicked=%v verified=%v detail=%q", res.Clicked, res.Verified, res.Detail)
	}
	if pg.dismissed != 1 {
		t.Fatalf("overlay should be dismissed once, got %d", pg.dismissed)
	}
	if !strings.Contains(res.Detail, "关闭弹窗「关闭」") {
		t.Fatalf("detail should name the dismissed overlay: %q", res.Detail)
	}
}

// A step is skipped when the entry is already on screen; otherwise MiniMax's
// auto-opened popover would be toggled shut by pressing the credits button.
func TestCheckinSkipsStepsWhenEntryVisible(t *testing.T) {
	pg := &stagedPage{
		fakePage: &fakePage{shot: []byte{7}},
		visible:  map[string]bool{traceEntryPattern: true},
	}
	p := testProfile("")
	p.Checkin = backends.CheckinProfile{
		Steps:   []string{`^用量`},
		Pattern: traceEntryPattern,
	}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if len(pg.clicks) == 0 || strings.HasPrefix(pg.clicks[0], "text:^用量") {
		t.Fatalf("the open panel must not be toggled: %v", pg.clicks)
	}
}

// The app saying "already claimed today" is a finished check-in, not a
// missing entry: it must not be reported as a failure, and nothing is clicked.
func TestCheckinAlreadyDoneToday(t *testing.T) {
	pg := &stagedPage{
		fakePage: &fakePage{shot: []byte{7}},
		visible:  map[string]bool{backends.CheckinDoneHint: true},
	}
	p := testProfile("")
	p.Checkin = backends.CheckinProfile{Pattern: `^签到$`}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if !res.Already || !res.Verified || res.Clicked {
		t.Fatalf("already=%v verified=%v clicked=%v detail=%q", res.Already, res.Verified, res.Clicked, res.Detail)
	}
	if !strings.Contains(res.Detail, "今日已签到") {
		t.Fatalf("detail should say it is already done: %q", res.Detail)
	}
	if len(pg.clicks) != 0 {
		t.Fatalf("nothing should be clicked: %v", pg.clicks)
	}
	if len(res.Evidence) == 0 {
		t.Fatal("already-done result should still carry a screenshot")
	}
}

// A missing entry must explain itself with controls, not with page content:
// sidebar entries that merely contain 签到 ("一键签到失败问题排查") are noise.
func TestCheckinNearControlsSkipPageContent(t *testing.T) {
	pg := &fakePage{
		shot: []byte{7},
		scanLabels: []string{
			"一键签到失败问题排查",
			"增加一键自动签到功能",
			"立即前往",
			"签到",
			"每日签到",
			"领取今日",
			"打卡",
			"签到得\n400",
		},
	}
	d := newCheckinDriver(t, pg)

	_, detail, _ := d.clickAndVerifyWithin(context.Background(), pg, 50*time.Millisecond, 50*time.Millisecond)

	if !strings.Contains(detail, "未找到签到入口") {
		t.Fatalf("detail should say the entry is missing: %q", detail)
	}
	if strings.Contains(detail, "一键签到失败问题排查") || strings.Contains(detail, "增加一键自动签到功能") {
		t.Fatalf("detail must not list page content: %q", detail)
	}
	if !strings.Contains(detail, "立即前往") {
		t.Fatalf("detail should keep real controls as hints: %q", detail)
	}
	if got := strings.Count(detail, "、") + 1; got > 5 {
		t.Fatalf("hints should be capped, got %d: %q", got, detail)
	}
}

func TestNearControlsCapsAndTrims(t *testing.T) {
	got := nearControls([]string{" 签到 ", "", "打卡", "领取", "每日", "福利", "奖励", "签到得\n400"})
	want := []string{"签到", "打卡", "领取", "每日", "福利"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

// carouselPage models a bubble that is parked on a promo card: the reward
// entry only exists once a specific indicator dot was pressed.
type carouselPage struct {
	*fakePage
	dots     []carouselDot
	rewardAt float64
	entry    bool
	proved   bool
	pressed  []float64
}

func (c *carouselPage) Dots(context.Context) ([]carouselDot, error) { return c.dots, nil }

func (c *carouselPage) ClickAt(_ context.Context, x, y float64) error {
	c.pressed = append(c.pressed, x)
	if x == c.rewardAt {
		c.entry = true
	}
	return nil
}

func (c *carouselPage) TextMatch(_ context.Context, pattern string) (string, error) {
	if pattern == backends.CheckinSuccessHint && c.proved {
		return "领取成功", nil
	}
	if c.entry && pattern == traceEntryPattern {
		return "立即领取", nil
	}
	return "", nil
}

func (c *carouselPage) ClickTextHit(_ context.Context, pattern string) (clickHit, error) {
	if pattern == traceEntryPattern && c.entry {
		// Claiming removes the card and shows a credit-arrival toast.
		c.entry = false
		c.proved = true
		return clickHit{Label: "立即领取", X: 40, Y: 40}, nil
	}
	return clickHit{}, nil
}

// A bubble showing a promo card is not a missing reward: the dots are pressed
// until the card with the entry comes up, and the first card that has it wins.
func TestCheckinWalksCarouselCards(t *testing.T) {
	pg := &carouselPage{
		fakePage: &fakePage{shot: []byte{7}},
		dots:     []carouselDot{{X: 10, Y: 500}, {X: 20, Y: 500}, {X: 30, Y: 500}},
		rewardAt: 20,
	}
	p := testProfile("")
	p.Checkin = backends.CheckinProfile{Pattern: traceEntryPattern, Carousel: true}
	d := newFakeDriver(t, p.Normalize(), pg)

	note := d.walkCarousel(context.Background(), pg, traceEntryPattern)

	if note != "轮播翻到第 2 张卡片" {
		t.Fatalf("note=%q", note)
	}
	if len(pg.pressed) != 2 || pg.pressed[1] != pg.rewardAt {
		t.Fatalf("dots pressed in order: %v", pg.pressed)
	}
}

// The carousel is walked as part of the check-in when the profile declares it,
// and the result names the card so the user can tell it moved.
func TestCheckinUsesCarouselWhenConfigured(t *testing.T) {
	pg := &carouselPage{
		fakePage: &fakePage{shot: []byte{7}},
		dots:     []carouselDot{{X: 10, Y: 500}, {X: 20, Y: 500}},
		rewardAt: 20,
	}
	p := testProfile("")
	p.Checkin = backends.CheckinProfile{Pattern: traceEntryPattern, Carousel: true, WaitSeconds: 1}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if !res.Clicked || res.ClickedLabel != "立即领取" || !res.Verified {
		t.Fatalf("clicked=%v label=%q verified=%v detail=%q", res.Clicked, res.ClickedLabel, res.Verified, res.Detail)
	}
	if !strings.Contains(res.Detail, "轮播翻到第 2 张卡片") {
		t.Fatalf("detail should name the card: %q", res.Detail)
	}
}

// Without the carousel flag a promo card must not be flipped through: apps
// with a plain panel would get stray clicks on unrelated dots.
func TestCheckinIgnoresCarouselByDefault(t *testing.T) {
	pg := &carouselPage{
		fakePage: &fakePage{shot: []byte{7}},
		dots:     []carouselDot{{X: 10, Y: 500}, {X: 20, Y: 500}},
		rewardAt: 20,
	}
	p := testProfile("")
	p.Checkin = backends.CheckinProfile{Pattern: traceEntryPattern, WaitSeconds: 1}
	d := newFakeDriver(t, p.Normalize(), pg)

	res := backends.CheckinResult{}
	d.applyCheckin(context.Background(), pg, &res)

	if len(pg.pressed) != 0 {
		t.Fatalf("dots must not be pressed without the flag: %v", pg.pressed)
	}
	if res.Clicked {
		t.Fatalf("nothing should have been clicked: %q", res.Detail)
	}
}

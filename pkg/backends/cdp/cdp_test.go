package cdp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

type fakePage struct {
	mu         sync.Mutex
	assistant  []assistantSnap
	idx        int
	chrome     []chromeSnap
	chromeIdx  int
	body       []string
	bodyIdx    int
	composer   string
	inserted   []string
	textLag    int
	dropInsert int
	clicks     int
	clickFail  int
	keys       []string
	readyFalse int
	closed     bool

	// check-in seams
	clickLabels []string
	clickIdx    int
	clickPoints [][2]float64
	textMatches map[string]string
	scanLabels  []string
	shot        []byte
	dots        []carouselDot

	// loop seams
	loopBusy          time.Duration
	loopBusyUntil     time.Time
	loopAssistant     int
	loopAssistantText string
}

func (f *fakePage) Assistant(context.Context) (assistantSnap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.idx
	if i >= len(f.assistant) {
		i = len(f.assistant) - 1
	}
	if f.idx < len(f.assistant)-1 {
		f.idx++
	}
	return f.assistant[i], nil
}

func (f *fakePage) Chrome(context.Context) (chromeSnap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.chromeIdx
	if i >= len(f.chrome) {
		i = len(f.chrome) - 1
	}
	if f.chromeIdx < len(f.chrome)-1 {
		f.chromeIdx++
	}
	return f.chrome[i], nil
}

func (f *fakePage) ComposerReady(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readyFalse > 0 {
		f.readyFalse--
		return false, nil
	}
	return true, nil
}

func (f *fakePage) Click(_ context.Context, selector string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clicks++
	return true, nil
}

func (f *fakePage) PressKey(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	return nil
}

func (f *fakePage) ComposerText(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.textLag > 0 {
		f.textLag--
		return "", nil
	}
	return f.composer, nil
}

func (f *fakePage) FocusComposer(context.Context) error { return nil }

func (f *fakePage) SelectAllComposer(context.Context) error { return nil }

func (f *fakePage) InsertText(_ context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inserted = append(f.inserted, text)
	if f.dropInsert > 0 {
		f.dropInsert--
		return nil
	}
	f.composer = text
	return nil
}

func (f *fakePage) ClickSend(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.clickFail > 0 {
		f.clickFail--
		return false, nil
	}
	f.clicks++
	f.composer = ""
	if f.loopBusy > 0 {
		f.loopBusyUntil = time.Now().Add(f.loopBusy)
	}
	return true, nil
}

func (f *fakePage) LoopState(context.Context) (loopState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	busy := time.Now().Before(f.loopBusyUntil)
	return loopState{Busy: busy, AssistantCount: f.loopAssistant, AssistantText: f.loopAssistantText}, nil
}

func (f *fakePage) Body(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.body) == 0 {
		return "", nil
	}
	i := f.bodyIdx
	if i >= len(f.body) {
		i = len(f.body) - 1
	}
	if f.bodyIdx < len(f.body)-1 {
		f.bodyIdx++
	}
	return f.body[i], nil
}

func (f *fakePage) RichReply(context.Context, string, string) (string, error) {
	return "", nil
}

func (f *fakePage) ClickText(context.Context, string) (bool, error) { return false, nil }

func (f *fakePage) ClickTextHit(_ context.Context, _ string) (clickHit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.clickIdx >= len(f.clickLabels) {
		return clickHit{}, nil
	}
	label := f.clickLabels[f.clickIdx]
	f.clickIdx++
	return clickHit{Label: label, X: 10, Y: 20}, nil
}

func (f *fakePage) ClickAt(_ context.Context, x, y float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clickPoints = append(f.clickPoints, [2]float64{x, y})
	return nil
}

func (f *fakePage) ScanText(context.Context, string, int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.scanLabels...), nil
}

func (f *fakePage) Dots(context.Context) ([]carouselDot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]carouselDot(nil), f.dots...), nil
}

func (f *fakePage) DismissOverlay(context.Context) (string, error) { return "", nil }

func (f *fakePage) Screenshot(context.Context) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.shot...), nil
}

func (f *fakePage) TextMatch(_ context.Context, pattern string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.textMatches == nil {
		return "", nil
	}
	return f.textMatches[pattern], nil
}

func (f *fakePage) FillInput(context.Context, string, string) (bool, error) { return false, nil }

func (f *fakePage) EditorInsert(context.Context, string, string) (bool, error) {
	return false, nil
}

func (f *fakePage) VisibleText(context.Context, string) (string, error) { return "", nil }

func (f *fakePage) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakePage) lastInserted() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.inserted) == 0 {
		return ""
	}
	return f.inserted[len(f.inserted)-1]
}

func newFakeDriver(t *testing.T, p backends.Profile, pg page) *Driver {
	t.Helper()
	p = p.Normalize()
	raw, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	d := raw.(*Driver)
	d.connect = func(context.Context) (page, string, error) { return pg, "target-1", nil }
	return d
}

func testProfile(assistant string) backends.Profile {
	return backends.Profile{
		Name:        "fake",
		Kind:        "cdp",
		WindowTitle: `(?i)fake`,
		CDP:         backends.CDPProfile{Port: 1, Composer: `[contenteditable="true"]`, SendButton: `button[aria-label="发送"]`, Assistant: assistant},
		Timing: backends.TimingProfile{
			PollMillis:     10,
			SettleSeconds:  1,
			MinWaitSeconds: 1,
			TimeoutSeconds: 5,
		},
	}
}

func TestTurnReadsAssistantAndHandsOff(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, ""}, {1, "work"}, {1, "working"}, {1, "working done"}},
		chrome:    []chromeSnap{{[]string{"发送"}}, {[]string{"停止"}}, {[]string{"发送"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	var updates []string
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "do it", Handoff: "BRIEF-MARK"}, func(u backends.Update) {
		updates = append(updates, u.Text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "working done" {
		t.Fatalf("reply = %q", reply.Text)
	}
	if !reply.FreshThread {
		t.Fatal("first turn should be fresh")
	}
	first := pg.lastInserted()
	if !strings.HasPrefix(first, "BRIEF-MARK") || !strings.Contains(first, "本轮请求：\ndo it") {
		t.Fatalf("inserted = %q", first)
	}
	if len(updates) == 0 {
		t.Fatal("expected live updates")
	}
	if pg.clicks != 1 {
		t.Fatalf("clicks = %d", pg.clicks)
	}
}

func TestTurnReusesThreadAndForceHandoff(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "first"}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "one"}, nil); err != nil {
		t.Fatal(err)
	}
	pg.mu.Lock()
	pg.assistant = []assistantSnap{{1, "first"}, {2, "second"}}
	pg.idx = 0
	pg.mu.Unlock()
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "two", Handoff: "BRIEF2"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := pg.lastInserted(); got != "two" {
		t.Fatalf("second insert = %q", got)
	}
	pg.mu.Lock()
	pg.assistant = []assistantSnap{{2, "second"}, {3, "third"}}
	pg.idx = 0
	pg.mu.Unlock()
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "three", Handoff: "BRIEF3", ForceHandoff: true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := pg.lastInserted(); !strings.HasPrefix(got, "BRIEF3") || !strings.Contains(got, "three") {
		t.Fatalf("forced handoff = %q", got)
	}
}

func TestTurnDetectsQuota(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "今日额度已用完，请升级套餐"}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestTurnWaitsWhileBusyThenTimesOut(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "partial"}},
		chrome:    []chromeSnap{{[]string{"发送"}}, {[]string{"停止"}}},
	}
	p := testProfile(".agent")
	p.Timing.TimeoutSeconds = 1
	d := newFakeDriver(t, p, pg)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestTurnRefusesNonEmptyComposer(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
		composer:  "draft",
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if len(pg.inserted) != 0 {
		t.Fatal("must not type over a draft")
	}
}

func TestTurnSendsBeforeQuotaOnDisabledComposer(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}},
		chrome:    []chromeSnap{{[]string{"今日额度已用完"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
	if len(pg.inserted) != 0 {
		t.Fatal("must not type into an exhausted app")
	}
}

func TestRetriesSendButton(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "done"}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
		clickFail: 2,
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "done" || pg.clicks != 1 {
		t.Fatalf("reply=%q clicks=%d", reply.Text, pg.clicks)
	}
}

func TestTurnSubmitsWithKeyWhenNoButton(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "done"}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
	}
	p := testProfile(".agent")
	p.CDP.SendButton = ""
	p.CDP.SubmitKey = "Enter"
	d := newFakeDriver(t, p, pg)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "done" {
		t.Fatalf("reply = %q", reply.Text)
	}
	if len(pg.keys) == 0 || pg.keys[len(pg.keys)-1] != "Enter" {
		t.Fatalf("keys = %v", pg.keys)
	}
}

func TestPickTargetByURL(t *testing.T) {
	p := testProfile(".agent")
	p.CDP.TargetURL = `solo-lite\.html`
	raw, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	d := raw.(*Driver)
	targets := []Target{
		{Type: "page", Title: "floatingButton.html", URL: "file:///Programs/Trae CN/floatingButton.html", WebSocketDebuggerURL: "ws://x/1"},
		{Type: "page", Title: "Task name", URL: "vscode-file://vscode-app/.../solo-lite.html", WebSocketDebuggerURL: "ws://x/2"},
	}
	got, err := d.pickTarget(targets)
	if err != nil {
		t.Fatal(err)
	}
	if got.WebSocketDebuggerURL != "ws://x/2" {
		t.Fatalf("target = %+v", got)
	}
}

func TestOpenClicksNewChatWhenComposerHidden(t *testing.T) {
	pg := &fakePage{readyFalse: 2}
	p := testProfile(".agent")
	p.CDP.NewChatButton = "button.new-task"
	p.Timing.LaunchWaitSeconds = 2
	d := newFakeDriver(t, p, pg)
	s := &cdpSurface{driver: d}
	if err := s.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pg.clicks != 1 {
		t.Fatalf("new-chat clicks = %d", pg.clicks)
	}
}

func TestBodyFallback(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
		body:      []string{"idle", "prompt echo", "answer"},
	}
	d := newFakeDriver(t, testProfile(""), pg)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply.Text, "answer") {
		t.Fatalf("reply = %q", reply.Text)
	}
}

func newTestSurface(t *testing.T, pg page) *cdpSurface {
	t.Helper()
	p := testProfile("")
	p.CDP.ReplaceDraft = true
	d := newFakeDriver(t, p, pg)
	return &cdpSurface{driver: d, pg: pg, targetID: "target-1"}
}

func TestSurfaceWriteWaitsForEditorUpdate(t *testing.T) {
	pg := &fakePage{textLag: 3}
	s := newTestSurface(t, pg)
	if err := s.Write(context.Background(), "handoff prompt"); err != nil {
		t.Fatal(err)
	}
	if got := pg.lastInserted(); got != "handoff prompt" {
		t.Fatalf("inserted = %q", got)
	}
}

func TestSurfaceWriteRetriesDroppedInsert(t *testing.T) {
	pg := &fakePage{dropInsert: 1}
	s := newTestSurface(t, pg)
	if err := s.Write(context.Background(), "handoff prompt"); err != nil {
		t.Fatal(err)
	}
	if len(pg.inserted) != 2 {
		t.Fatalf("insert attempts = %d, want 2", len(pg.inserted))
	}
}

func TestTurnDetectsNativeDialogQuota(t *testing.T) {
	orig := backends.ScanNativeDialogs
	t.Cleanup(func() { backends.ScanNativeDialogs = orig })
	backends.ScanNativeDialogs = func([]string) string {
		return backends.FormatDialogChrome([]backends.NativeDialog{{
			Title: "用量提示", Class: "#32770", Texts: []string{"本月额度已用完"}, Buttons: []string{"确定"},
		}})
	}
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "partial"}},
		chrome:    []chromeSnap{{[]string{"发送"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("native dialog should trip quota, err = %v", err)
	}
}

func TestTurnUpgradeButtonAloneDoesNotTripQuota(t *testing.T) {
	pg := &fakePage{
		assistant: []assistantSnap{{0, ""}, {1, "done"}},
		chrome:    []chromeSnap{{[]string{"发送", "升级套餐"}}},
	}
	d := newFakeDriver(t, testProfile(".agent"), pg)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatalf("in-page upgrade button must not trip failover: %v", err)
	}
	if reply.Text != "done" {
		t.Fatalf("reply = %q", reply.Text)
	}
}

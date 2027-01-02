package gui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

type fakeAuto struct {
	mu         sync.Mutex
	wins       []Window
	snaps      []Snapshot
	dumpIdx    int
	sent       []string
	sendErr    error
	avail      error
	restoreErr error
	restored   int
	clicks     []string
	edits      []string
	clickOK    map[string]bool
	editOK     map[string]bool
}

func (f *fakeAuto) Available(context.Context) error { return f.avail }

func (f *fakeAuto) ListWindows(context.Context) ([]Window, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Window(nil), f.wins...), nil
}

func (f *fakeAuto) Dump(context.Context, int64) (*Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.snaps) == 0 {
		return &Snapshot{}, nil
	}
	i := f.dumpIdx
	if i >= len(f.snaps) {
		i = len(f.snaps) - 1
	}
	if f.dumpIdx < len(f.snaps)-1 {
		f.dumpIdx++
	}
	s := f.snaps[i]
	return &s, nil
}

func (f *fakeAuto) Type(_ context.Context, _ int64, text string, _ backends.InputProfile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent = append(f.sent, text)
	return nil
}

func (f *fakeAuto) Submit(context.Context, int64, backends.InputProfile) (bool, error) {
	return true, nil
}

func (f *fakeAuto) Restore(_ context.Context, hwnd int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.restoreErr != nil {
		return f.restoreErr
	}
	f.restored++
	for i := range f.wins {
		if f.wins[i].Hwnd == hwnd {
			f.wins[i].Minimized = false
			f.wins[i].Visible = true
		}
	}
	return nil
}

func (f *fakeAuto) ClickName(_ context.Context, _ int64, namePattern string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clicks = append(f.clicks, namePattern)
	if f.clickOK == nil {
		return true, nil
	}
	if ok, exists := f.clickOK[namePattern]; exists {
		return ok, nil
	}
	for pat, ok := range f.clickOK {
		if strings.Contains(namePattern, strings.Trim(pat, "^$")) || strings.Contains(pat, namePattern) {
			return ok, nil
		}
	}
	return false, nil
}

func (f *fakeAuto) SetEdit(_ context.Context, _ int64, namePattern, value string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, namePattern+"="+value)
	if f.editOK == nil {
		return true, nil
	}
	if ok, exists := f.editOK[namePattern]; exists {
		return ok, nil
	}
	return false, nil
}

func (f *fakeAuto) setSnaps(snaps ...Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snaps = snaps
	f.dumpIdx = 0
}

func (f *fakeAuto) sentPrompts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

func testProfile() backends.Profile {
	return backends.Profile{
		Name:         "fake",
		Kind:         "gui",
		WindowTitle:  `(?i)fake`,
		ProcessNames: []string{"FakeApp"},
		Timing: backends.TimingProfile{
			PollMillis:     10,
			SettleSeconds:  1,
			MinWaitSeconds: 1,
			TimeoutSeconds: 5,
		},
	}.Normalize()
}

func newTestDriver(t *testing.T, auto automation) *Driver {
	t.Helper()
	d, err := newDriver(testProfile(), auto)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func baseWindow() Window {
	return Window{PID: 42, Hwnd: 100, Title: "Fake App", Process: "FakeApp", Width: 1000, Height: 800}
}

func TestExtractDelta(t *testing.T) {
	cases := []struct{ before, after, want string }{
		{"hello", "hello\nworld", "world"},
		{"hello", "hello", ""},
		{"", "first", "first"},
		{"a\nb", "a\nb\nc\nd", "c\nd"},
		{"old text", "old text\nnew", "new"},
	}
	for _, c := range cases {
		if got := ExtractDelta(c.before, c.after); got != c.want {
			t.Fatalf("ExtractDelta(%q,%q) = %q, want %q", c.before, c.after, got, c.want)
		}
	}
	// A view that cleared and re-rendered should not duplicate old text.
	if got := ExtractDelta("old\nhistory", "fresh reply"); got != "fresh reply" {
		t.Fatalf("re-render delta = %q", got)
	}
}

func TestStripEcho(t *testing.T) {
	cases := []struct{ delta, prompt, want string }{
		{"do it\nanswer", "do it", "answer"},
		{"do it", "do it", ""},
		{"please do...\nanswer", "please do the thing", "answer"},
		{"answer", "do it", "answer"},
	}
	for _, c := range cases {
		if got := StripEcho(c.delta, c.prompt); got != c.want {
			t.Fatalf("StripEcho(%q,%q) = %q, want %q", c.delta, c.prompt, got, c.want)
		}
	}
}

func TestFlattenDedupesAndExcludesEdits(t *testing.T) {
	s := &Snapshot{Texts: []string{"a", "a", "b", ""}, Edits: []Control{{Name: "composer"}}}
	if got := s.Flatten(); got != "a\nb" {
		t.Fatalf("flatten = %q", got)
	}
}

func TestStringListUnmarshal(t *testing.T) {
	var s stringList
	if err := s.UnmarshalJSON([]byte(`"one"`)); err != nil || len(s) != 1 || s[0] != "one" {
		t.Fatalf("string: %v %v", s, err)
	}
	if err := s.UnmarshalJSON([]byte(`["a","b"]`)); err != nil || len(s) != 2 {
		t.Fatalf("array: %v %v", s, err)
	}
	if err := s.UnmarshalJSON([]byte(`null`)); err != nil || s != nil {
		t.Fatalf("null: %v %v", s, err)
	}
}

func TestDriverTurnReadsReplyAndHandoff(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	composed := backends.ComposePrompt("BRIEF-MARK", "do it")
	auto.setSnaps(
		Snapshot{Texts: []string{"old turn"}},
		Snapshot{Texts: []string{"old turn", composed}},
		Snapshot{Texts: []string{"old turn", composed, "working"}},
		Snapshot{Texts: []string{"old turn", composed, "working", "done"}},
	)
	d := newTestDriver(t, auto)
	var updates []string
	reply, err := d.Turn(context.Background(), backends.Request{
		Prompt:  "do it",
		Handoff: "BRIEF-MARK",
	}, func(u backends.Update) { updates = append(updates, u.Text) })
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "working\ndone" {
		t.Fatalf("reply = %q", reply.Text)
	}
	if !reply.FreshThread {
		t.Fatal("first turn should report a fresh thread")
	}
	sent := auto.sentPrompts()
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "BRIEF-MARK") || !strings.Contains(sent[0], "本轮请求：\ndo it") {
		t.Fatalf("handoff not prepended: %q", sent)
	}
	if len(updates) == 0 {
		t.Fatal("expected live updates")
	}
}

func TestDriverSecondTurnReusesThreadUnlessForced(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(Snapshot{Texts: []string{"base"}}, Snapshot{Texts: []string{"base", "answer"}})
	d := newTestDriver(t, auto)
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "one"}, nil); err != nil {
		t.Fatal(err)
	}
	auto.setSnaps(Snapshot{Texts: []string{"base", "answer"}}, Snapshot{Texts: []string{"base", "answer", "second"}})
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "two", Handoff: "BRIEF2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.FreshThread {
		t.Fatal("second turn on the same window must not claim a fresh thread")
	}
	sent := auto.sentPrompts()
	if len(sent) != 2 || sent[1] != "two" {
		t.Fatalf("second prompt = %q", sent)
	}
	auto.setSnaps(Snapshot{Texts: []string{"base", "answer", "second"}}, Snapshot{Texts: []string{"base", "answer", "second", "third"}})
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "three", Handoff: "BRIEF3", ForceHandoff: true}, nil); err != nil {
		t.Fatal(err)
	}
	sent = auto.sentPrompts()
	if !strings.Contains(sent[2], "BRIEF3") || !strings.Contains(sent[2], "three") {
		t.Fatalf("forced handoff missing: %q", sent[2])
	}
}

func TestDriverDetectsQuota(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(
		Snapshot{Texts: []string{"hello"}},
		Snapshot{Texts: []string{"hello", "今日额度已用完，请升级套餐"}},
	)
	d := newTestDriver(t, auto)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestDriverKeepsWaitingWhileBusy(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(
		Snapshot{Texts: []string{"hello"}},
		Snapshot{Texts: []string{"hello", "partial"}, Buttons: []string{"Stop generating"}},
	)
	p := testProfile()
	p.Timing.TimeoutSeconds = 1
	d, err := newDriver(p, auto)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestFindWindowPrefersTitleMatchAndBiggerWindow(t *testing.T) {
	auto := &fakeAuto{wins: []Window{
		{PID: 1, Hwnd: 10, Title: "other", Process: "FakeApp", Width: 2000, Height: 2000},
		{PID: 2, Hwnd: 20, Title: "Fake App", Process: "NotFake", Width: 500, Height: 500},
		{PID: 3, Hwnd: 30, Title: "Fake App", Process: "FakeApp", Width: 1200, Height: 900},
	}}
	d := newTestDriver(t, auto)
	win, ok := d.findWindow(context.Background())
	if !ok || win.Hwnd != 30 {
		t.Fatalf("win = %+v ok=%v", win, ok)
	}
}

// Another app whose window title merely contains the configured title keyword
// (a Trae conversation titled "修复豆包签到") must never be picked for a GUI
// backend that names its process.
func TestFindWindowRequiresConfiguredProcess(t *testing.T) {
	auto := &fakeAuto{wins: []Window{
		{PID: 1, Hwnd: 10, Title: "修复豆包签到", Process: "Trae CN", Width: 1936, Height: 1048},
	}}
	d := newTestDriver(t, auto)
	if win, ok := d.findWindow(context.Background()); ok {
		t.Fatalf("foreign process window picked: %+v", win)
	}

	auto.wins = append(auto.wins, Window{PID: 2, Hwnd: 20, Title: "豆包工作", Process: "FakeApp", Width: 1200, Height: 800})
	win, ok := d.findWindow(context.Background())
	if !ok || win.Hwnd != 20 {
		t.Fatalf("win = %+v ok=%v", win, ok)
	}
}

func TestWaitContentWaitsForWindowContent(t *testing.T) {
	auto := &fakeAuto{snaps: []Snapshot{{}, {Texts: stringList{"你好"}}}}
	driver := &Driver{profile: backends.Profile{Name: "example"}, auto: auto}

	start := time.Now()
	if !driver.waitContent(context.Background(), 1, 5*time.Second) {
		t.Fatal("waitContent gave up before the content showed up")
	}
	if auto.dumpIdx != 1 {
		t.Fatalf("content probes=%d, want 2", auto.dumpIdx+1)
	}
	if time.Since(start) < 800*time.Millisecond {
		t.Fatal("waitContent did not wait for the content to load")
	}
}

func TestDriverPreSendQuotaAndBusyRefuseToType(t *testing.T) {
	quotaAuto := &fakeAuto{wins: []Window{baseWindow()}}
	// Quota is judged from UI chrome, not from whatever the transcript
	// happens to be discussing.
	quotaAuto.setSnaps(Snapshot{Texts: []string{"hello"}, Buttons: []string{"额度已用完"}})
	d := newTestDriver(t, quotaAuto)
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil); !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("quota err = %v", err)
	}
	if len(quotaAuto.sentPrompts()) != 0 {
		t.Fatal("prompt was sent into an exhausted app")
	}

	// Historical prose mentioning a quota must not trigger a failover.
	proseAuto := &fakeAuto{wins: []Window{baseWindow()}}
	proseAuto.setSnaps(Snapshot{Texts: []string{"昨天的对话提到额度用完的解决办法", "ok"}}, Snapshot{Texts: []string{"昨天的对话提到额度用完的解决办法", "ok", "done"}})
	dProse := newTestDriver(t, proseAuto)
	if _, err := dProse.Turn(context.Background(), backends.Request{Prompt: "task"}, nil); err != nil {
		t.Fatalf("prose should not be treated as quota: %v", err)
	}

	busyAuto := &fakeAuto{wins: []Window{baseWindow()}}
	busyAuto.setSnaps(Snapshot{Texts: []string{"working"}, Buttons: []string{"Stop generating"}})
	d2 := newTestDriver(t, busyAuto)
	if _, err := d2.Turn(context.Background(), backends.Request{Prompt: "task"}, nil); !errors.Is(err, backends.ErrBusy) {
		t.Fatalf("busy err = %v", err)
	}
	if len(busyAuto.sentPrompts()) != 0 {
		t.Fatal("prompt was sent into a busy app")
	}
}

func TestDriverSendFailure(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}, sendErr: errors.New("foreground blocked")}
	auto.setSnaps(Snapshot{Texts: []string{"hello"}})
	d := newTestDriver(t, auto)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, backends.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestDriverUnavailable(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}, avail: backends.ErrUnavailable}
	d := newTestDriver(t, auto)
	if err := d.Available(context.Background()); !errors.Is(err, backends.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "x"}, nil); !errors.Is(err, backends.ErrUnavailable) {
		t.Fatalf("turn err = %v", err)
	}
}

func TestDriverHonorsContextCancel(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(Snapshot{Texts: []string{"hello"}}, Snapshot{Texts: []string{"hello", "partial"}})
	d := newTestDriver(t, auto)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := d.Turn(ctx, backends.Request{Prompt: "task"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("cancel was slow: %v", time.Since(start))
	}
}

func TestSnapshotChromeIncludesDialogs(t *testing.T) {
	s := &Snapshot{
		Title:   "Qoder",
		Buttons: stringList{"发送"},
		Dialogs: []NativeDialog{{Title: "额度已用完", Texts: []string{"请升级套餐后再试"}}},
	}
	got := s.Chrome()
	for _, sub := range []string{"Qoder", "发送", "额度已用完", "请升级套餐后再试"} {
		if !strings.Contains(got, sub) {
			t.Fatalf("chrome missing %q: %q", sub, got)
		}
	}
}

func TestDriverRestoresMinimizedWindow(t *testing.T) {
	win := baseWindow()
	win.Minimized = true
	auto := &fakeAuto{wins: []Window{win}}
	auto.setSnaps(
		Snapshot{Texts: []string{"old"}},
		Snapshot{Texts: []string{"old", "do it"}},
		Snapshot{Texts: []string{"old", "do it", "done"}},
	)
	d := newTestDriver(t, auto)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "do it"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "done" {
		t.Fatalf("reply = %q", reply.Text)
	}
	if auto.restored != 1 {
		t.Fatalf("restored = %d", auto.restored)
	}
}

func TestDriverMinimizedRestoreFailure(t *testing.T) {
	win := baseWindow()
	win.Minimized = true
	auto := &fakeAuto{
		wins:       []Window{win},
		restoreErr: backends.MinimizedWindowError("fake"),
	}
	d := newTestDriver(t, auto)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "do it"}, nil)
	if !errors.Is(err, backends.ErrUnavailable) || !strings.Contains(err.Error(), "最小化") {
		t.Fatalf("err = %v", err)
	}
}

func TestDriverNewConversationForcesFreshThread(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(
		Snapshot{Texts: []string{"old"}},
		Snapshot{Texts: []string{"old", "one"}},
		Snapshot{Texts: []string{"old", "one", "first"}},
	)
	d := newTestDriver(t, auto)
	if _, err := d.Turn(context.Background(), backends.Request{Prompt: "one", ConversationID: "conv_a", Handoff: "BRIEF-A"}, nil); err != nil {
		t.Fatal(err)
	}
	auto.setSnaps(
		Snapshot{Texts: []string{"first"}},
		Snapshot{Texts: []string{"first", "two"}},
		Snapshot{Texts: []string{"first", "two", "second"}},
	)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "two", ConversationID: "conv_b", Handoff: "BRIEF-B", ForceHandoff: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply.Text, "second") {
		t.Fatalf("reply = %q", reply.Text)
	}
	got := auto.sentPrompts()
	if len(got) < 2 || !strings.Contains(got[1], "BRIEF-B") {
		t.Fatalf("second prompt should include isolation handoff: %q", got)
	}
}

func TestDriverIgnoresZeroHwndTrayWindows(t *testing.T) {
	auto := &fakeAuto{wins: []Window{{
		PID: 7, Hwnd: 0, Title: "Fake App", Process: "FakeApp", Width: 800, Height: 600, Minimized: true,
	}}}
	d := newTestDriver(t, auto)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "do it"}, nil)
	if !errors.Is(err, backends.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "没有找到") {
		t.Fatalf("tray/no-hwnd error should be explicit, got %v", err)
	}
	if auto.restored != 0 {
		t.Fatalf("must not restore a window without a handle: %d", auto.restored)
	}
}

func TestDriverQuotaFromOwnedDialogUsesDefaultPatterns(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(
		Snapshot{Title: "Fake App", Buttons: stringList{"发送"}},
		Snapshot{Title: "Fake App", Buttons: stringList{"发送"}, Texts: stringList{"do it"}},
		Snapshot{
			Title:   "Fake App",
			Buttons: stringList{"发送"},
			Texts:   stringList{"do it", "partial"},
			Dialogs: []NativeDialog{{Title: "用量提示", Class: "#32770", Texts: []string{"本月额度已用完"}, Buttons: []string{"确定"}}},
		},
	)
	d := newTestDriver(t, auto)
	_, err := d.Turn(context.Background(), backends.Request{Prompt: "do it"}, nil)
	if !errors.Is(err, backends.ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestDriverUpgradeButtonAloneDoesNotTripQuota(t *testing.T) {
	auto := &fakeAuto{wins: []Window{baseWindow()}}
	auto.setSnaps(
		Snapshot{Title: "Fake App", Buttons: stringList{"发送", "升级套餐"}},
		Snapshot{Title: "Fake App", Buttons: stringList{"发送", "升级套餐"}, Texts: stringList{"do it"}},
		Snapshot{Title: "Fake App", Buttons: stringList{"发送", "升级套餐"}, Texts: stringList{"do it", "done"}},
	)
	d := newTestDriver(t, auto)
	reply, err := d.Turn(context.Background(), backends.Request{Prompt: "do it"}, nil)
	if err != nil {
		t.Fatalf("upgrade button must not trip failover: %v", err)
	}
	if !strings.Contains(reply.Text, "done") {
		t.Fatalf("reply = %q", reply.Text)
	}
}

package backends

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

type fakeSurface struct {
	mu     sync.Mutex
	fresh  bool
	init   Observation
	draft  string
	writes []string
	submit []bool
	obs    []Observation
	obsIdx int
	// obsFailTimes makes the next Observe calls fail, simulating a busy
	// renderer whose devtools reads time out while it is still generating.
	obsFailTimes int
	obsFailErr   error
	rich         string
	richErr      error
	closed       bool
	opens        int
}

func (f *fakeSurface) Open(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	return nil
}

func (f *fakeSurface) Begin(context.Context) (bool, Observation, error) {
	return f.fresh, f.init, nil
}

func (f *fakeSurface) Draft(context.Context) (string, error) { return f.draft, nil }

func (f *fakeSurface) Write(_ context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, text)
	return nil
}

func (f *fakeSurface) Submit(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.submit) == 0 {
		return true, nil
	}
	v := f.submit[0]
	f.submit = f.submit[1:]
	return v, nil
}

func (f *fakeSurface) Observe(context.Context) (Observation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.obsFailTimes > 0 {
		f.obsFailTimes--
		return Observation{}, f.obsFailErr
	}
	if len(f.obs) == 0 {
		return Observation{}, nil
	}
	i := f.obsIdx
	if i >= len(f.obs) {
		i = len(f.obs) - 1
	}
	if f.obsIdx < len(f.obs)-1 {
		f.obsIdx++
	}
	return f.obs[i], nil
}

func (f *fakeSurface) RichHTML(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rich, f.richErr
}

func (f *fakeSurface) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeSurface) lastWrite() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return ""
	}
	return f.writes[len(f.writes)-1]
}

func runnerProfile() Profile {
	return Profile{
		Name:   "fake",
		Kind:   "test",
		Output: OutputProfile{MaxChars: 200},
		Timing: TimingProfile{
			PollMillis:     10,
			SettleSeconds:  1,
			MinWaitSeconds: 1,
			TimeoutSeconds: 5,
		},
	}.Normalize()
}

func TestMatcherAnchorsEachChromeLine(t *testing.T) {
	m, err := NewMatcher([]string{`^停止$`})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Match("发送\n停止\n上传") {
		t.Fatal("anchored pattern must match one button line among many")
	}
	if m.Match("发送\n停止生成") {
		t.Fatal("exact anchored pattern must not match a different label")
	}
}

func quotaMatcher(t *testing.T) *Matcher {
	t.Helper()
	m, err := NewMatcher([]string{`额度.{0,12}(用完|不足)`, `升级.{0,12}套餐`})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRunTurnSuccessAndHandoff(t *testing.T) {
	sf := &fakeSurface{
		fresh: true,
		obs: []Observation{
			{},
			{Reply: "work"},
			{Reply: "done"},
		},
	}
	var updates []string
	reply, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{
		Prompt:  "do it",
		Handoff: "BRIEF",
	}, func(u Update) { updates = append(updates, u.Text) })
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "done" || !reply.FreshThread {
		t.Fatalf("reply = %+v", reply)
	}
	if got := sf.lastWrite(); !strings.HasPrefix(got, "BRIEF") || !strings.Contains(got, "本轮请求：\ndo it") {
		t.Fatalf("write = %q", got)
	}
	if len(updates) == 0 {
		t.Fatal("expected live updates")
	}
	if !sf.closed {
		t.Fatal("surface not closed")
	}
}

func TestRunTurnNoHandoffWithoutBrief(t *testing.T) {
	sf := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "ok"}}}
	if _, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "plain"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := sf.lastWrite(); got != "plain" {
		t.Fatalf("write = %q", got)
	}
}

func TestRunTurnQuotaBeforeSend(t *testing.T) {
	sf := &fakeSurface{fresh: true, init: Observation{Chrome: "升级套餐"}}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
	if len(sf.writes) != 0 {
		t.Fatal("must not write into an exhausted app")
	}
}

func TestRunTurnBusyBeforeSend(t *testing.T) {
	sf := &fakeSurface{fresh: true, init: Observation{Busy: true}}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if len(sf.writes) != 0 {
		t.Fatal("must not write while busy")
	}
}

func TestRunTurnRefusesDraft(t *testing.T) {
	sf := &fakeSurface{fresh: true, draft: "unsent"}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if len(sf.writes) != 0 {
		t.Fatal("must not type over a draft")
	}
}

func TestRunTurnRetriesSubmit(t *testing.T) {
	sf := &fakeSurface{fresh: true, submit: []bool{false, false, true}, obs: []Observation{{}, {Reply: "ok"}}}
	reply, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "ok" {
		t.Fatalf("reply = %q", reply.Text)
	}
}

func TestRunTurnTimesOutWhileBusy(t *testing.T) {
	p := runnerProfile()
	p.Timing.TimeoutSeconds = 1
	sf := &fakeSurface{fresh: true, obs: []Observation{{Busy: true, Reply: "partial"}}}
	_, err := RunTurn(context.Background(), p, quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

// A slow app whose window reads keep timing out is not "unavailable": the
// upper layer replays the turn on another app when it sees ErrUnavailable,
// abandoning the answer that is still being generated.
func TestRunTurnRetriesReadFailuresInsteadOfSwitching(t *testing.T) {
	p := runnerProfile()
	p.Timing.TimeoutSeconds = 2
	sf := &fakeSurface{fresh: true, obsFailTimes: 1000, obsFailErr: errors.New("cdp eval: context deadline exceeded")}
	_, err := RunTurn(context.Background(), p, quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("slow reads must not be reported as unavailable: %v", err)
	}
}

func TestRunTurnRecoversAfterReadFailures(t *testing.T) {
	sf := &fakeSurface{
		fresh:        true,
		obsFailTimes: 3,
		obsFailErr:   errors.New("cdp eval: context deadline exceeded"),
		obs:          []Observation{{}, {Reply: "slow but done"}},
	}
	reply, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "slow but done" {
		t.Fatalf("reply = %q", reply.Text)
	}
}

func TestRunTurnCapsReply(t *testing.T) {
	p := runnerProfile()
	p.Output.MaxChars = 5
	sf := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "abcdefgh"}}}
	reply, err := RunTurn(context.Background(), p, quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(reply.Text, "defgh") || !strings.Contains(reply.Text, "截断") {
		t.Fatalf("reply = %q", reply.Text)
	}
}

func TestCapReplyKeepsUTF8Boundary(t *testing.T) {
	p := runnerProfile()
	p.Output.MaxChars = 6
	got := capReply(p, strings.Repeat("中", 10))
	if !utf8.ValidString(got) {
		t.Fatalf("capReply produced invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "中中") {
		t.Fatalf("capReply cut too much: %q", got)
	}
}

func TestRunTurnRichHTMLIsOptional(t *testing.T) {
	sf := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "ok"}}, rich: "<p><strong>ok</strong></p>"}
	reply, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.HTML != "<p><strong>ok</strong></p>" {
		t.Fatalf("html = %q", reply.HTML)
	}

	failing := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "ok"}}, richErr: errors.New("no screenshot")}
	reply, err = RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), failing, Request{Prompt: "task"}, nil)
	if err != nil || reply.Text != "ok" || reply.HTML != "" {
		t.Fatalf("rich failure should keep the text reply: %+v err=%v", reply, err)
	}
}

func TestRunTurnDesktopLocked(t *testing.T) {
	orig := inspectDesktop
	t.Cleanup(func() { inspectDesktop = orig })
	inspectDesktop = func() DesktopAccess {
		return DesktopAccess{State: AccessLocked, Message: "会话已锁定"}
	}
	sf := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "ok"}}}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "会话已锁定") {
		t.Fatalf("err = %v", err)
	}
	if len(sf.writes) != 0 || sf.opens != 0 {
		t.Fatalf("must not open or type while the session is locked (opens=%d writes=%d)", sf.opens, len(sf.writes))
	}
}

func TestRunTurnDesktopDisconnected(t *testing.T) {
	orig := inspectDesktop
	t.Cleanup(func() { inspectDesktop = orig })
	inspectDesktop = func() DesktopAccess { return DesktopAccess{State: AccessDisconnected} }
	sf := &fakeSurface{fresh: true, obs: []Observation{{}, {Reply: "ok"}}}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "没有已登录") {
		t.Fatalf("err = %v", err)
	}
	if sf.opens != 0 || len(sf.writes) != 0 {
		t.Fatalf("must not open or type while logged out (opens=%d writes=%d)", sf.opens, len(sf.writes))
	}
}

func defaultQuota(t *testing.T) *Matcher {
	t.Helper()
	m, err := NewMatcher(defaultQuotaPatterns())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDefaultQuotaPatternsHitDialogsNotUpgradeButton(t *testing.T) {
	m := defaultQuota(t)
	hits := []string{
		"本月额度已用完",
		"额度不足，请稍后",
		"usage limit reached",
		"quota exceeded",
		"out of credits",
		"credit balance exhausted",
		"rate limit exceeded",
		"已达上限",
		"please upgrade your plan",
		FormatDialogChrome([]NativeDialog{{
			Title:   "用量提示",
			Class:   "#32770",
			Texts:   []string{"本月额度已耗尽"},
			Buttons: []string{"确定"},
		}}),
	}
	for _, text := range hits {
		if !m.Match(text) {
			t.Fatalf("default quota should match %q", text)
		}
	}
	misses := []string{
		"升级套餐",
		"Upgrade",
		"请升级套餐后再试",
		"发送",
		"本月还可使用 3 次",
		FormatDialogChrome([]NativeDialog{{Title: "账号", Buttons: []string{"升级套餐", "关闭"}}}),
	}
	for _, text := range misses {
		if m.Match(text) {
			t.Fatalf("default quota must not match upgrade/chrome noise %q", text)
		}
	}
}

func TestRunTurnIgnoresStandaloneUpgradeButton(t *testing.T) {
	upgrade := "发送\n升级套餐"
	sf := &fakeSurface{
		fresh: true,
		init:  Observation{Chrome: upgrade},
		obs:   []Observation{{Chrome: upgrade}, {Reply: "done", Chrome: upgrade}},
	}
	reply, err := RunTurn(context.Background(), runnerProfile(), defaultQuota(t), sf, Request{Prompt: "task"}, nil)
	if err != nil {
		t.Fatalf("upgrade button must not trip failover: %v", err)
	}
	if reply.Text != "done" {
		t.Fatalf("reply = %q", reply.Text)
	}
}

func TestRunTurnQuotaFromNativeDialogUsesDefaultPatterns(t *testing.T) {
	chrome := FormatDialogChrome([]NativeDialog{{
		Title:   "用量提示",
		Class:   "#32770",
		Texts:   []string{"本月额度已用完"},
		Buttons: []string{"确定"},
	}})
	sf := &fakeSurface{
		fresh: true,
		obs:   []Observation{{}, {Reply: "partial", Chrome: chrome}},
	}
	_, err := RunTurn(context.Background(), runnerProfile(), defaultQuota(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTurnQuotaFromNativeDialogChrome(t *testing.T) {
	chrome := FormatDialogChrome([]NativeDialog{{
		Title:   "用量提示",
		Texts:   []string{"本月额度已用完，请升级后再试"},
		Buttons: []string{"确定"},
	}})
	sf := &fakeSurface{
		fresh: true,
		obs: []Observation{
			{},
			{Reply: "partial", Chrome: chrome},
		},
	}
	_, err := RunTurn(context.Background(), runnerProfile(), quotaMatcher(t), sf, Request{Prompt: "task"}, nil)
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTurnLiveHTMLOnDelta(t *testing.T) {
	sf := &fakeSurface{
		fresh: true,
		obs:   []Observation{{}, {Reply: "hello"}},
		rich:  "<p><em>hello</em></p>",
	}
	p := runnerProfile()
	p.Timing.PollMillis = 5
	p.Timing.MinWaitSeconds = 0
	p.Timing.SettleSeconds = 0
	var updates []Update
	reply, err := RunTurn(context.Background(), p, quotaMatcher(t), sf, Request{Prompt: "hi"}, func(u Update) {
		updates = append(updates, u)
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.HTML == "" {
		t.Fatal("expected final HTML")
	}
	found := false
	for _, u := range updates {
		if u.Kind == UpdateDelta && strings.Contains(u.HTML, "hello") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected live HTML on delta, updates=%+v", updates)
	}
}

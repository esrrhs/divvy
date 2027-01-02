package backends

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Credit arrival / numeric delta must count as proof; bare claimed-state chips
// and card descriptions that merely say "签到领积分" must not.
func TestCheckinSuccessHintRequiresConfirmationCopy(t *testing.T) {
	re := regexp.MustCompile(CheckinSuccessHint)
	for _, s := range []string{
		"领取成功",
		"领取成功！获得 100 Credits",
		"今日礼包已到账",
		"+100 ✓",
		"积分 +100",
		"签到成功，获得 300 额度",
	} {
		if !re.MatchString(s) {
			t.Errorf("success hint missed %q", s)
		}
	}
	for _, s := range []string{
		"Buddy加油站",
		"每日可领 100 积分，有效期为领取之日 起1个月",
		"Buddy加油站 签到领积分",
		"邀请好友赚积分，最高得3万！",
		"今日已签到",
		"今日已领取",
		"已签到",
		"已领取",
		"明天再来",
		"签到得 400",
	} {
		if re.MatchString(s) {
			t.Errorf("success hint false-matched %q", s)
		}
	}
}

func TestParseCheckinBalance(t *testing.T) {
	got, ok := ParseCheckinBalance(`积分\s*\d+\s*[+＋]\s*([\d,，]+)`, "M Plan 未订阅 积分 0 + 11,000 查看用量")
	if !ok || got != 11000 {
		t.Fatalf("balance = %d,%v want 11000,true", got, ok)
	}
	if _, ok := ParseCheckinBalance("", "积分 +100"); ok {
		t.Fatal("empty pattern must not parse a balance")
	}
	if _, ok := ParseCheckinBalance(`积分\s*([\d,，]+)`, "没有余额字段"); ok {
		t.Fatal("missing balance must not parse")
	}
}

func TestProfileNormalizeDefaults(t *testing.T) {
	p := Profile{Name: "  Qoder "}.Normalize()
	if p.Name != "qoder" {
		t.Fatalf("name = %q", p.Name)
	}
	if p.Kind != "gui" || p.Input.Strategy != "auto" || p.Input.SubmitKeys != "{ENTER}" {
		t.Fatalf("input defaults missing: %+v", p)
	}
	if p.Output.MaxChars != 20000 || p.Timing.PollMillis != 1500 || p.Timing.SettleSeconds != 6 {
		t.Fatalf("timing/output defaults missing: %+v", p)
	}
	if len(p.Quota.Patterns) == 0 || len(p.BusyPatterns) == 0 {
		t.Fatalf("pattern defaults missing")
	}
	if p.Timeout(Request{}) != 30*time.Minute {
		t.Fatalf("default timeout = %v", p.Timeout(Request{}))
	}
}

// Only apps that declare a daily reward are offered to the one-click
// check-in: every driver type supports the flow, so a chat app without a
// reward would otherwise show up as a failure.
func TestDefaultProfilesOnlyEnableCheckinWhereDeclared(t *testing.T) {
	want := map[string]bool{"workbuddy": true, "trae": true, "dumate": true, "minimax": true, "doubao": true}
	for _, p := range DefaultProfiles() {
		if got := CanCheckin(p); got != want[p.Name] {
			t.Fatalf("%s checkin = %v, want %v", p.Name, got, want[p.Name])
		}
	}
}

func TestMiniMaxCheckinPatternAcceptsGroupedReward(t *testing.T) {
	for _, p := range DefaultProfiles() {
		if p.Name != "minimax" {
			continue
		}
		re := regexp.MustCompile(p.Checkin.Pattern)
		for _, label := range []string{"签到得 400", "签到得 1,000", "签到得\n1,000"} {
			if !re.MatchString(label) {
				t.Fatalf("MiniMax check-in pattern does not match %q", label)
			}
		}
		return
	}
	t.Fatal("MiniMax default profile not found")
}

func TestDuMateCheckinWaitsForLateRewardCard(t *testing.T) {
	for _, p := range DefaultProfiles() {
		if p.Name == "dumate" {
			if p.Checkin.WaitSeconds < 90 {
				t.Fatalf("DuMate check-in wait = %ds, want at least 90s", p.Checkin.WaitSeconds)
			}
			return
		}
	}
	t.Fatal("DuMate default profile not found")
}

// 豆包工作's self-drawn window exposes no UIA controls; its built-in profile
// must locate the entry by OCR text instead of a fixed xy coordinate.
func TestDoubaoCheckinUsesVisualTextMatching(t *testing.T) {
	for _, p := range DefaultProfiles() {
		if p.Name != "doubao" {
			continue
		}
		if !p.Checkin.Visual {
			t.Fatal("Doubao check-in must use visual OCR mode")
		}
		if len(p.Checkin.Steps) != 0 {
			t.Fatalf("Doubao check-in still has fixed steps: %v", p.Checkin.Steps)
		}
		re, err := regexp.Compile(p.Checkin.Pattern)
		if err != nil {
			t.Fatalf("Doubao check-in pattern invalid: %v", err)
		}
		for _, label := range []string{"立即签到", "签到"} {
			if !re.MatchString(label) {
				t.Fatalf("Doubao check-in pattern does not match %q", label)
			}
		}
		return
	}
	t.Fatal("Doubao default profile not found")
}

func TestMergeProfilesKeepsBaseDefaults(t *testing.T) {
	base := DefaultProfiles()
	over := []Profile{{Name: "qoder", WindowTitle: `(?i)qoder preview`, Timing: TimingProfile{SettleSeconds: 12}}}
	merged := MergeProfiles(base, over)
	var got Profile
	for _, p := range merged {
		if p.Name == "qoder" {
			got = p
		}
	}
	if got.WindowTitle != `(?i)qoder preview` {
		t.Fatalf("window title = %q", got.WindowTitle)
	}
	if len(got.ProcessNames) == 0 || len(got.Launch) == 0 {
		t.Fatalf("base fields lost: %+v", got)
	}
	if got.Timing.SettleSeconds != 12 {
		t.Fatalf("override timing lost: %+v", got.Timing)
	}
	if got.Input.Strategy != "auto" || got.Output.MaxChars != 20000 {
		t.Fatalf("normalize defaults lost: %+v", got)
	}
}

// A backends.json entry that changes one field must not rewrite the rest: the
// override is raw until it is merged, so an omitted kind keeps the base kind.
// Normalizing first used to fill Kind with "gui" and turn a CDP app into a GUI
// app (which then waited a minute for a window that never came).
func TestMergeProfilesKeepsBaseKindForPartialOverride(t *testing.T) {
	over := []Profile{{Name: "workbuddy", Launch: []string{`C:\tools\WorkBuddy-app.exe`}}}
	merged := MergeProfiles(DefaultProfiles(), over)
	var got Profile
	for _, p := range merged {
		if p.Name == "workbuddy" {
			got = p
		}
	}
	if got.Kind != "cdp" {
		t.Fatalf("kind = %q, want cdp", got.Kind)
	}
	if got.CDP.Port != 9223 || got.CDP.Composer == "" {
		t.Fatalf("cdp profile lost: %+v", got.CDP)
	}
	if len(got.Launch) != 1 || got.Launch[0] != `C:\tools\WorkBuddy-app.exe` {
		t.Fatalf("launch override lost: %v", got.Launch)
	}
	if got.Checkin.WaitSeconds <= 0 || got.Checkin.Pattern == "" || !got.Checkin.Carousel {
		t.Fatalf("checkin profile lost: %+v", got.Checkin)
	}
}

func TestLoadProfilesFileAndRegistry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "backends.json")
	body := `{"backends":{"myapp":{"kind":"fake","process_names":["MyApp"],"window_title":"(?i)my app"},"qoder":{"window_title":"(?i)qoder beta"}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	profiles, err := LoadProfilesFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 {
		t.Fatalf("profiles = %d", len(profiles))
	}
	merged := MergeProfiles(DefaultProfiles(), profiles)
	reg := NewRegistry(merged, map[string]Factory{
		"fake": func(p Profile) (Driver, error) { return NewScripted(p.Name), nil },
		"gui":  func(p Profile) (Driver, error) { return NewScripted(p.Name), nil },
	})
	names := reg.Names()
	if !contains(names, "myapp") || !contains(names, "qoder") || !contains(names, "workbuddy") {
		t.Fatalf("names = %v", names)
	}
	infos := reg.List(context.Background())
	var sawMyApp bool
	for _, info := range infos {
		if info.Name == "myapp" && info.Available {
			sawMyApp = true
		}
		if info.Name == "native" {
			t.Fatal("the native executor must not be registered anymore")
		}
	}
	if !sawMyApp {
		t.Fatalf("list = %+v", infos)
	}
	if len(infos) != len(names) {
		t.Fatalf("list/names mismatch: %d vs %d", len(infos), len(names))
	}
	if _, err := reg.Driver("myapp"); err != nil {
		t.Fatalf("driver: %v", err)
	}
}

func TestRegistryWithoutFactoryIsUnavailable(t *testing.T) {
	reg := NewRegistry([]Profile{{Name: "x", Kind: "nope"}}, nil)
	_, err := reg.Driver("x")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	infos := reg.List(context.Background())
	for _, info := range infos {
		if info.Name == "x" && info.Available {
			t.Fatal("backend without factory reported available")
		}
	}
}

func TestHandoffAndCompose(t *testing.T) {
	brief := BuildHandoff("workbuddy", "qoder", "/ws", "1. 用户要求加 /health", "改动 2 个文件", "/data/handoffs/conv_1.md")
	for _, want := range []string{"workbuddy", "qoder", "/ws", "/health", "工作区里的文件才是事实来源", "完整上层对话记录", "/data/handoffs/conv_1.md"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("handoff missing %q:\n%s", want, brief)
		}
	}
	got := ComposePrompt(brief, "继续把测试补上")
	if !strings.HasPrefix(got, "【divvy 会话接管说明】") || !strings.Contains(got, "本轮请求：\n继续把测试补上") {
		t.Fatalf("compose = %q", got)
	}
	if ComposePrompt("", "x") != "x" || ComposePrompt("h", "") != "h" {
		t.Fatal("compose empty handling")
	}
}

func TestScriptedDriverQuotaAndRequests(t *testing.T) {
	s := NewScripted("fake", ScriptedTurn{Err: ErrQuotaExceeded}, ScriptedTurn{Reply: "done"})
	if _, err := s.Turn(context.Background(), Request{Prompt: "one"}, nil); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("err = %v", err)
	}
	reply, err := s.Turn(context.Background(), Request{Prompt: "two"}, nil)
	if err != nil || reply.Text != "done" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	reqs := s.Requests()
	if len(reqs) != 2 || reqs[0].Prompt != "one" || reqs[1].Prompt != "two" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestAppendNote(t *testing.T) {
	cases := []struct{ note, extra, want string }{
		{"已点击签到", "", "已点击签到"},
		{"", "应用未能关闭：超时", "应用未能关闭：超时"},
		{"已点击签到", "应用未能关闭：超时", "已点击签到；应用未能关闭：超时"},
		{"", "  ", ""},
	}
	for _, c := range cases {
		if got := AppendNote(c.note, c.extra); got != c.want {
			t.Fatalf("AppendNote(%q, %q) = %q, want %q", c.note, c.extra, got, c.want)
		}
	}
}

// Package backends treats other coding-agent applications (WorkBuddy, Qoder,
// Trae, …) as replaceable execution backends. divvy owns the upper
// conversation and drives an app window directly — it never rev-proxies the
// app's API — so switching to another app mid-conversation is a matter of
// handing over a compact brief instead of losing the thread.
package backends

import (
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
)

// The upper layer consumes these through pkg/agent; the aliases keep the
// adapter/driver code and existing tests on the same concrete types.
var (
	ErrQuotaExceeded = agent.ErrQuotaExceeded
	ErrUnavailable   = agent.ErrUnavailable
	ErrTimeout       = agent.ErrTimeout
	ErrBusy          = agent.ErrBusy
)

type Request = agent.Request
type Update = agent.Update
type Reply = agent.Reply
type Driver = agent.Executor
type Info = agent.Info

// Checkin types stay aliased so drivers implement the same optional
// capability the server detects through pkg/agent.
type (
	CheckinRequest = agent.CheckinRequest
	CheckinResult  = agent.CheckinResult
	Checkiner      = agent.Checkiner
)

const (
	UpdateStage = agent.UpdateStage
	UpdateDelta = agent.UpdateDelta
)

// Profile is the persisted description of one backend app. It is data, not
// code, so users can add or tune apps without rebuilding divvy.
type Profile struct {
	Name string `json:"name"`
	// Kind selects the driver implementation. Built-ins use "gui"; a profile
	// can name another registered factory kind.
	Kind         string   `json:"kind"`
	ProcessNames []string `json:"process_names,omitempty"`
	// WindowTitle is a Go regular expression matched against window titles
	// (case-insensitive when the pattern itself is).
	WindowTitle string `json:"window_title,omitempty"`
	// Launch lists candidate executables; the first existing path is started
	// when no matching window is found. %VAR% is expanded.
	Launch []string `json:"launch,omitempty"`
	// LaunchArgs are appended when starting a Launch executable (e.g.
	// --remote-debugging-port=9223 for the CDP driver).
	LaunchArgs []string `json:"launch_args,omitempty"`
	// CDP configures the Chrome DevTools Protocol driver (Electron/CEF apps
	// whose accessibility tree is not exposed to UI Automation).
	CDP CDPProfile `json:"cdp,omitempty"`
	// AlwaysHandoff prepends the handoff brief on every turn. Use it for apps
	// that frequently lose their thread; the cost is a longer prompt.
	AlwaysHandoff bool `json:"always_handoff,omitempty"`
	// BusyPatterns are matched against visible button names; a match means
	// the app is still generating, so the driver keeps waiting even after
	// the text has been stable for the settle window.
	BusyPatterns []string `json:"busy_patterns,omitempty"`
	// Setup configures GUI-driver session prep (new task / workspace /
	// full-access). CDP apps keep setup under CDP.Setup; text fields here
	// are UIA name regular expressions, not CSS selectors.
	Setup *SetupProfile `json:"setup,omitempty"`

	Input  InputProfile  `json:"input"`
	Output OutputProfile `json:"output"`
	Timing TimingProfile `json:"timing"`
	Quota  QuotaProfile  `json:"quota"`
	// Checkin configures the one-click daily check-in flow.
	Checkin CheckinProfile `json:"checkin,omitempty"`
}

// CDPProfile configures the Chrome DevTools Protocol driver.
type CDPProfile struct {
	// Port is the app's devtools port (launched with
	// --remote-debugging-port=<port>).
	Port int `json:"port,omitempty"`
	// Composer is a CSS selector for the input. Default:
	// [contenteditable="true"], textarea
	Composer string `json:"composer,omitempty"`
	// SendButton is a CSS selector for the send button.
	// Default: button[aria-label="发送"], button[aria-label="Send"], button[type="submit"]
	SendButton string `json:"send_button,omitempty"`
	// Assistant is a CSS selector for assistant message content. When empty,
	// the driver diffs the whole page text instead.
	Assistant string `json:"assistant,omitempty"`
	// EditorInput inserts via the app's Slate/React editor instance instead
	// of Input.insertText. Use it for Slate composers that reject synthetic
	// DOM/clipboard input while the window is backgrounded or an IME is active.
	EditorInput bool `json:"editor_input,omitempty"`
	// ReplaceDraft makes the driver select the composer's existing content
	// before inserting, instead of refusing to type over it. Use it for apps
	// that prefill the composer with a suggested prompt.
	ReplaceDraft bool `json:"replace_draft,omitempty"`
	// SubmitKey is a key dispatched to submit when SendButton is empty
	// (e.g. "Enter" for apps whose composer sends on Enter).
	SubmitKey string `json:"submit_key,omitempty"`
	// TargetURL is a regex matched against devtools page URLs. Use it when the
	// app exposes helper pages (floating buttons) whose titles/URLs also match
	// the app name, or when the page title changes per task.
	TargetURL string `json:"target_url,omitempty"`
	// NewChatButton is a CSS selector clicked when the composer is not visible
	// after Open (apps that show a task list first).
	NewChatButton string `json:"new_chat_button,omitempty"`
	// RestartIfRunning restarts a running app with the configured debug
	// arguments when its devtools port is missing (Electron single-instance
	// would otherwise ignore --remote-debugging-port).
	RestartIfRunning bool `json:"restart_if_running,omitempty"`
	// Setup configures the app task before the first prompt: new task,
	// workspace folder, and full-access permission.
	Setup *SetupProfile `json:"setup,omitempty"`
	// ReplyRoot is a CSS selector for the whole assistant message. When set,
	// Assistant text is joined from all matching content blocks inside the
	// newest root instead of taking only the last block.
	ReplyRoot string `json:"reply_root,omitempty"`
	// ReplyWidget is a CSS selector for rendered widgets inside ReplyRoot
	// (for example a Mermaid iframe). Each widget is captured as an image and
	// inlined into the rich reply HTML.
	ReplyWidget string `json:"reply_widget,omitempty"`
}

// SetupProfile describes how to start a clean app task for a conversation
// and put it in the right folder with full access. For CDP apps, button
// fields may be CSS selectors; for GUI/UIA apps, text fields are regular
// expressions matched against visible control names.
type SetupProfile struct {
	NewTaskButton        string `json:"new_task_button,omitempty"`
	NewTaskText          string `json:"new_task_text,omitempty"`
	WorkspaceButton      string `json:"workspace_button,omitempty"`
	WorkspaceButtonText  string `json:"workspace_button_text,omitempty"`
	WorkspaceOption      string `json:"workspace_option,omitempty"`
	WorkspaceInput       string `json:"workspace_input,omitempty"`
	WorkspacePickButton  string `json:"workspace_pick_button,omitempty"`
	WorkspaceConfirm     string `json:"workspace_confirm,omitempty"`
	WorkspaceTrust       string `json:"workspace_trust,omitempty"`
	PermissionButton     string `json:"permission_button,omitempty"`
	PermissionButtonText string `json:"permission_button_text,omitempty"`
	PermissionFull       string `json:"permission_full,omitempty"`
}

// InputProfile controls how the prompt is delivered.
type InputProfile struct {
	// Strategy is "auto" (UI Automation: focus the first editable control),
	// "automation_id" (focus by AutomationId), or "click" (click window
	// coordinates, then paste).
	Strategy string `json:"strategy,omitempty"`
	// AutomationID and NameRegex narrow the editable control for "auto" /
	// "automation_id".
	AutomationID string `json:"automation_id,omitempty"`
	NameRegex    string `json:"name_regex,omitempty"`
	// ClickX/ClickY are fractions of the window (0..1) used by "click" or as
	// a fallback when no editable control is found.
	ClickX float64 `json:"click_x,omitempty"`
	ClickY float64 `json:"click_y,omitempty"`
	// SubmitKeys is sent after the paste. Default "{ENTER}".
	SubmitKeys string `json:"submit_keys,omitempty"`
	// SendButton is a regex matching the app's send/submit button. When it
	// matches, divvy invokes that button through UI Automation instead of
	// pressing Enter, so the app does not need to own the keyboard focus.
	SendButton string `json:"send_button,omitempty"`
}

// OutputProfile controls how assistant text is read back.
type OutputProfile struct {
	// Strategy is "uia_text" (default): the UI Automation text tree.
	Strategy string `json:"strategy,omitempty"`
	// MaxChars bounds the reply kept in the upper transcript.
	MaxChars int `json:"max_chars,omitempty"`
}

// TimingProfile controls polling and settling.
type TimingProfile struct {
	PollMillis     int `json:"poll_millis,omitempty"`
	SettleSeconds  int `json:"settle_seconds,omitempty"`
	MinWaitSeconds int `json:"min_wait_seconds,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// LaunchWaitSeconds bounds waiting for a launched app's window.
	LaunchWaitSeconds int `json:"launch_wait_seconds,omitempty"`
}

// QuotaProfile carries the patterns that mean "this plan is exhausted".
type QuotaProfile struct {
	Patterns []string `json:"patterns,omitempty"`
}

// CheckinProfile configures the optional daily check-in step: the app is
// opened, a visible check-in control (if any) is clicked, and the app is
// closed again. Apps that are already running are never closed.
type CheckinProfile struct {
	// Pattern matches the visible check-in control's whole label. The
	// default covers the common 签到/打卡/领取 labels plus English variants.
	Pattern string `json:"pattern,omitempty"`
	// HoldSeconds keeps the app open after it becomes ready so the app can
	// record the check-in before it is closed.
	HoldSeconds int `json:"hold_seconds,omitempty"`
	// ClickWaitSeconds bounds polling for the check-in control. Some apps
	// show their daily-reward bubble a minute or more after launch.
	ClickWaitSeconds int `json:"click_wait_seconds,omitempty"`
	// Entrance optionally matches a control that opens the check-in surface
	// (a sidebar card or account-menu item). When set, the driver clicks it
	// first and then looks for Pattern inside what opens.
	Entrance string `json:"entrance,omitempty"`
	// EntranceSelector is a CSS selector clicked before Entrance, for entry
	// controls whose label is user-specific (e.g. an account/avatar button).
	// CDP driver only.
	EntranceSelector string `json:"entrance_selector,omitempty"`
}

// AppendNote joins a check-in note with a follow-up warning (for example an
// app that stayed open after the check-in already happened) so the run is not
// reported as a failed check-in.
func AppendNote(note, extra string) string {
	note = strings.TrimSpace(note)
	extra = strings.TrimSpace(extra)
	switch {
	case extra == "":
		return note
	case note == "":
		return extra
	default:
		return note + "；" + extra
	}
}

// Normalize fills defaults so partially written user configs work. It also
// lower-cases the backend name.
func (p Profile) Normalize() Profile {
	p.Name = strings.ToLower(strings.TrimSpace(p.Name))
	if p.Kind == "" {
		p.Kind = "gui"
	}
	p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
	if p.Input.Strategy == "" {
		p.Input.Strategy = "auto"
	}
	if p.Input.SubmitKeys == "" {
		p.Input.SubmitKeys = "{ENTER}"
	}
	if p.Input.SendButton == "" {
		p.Input.SendButton = defaultSendButtonPattern()
	}
	if p.Input.ClickX < 0 {
		p.Input.ClickX = 0
	}
	if p.Input.ClickY < 0 {
		p.Input.ClickY = 0
	}
	if p.Output.Strategy == "" {
		p.Output.Strategy = "uia_text"
	}
	if p.Output.MaxChars <= 0 {
		p.Output.MaxChars = 20000
	}
	if p.Timing.PollMillis <= 0 {
		p.Timing.PollMillis = 1500
	}
	if p.Timing.SettleSeconds <= 0 {
		p.Timing.SettleSeconds = 6
	}
	if p.Timing.MinWaitSeconds <= 0 {
		p.Timing.MinWaitSeconds = 3
	}
	if p.Timing.TimeoutSeconds <= 0 {
		p.Timing.TimeoutSeconds = 1800
	}
	if p.Timing.LaunchWaitSeconds <= 0 {
		p.Timing.LaunchWaitSeconds = 30
	}
	if len(p.Quota.Patterns) == 0 {
		p.Quota.Patterns = defaultQuotaPatterns()
	}
	if len(p.BusyPatterns) == 0 {
		p.BusyPatterns = defaultBusyPatterns()
	}
	if strings.TrimSpace(p.Checkin.Pattern) == "" {
		p.Checkin.Pattern = defaultCheckinPattern()
	}
	if p.Checkin.HoldSeconds <= 0 {
		p.Checkin.HoldSeconds = 4
	}
	if p.Checkin.ClickWaitSeconds <= 0 {
		p.Checkin.ClickWaitSeconds = 8
	}
	if p.Kind == "cdp" {
		if p.CDP.Composer == "" {
			p.CDP.Composer = `[contenteditable="true"], textarea`
		}
		if p.CDP.SendButton == "" && p.CDP.SubmitKey == "" {
			p.CDP.SendButton = `button[aria-label="发送"], button[aria-label="Send"], button[type="submit"]`
		}
	}
	return p
}

func defaultBusyPatterns() []string {
	return []string{
		`(?i)^(stop|cancel|stop generating|cancel generation)$`,
		`^(停止|中止|取消|停止生成|停止回答)$`,
	}
}

func defaultSendButtonPattern() string {
	return `(?i)^(send|submit|send message|发送|发送消息|提交|提交消息)$`
}

// defaultCheckinPattern is a Go/JS-compatible alternation: the CDP driver
// feeds it to JavaScript's RegExp, which does not support inline (?i), so
// English alternatives spell out their own case classes.
func defaultCheckinPattern() string {
	return `^(每日签到|一键签到|立即签到|去签到|签到|打卡|领取今日|领取奖励|每日福利|[Cc]heck[ ._-]?[Ii]n|[Dd]aily[ ._-]?[Cc]heck[ ._-]?[Ii]n|[Cc]laim( [Rr]eward)?)$`
}

func defaultQuotaPatterns() []string {
	return []string{
		`(?i)额度.{0,12}(用完|不足|耗尽|上限)`,
		`(?i)(usage|message|request)\s*limit`,
		`(?i)quota.{0,20}(exceed|exhaust|limit|reached)`,
		`(?i)out of (quota|credits)`,
		`(?i)(credit|balance).{0,20}(insufficient|exhausted|used up)`,
		`(?i)rate limit.{0,20}(reached|exceeded)`,
		`(?i)(已达|达到).{0,8}(上限|限额)`,
		`(?i)please (upgrade|renew).{0,20}(plan|subscription)`,
	}
}

// Timeout returns the turn budget from request or profile.
func (p Profile) Timeout(req Request) time.Duration {
	if req.Timeout > 0 {
		return req.Timeout
	}
	return time.Duration(p.Timing.TimeoutSeconds) * time.Second
}

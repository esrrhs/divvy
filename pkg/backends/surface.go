package backends

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Observation is one reading of the app after (or before) a turn is sent.
type Observation struct {
	// Reply is the newest assistant content observed for this turn. Surfaces
	// must strip the user's prompt echo; the runner caps the length.
	Reply string
	// Busy reports that the app is still generating.
	Busy bool
	// Chrome is UI chrome text (window title, buttons, aria labels) used only
	// for quota detection.
	Chrome string
}

// Surface is the platform operation layer. A new agent platform only has to
// implement these actions; prompt/handoff composition, polling, settling,
// live updates, quota failover and length caps are shared by RunTurn.
//
// Contract:
//   - Open launches/connects/focuses the app and returns when it can accept
//     input. Errors are wrapped as ErrUnavailable.
//   - Begin captures the baseline for this turn and reports whether the app
//     has no live thread (so the handoff should be prepended). The returned
//     Observation.Reply is ignored; Busy/Chrome describe the pre-send state.
//   - Draft returns unsent composer text ("" when the platform cannot read
//     it). A non-empty draft makes RunTurn refuse to type.
//   - Write puts the prompt into the composer WITHOUT submitting it.
//   - Submit sends it. Returning false means "UI not ready yet"; RunTurn
//     retries briefly. Platforms that cannot separate write/submit may submit
//     in Write and return true from Submit.
//   - Observe reports the newest assistant text for this turn, whether the
//     app is still generating, and UI chrome for quota checks.
//   - Close releases per-turn resources (connections, handles).
type Surface interface {
	Open(ctx context.Context) error
	Begin(ctx context.Context) (fresh bool, initial Observation, err error)
	Draft(ctx context.Context) (string, error)
	Write(ctx context.Context, text string) error
	Submit(ctx context.Context) (bool, error)
	Observe(ctx context.Context) (Observation, error)
	Close() error
}

// RichRenderer is an optional Surface capability. When implemented, RunTurn
// asks for an HTML rendering of the completed reply (headings, tables,
// images and captured widgets). Text remains authoritative for handoff and
// fallback rendering.
type RichRenderer interface {
	RichHTML(ctx context.Context) (string, error)
}

// SessionSetup is an optional Surface capability. RunTurn calls it after
// Open and before the baseline: the driver may start a new app task, open
// the conversation's folder, and enforce full-access permissions.
type SessionSetup interface {
	Setup(ctx context.Context, req Request) error
}

// Matcher is a compiled set of regular expressions.
type Matcher struct {
	res []*regexp.Regexp
}

// NewMatcher compiles patterns; invalid patterns are an error. Patterns are
// compiled in multiline mode so ^/$ also anchor on individual lines: chrome
// text is a newline-joined list of button labels, and drivers match patterns
// like ^停止$ against that list.
func NewMatcher(patterns []string) (*Matcher, error) {
	m := &Matcher{}
	for _, pat := range patterns {
		re, err := regexp.Compile("(?m)" + pat)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", pat, err)
		}
		m.res = append(m.res, re)
	}
	return m, nil
}

// Match reports whether any pattern matches text.
func (m *Matcher) Match(text string) bool {
	if m == nil || text == "" {
		return false
	}
	for _, re := range m.res {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// readFailureGrace bounds how long one turn keeps polling a window it cannot
// read. A slow app (a long streaming answer) can block the surface read for
// minutes while it is still working, so a few failed polls must not end the
// turn: the upper layer treats ErrUnavailable as "replay this turn on another
// app", which abandons the answer that is still being generated.
const readFailureGrace = 5 * time.Minute

// RunTurn is the shared turn policy: handoff composition, write/submit,
// polling, settling, live updates, quota detection and truncation.
func RunTurn(ctx context.Context, p Profile, quota *Matcher, s Surface, req Request, onUpdate func(Update)) (Reply, error) {
	reply := Reply{Backend: p.Name}
	log := req.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	started := time.Now()
	log.Info("turn start",
		"profile", p.Name, "workdir", req.WorkDir,
		"prompt_len", len(req.Prompt), "handoff_len", len(req.Handoff), "force_handoff", req.ForceHandoff)
	if err := CheckDesktopAccess(); err != nil {
		log.Error("turn desktop inaccessible", "error", err)
		return reply, err
	}
	if err := s.Open(ctx); err != nil {
		log.Error("turn open failed", "error", err)
		return reply, asUnavailable(err)
	}
	log.Debug("turn open ok")
	defer func() { _ = s.Close() }()

	if su, ok := s.(SessionSetup); ok {
		if err := su.Setup(ctx, req); err != nil {
			log.Error("turn setup failed", "error", err)
			return reply, asUnavailable(fmt.Errorf("准备 %s 会话失败：%w", p.Name, err))
		}
		log.Debug("turn setup ok")
	}

	fresh, initial, err := s.Begin(ctx)
	if err != nil {
		log.Error("turn begin failed", "error", err)
		return reply, asUnavailable(fmt.Errorf("读取 %s 窗口失败：%w", p.Name, err))
	}
	log.Debug("turn begin", "fresh", fresh, "busy", initial.Busy, "chrome_len", len(initial.Chrome))
	if quota.Match(initial.Chrome) {
		log.Warn("turn quota before send")
		return reply, fmt.Errorf("%w：%s 在发送前就显示额度/套餐已用尽", ErrQuotaExceeded, p.Name)
	}
	if initial.Busy {
		log.Warn("turn busy before send")
		return reply, fmt.Errorf("%w：%s 仍在生成上一轮，等它结束（或中止）后再发送", ErrBusy, p.Name)
	}

	prompt := strings.TrimSpace(req.Prompt)
	if (fresh || req.ForceHandoff) && strings.TrimSpace(req.Handoff) != "" {
		prompt = ComposePrompt(req.Handoff, prompt)
	}
	if prompt == "" {
		return reply, errors.New("empty prompt")
	}
	if draft, derr := s.Draft(ctx); derr == nil && strings.TrimSpace(draft) != "" {
		log.Warn("turn refused draft", "draft_len", len(draft))
		return reply, fmt.Errorf("%w：%s 的输入框已有未发送内容，请先清空（避免把两段内容拼在一起）", ErrBusy, p.Name)
	}
	if onUpdate != nil {
		onUpdate(Update{Kind: UpdateStage, Text: "正在把本轮请求输入 " + p.Name + "…"})
	}
	log.Debug("turn write", "prompt_len", len(prompt), "used_handoff", prompt != strings.TrimSpace(req.Prompt))
	if err := s.Write(ctx, prompt); err != nil {
		log.Error("turn write failed", "error", err)
		return reply, asUnavailable(fmt.Errorf("向 %s 输入失败：%w", p.Name, err))
	}
	sent := false
	for attempt := 0; attempt < 20 && !sent; attempt++ {
		ok, serr := s.Submit(ctx)
		if serr != nil {
			log.Error("turn submit failed", "error", serr)
			return reply, asUnavailable(fmt.Errorf("提交 %s 失败：%w", p.Name, serr))
		}
		if ok {
			sent = true
			break
		}
		select {
		case <-ctx.Done():
			return reply, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if !sent {
		return reply, fmt.Errorf("%w：找不到 %s 的发送按钮", ErrUnavailable, p.Name)
	}
	reply.FreshThread = fresh && strings.TrimSpace(req.Handoff) != ""

	timeout := p.Timeout(req)
	deadline := time.Now().Add(timeout)
	poll := time.Duration(p.Timing.PollMillis) * time.Millisecond
	settle := time.Duration(p.Timing.SettleSeconds) * time.Second
	minWait := time.Duration(p.Timing.MinWaitSeconds) * time.Second
	sentAt := time.Now()
	lastChange := sentAt
	best := ""
	newSeen := false
	var lastReadErr error
	var failingSince time.Time

	for {
		if time.Now().After(deadline) {
			reply.Text = capReply(p, best)
			log.Error("turn timeout", "timeout", timeout.String(), "reply_len", len(reply.Text), "read_error", lastReadErr)
			msg := fmt.Sprintf("%s 在 %s 内没有结束", p.Name, timeout)
			if lastReadErr != nil {
				msg += fmt.Sprintf("，且最近一直读不到它的窗口（%v）", lastReadErr)
			}
			return reply, fmt.Errorf("%w：%s；最后观察到的输出：%s", ErrTimeout, msg, Summarize(reply.Text, 300))
		}
		if !failingSince.IsZero() && time.Since(failingSince) >= readFailureGrace {
			reply.Text = capReply(p, best)
			log.Error("turn reads blocked", "grace", readFailureGrace.String(), "error", lastReadErr)
			// ErrTimeout, not ErrUnavailable: the app may still be generating,
			// and "unavailable" makes the upper layer replay the turn on
			// another app while this one keeps working.
			return reply, fmt.Errorf("%w：连续 %s 读不到 %s 的窗口（%v）；应用可能仍在生成，可稍后重新追问", ErrTimeout, readFailureGrace, p.Name, lastReadErr)
		}
		select {
		case <-ctx.Done():
			reply.Text = capReply(p, best)
			log.Warn("turn aborted", "reply_len", len(reply.Text))
			return reply, ctx.Err()
		case <-time.After(poll):
		}

		obs, oerr := s.Observe(ctx)
		if oerr != nil {
			// A busy renderer can miss a read for a stretch while it is still
			// generating. Retry until the turn budget (or the read grace)
			// expires and restart the settle window afterwards, so a stale
			// reading cannot be mistaken for a finished answer.
			if failingSince.IsZero() {
				failingSince = time.Now()
				log.Warn("turn read failed; retrying", "error", oerr)
				if onUpdate != nil {
					onUpdate(Update{Kind: UpdateStage, Text: "暂时读不到 " + p.Name + " 的窗口，正在重试…"})
				}
			} else {
				log.Debug("turn read still failing", "error", oerr)
			}
			lastReadErr = oerr
			lastChange = time.Now()
			continue
		}
		if !failingSince.IsZero() {
			log.Info("turn read recovered", "after", time.Since(failingSince).String())
			failingSince = time.Time{}
			lastReadErr = nil
			lastChange = time.Now()
			if onUpdate != nil {
				onUpdate(Update{Kind: UpdateStage, Text: "已恢复读取 " + p.Name + " 的窗口，继续等待回复…"})
			}
		}
		if quota.Match(obs.Reply + "\n" + obs.Chrome) {
			reply.Text = capReply(p, best)
			return reply, fmt.Errorf("%w：%s 报告额度/套餐已用尽", ErrQuotaExceeded, p.Name)
		}
		if strings.TrimSpace(obs.Reply) != "" {
			newSeen = true
			if obs.Reply != best {
				best = obs.Reply
				lastChange = time.Now()
				if onUpdate != nil {
					u := Update{Kind: UpdateDelta, Text: capReply(p, best)}
					if rr, ok := s.(RichRenderer); ok {
						hctx, hcancel := context.WithTimeout(ctx, 1500*time.Millisecond)
						html, herr := rr.RichHTML(hctx)
						hcancel()
						if herr == nil {
							u.HTML = capHTML(html)
						}
					}
					onUpdate(u)
				}
			}
		}
		if time.Since(sentAt) < minWait {
			lastChange = time.Now()
			continue
		}
		if time.Since(lastChange) < settle {
			continue
		}
		if obs.Busy {
			lastChange = time.Now()
			continue
		}
		if !newSeen || strings.TrimSpace(best) == "" {
			continue
		}
		reply.Text = capReply(p, best)
		log.Info("turn done", "reply_len", len(reply.Text), "elapsed_ms", time.Since(started).Milliseconds())
		if rr, ok := s.(RichRenderer); ok && strings.TrimSpace(best) != "" {
			hctx, hcancel := context.WithTimeout(ctx, 6*time.Second)
			html, herr := rr.RichHTML(hctx)
			hcancel()
			if herr == nil {
				reply.HTML = capHTML(html)
			}
		}
		return reply, nil
	}
}

func asUnavailable(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

func capReply(p Profile, text string) string {
	text = strings.TrimSpace(text)
	max := p.Output.MaxChars
	if max <= 0 || len(text) <= max {
		return text
	}
	cut := len(text) - max
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return "…（前文已截断）\n" + text[cut:]
}

const maxHTMLBytes = 2 << 20

func capHTML(html string) string {
	html = strings.TrimSpace(html)
	if html == "" || len(html) > maxHTMLBytes {
		return ""
	}
	return html
}

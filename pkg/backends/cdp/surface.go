package cdp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// cdpSurface maps the page actions onto backends.Surface: connect/open,
// baseline, composer, send button and assistant messages. Turn policy lives
// in backends.RunTurn.
type cdpSurface struct {
	driver   *Driver
	pg       page
	targetID string

	bodyMode          bool
	baselineAssistant assistantSnap
	baselineBody      string
	prompt            string
}

func (s *cdpSurface) Open(ctx context.Context) error {
	pg, targetID, err := s.driver.connect(ctx)
	if err != nil {
		return err
	}
	s.pg, s.targetID = pg, targetID
	if ready, _ := pg.ComposerReady(ctx); !ready && strings.TrimSpace(s.driver.profile.CDP.NewChatButton) != "" {
		_, _ = pg.Click(ctx, s.driver.profile.CDP.NewChatButton)
	}
	if err := s.driver.waitComposer(ctx, pg); err != nil {
		_ = pg.Close()
		return err
	}
	return nil
}

func (s *cdpSurface) Begin(ctx context.Context) (bool, backends.Observation, error) {
	s.bodyMode = strings.TrimSpace(s.driver.profile.CDP.Assistant) == ""
	if s.bodyMode {
		body, err := s.pg.Body(ctx)
		if err != nil {
			return false, backends.Observation{}, err
		}
		s.baselineBody = body
	} else {
		snap, err := s.pg.Assistant(ctx)
		if err != nil {
			return false, backends.Observation{}, err
		}
		s.baselineAssistant = snap
	}
	chrome, err := s.pg.Chrome(ctx)
	if err != nil {
		return false, backends.Observation{}, err
	}
	buttons := strings.Join(chrome.Buttons, "\n")
	fresh := s.driver.threadKey == "" || s.driver.threadKey != s.targetID
	return fresh, backends.Observation{
		Busy:   s.driver.busy.Match(buttons),
		Chrome: buttons,
	}, nil
}

func (s *cdpSurface) Draft(ctx context.Context) (string, error) {
	if s.driver.profile.CDP.ReplaceDraft {
		return "", nil
	}
	return s.pg.ComposerText(ctx)
}

func (s *cdpSurface) Write(ctx context.Context, text string) error {
	s.prompt = text
	if s.driver.profile.CDP.ReplaceDraft {
		if err := s.pg.SelectAllComposer(ctx); err != nil {
			return fmt.Errorf("找不到输入框：%w", err)
		}
	} else if err := s.pg.FocusComposer(ctx); err != nil {
		return fmt.Errorf("找不到输入框：%w", err)
	}
	if err := s.pg.InsertText(ctx, text); err != nil {
		return err
	}
	probe := []rune(text)
	if len(probe) > 16 {
		probe = probe[:16]
	}
	needle := string(probe)
	got, ok, err := s.waitComposerText(ctx, needle)
	if err != nil {
		return err
	}
	if !ok {
		// ProseMirror/Tiptap editors (MiniMax) can drop the first synthetic
		// insertion while the editor is still mounting. Replace once and
		// wait again instead of failing a turn that would have worked.
		if err := s.pg.SelectAllComposer(ctx); err != nil {
			return fmt.Errorf("输入框没有接受文本（当前内容：%q）", excerpt(got, 80))
		}
		if err := s.pg.InsertText(ctx, text); err != nil {
			return err
		}
		got, ok, err = s.waitComposerText(ctx, needle)
		if err != nil {
			return err
		}
	}
	if !ok {
		return fmt.Errorf("输入框没有接受文本（当前内容：%q）", excerpt(got, 80))
	}
	return nil
}

// waitComposerText waits for the editor to apply an insertion. Chromium
// contenteditable widgets update their DOM asynchronously after
// Input.insertText, so an immediate read can race the editor's own state.
func (s *cdpSurface) waitComposerText(ctx context.Context, needle string) (string, bool, error) {
	var got string
	for attempt := 0; attempt < 20; attempt++ {
		text, err := s.pg.ComposerText(ctx)
		if err != nil {
			return got, false, err
		}
		got = text
		if strings.Contains(text, needle) {
			return text, true, nil
		}
		select {
		case <-ctx.Done():
			return got, false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return got, false, nil
}

func excerpt(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

func (s *cdpSurface) Submit(ctx context.Context) (bool, error) {
	if strings.TrimSpace(s.driver.profile.CDP.SendButton) != "" {
		ok, err := s.pg.ClickSend(ctx)
		if err == nil && ok {
			s.driver.threadKey = s.targetID
		}
		return ok, err
	}
	key := strings.TrimSpace(s.driver.profile.CDP.SubmitKey)
	if key == "" {
		key = "Enter"
	}
	if err := s.pg.PressKey(ctx, key); err != nil {
		return false, err
	}
	s.driver.threadKey = s.targetID
	return true, nil
}

func (s *cdpSurface) Observe(ctx context.Context) (backends.Observation, error) {
	reply := ""
	if s.bodyMode {
		body, err := s.pg.Body(ctx)
		if err != nil {
			return backends.Observation{}, err
		}
		reply = stripEcho(extractDelta(s.baselineBody, body), s.prompt)
	} else {
		snap, err := s.pg.Assistant(ctx)
		if err != nil {
			return backends.Observation{}, err
		}
		if snap.Count > s.baselineAssistant.Count || (snap.Last != "" && snap.Last != s.baselineAssistant.Last) {
			reply = snap.Last
		}
	}
	chrome, err := s.pg.Chrome(ctx)
	if err != nil {
		return backends.Observation{}, err
	}
	buttons := strings.Join(chrome.Buttons, "\n")
	return backends.Observation{
		Reply:  strings.TrimSpace(reply),
		Busy:   s.driver.busy.Match(buttons),
		Chrome: buttons,
	}, nil
}

// RichHTML implements backends.RichRenderer for profiles that declare a
// ReplyRoot. Widgets (Mermaid diagrams and similar iframes) are captured as
// images and inlined.
func (s *cdpSurface) RichHTML(ctx context.Context) (string, error) {
	cfg := s.driver.profile.CDP
	if strings.TrimSpace(cfg.ReplyRoot) == "" {
		return "", nil
	}
	return s.pg.RichReply(ctx, cfg.ReplyRoot, cfg.ReplyWidget)
}

func (s *cdpSurface) Close() error {
	if s.pg == nil {
		return nil
	}
	return s.pg.Close()
}

func stripEcho(delta, prompt string) string {
	delta = strings.TrimSpace(delta)
	prompt = strings.TrimSpace(prompt)
	if prompt != "" && strings.HasPrefix(delta, prompt) {
		return strings.TrimSpace(delta[len(prompt):])
	}
	return delta
}

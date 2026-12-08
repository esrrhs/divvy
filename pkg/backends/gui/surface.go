package gui

import (
	"context"
	"strings"

	"github.com/esrrhs/divvy/pkg/backends"
)

// guiSurface adapts the UI Automation window to the shared turn runner: the
// actions are find window / read snapshot / type / submit, while handoff,
// polling, settling, quota and truncation live in backends.RunTurn.
type guiSurface struct {
	driver   *Driver
	win      Window
	key      string
	baseline string
	prompt   string
}

func (s *guiSurface) Open(ctx context.Context) error {
	win, err := s.driver.ensureWindow(ctx)
	if err != nil {
		return err
	}
	if win.Minimized {
		if rerr := s.driver.auto.Restore(ctx, win.Hwnd); rerr != nil {
			return rerr
		}
		if refreshed, ok := s.driver.findWindow(ctx); ok {
			win = refreshed
		}
		if win.Minimized {
			return backends.MinimizedWindowError(s.driver.profile.Name)
		}
	}
	s.win = win
	s.key = windowKey(win)
	return nil
}

func (s *guiSurface) Setup(ctx context.Context, req backends.Request) error {
	if strings.TrimSpace(req.ConversationID) != "" {
		s.driver.stateMu.Lock()
		if s.driver.lastConv != "" && s.driver.lastConv != req.ConversationID {
			// Same window, different divvy conversation: treat the thread as
			// fresh so RunTurn prepends the handoff instead of silently
			// continuing the previous in-app transcript.
			s.driver.threadKey = ""
		}
		s.driver.lastConv = req.ConversationID
		s.driver.stateMu.Unlock()
	}
	return s.runSetup(ctx, req)
}

func (s *guiSurface) Begin(ctx context.Context) (bool, backends.Observation, error) {
	snap, err := s.driver.auto.Dump(ctx, s.win.Hwnd)
	if err != nil {
		return false, backends.Observation{}, err
	}
	s.baseline = snap.Flatten()
	buttons := strings.Join(snap.Buttons, "\n")
	s.driver.stateMu.Lock()
	fresh := s.driver.threadKey == "" || s.driver.threadKey != s.key
	s.driver.stateMu.Unlock()
	return fresh, backends.Observation{
		Busy:   s.driver.busy.Match(buttons),
		Chrome: snap.Chrome(),
	}, nil
}

func (s *guiSurface) Draft(context.Context) (string, error) { return "", nil }

func (s *guiSurface) Write(ctx context.Context, text string) error {
	s.prompt = text
	return s.driver.auto.Type(ctx, s.win.Hwnd, text, s.driver.profile.Input)
}

func (s *guiSurface) Submit(ctx context.Context) (bool, error) {
	ok, err := s.driver.auto.Submit(ctx, s.win.Hwnd, s.driver.profile.Input)
	if err == nil && ok {
		s.driver.stateMu.Lock()
		s.driver.threadKey = s.key
		s.driver.stateMu.Unlock()
	}
	return ok, err
}

func (s *guiSurface) Observe(ctx context.Context) (backends.Observation, error) {
	snap, err := s.driver.auto.Dump(ctx, s.win.Hwnd)
	if err != nil {
		return backends.Observation{}, err
	}
	delta := ExtractDelta(s.baseline, snap.Flatten())
	buttons := strings.Join(snap.Buttons, "\n")
	return backends.Observation{
		Reply:  StripEcho(strings.TrimSpace(delta), s.prompt),
		Busy:   s.driver.busy.Match(buttons),
		Chrome: snap.Chrome(),
	}, nil
}

func (s *guiSurface) Close() error { return nil }

package backends

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ScriptedTurn is one canned turn for the Scripted driver.
type ScriptedTurn struct {
	Reply string
	// Err is returned instead of Reply; wrap ErrQuotaExceeded to exercise
	// the fallback path.
	Err   error
	Delay time.Duration
	// Fresh forces the FreshThread flag without a handoff brief.
	Fresh bool
	// HTML is an optional rich reply for UI tests.
	HTML string
}

// Scripted is an in-memory driver used by tests and by `divvy -serve
// -backend demo` style dry runs. It records every request it receives.
type Scripted struct {
	name string

	mu          sync.Mutex
	turns       []ScriptedTurn
	next        int
	unavailable error
	requests    []Request

	checkins     []CheckinRequest
	checkinErr   error
	checkinReply CheckinResult
}

// NewScripted builds a scripted driver; when the script runs out it answers
// with a generic acknowledgement instead of failing.
func NewScripted(name string, turns ...ScriptedTurn) *Scripted {
	return &Scripted{name: name, turns: turns}
}

// Name implements Driver.
func (s *Scripted) Name() string { return s.name }

// SetUnavailable makes Available fail with err (nil clears it).
func (s *Scripted) SetUnavailable(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unavailable = err
}

// Requests returns a copy of everything delivered so far.
func (s *Scripted) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, len(s.requests))
	copy(out, s.requests)
	return out
}

// SetCheckin scripts the check-in outcome (nil error + empty result means a
// successful launch-and-close run).
func (s *Scripted) SetCheckin(err error, res CheckinResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkinErr = err
	s.checkinReply = res
}

// Checkins returns every check-in call received, in order.
func (s *Scripted) Checkins() []CheckinRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CheckinRequest, len(s.checkins))
	copy(out, s.checkins)
	return out
}

// Checkin implements Checkiner so tests can drive the one-click check-in
// flow without a desktop.
func (s *Scripted) Checkin(_ context.Context, req CheckinRequest) (CheckinResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkins = append(s.checkins, req)
	if s.checkinErr != nil {
		return CheckinResult{}, s.checkinErr
	}
	res := s.checkinReply
	if !res.Already && !res.Launched && !res.Clicked && res.Note == "" {
		// The zero value is the scripted happy path: a launch, a click on
		// the daily entry, and an app that confirms it.
		res.Launched = true
		res.Clicked = true
		res.ClickedLabel = "签到"
		res.Verified = true
		res.Detail = "已点击「签到」，出现确认：「签到成功，积分 +100」"
		res.Note = "scripted checkin"
	}
	return res, nil
}

// Available implements Driver.
func (s *Scripted) Available(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, s.unavailable)
	}
	return nil
}

// Turn implements Driver. The prompt reported to the upper layer includes
// the handoff when it was forced, mirroring GUI drivers.
func (s *Scripted) Turn(ctx context.Context, req Request, onUpdate func(Update)) (Reply, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	var turn ScriptedTurn
	if s.next < len(s.turns) {
		turn = s.turns[s.next]
		s.next++
	} else {
		turn = ScriptedTurn{Reply: "scripted reply: " + req.Prompt}
	}
	s.mu.Unlock()

	if onUpdate != nil {
		onUpdate(Update{Kind: UpdateStage, Text: "scripted backend running"})
	}
	if turn.Delay > 0 {
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-time.After(turn.Delay):
		}
	}
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	if turn.Err != nil {
		return Reply{}, turn.Err
	}
	if onUpdate != nil && turn.Reply != "" {
		onUpdate(Update{Kind: UpdateDelta, Text: turn.Reply, HTML: turn.HTML})
	}
	return Reply{Text: turn.Reply, HTML: turn.HTML, Backend: s.name, FreshThread: turn.Fresh}, nil
}

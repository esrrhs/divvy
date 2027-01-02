// Package agent is divvy's virtual agent interface. The upper layer (server,
// UI protocol, goal loop) sees only these opaque agents and Executors; it has
// no dependency on CDP/GUI drivers or concrete app profiles.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Sentinel errors the upper layer reacts to.
var (
	ErrQuotaExceeded = errors.New("agent quota exhausted")
	ErrUnavailable   = errors.New("agent unavailable")
	ErrTimeout       = errors.New("agent turn timed out")
	ErrBusy          = errors.New("agent is still generating")
)

// Info is the upper-layer description of one virtual agent. Concrete process
// names, window titles and driver kinds stay inside the adapter layer.
type Info struct {
	Name       string `json:"name"`
	Available  bool   `json:"available"`
	Launchable bool   `json:"launchable"`
	// Checkin reports whether this agent supports the one-click daily
	// check-in capability.
	Checkin bool   `json:"checkin"`
	Reason  string `json:"reason,omitempty"`
}

// Request is one turn delivered through the virtual interface.
type Request struct {
	Prompt         string
	Handoff        string
	ForceHandoff   bool
	Timeout        time.Duration
	ConversationID string
	WorkDir        string
	Log            *slog.Logger
}

// Update is a progress notification emitted while a turn runs.
type Update struct {
	Kind string
	Text string
	// HTML is an optional rich rendering of Text for live assistant previews.
	HTML string
}

const (
	UpdateStage = "stage"
	UpdateDelta = "delta"
)

// Reply is the outcome of one turn.
type Reply struct {
	Text        string
	HTML        string
	Backend     string
	FreshThread bool
}

// Executor is a single virtual agent. The upper layer cannot reach the app's
// UI directly; it only calls this interface.
type Executor interface {
	Name() string
	Available(ctx context.Context) error
	Turn(ctx context.Context, req Request, onUpdate func(Update)) (Reply, error)
}

// Supervisor owns the registered virtual agents and their auto priority.
// Concrete names and availability probes live behind this interface.
type Supervisor interface {
	List(ctx context.Context) []Info
	Has(name string) bool
	Names() []string
	AutoOrder() []string
	Executor(name string) (Executor, error)
}

// CheckinRequest configures one app's daily check-in run.
type CheckinRequest struct {
	// Wait bounds launch → ready for one app. Zero means the driver default.
	Wait time.Duration
	// Hold keeps the app open after it is ready, giving it time to record
	// the check-in before it is closed. Zero means the profile default.
	Hold time.Duration
	// CloseRunning restarts an app that is already open: the existing
	// processes are closed first, then the check-in runs on a fresh launch.
	// Apps that are already running are otherwise left open (and only the
	// check-in button is tried in place).
	CloseRunning bool
	// Log receives progress details.
	Log *slog.Logger
}

// CheckinResult describes what one check-in run actually did.
type CheckinResult struct {
	// Already is set when the app was already open; such an app is never
	// closed, so the user's working window stays untouched.
	Already bool
	// Unreachable reports that the app was already open but divvy could not
	// drive it (no debug port, no window). Nothing was attempted, so this is
	// a skip rather than a failed check-in.
	Unreachable bool
	// Launched reports that this run started the app.
	Launched bool
	// Clicked reports that a visible check-in button was clicked.
	Clicked bool
	// ClickedLabel is the label of the control that was clicked, so the
	// result can show what exactly the run acted on.
	ClickedLabel string
	// Verified reports that the app confirmed the check-in after the click:
	// the control disappeared or a success message showed up.
	Verified bool
	// Detail is one line of proof ("已点击「立即领取」，出现确认：「领取成功」"). It is
	// shown next to the screenshot so a success can be checked at a glance.
	Detail string
	// Evidence is a PNG screenshot of the app taken after the click attempt.
	// It is the proof a check-in actually happened, not just that a window
	// was opened.
	Evidence []byte
	// Note is a short human-readable summary.
	Note string
}

// Checkiner is an optional Executor capability: open the app long enough for
// its built-in daily check-in to happen (clicking a check-in button when one
// is visible), then close it again. Apps that are already running are left
// open. The upper layer only sees this interface, never a concrete driver.
type Checkiner interface {
	Checkin(ctx context.Context, req CheckinRequest) (CheckinResult, error)
}

// LoopRequest configures a repeated-prompt run against one agent app: every
// time the assistant finishes a round, the same prompt is sent again until
// Loops rounds have been sent.
type LoopRequest struct {
	Prompt string
	Loops  int
	Log    *slog.Logger
}

// Looper is an optional Executor capability: drive the app in a loop,
// resending a prompt each time the AI finishes a round. onLog receives
// human-readable progress lines (round sends, waits, errors).
type Looper interface {
	Loop(ctx context.Context, req LoopRequest, onLog func(string)) error
}

// EmptySupervisor is the zero supervisor used before an adapter is installed.
type EmptySupervisor struct{}

func (EmptySupervisor) List(context.Context) []Info { return nil }
func (EmptySupervisor) Has(string) bool             { return false }
func (EmptySupervisor) Names() []string             { return nil }
func (EmptySupervisor) AutoOrder() []string         { return nil }
func (EmptySupervisor) Executor(name string) (Executor, error) {
	return nil, fmt.Errorf("%w: unknown agent %q", ErrUnavailable, name)
}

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
	Reason     string `json:"reason,omitempty"`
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

// EmptySupervisor is the zero supervisor used before an adapter is installed.
type EmptySupervisor struct{}

func (EmptySupervisor) List(context.Context) []Info { return nil }
func (EmptySupervisor) Has(string) bool             { return false }
func (EmptySupervisor) Names() []string             { return nil }
func (EmptySupervisor) AutoOrder() []string         { return nil }
func (EmptySupervisor) Executor(name string) (Executor, error) {
	return nil, fmt.Errorf("%w: unknown agent %q", ErrUnavailable, name)
}

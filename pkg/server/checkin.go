package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
)

// Check-in status values reported to the UI.
const (
	checkinPending = "pending"
	checkinRunning = "running"
	checkinOK      = "ok"
	checkinSkipped = "skipped"
	checkinFailed  = "failed"
)

// checkinBusyOwner marks a backend as occupied by the check-in flow so a
// conversation cannot drive the same app window while it is being opened or
// closed.
const checkinBusyOwner = "divvy 一键签到"

const (
	checkinWaitTimeout = 60 * time.Second
	checkinHoldTimeout = 0 // 0 = profile default
	checkinRunTimeout  = 480 * time.Second
)

// checkinItem is one app's progress in a check-in run.
type checkinItem struct {
	Backend   string `json:"backend"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
}

// checkinSnapshot is the JSON view of a job.
type checkinSnapshot struct {
	ID        string        `json:"id"`
	Running   bool          `json:"running"`
	StartedAt string        `json:"started_at,omitempty"`
	EndedAt   string        `json:"ended_at,omitempty"`
	Items     []checkinItem `json:"items"`
}

// checkinJob runs agents one after another: launch, let the app sign in,
// close. Only the newest job is kept for the UI.
type checkinJob struct {
	id           string
	names        []string
	closeRunning bool

	mu      sync.Mutex
	running bool
	started time.Time
	ended   time.Time
	items   []checkinItem
}

func newCheckinJob(names []string, closeRunning bool) *checkinJob {
	items := make([]checkinItem, len(names))
	for i, name := range names {
		items[i] = checkinItem{Backend: name, Status: checkinPending}
	}
	return &checkinJob{
		id:           time.Now().Format("20060102-150405"),
		names:        append([]string(nil), names...),
		closeRunning: closeRunning,
		running:      true,
		started:      time.Now(),
		items:        items,
	}
}

func (j *checkinJob) snapshot() checkinSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	return checkinSnapshot{
		ID:        j.id,
		Running:   j.running,
		StartedAt: formatCheckinTime(j.started),
		EndedAt:   formatCheckinTime(j.ended),
		Items:     append([]checkinItem(nil), j.items...),
	}
}

func (j *checkinJob) isRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running
}

func (j *checkinJob) update(i int, status, message string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i < 0 || i >= len(j.items) {
		return
	}
	item := &j.items[i]
	item.Status = status
	item.Message = message
	if status == checkinRunning {
		item.StartedAt = formatCheckinTime(time.Now())
	} else {
		if item.StartedAt == "" {
			item.StartedAt = formatCheckinTime(time.Now())
		}
		item.EndedAt = formatCheckinTime(time.Now())
	}
}

func (j *checkinJob) finish() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.running = false
	j.ended = time.Now()
}

func formatCheckinTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func (s *Server) handleGetCheckin(w http.ResponseWriter, _ *http.Request) {
	s.checkinMu.Lock()
	job := s.checkinJob
	s.checkinMu.Unlock()
	if job == nil {
		writeJSON(w, http.StatusOK, checkinSnapshot{Running: false, Items: []checkinItem{}})
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (s *Server) handleStartCheckin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Backends []string `json:"backends"`
		// CloseRunning restarts agents that are already open so the check-in
		// runs on a fresh launch. Defaults to true when omitted.
		CloseRunning *bool `json:"close_running"`
	}
	closeRunning := true
	if r.ContentLength != 0 {
		if err := decodeBody(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.CloseRunning != nil {
		closeRunning = *req.CloseRunning
	}
	names, err := s.checkinTargets(req.Backends)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(names) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有可签到的执行者"})
		return
	}

	s.checkinMu.Lock()
	if s.checkinJob != nil && s.checkinJob.isRunning() {
		s.checkinMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "签到任务正在进行，请等它结束"})
		return
	}
	job := newCheckinJob(names, closeRunning)
	s.checkinJob = job
	s.checkinMu.Unlock()

	s.logger.Info("checkin start", "job", job.id, "backends", strings.Join(names, ","), "close_running", closeRunning)
	go s.runCheckin(job)
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

// checkinTargets validates the requested list. An empty list means "every
// agent in auto priority order"; explicit names must exist and support
// check-in so a typo is reported instead of silently ignored.
func (s *Server) checkinTargets(requested []string) ([]string, error) {
	strict := len(requested) > 0
	candidates := requested
	if !strict {
		candidates = s.agents.AutoOrder()
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(candidates))
	for _, raw := range candidates {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || isAutoBackend(name) || seen[name] {
			continue
		}
		seen[name] = true
		if !s.agents.Has(name) {
			if strict {
				return nil, fmt.Errorf("未知的底层 Agent %q", name)
			}
			continue
		}
		ex, err := s.agents.Executor(name)
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		if _, ok := ex.(agent.Checkiner); !ok {
			if strict {
				return nil, fmt.Errorf("%s 不支持自动签到", name)
			}
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

func (s *Server) runCheckin(job *checkinJob) {
	defer job.finish()
	for i, name := range job.names {
		job.update(i, checkinRunning, "启动中…")
		status, message := s.checkinOne(job, name)
		job.update(i, status, message)
		s.logger.Info("checkin item", "job", job.id, "backend", name, "status", status, "message", message)
	}
	s.logger.Info("checkin done", "job", job.id)
}

// checkinOne runs one app while holding the backend occupancy slot, so a
// conversation cannot be delivered to the app being opened or closed.
func (s *Server) checkinOne(job *checkinJob, name string) (status, message string) {
	s.mu.Lock()
	if owner := s.backendBusy[name]; owner != "" {
		s.mu.Unlock()
		return checkinSkipped, "正在执行对话，跳过"
	}
	s.backendBusy[name] = checkinBusyOwner
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.backendBusy[name] == checkinBusyOwner {
			delete(s.backendBusy, name)
		}
		s.mu.Unlock()
	}()

	ex, err := s.agents.Executor(name)
	if err != nil {
		return checkinFailed, err.Error()
	}
	ck, ok := ex.(agent.Checkiner)
	if !ok {
		return checkinFailed, "该执行者不支持自动签到"
	}

	ctx, cancel := context.WithTimeout(context.Background(), checkinRunTimeout)
	defer cancel()
	log := s.logger.With("checkin", name, "job", job.id)
	res, cerr := ck.Checkin(ctx, agent.CheckinRequest{
		Wait:         checkinWaitTimeout,
		Hold:         time.Duration(checkinHoldTimeout),
		CloseRunning: job.closeRunning,
		Log:          log,
	})
	if cerr != nil {
		return checkinFailed, cerr.Error()
	}
	switch {
	case res.Already:
		return checkinSkipped, fallbackNote(res.Note, "已在运行，跳过")
	case res.Clicked:
		return checkinOK, fallbackNote(res.Note, "已点击签到并关闭")
	default:
		return checkinOK, fallbackNote(res.Note, "已打开应用完成登录签到并关闭")
	}
}

func fallbackNote(note, def string) string {
	if strings.TrimSpace(note) == "" {
		return def
	}
	return note
}

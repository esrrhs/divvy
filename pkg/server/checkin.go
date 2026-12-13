package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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
	// checkinWarn is an honest "not proven" state: the app opened but no
	// check-in entry was found, or a click was not confirmed by the app.
	checkinWarn    = "warn"
	checkinSkipped = "skipped"
	// checkinDone means the app itself said today's reward is already
	// claimed. It is not a failure and not a new check-in.
	checkinDone   = "done"
	checkinFailed = "failed"
)

// checkinBusyOwner marks a backend as occupied by the check-in flow so a
// conversation cannot drive the same app window while it is being opened or
// closed.
const checkinBusyOwner = "divvy 一键签到"

const (
	checkinWaitTimeout = 60 * time.Second
	checkinHoldTimeout = 0 // 0 = profile default
	// checkinRunTimeout has to cover a slow close, a cold launch, the poll
	// window for the daily bubble (WorkBuddy's appears tens of seconds after
	// launch, and the carousel may need flipping) and the hold before closing
	// again.
	checkinRunTimeout = 480 * time.Second
)

// checkinItem is one app's progress in a check-in run.
type checkinItem struct {
	Backend string `json:"backend"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	// Detail is the proof line from the driver (what was clicked, what the
	// app confirmed).
	Detail string `json:"detail,omitempty"`
	// Clicked is the label of the control that was clicked.
	Clicked string `json:"clicked,omitempty"`
	// Verified is true when the app confirmed the check-in after the click.
	Verified bool `json:"verified,omitempty"`
	// Screenshot is the URL of the evidence image for this item.
	Screenshot string `json:"screenshot,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	EndedAt    string `json:"ended_at,omitempty"`
}

// checkinOutcome is the driver result flattened for one item.
type checkinOutcome struct {
	status     string
	message    string
	detail     string
	clicked    string
	verified   bool
	screenshot string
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

func (j *checkinJob) update(i int, out checkinOutcome) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i < 0 || i >= len(j.items) {
		return
	}
	item := &j.items[i]
	item.Status = out.status
	item.Message = out.message
	item.Detail = out.detail
	item.Clicked = out.clicked
	item.Verified = out.verified
	item.Screenshot = out.screenshot
	if out.status == checkinRunning {
		item.StartedAt = formatCheckinTime(time.Now())
		return
	}
	if item.StartedAt == "" {
		item.StartedAt = formatCheckinTime(time.Now())
	}
	item.EndedAt = formatCheckinTime(time.Now())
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
	// A driver type supports check-in for every app of that kind, so the
	// capability flags alone would drag apps without a daily reward (plain
	// chat windows) into the run and report them as failures.
	capable := map[string]bool{}
	for _, info := range s.agents.List(context.Background()) {
		capable[info.Name] = info.Checkin
	}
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
		if _, ok := ex.(agent.Checkiner); !ok || !capable[name] {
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
		job.update(i, checkinOutcome{status: checkinRunning, message: "启动中…"})
		out := s.checkinOne(job, name)
		job.update(i, out)
		s.logger.Info("checkin item", "job", job.id, "backend", name,
			"status", out.status, "clicked", out.clicked, "verified", out.verified, "message", out.message)
	}
	s.logger.Info("checkin done", "job", job.id)
}

// checkinOne runs one app while holding the backend occupancy slot, so a
// conversation cannot be delivered to the app being opened or closed.
func (s *Server) checkinOne(job *checkinJob, name string) checkinOutcome {
	// A reward divvy already claimed today is not claimed again. Relaunching
	// the app only to find no entry is what made a correct run look like a
	// failure: once the daily card is gone there is nothing to click, and no
	// amount of restarting brings it back.
	if at, ok := s.lastCheckinClaim(name); ok && sameLocalDay(at, time.Now()) {
		return checkinOutcome{
			status:  checkinDone,
			message: "今天已经领过（" + at.Format("15:04") + " 确认），无需重复",
			detail:  "上次确认领取：" + at.Format("2006-01-02 15:04"),
		}
	}
	s.mu.Lock()
	if owner := s.backendBusy[name]; owner != "" {
		s.mu.Unlock()
		return checkinOutcome{status: checkinSkipped, message: "正在执行对话，跳过"}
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
		return checkinOutcome{status: checkinFailed, message: err.Error()}
	}
	ck, ok := ex.(agent.Checkiner)
	if !ok {
		return checkinOutcome{status: checkinFailed, message: "该执行者不支持自动签到"}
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
		return checkinOutcome{status: checkinFailed, message: cerr.Error()}
	}

	out := checkinOutcome{
		detail:   res.Detail,
		clicked:  res.ClickedLabel,
		verified: res.Verified,
	}
	switch {
	case res.Clicked && res.Verified:
		out.status = checkinOK
		out.message = fallbackNote(res.Note, "已点击签到并确认")
	case res.Clicked:
		out.status = checkinWarn
		out.message = fallbackNote(res.Note, "已点击签到，但应用没有给出确认")
	case res.Already:
		switch {
		case res.Verified:
			// The app itself said today's reward is already claimed. Whether
			// divvy relaunched it first makes no difference: 已领取 is proof.
			out.status = checkinDone
			out.message = fallbackNote(res.Note, "今日已签到")
		case res.Unreachable:
			// Already open but divvy cannot drive it: nothing was tried.
			out.status = checkinSkipped
			out.message = fallbackNote(res.Note, "已在运行，跳过")
		default:
			// divvy looked at a live app and found no check-in entry: that
			// is "not confirmed", not "nothing to do".
			out.status = checkinWarn
			out.message = fallbackNote(res.Note, "已在运行，未找到签到入口")
		}
	default:
		out.status = checkinWarn
		out.message = fallbackNote(res.Note, "未找到签到入口")
	}
	if len(res.Evidence) > 0 {
		url, serr := s.saveCheckinEvidence(job.id, name, res.Evidence)
		if serr != nil {
			log.Warn("checkin evidence not saved", "error", serr)
		} else {
			out.screenshot = url
		}
	}
	// Any confirmed "today is done" is remembered — a click the app confirmed
	// and an app that already shows 已领取 both mean there is nothing left to
	// collect. An unconfirmed click must be retried, not skipped because "we
	// tried once today".
	if res.Verified && (res.Clicked || res.Already) {
		if cerr := s.saveCheckinClaim(name); cerr != nil {
			log.Warn("checkin claim not saved", "error", cerr)
		}
	}
	// A noisy diagnostic (a sidebar full of project names) must not turn the
	// modal into a wall of text; the screenshot holds the detail.
	out.message = agent.Summarize(out.message, 220)
	out.detail = agent.Summarize(out.detail, 300)
	// res.Detail keeps the untruncated proof line (clicked step, confirmation,
	// nearby controls when the entry was missing); the log has to keep it too,
	// otherwise a failure can only be guessed at from the shortened UI text.
	if res.Detail != "" || out.screenshot != "" {
		log.Info("checkin detail", "detail", res.Detail, "screenshot", out.screenshot)
	}
	return out
}

func fallbackNote(note, def string) string {
	if strings.TrimSpace(note) == "" {
		return def
	}
	return note
}

// checkinEvidenceName is the only file-name shape the evidence endpoint
// serves, so a request can never escape the evidence directory.
var checkinEvidenceName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[a-z0-9]+\.png$`)

var checkinBackendName = regexp.MustCompile(`[^a-z0-9]+`)

// checkinSlug turns an app name into a file-name safe token.
func checkinSlug(backend string) string {
	return checkinBackendName.ReplaceAllString(strings.ToLower(backend), "")
}

// claimPath is where the last confirmed claim for one app is remembered. It
// lives next to the evidence screenshots and never matches the evidence
// name shape, so it can not be served over the API.
func (s *Server) claimPath(backend string) (string, error) {
	slug := checkinSlug(backend)
	if slug == "" {
		return "", fmt.Errorf("invalid backend name %q", backend)
	}
	return filepath.Join(s.dataDir, "checkin", slug+".claim"), nil
}

// lastCheckinClaim reports when divvy last saw the app confirm a claim.
func (s *Server) lastCheckinClaim(backend string) (time.Time, bool) {
	path, err := s.claimPath(backend)
	if err != nil {
		return time.Time{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

// saveCheckinClaim records a confirmed claim so a second run the same day
// reports "already claimed" instead of restarting the app for nothing.
func (s *Server) saveCheckinClaim(backend string) error {
	path, err := s.claimPath(backend)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
}

// sameLocalDay compares two instants in the local day the user is living in:
// these rewards reset per day, not per 24 hours.
func sameLocalDay(a, b time.Time) bool {
	ay, am, ad := a.Local().Date()
	by, bm, bd := b.Local().Date()
	return ay == by && am == bm && ad == bd
}

// saveCheckinEvidence stores one app's screenshot under the data directory
// and returns the URL the UI can load (it appends the access token).
func (s *Server) saveCheckinEvidence(jobID, backend string, png []byte) (string, error) {
	slug := checkinSlug(backend)
	if slug == "" {
		return "", fmt.Errorf("invalid backend name %q", backend)
	}
	name := jobID + "-" + slug + ".png"
	if !checkinEvidenceName.MatchString(name) {
		return "", fmt.Errorf("invalid evidence name %q", name)
	}
	dir := filepath.Join(s.dataDir, "checkin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, name), png, 0o644); err != nil {
		return "", err
	}
	return "/api/checkin/evidence/" + name, nil
}

// handleCheckinEvidence serves a stored check-in screenshot: the proof that a
// check-in actually happened.
func (s *Server) handleCheckinEvidence(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !checkinEvidenceName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	png, err := os.ReadFile(filepath.Join(s.dataDir, "checkin", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(png)))
	_, _ = w.Write(png)
}

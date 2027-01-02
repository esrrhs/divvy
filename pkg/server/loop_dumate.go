package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
)

// Loop DuMate is the DuMate (百度搭子) counterpart of Loop Gemini: divvy
// drives the already-installed DuMate app over CDP, resending a prompt every
// time the assistant finishes a round, until the requested number of rounds
// is reached. It runs in-process (no external helper) and keeps the same
// small HTTP surface as /api/loop-gemini.

const (
	loopDuMateDefaultLoops = 30
	loopDuMateMaxLoops     = 9999
	loopDuMateMaxLogLines  = 80
)

var loopDuMateRound = regexp.MustCompile(`第 (\d+) 轮`)

type loopDuMateSnapshot struct {
	ID        string   `json:"id"`
	Running   bool     `json:"running"`
	Prompt    string   `json:"prompt,omitempty"`
	Loops     int      `json:"loops"`
	Completed int      `json:"completed"`
	StartedAt string   `json:"started_at,omitempty"`
	EndedAt   string   `json:"ended_at,omitempty"`
	Error     string   `json:"error,omitempty"`
	Log       []string `json:"log"`
}

type loopDuMateJob struct {
	id      string
	prompt  string
	loops   int
	logPath string
	cancel  context.CancelFunc

	mu      sync.Mutex
	running bool
	started time.Time
	ended   time.Time
	errText string
	lines   []string
}

func (j *loopDuMateJob) isRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running
}

func (j *loopDuMateJob) appendLog(msg string) {
	line := "[" + time.Now().Format("2006-01-02 15:04:05") + "] " + msg
	j.mu.Lock()
	j.lines = append(j.lines, line)
	if len(j.lines) > loopDuMateMaxLogLines {
		j.lines = j.lines[len(j.lines)-loopDuMateMaxLogLines:]
	}
	logPath := j.logPath
	j.mu.Unlock()
	if logPath == "" {
		return
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(line + "\n")
		_ = f.Close()
	}
}

func (j *loopDuMateJob) finish(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.running = false
	j.ended = time.Now()
	if err != nil && !errors.Is(err, context.Canceled) {
		j.errText = err.Error()
	}
}

func (j *loopDuMateJob) snapshot() loopDuMateSnapshot {
	j.mu.Lock()
	running, started, ended, errText := j.running, j.started, j.ended, j.errText
	lines := append([]string(nil), j.lines...)
	j.mu.Unlock()
	completed := 0
	for _, line := range lines {
		if m := loopDuMateRound.FindStringSubmatch(line); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > completed {
				completed = n
			}
		}
	}
	s := loopDuMateSnapshot{
		ID:        j.id,
		Running:   running,
		Prompt:    j.prompt,
		Loops:     j.loops,
		Completed: completed,
		Error:     errText,
		Log:       lines,
	}
	if !started.IsZero() {
		s.StartedAt = started.Format(time.RFC3339)
	}
	if !ended.IsZero() {
		s.EndedAt = ended.Format(time.RFC3339)
	}
	return s
}

func (s *Server) handleGetLoopDuMate(w http.ResponseWriter, _ *http.Request) {
	s.loopDuMateMu.Lock()
	job := s.loopDuMateJob
	s.loopDuMateMu.Unlock()
	if job == nil {
		writeJSON(w, http.StatusOK, loopDuMateSnapshot{
			Running: false,
			Loops:   loopDuMateDefaultLoops,
			Log:     []string{},
		})
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (s *Server) handleStartLoopDuMate(w http.ResponseWriter, r *http.Request) {
	if s.duMateLooper == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Loop DuMate 不可用：缺少 DuMate 的 CDP 适配器"})
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
		Loops  int    `json:"loops"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "prompt 不能为空"})
		return
	}
	loops := req.Loops
	if loops == 0 {
		loops = loopDuMateDefaultLoops
	}
	if loops < 0 || loops > loopDuMateMaxLoops {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("循环次数需在 1~%d 之间", loopDuMateMaxLoops)})
		return
	}
	s.loopDuMateMu.Lock()
	if s.loopDuMateJob != nil && s.loopDuMateJob.isRunning() {
		s.loopDuMateMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Loop DuMate 正在运行，请先停止"})
		return
	}
	id := time.Now().Format("20060102-150405")
	controlDir := filepath.Join(s.dataDir, "loop-dumate-"+id)
	if err := os.MkdirAll(controlDir, 0o755); err != nil {
		s.loopDuMateMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建任务目录失败：" + err.Error()})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &loopDuMateJob{
		id:      id,
		prompt:  prompt,
		loops:   loops,
		logPath: filepath.Join(controlDir, "watchdog.log"),
		cancel:  cancel,
		running: true,
		started: time.Now(),
	}
	s.loopDuMateJob = job
	looper := s.duMateLooper
	s.loopDuMateMu.Unlock()

	s.logger.Info("loop dumate start", "job", id, "loops", loops)
	go func() {
		log := s.logger.With("loop", "dumate", "job", id)
		err := looper.Loop(ctx, agent.LoopRequest{
			Prompt: prompt,
			Loops:  loops,
			Log:    log,
		}, job.appendLog)
		if err != nil && !errors.Is(err, context.Canceled) {
			job.appendLog("❌ " + err.Error())
		}
		job.finish(err)
		cancel()
		s.logger.Info("loop dumate done", "job", id, "error", err)
	}()
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) handleStopLoopDuMate(w http.ResponseWriter, _ *http.Request) {
	s.loopDuMateMu.Lock()
	job := s.loopDuMateJob
	s.loopDuMateMu.Unlock()
	if job == nil {
		writeJSON(w, http.StatusOK, loopDuMateSnapshot{Running: false, Log: []string{}})
		return
	}
	if job.isRunning() {
		job.appendLog("⏹ 收到停止请求")
		if job.cancel != nil {
			job.cancel()
		}
		s.logger.Info("loop dumate stop requested", "job", job.id)
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

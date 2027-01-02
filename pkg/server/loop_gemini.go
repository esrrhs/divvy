package server

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Loop Gemini is an independent sub-feature alongside one-click check-in:
// drive the native Gemini.app agent in a loop, sending an arbitrary prompt
// every time the AI finishes, up to a requested number of rounds.
//
// The actual macOS accessibility work lives in the gemini-watchdog helper
// (Swift, no third-party deps). divvy only owns the process lifecycle and
// exposes a small HTTP surface, mirroring /api/checkin.

const (
	loopGeminiDefaultLoops = 30
	loopGeminiMaxLoops     = 9999
	loopGeminiMaxLogLines  = 80
	// loopGeminiStopGrace lets the helper notice its STOP file and exit
	// cleanly before we fall back to killing the process.
	loopGeminiStopGrace = 3 * time.Second
)

const (
	// loopGeminiDefaultCommitEvery: after this many rounds, trigger
	// Antigravity with the commit/push prompt. 0 disables the trigger.
	loopGeminiDefaultCommitEvery  = 5
	loopGeminiMaxCommitEvery      = 1000
	loopGeminiDefaultCommitPrompt = "本地有变更，提交推送git"
)

const (
	// loopGeminiDefaultNewSessionEvery: after this many rounds, open a
	// fresh Gemini conversation to keep context (and token cost) small.
	// 0 disables opening new sessions.
	loopGeminiDefaultNewSessionEvery = 3
	loopGeminiMaxNewSessionEvery     = 1000
)

var loopGeminiRound = regexp.MustCompile(`第 (\d+) 轮`)

type loopGeminiSnapshot struct {
	ID              string   `json:"id"`
	Running         bool     `json:"running"`
	Prompt          string   `json:"prompt,omitempty"`
	Loops           int      `json:"loops"`
	Completed       int      `json:"completed"`
	CommitEvery     int      `json:"commit_every"`
	CommitPrompt    string   `json:"commit_prompt,omitempty"`
	NewSessionEvery int      `json:"new_session_every"`
	Conversation    string   `json:"conversation,omitempty"`
	StartedAt       string   `json:"started_at,omitempty"`
	EndedAt         string   `json:"ended_at,omitempty"`
	Error           string   `json:"error,omitempty"`
	Binary          string   `json:"binary,omitempty"`
	Log             []string `json:"log"`
}

type loopGeminiJob struct {
	id              string
	prompt          string
	loops           int
	commitEvery     int
	commitPrompt    string
	newSessionEvery int
	conversation    string
	binary          string
	logPath         string
	controlDir      string
	cmd             *exec.Cmd

	mu      sync.Mutex
	running bool
	started time.Time
	ended   time.Time
	errText string
}

func (j *loopGeminiJob) isRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running
}

func (j *loopGeminiJob) finish(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.running = false
	j.ended = time.Now()
	if err != nil && !strings.Contains(err.Error(), "signal: terminated") {
		j.errText = err.Error()
	}
}

// readLog returns the tail of the helper log and the highest round number
// found in it. The helper prints "第 N 轮" on every send, so this is a
// reliable, dependency-free progress counter.
func (j *loopGeminiJob) readLog() ([]string, int) {
	data, err := os.ReadFile(j.logPath)
	if err != nil {
		return []string{}, 0
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return []string{}, 0
	}
	completed := 0
	for _, line := range lines {
		if m := loopGeminiRound.FindStringSubmatch(line); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > completed {
				completed = n
			}
		}
	}
	if len(lines) > loopGeminiMaxLogLines {
		lines = lines[len(lines)-loopGeminiMaxLogLines:]
	}
	return lines, completed
}

func (j *loopGeminiJob) snapshot() loopGeminiSnapshot {
	j.mu.Lock()
	running, started, ended, errText := j.running, j.started, j.ended, j.errText
	j.mu.Unlock()
	logLines, completed := j.readLog()
	s := loopGeminiSnapshot{
		ID:              j.id,
		Running:         running,
		Prompt:          j.prompt,
		Loops:           j.loops,
		Completed:       completed,
		CommitEvery:     j.commitEvery,
		CommitPrompt:    j.commitPrompt,
		NewSessionEvery: j.newSessionEvery,
		Conversation:    j.conversation,
		Binary:          j.binary,
		Error:           errText,
		Log:             logLines,
	}
	if !started.IsZero() {
		s.StartedAt = started.Format(time.RFC3339)
	}
	if !ended.IsZero() {
		s.EndedAt = ended.Format(time.RFC3339)
	}
	return s
}

// resolveLoopGeminiBin finds the helper next to the installed divvy binary,
// via an explicit override, or on PATH.
func resolveLoopGeminiBin() (string, error) {
	var candidates []string
	if v := strings.TrimSpace(os.Getenv("DIVVY_GEMINI_LOOP_BIN")); v != "" {
		candidates = append(candidates, v)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, "Library", "Application Support", "divvy", "bin", "gemini-watchdog"))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "gemini-watchdog"))
	}
	if p, err := exec.LookPath("gemini-watchdog"); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		st, err := os.Stat(c)
		if err == nil && !st.IsDir() && (runtime.GOOS == "windows" || st.Mode()&0111 != 0) {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到 gemini-watchdog 助手程序（可用 DIVVY_GEMINI_LOOP_BIN 指定路径）")
}

func (s *Server) handleGetLoopGemini(w http.ResponseWriter, _ *http.Request) {
	s.loopGeminiMu.Lock()
	job := s.loopGeminiJob
	s.loopGeminiMu.Unlock()
	if job == nil {
		writeJSON(w, http.StatusOK, loopGeminiSnapshot{
			Running:         false,
			Loops:           loopGeminiDefaultLoops,
			CommitEvery:     loopGeminiDefaultCommitEvery,
			CommitPrompt:    loopGeminiDefaultCommitPrompt,
			NewSessionEvery: loopGeminiDefaultNewSessionEvery,
			Log:             []string{},
		})
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (s *Server) handleStartLoopGemini(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "darwin" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Loop Gemini 仅支持 macOS（需要 Gemini.app 与辅助功能权限）"})
		return
	}
	var req struct {
		Prompt          string  `json:"prompt"`
		Loops           int     `json:"loops"`
		CommitEvery     *int    `json:"commit_every"`
		CommitPrompt    *string `json:"commit_prompt"`
		NewSessionEvery *int    `json:"new_session_every"`
		Conversation    *string `json:"conversation"`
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
		loops = loopGeminiDefaultLoops
	}
	if loops < 0 || loops > loopGeminiMaxLoops {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("循环次数需在 1~%d 之间", loopGeminiMaxLoops)})
		return
	}
	commitEvery := loopGeminiDefaultCommitEvery
	if req.CommitEvery != nil {
		commitEvery = *req.CommitEvery
	}
	if commitEvery < 0 || commitEvery > loopGeminiMaxCommitEvery {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("提交间隔需在 0~%d 之间（0 = 关闭）", loopGeminiMaxCommitEvery)})
		return
	}
	commitPrompt := loopGeminiDefaultCommitPrompt
	if req.CommitPrompt != nil && strings.TrimSpace(*req.CommitPrompt) != "" {
		commitPrompt = strings.TrimSpace(*req.CommitPrompt)
	}
	newSessionEvery := loopGeminiDefaultNewSessionEvery
	if req.NewSessionEvery != nil {
		newSessionEvery = *req.NewSessionEvery
	}
	if newSessionEvery < 0 || newSessionEvery > loopGeminiMaxNewSessionEvery {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("新开会话间隔需在 0~%d 之间（0 = 关闭）", loopGeminiMaxNewSessionEvery)})
		return
	}
	conversation := ""
	if req.Conversation != nil {
		conversation = strings.TrimSpace(*req.Conversation)
	}
	bin, err := resolveLoopGeminiBin()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	s.loopGeminiMu.Lock()
	if s.loopGeminiJob != nil && s.loopGeminiJob.isRunning() {
		s.loopGeminiMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Loop Gemini 正在运行，请先停止"})
		return
	}
	id := time.Now().Format("20060102-150405")
	controlDir := filepath.Join(s.dataDir, "loop-gemini-"+id)
	if err := os.MkdirAll(controlDir, 0o755); err != nil {
		s.loopGeminiMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建任务目录失败：" + err.Error()})
		return
	}
	// A fresh control dir must never inherit a pause/stop marker.
	_ = os.Remove(filepath.Join(controlDir, "STOP"))
	_ = os.Remove(filepath.Join(controlDir, "PAUSE"))
	logPath := filepath.Join(controlDir, "watchdog.log")

	args := make([]string, 0, 12)
	if cfg := filepath.Join(filepath.Dir(bin), "config.json"); fileExists(cfg) {
		args = append(args, "--config", cfg)
	}
	args = append(args,
		"--prompt", prompt,
		"--max-cycles", strconv.Itoa(loops),
		"--log-path", logPath,
		"--control-dir", controlDir,
		"--conversation", conversation,
		"--commit-every", strconv.Itoa(commitEvery),
		"--commit-prompt", commitPrompt,
		"--new-session-every", strconv.Itoa(newSessionEvery),
	)
	cmd := exec.Command(bin, args...)
	// The helper writes watchdog.log itself; keep stdout/stderr separate so a
	// Swift-level crash is still diagnosable without duplicating log lines.
	stdio, err := os.OpenFile(filepath.Join(controlDir, "stdio.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		s.loopGeminiMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建日志失败：" + err.Error()})
		return
	}
	cmd.Stdout = stdio
	cmd.Stderr = stdio
	if err := cmd.Start(); err != nil {
		_ = stdio.Close()
		s.loopGeminiMu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "启动助手失败：" + err.Error()})
		return
	}
	job := &loopGeminiJob{
		id:              id,
		prompt:          prompt,
		loops:           loops,
		commitEvery:     commitEvery,
		commitPrompt:    commitPrompt,
		newSessionEvery: newSessionEvery,
		conversation:    conversation,
		binary:          bin,
		logPath:         logPath,
		controlDir:      controlDir,
		cmd:             cmd,
		running:         true,
		started:         time.Now(),
	}
	s.loopGeminiJob = job
	s.loopGeminiMu.Unlock()

	s.logger.Info("loop gemini start", "job", id, "loops", loops, "conversation", conversation, "binary", bin)
	go func() {
		waitErr := cmd.Wait()
		_ = stdio.Close()
		job.finish(waitErr)
		s.logger.Info("loop gemini done", "job", id, "error", waitErr)
	}()
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) handleStopLoopGemini(w http.ResponseWriter, _ *http.Request) {
	s.loopGeminiMu.Lock()
	job := s.loopGeminiJob
	s.loopGeminiMu.Unlock()
	if job == nil || !job.isRunning() {
		if job != nil {
			writeJSON(w, http.StatusOK, job.snapshot())
			return
		}
		writeJSON(w, http.StatusOK, loopGeminiSnapshot{Running: false, Log: []string{}})
		return
	}
	// Prefer the helper's own STOP marker for a clean shutdown.
	_ = os.WriteFile(filepath.Join(job.controlDir, "STOP"), []byte("stopped via divvy"), 0o644)
	s.logger.Info("loop gemini stop requested", "job", job.id)
	go func() {
		time.Sleep(loopGeminiStopGrace)
		if !job.isRunning() {
			return
		}
		job.mu.Lock()
		proc := job.cmd.Process
		job.mu.Unlock()
		if proc != nil {
			_ = proc.Kill()
		}
	}()
	writeJSON(w, http.StatusOK, job.snapshot())
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
)

var errConversationRunning = errors.New("底层 Agent 正在执行本轮")

// autoBackendName is the pseudo-agent the UI can select to let divvy pick an
// available app and keep failing over automatically. Concrete priority lives
// behind the agent.Supervisor adapter.
const autoBackendName = "auto"

func isAutoBackend(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), autoBackendName)
}

func (s *Server) autoCandidates() []string {
	return s.agents.AutoOrder()
}

func (s *Server) autoBackendReady(ctx context.Context, name string) bool {
	if !s.agents.Has(name) {
		return false
	}
	d, err := s.agents.Executor(name)
	if err != nil {
		return false
	}
	return d.Available(ctx) == nil
}

func (s *Server) selectAutoBackend(ctx context.Context, skip map[string]bool) string {
	for _, name := range s.autoCandidates() {
		if skip[name] {
			continue
		}
		if s.autoBackendReady(ctx, name) {
			return name
		}
	}
	return ""
}

func (s *Server) autoFallbackNames(chosen string) []string {
	var out []string
	for _, name := range s.autoCandidates() {
		if name != chosen {
			out = append(out, name)
		}
	}
	return out
}

func (s *Server) autoRequested(raw string) bool {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(s.defaultBackend))
	}
	return isAutoBackend(name)
}

// backendRun is one in-flight delegated turn. It lives in Server memory
// because divvy has no LLM session of its own.
type backendRun struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	stage    string
	live     string
	liveHTML string
}

func (r *backendRun) apply(u agent.Update) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch u.Kind {
	case agent.UpdateStage:
		r.stage = strings.TrimSpace(u.Text)
	case agent.UpdateDelta:
		text := u.Text
		const maxLive = 200_000
		if len(text) > maxLive {
			text = text[len(text)-maxLive:]
		}
		r.live = text
		html := strings.TrimSpace(u.HTML)
		const maxLiveHTML = 2 << 20
		if len(html) > maxLiveHTML {
			html = ""
		}
		r.liveHTML = html
	}
}

func (r *backendRun) snapshotState() (stage, live, liveHTML string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stage, r.live, r.liveHTML
}

func backendName(c *Conversation) string {
	if c == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(c.Backend))
}

func (s *Server) turnLogger(convID, backend string) *slog.Logger {
	if s.logger == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return s.logger.With("conv", convID, "backend", backend)
}

func (s *Server) backendRun(convID string) *backendRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[convID]
}

func (s *Server) removeBackendRun(convID string, run *backendRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[convID] == run {
		delete(s.runs, convID)
	}
}

func (s *Server) stopBackendRun(convID string) {
	run := s.backendRun(convID)
	if run == nil {
		return
	}
	run.cancel()
	select {
	case <-run.done:
	case <-time.After(15 * time.Second):
	}
}

func (s *Server) normalizeFallbacks(names []string, current string) []string {
	current = strings.ToLower(strings.TrimSpace(current))
	seen := map[string]bool{"": true, current: true}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if seen[name] || !s.agents.Has(name) {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// resolveBackendSelection validates a create request. There is no native
// executor anymore, so a backend is required (explicit or via -backend).
// The special name "auto" resolves to the first ready agent and gives the
// conversation the remaining agents as its automatic fallback chain.
func (s *Server) resolveBackendSelection(ctx context.Context, raw string, fallback []string) (string, []string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(s.defaultBackend))
	}
	if name == "" {
		return "", nil, fmt.Errorf("请选择执行者（启动时用 -backend 指定，或在请求里传 backend）")
	}
	if isAutoBackend(name) {
		chosen := s.selectAutoBackend(ctx, nil)
		if chosen == "" {
			return "", nil, fmt.Errorf("没有可用的底层 Agent；请先安装/启动一个 agent，或在 backends.json 里配置")
		}
		names := fallback
		if len(names) == 0 {
			names = s.autoFallbackNames(chosen)
		}
		return chosen, s.normalizeFallbacks(names, chosen), nil
	}
	if !s.agents.Has(name) {
		return "", nil, fmt.Errorf("未知的底层 Agent %q；可在 backends.json 里添加配置", name)
	}
	if fallback == nil {
		fallback = s.defaultFallbacks
	}
	return name, s.normalizeFallbacks(fallback, name), nil
}

func (s *Server) handleListBackends(w http.ResponseWriter, r *http.Request) {
	// Agents that implement the optional check-in capability are marked so
	// the UI can decide which ones the one-click check-in can start.
	infos := s.agents.List(r.Context())
	for i := range infos {
		if infos[i].Checkin {
			continue
		}
		if ex, err := s.agents.Executor(infos[i].Name); err == nil {
			_, infos[i].Checkin = ex.(agent.Checkiner)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backends": infos,
		"default":  s.defaultBackend,
		"workdir":  s.workdir,
		"platform": runtime.GOOS,
	})
}

func (s *Server) handleSetConversationBackend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Backend         string    `json:"backend"`
		BackendFallback *[]string `json:"backend_fallback"`
		Reason          string    `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	c, err := s.loadConv(r.PathValue("id"))
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	if s.backendRun(c.ID) != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "底层 Agent 正在执行本轮；请等待完成或先中止，再切换"})
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.Backend))
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请选择执行者"})
		return
	}
	auto := isAutoBackend(target)
	if auto {
		target = s.selectAutoBackend(r.Context(), nil)
		if target == "" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "没有可用的底层 Agent"})
			return
		}
	} else {
		if !s.agents.Has(target) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("未知的底层 Agent %q", target)})
			return
		}
		if d, derr := s.agents.Executor(target); derr != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": derr.Error()})
			return
		} else if aerr := d.Available(r.Context()); aerr != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": aerr.Error()})
			return
		}
	}

	s.mu.Lock()
	latest, lerr := loadConversation(s.dataDir, c.ID)
	if lerr == nil {
		*c = *latest
	}
	from := backendName(c)
	wasAuto := c.BackendAuto
	s.logger.Info("backend switch", "conv", c.ID, "from", from, "to", target, "auto", auto, "reason", req.Reason)
	if auto {
		c.BackendAuto = true
		if from != target {
			c.Backend = target
			c.NeedsHandoff = len(c.Messages) > 0
			c.BackendSwitches = append(c.BackendSwitches, BackendSwitch{
				From: from, To: target, Reason: req.Reason, At: time.Now().UTC(),
			})
			if len(c.BackendSwitches) > 32 {
				c.BackendSwitches = append([]BackendSwitch(nil), c.BackendSwitches[len(c.BackendSwitches)-32:]...)
			}
			c.appendMessage("system", kindNotice, backendAutoSwitchNotice(from, target), "backend_switched")
		} else if !wasAuto {
			c.appendMessage("system", kindNotice, backendAutoNotice(target), "backend_switched")
		}
		if req.BackendFallback != nil && len(*req.BackendFallback) > 0 {
			c.BackendFallback = s.normalizeFallbacks(*req.BackendFallback, target)
		} else {
			c.BackendFallback = s.normalizeFallbacks(s.autoFallbackNames(target), target)
		}
	} else {
		c.BackendAuto = false
		if from != target {
			c.Backend = target
			c.NeedsHandoff = len(c.Messages) > 0
			c.BackendSwitches = append(c.BackendSwitches, BackendSwitch{
				From: from, To: target, Reason: req.Reason, At: time.Now().UTC(),
			})
			if len(c.BackendSwitches) > 32 {
				c.BackendSwitches = append([]BackendSwitch(nil), c.BackendSwitches[len(c.BackendSwitches)-32:]...)
			}
			c.appendMessage("system", kindNotice, backendSwitchNotice(from, target), "backend_switched")
		} else if wasAuto {
			c.appendMessage("system", kindNotice,
				fmt.Sprintf("已关闭自动选择执行者，固定使用 %s。上层对话全部保留。", target),
				"backend_switched")
		}
		if req.BackendFallback != nil {
			c.BackendFallback = s.normalizeFallbacks(*req.BackendFallback, target)
		}
	}
	saveErr := saveConversation(s.dataDir, c)
	s.mu.Unlock()
	if saveErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": saveErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.viewConversation(c))
}

func backendSwitchNotice(from, to string) string {
	if from == "" {
		return fmt.Sprintf("底层 Agent 已切换到 %s。上层对话全部保留；下一轮会把会话摘要交接给它，由它在自己的窗口里接着做。", to)
	}
	return fmt.Sprintf("底层 Agent 已切换：%s → %s。上层对话全部保留；下一轮会把会话摘要交接给 %s，让它接着做。", from, to, to)
}

func backendAutoNotice(current string) string {
	return fmt.Sprintf("已开启自动选择执行者，当前使用 %s。之后它不可用或额度用尽时，divvy 会按顺序自动换下一个可用 Agent，并带上会话摘要。模型不固定，由当前 Agent 的 Auto/默认设置决定。", current)
}

func backendAutoSwitchNotice(from, to string) string {
	if from == "" {
		from = "无"
	}
	return fmt.Sprintf("已开启自动选择执行者：%s → %s。上层对话全部保留；之后不可用或额度用尽会自动换下一个，模型由当前 Agent 的 Auto/默认设置决定。", from, to)
}

func delegateContextNote(backendName string) string {
	return fmt.Sprintf("本对话由 divvy 持有上层会话，当前执行者是 %s 应用：divvy 直接把请求输入它的窗口并读取输出，不代理它的 API。切换执行者不会清空这里的消息；下一轮会把会话摘要交接给新 Agent，额度用尽时可按备选链自动切换。", backendName)
}

// startDelegateTurn persists the user turn, registers the live run, and
// launches the driver loop. The upper transcript is written first so a crash
// cannot lose the request.
func (s *Server) startDelegateTurn(c *Conversation, userText, intro string) error {
	name := backendName(c)
	if name == "" {
		return fmt.Errorf("没有选择底层 Agent")
	}
	if !s.agents.Has(name) {
		return fmt.Errorf("未知的底层 Agent：%s", name)
	}
	drv, err := s.agents.Executor(name)
	if err != nil {
		return err
	}
	if err := drv.Available(context.Background()); err != nil {
		return err
	}

	prompt := fmt.Sprintf("工作目录：%s\n\n%s", c.WorkDir, strings.TrimSpace(userText))
	memory := conversationMemory(c)
	worklog := strings.Join(c.WorkLog, "\n")
	force := c.NeedsHandoff
	handoff := ""
	if force || memory != "" || worklog != "" {
		transcript, _ := s.writeHandoffTranscript(c)
		handoff = agent.BuildHandoff("", name, c.WorkDir, memory, worklog, transcript)
	}

	ctx, cancel := context.WithCancel(context.Background())
	run := &backendRun{cancel: cancel, done: make(chan struct{})}

	s.mu.Lock()
	latest, lerr := loadConversation(s.dataDir, c.ID)
	if lerr == nil {
		*c = *latest
	}
	if s.runs[c.ID] != nil {
		s.mu.Unlock()
		cancel()
		return errConversationRunning
	}
	lockKey := canonicalPath(c.WorkDir)
	if owner, ok := s.workdirLocks[lockKey]; ok && owner != c.ID {
		s.mu.Unlock()
		cancel()
		return fmt.Errorf("工作区正在被另一个对话使用（%s）", owner)
	}
	if err := s.acquireBackendLocked(name, c.ID); err != nil {
		s.mu.Unlock()
		cancel()
		return err
	}
	var sharePrev string
	handoff, force, sharePrev, _ = s.prepareSharedBackend(name, c.ID, handoff, force)
	s.workdirLocks[lockKey] = c.ID
	s.runs[c.ID] = run
	if strings.TrimSpace(c.Title) == "" || c.Title == baseName(c.WorkDir) {
		c.Title = oneLine(userText, 80)
	}
	c.appendMessage("user", kindUser, userText, "")
	if strings.TrimSpace(intro) != "" {
		c.appendMessage("system", kindNotice, intro, "goal")
	}
	if sharePrev != "" {
		c.appendMessage("system", kindNotice, windowShareNotice(name, sharePrev, c.ID), "window_share")
	}
	c.appendMessage("system", kindRunStarted, delegateStartNotice(name, force), "")
	saveErr := saveConversation(s.dataDir, c)
	s.mu.Unlock()
	if saveErr != nil {
		s.removeBackendRun(c.ID, run)
		s.releaseWorkdir(c.ID, lockKey)
		s.releaseBackend(name, c.ID)
		cancel()
		return saveErr
	}

	s.logger.Info("delegate start",
		"conv", c.ID, "backend", name, "workdir", c.WorkDir,
		"prompt_len", len(prompt), "handoff_len", len(handoff), "force_handoff", force)
	go s.runDelegateLoop(ctx, c.ID, run, drv, name, prompt, handoff, force, lockKey, c.WorkDir)
	return nil
}

func delegateStartNotice(backendName string, handoff bool) string {
	if handoff {
		return fmt.Sprintf("已交给底层 Agent %s 执行本轮，并附带上层会话的接管摘要。运行中不能插入指令；可以等待完成，或中止本轮。", backendName)
	}
	return fmt.Sprintf("已交给底层 Agent %s 执行本轮。上层对话由 divvy 保留，完成后可以继续追问，也可以随时切换成别的底层 Agent。", backendName)
}

func (s *Server) releaseWorkdir(convID, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workdirLocks[key] == convID {
		delete(s.workdirLocks, key)
	}
}

// runDelegateLoop executes the turn, and on an exhausted quota walks the
// configured fallback chain: switch backend, rebuild the handoff, replay the
// same request.
func (s *Server) runDelegateLoop(ctx context.Context, convID string, run *backendRun, drv agent.Executor, name, prompt, handoff string, force bool, lockKey, workdir string) {
	currentName, currentDriver := name, drv
	currentHandoff, currentForce := handoff, force
	defer func() {
		s.removeBackendRun(convID, run)
		s.releaseWorkdir(convID, lockKey)
		s.releaseBackend(currentName, convID)
		close(run.done)
	}()

	tried := map[string]bool{currentName: true}

	for {
		reply, err := currentDriver.Turn(ctx, agent.Request{
			Prompt:         prompt,
			Handoff:        currentHandoff,
			ForceHandoff:   currentForce,
			ConversationID: convID,
			WorkDir:        workdir,
			Log:            s.turnLogger(convID, currentName),
		}, run.apply)
		if err == nil {
			s.finishDelegateTurn(convID, currentName, reply, nil)
			if g, workdir, ok := s.goalStatus(convID); ok && g.Active {
				s.runGoalLoop(ctx, convID, run, currentDriver, currentName, workdir)
			}
			return
		}
		if ctx.Err() != nil {
			s.finishDelegateTurn(convID, currentName, reply, context.Canceled)
			return
		}
		if errors.Is(err, agent.ErrQuotaExceeded) {
			if next, nextDriver := s.pickFreeFallback(convID, tried); next != "" {
				tried[next] = true
				if terr := s.transferBackend(convID, currentName, next); terr != nil {
					s.logger.Warn("delegate quota fallback busy", "conv", convID, "from", currentName, "to", next, "error", terr)
					continue
				}
				workdir, memory, worklog, transcript := s.delegateHandoffMaterial(convID)
				s.logger.Warn("delegate quota fallback", "conv", convID, "from", currentName, "to", next)
				notice := fmt.Sprintf("底层 Agent %s 报告额度/套餐已用尽，已自动切换到 %s 重试本轮；上层对话全部保留。", currentName, next)
				s.recordBackendSwitch(convID, currentName, next, "额度用尽，自动切换", notice)
				currentHandoff = agent.BuildHandoff(currentName, next, workdir, memory, worklog, transcript)
				currentHandoff, currentForce, _, _ = s.prepareSharedBackendUnlocked(next, convID, currentHandoff, true)
				currentName, currentDriver = next, nextDriver
				continue
			}
		}
		if errors.Is(err, agent.ErrUnavailable) && s.conversationAuto(convID) {
			if next, nextDriver := s.pickFreeFallback(convID, tried); next != "" {
				tried[next] = true
				if terr := s.transferBackend(convID, currentName, next); terr != nil {
					s.logger.Warn("delegate unavailable fallback busy", "conv", convID, "from", currentName, "to", next, "error", terr)
					continue
				}
				workdir, memory, worklog, transcript := s.delegateHandoffMaterial(convID)
				s.logger.Warn("delegate unavailable fallback", "conv", convID, "from", currentName, "to", next)
				notice := fmt.Sprintf("底层 Agent %s 当前不可用，已自动切换到 %s 重试本轮；上层对话全部保留。", currentName, next)
				s.recordBackendSwitch(convID, currentName, next, "执行者不可用，自动切换", notice)
				currentHandoff = agent.BuildHandoff(currentName, next, workdir, memory, worklog, transcript)
				currentHandoff, currentForce, _, _ = s.prepareSharedBackendUnlocked(next, convID, currentHandoff, true)
				currentName, currentDriver = next, nextDriver
				continue
			}
		}
		s.finishDelegateTurn(convID, currentName, reply, err)
		return
	}
}

func (s *Server) pickFallbackBackend(convID string, tried map[string]bool) string {
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return ""
	}
	for _, name := range c.BackendFallback {
		name = strings.ToLower(strings.TrimSpace(name))
		if tried[name] || backendName(c) == name || !s.agents.Has(name) {
			continue
		}
		d, derr := s.agents.Executor(name)
		if derr != nil {
			continue
		}
		if aerr := d.Available(context.Background()); aerr != nil {
			continue
		}
		return name
	}
	return ""
}

func (s *Server) delegateHandoffMaterial(convID string) (workdir, memory, worklog, transcript string) {
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return "", "", "", ""
	}
	transcript, _ = s.writeHandoffTranscript(c)
	return c.WorkDir, conversationMemory(c), strings.Join(c.WorkLog, "\n"), transcript
}

func (s *Server) conversationAuto(convID string) bool {
	c, err := loadConversation(s.dataDir, convID)
	return err == nil && c.BackendAuto
}

func (s *Server) recordBackendSwitch(convID, from, to, reason, notice string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return
	}
	c.Backend = to
	c.NeedsHandoff = true
	c.BackendSwitches = append(c.BackendSwitches, BackendSwitch{
		From: from, To: to, Reason: reason, At: time.Now().UTC(),
	})
	if len(c.BackendSwitches) > 32 {
		c.BackendSwitches = append([]BackendSwitch(nil), c.BackendSwitches[len(c.BackendSwitches)-32:]...)
	}
	c.appendMessage("system", kindNotice, notice, "backend_switch")
	_ = saveConversation(s.dataDir, c)
}

// finishDelegateTurn writes the reply/outcome into the upper transcript.
func (s *Server) finishDelegateTurn(convID, name string, reply agent.Reply, turnErr error) {
	if turnErr != nil {
		s.logger.Error("delegate finish", "conv", convID, "backend", name, "error", turnErr)
	} else {
		s.logger.Info("delegate finish", "conv", convID, "backend", name, "reply_len", len(reply.Text), "fresh_thread", reply.FreshThread)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return
	}
	outcome := "completed"
	result := ""
	if turnErr != nil {
		outcome = "failed"
		if errors.Is(turnErr, context.Canceled) {
			outcome = "aborted"
		} else {
			result = turnErr.Error()
		}
	}
	if text := strings.TrimSpace(reply.Text); text != "" {
		c.appendMessageHTML("assistant", kindModelReply, text, "model", reply.HTML)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "底层 Agent %s %s。", name, delegateOutcomeText(outcome))
	if reply.FreshThread {
		b.WriteString(" 本轮附带了上层会话的接管摘要。")
	}
	if result != "" {
		b.WriteString(" ")
		b.WriteString(agent.Summarize(result, 600))
	}
	c.appendMessage("system", kindRunFinished, b.String(), outcome)
	c.appendWorkLog(compactDelegateTurn(lastUserText(c), name, outcome, reply.Text))
	if turnErr == nil {
		c.NeedsHandoff = false
	}
	_ = saveConversation(s.dataDir, c)
}

func delegateOutcomeText(outcome string) string {
	switch outcome {
	case "completed":
		return "已完成本轮"
	case "aborted":
		return "已中止本轮"
	default:
		return "执行失败"
	}
}

func compactDelegateTurn(userText, name, outcome, reply string) string {
	line := fmt.Sprintf("%s | 底层 %s %s", oneLine(userText, 200), name, outcome)
	if s := oneLine(reply, 120); s != "" {
		line += " | " + s
	}
	return line
}

func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

var (
	goalVerdictRe = regexp.MustCompile(`(?im)GOAL_VERDICT\s*[:：]\s*(PASS|FAIL)`)
	goalReasonRe  = regexp.MustCompile(`(?im)GOAL_REASON\s*[:：]\s*(.+)$`)
)

func goalJudgePrompt(g GoalState, workdir string) string {
	return fmt.Sprintf(`【divvy Goal 验收｜第 %d/%d 轮】
目标：%s
工作目录：%s

请检查当前工作区是否已经满足目标。只做验收和必要的只读核验，不要修改文件，也不要执行会改变状态的命令。
先简要列出证据，最后两行必须是：
GOAL_VERDICT: PASS
GOAL_REASON: 一句话原因
（未通过时第一行写 GOAL_VERDICT: FAIL）`, g.Round, g.MaxRounds, g.Objective, workdir)
}

func goalContinuePrompt(g GoalState, reason string) string {
	return fmt.Sprintf(`【divvy Goal 继续｜第 %d/%d 轮】
目标：%s
上一轮验收未通过：%s

请基于当前工作区继续完成目标，不要重复已完成的工作。完成后直接给出结果。`, g.Round, g.MaxRounds, g.Objective, reason)
}

func parseGoalVerdict(text string) (string, string) {
	text = strings.TrimSpace(text)
	verdict := ""
	if m := goalVerdictRe.FindStringSubmatch(text); len(m) == 2 {
		verdict = strings.ToUpper(strings.TrimSpace(m[1]))
	}
	reason := ""
	if m := goalReasonRe.FindStringSubmatch(text); len(m) == 2 {
		reason = strings.TrimSpace(m[1])
	}
	if reason == "" {
		reason = agent.Summarize(text, 300)
	}
	if reason == "" {
		reason = "验收未给出原因"
	}
	return verdict, reason
}

func (s *Server) runGoalLoop(ctx context.Context, convID string, run *backendRun, drv agent.Executor, name, workdir string) {
	for {
		g, wd, ok := s.goalStatus(convID)
		if !ok || !g.Active {
			return
		}
		if strings.TrimSpace(wd) != "" {
			workdir = wd
		}
		if ctx.Err() != nil {
			s.stopGoal(convID, "本轮被中止")
			return
		}

		run.apply(agent.Update{Kind: agent.UpdateStage, Text: fmt.Sprintf("Goal 验收第 %d/%d 轮…", g.Round, g.MaxRounds)})
		judgePrompt := goalJudgePrompt(g, workdir)
		judgeReply, err := drv.Turn(ctx, agent.Request{
			Prompt:         judgePrompt,
			ConversationID: convID,
			WorkDir:        workdir,
		}, func(u agent.Update) {
			if u.Kind == agent.UpdateStage {
				run.apply(u)
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				s.stopGoal(convID, "本轮被中止")
			} else {
				s.failGoal(convID, fmt.Sprintf("验收调用失败：%v", err))
			}
			return
		}

		verdict, reason := parseGoalVerdict(judgeReply.Text)
		if verdict == "PASS" {
			s.passGoal(convID, reason)
			return
		}
		if g.Round >= g.MaxRounds {
			s.failGoal(convID, "达到最大轮次，最后验收："+reason)
			return
		}

		nextRound := g.Round + 1
		if err := s.mutateGoal(convID, func(c *Conversation, gs *GoalState) {
			if !gs.Active {
				return
			}
			gs.Round = nextRound
			gs.LastReason = reason
			c.appendMessage("system", kindNotice,
				fmt.Sprintf("Goal 第 %d 轮验收未通过：%s。继续第 %d 轮。", nextRound-1, reason, nextRound),
				"goal_check")
		}); err != nil {
			s.failGoal(convID, err.Error())
			return
		}

		g.Round = nextRound
		g.LastReason = reason
		run.apply(agent.Update{Kind: agent.UpdateStage, Text: fmt.Sprintf("Goal 第 %d/%d 轮继续…", nextRound, g.MaxRounds)})
		reply, err := drv.Turn(ctx, agent.Request{
			Prompt:         goalContinuePrompt(g, reason),
			ConversationID: convID,
			WorkDir:        workdir,
		}, run.apply)
		if err != nil {
			if ctx.Err() != nil {
				s.stopGoal(convID, "本轮被中止")
			} else {
				s.failGoal(convID, fmt.Sprintf("继续执行失败：%v", err))
			}
			return
		}
		s.recordGoalWorker(convID, name, reply, nextRound)
	}
}

func (s *Server) recordGoalWorker(convID, name string, reply agent.Reply, round int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return
	}
	if text := strings.TrimSpace(reply.Text); text != "" {
		c.appendMessageHTML("assistant", kindModelReply, text, "model", reply.HTML)
	}
	c.appendMessage("system", kindRunFinished,
		fmt.Sprintf("Goal 第 %d 轮执行完成，继续验收。", round), "completed")
	c.appendWorkLog(compactDelegateTurn(fmt.Sprintf("Goal 第 %d 轮", round), name, "completed", reply.Text))
	_ = saveConversation(s.dataDir, c)
}

func (s *Server) passGoal(convID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil || c.Goal == nil || !c.Goal.Active {
		return
	}
	c.Goal.Active = false
	c.Goal.Status = goalStatusPassed
	c.Goal.LastReason = reason
	c.Goal.UpdatedAt = time.Now().UTC()
	c.appendMessage("system", kindNotice,
		fmt.Sprintf("Goal 已达成（第 %d/%d 轮）：%s", c.Goal.Round, c.Goal.MaxRounds, reason), "goal_passed")
	c.appendWorkLog(fmt.Sprintf("Goal 达成 | %s", oneLine(reason, 160)))
	_ = saveConversation(s.dataDir, c)
}

func (s *Server) failGoal(convID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil || c.Goal == nil || !c.Goal.Active {
		return
	}
	c.Goal.Active = false
	c.Goal.Status = goalStatusFailed
	c.Goal.LastReason = reason
	c.Goal.UpdatedAt = time.Now().UTC()
	c.appendMessage("system", kindNotice,
		fmt.Sprintf("Goal 未达成（第 %d/%d 轮）：%s", c.Goal.Round, c.Goal.MaxRounds, reason), "goal_failed")
	c.appendWorkLog(fmt.Sprintf("Goal 未达成 | %s", oneLine(reason, 160)))
	_ = saveConversation(s.dataDir, c)
}

func (s *Server) stopGoal(convID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil || c.Goal == nil || !c.Goal.Active {
		return
	}
	c.Goal.Active = false
	c.Goal.Status = goalStatusStopped
	c.Goal.LastReason = reason
	c.Goal.UpdatedAt = time.Now().UTC()
	c.appendMessage("system", kindNotice, "Goal 已停止："+reason, "goal_stopped")
	_ = saveConversation(s.dataDir, c)
}

package server

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	goalCmdNone   = ""
	goalCmdStart  = "start"
	goalCmdStop   = "stop"
	goalCmdStatus = "status"
	goalCmdHelp   = "help"
)

type goalCommand struct {
	Kind      string
	Objective string
}

// parseGoalCommand recognizes divvy's own /goal loop. It is deliberately a
// thin command parser: the actual worker and verifier are still Agent apps.
func parseGoalCommand(text string) goalCommand {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(text)
	if lower != "/goal" && !strings.HasPrefix(lower, "/goal ") && !strings.HasPrefix(lower, "/goal\t") {
		return goalCommand{}
	}
	rest := strings.TrimSpace(text[len("/goal"):])
	if rest == "" {
		return goalCommand{Kind: goalCmdStatus}
	}
	if strings.EqualFold(rest, "stop") {
		return goalCommand{Kind: goalCmdStop}
	}
	if strings.EqualFold(rest, "status") {
		return goalCommand{Kind: goalCmdStatus}
	}
	if strings.EqualFold(rest, "help") || strings.HasPrefix(rest, "?") {
		return goalCommand{Kind: goalCmdHelp}
	}
	if rest == "" {
		return goalCommand{Kind: goalCmdHelp}
	}
	return goalCommand{Kind: goalCmdStart, Objective: rest}
}

func (s *Server) goalStart(c *Conversation, cmd goalCommand) (*Conversation, error) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	latest, err := loadConversation(s.dataDir, c.ID)
	if err != nil {
		return nil, err
	}
	maxRounds := s.settings.GoalMaxRounds
	if maxRounds <= 0 {
		maxRounds = goalDefaultRounds
	}
	if maxRounds > goalMaxRounds {
		maxRounds = goalMaxRounds
	}
	latest.Goal = &GoalState{
		Active:    true,
		Objective: cmd.Objective,
		Round:     1,
		MaxRounds: maxRounds,
		Status:    goalStatusRunning,
		StartedAt: now,
		UpdatedAt: now,
	}
	if err := saveConversation(s.dataDir, latest); err != nil {
		return nil, err
	}
	return latest, nil
}

func (s *Server) mutateGoal(convID string, fn func(*Conversation, *GoalState)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := loadConversation(s.dataDir, convID)
	if err != nil {
		return err
	}
	if c.Goal == nil {
		return fmt.Errorf("goal 不存在")
	}
	fn(c, c.Goal)
	c.Goal.UpdatedAt = time.Now().UTC()
	return saveConversation(s.dataDir, c)
}

func (s *Server) goalStatus(convID string) (GoalState, string, bool) {
	c, err := loadConversation(s.dataDir, convID)
	if err != nil || c.Goal == nil {
		return GoalState{}, "", false
	}
	return *c.Goal, c.WorkDir, true
}

func goalSummary(g *GoalState) string {
	if g == nil {
		return "没有 Goal"
	}
	state := g.Status
	switch g.Status {
	case goalStatusRunning:
		state = "进行中"
	case goalStatusPassed:
		state = "已达成"
	case goalStatusFailed:
		state = "未达成"
	case goalStatusStopped:
		state = "已停止"
	}
	line := fmt.Sprintf("Goal %s：第 %d/%d 轮，目标：%s", state, g.Round, g.MaxRounds, g.Objective)
	if strings.TrimSpace(g.LastReason) != "" {
		line += "；最近验收：" + g.LastReason
	}
	return line
}

func (s *Server) handleGoalCommand(w http.ResponseWriter, r *http.Request, c *Conversation, cmd goalCommand) bool {
	switch cmd.Kind {
	case goalCmdNone:
		return false
	case goalCmdHelp:
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "用法：/goal <目标>；/goal status；/goal stop（轮数在设置里配置，默认 30）",
		})
		return true
	case goalCmdStatus:
		if c.Goal == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前对话没有 Goal"})
			return true
		}
		s.mu.Lock()
		latest, err := loadConversation(s.dataDir, c.ID)
		if err == nil {
			latest.appendMessage("system", kindNotice, goalSummary(latest.Goal), "goal_status")
			err = saveConversation(s.dataDir, latest)
			c = latest
		}
		s.mu.Unlock()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, s.viewConversation(c))
		return true
	case goalCmdStop:
		latest, err := loadConversation(s.dataDir, c.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		if latest.Goal == nil || !latest.Goal.Active {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前没有进行中的 Goal"})
			return true
		}
		s.logger.Info("goal stop requested", "conv", c.ID)
		if s.backendRun(c.ID) != nil {
			s.stopBackendRun(c.ID)
		}
		_ = s.mutateGoal(c.ID, func(_ *Conversation, g *GoalState) {
			if g.Active {
				g.Active = false
				g.Status = goalStatusStopped
				g.LastReason = "用户停止"
			}
		})
		s.mu.Lock()
		latest, err = loadConversation(s.dataDir, c.ID)
		if err == nil {
			latest.appendMessage("system", kindNotice, "Goal 已停止。", "goal_stopped")
			err = saveConversation(s.dataDir, latest)
			c = latest
		}
		s.mu.Unlock()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, s.viewConversation(c))
		return true
	case goalCmdStart:
		if s.backendRun(c.ID) != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "底层 Agent 正在执行；请先中止或等待完成"})
			return true
		}
		s.logger.Info("goal start", "conv", c.ID, "objective", cmd.Objective, "max_rounds", s.settings.GoalMaxRounds)
		updated, err := s.goalStart(c, cmd)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		maxRounds := updated.Goal.MaxRounds
		intro := fmt.Sprintf("Goal 模式已启动：最多 %d 轮；每轮完成后由 divvy 调用 Agent 验收，未通过会自动继续。目标：%s", maxRounds, cmd.Objective)
		if err := s.startDelegateTurn(updated, cmd.Objective, intro); err != nil {
			_ = s.mutateGoal(c.ID, func(_ *Conversation, g *GoalState) {
				g.Active = false
				g.Status = goalStatusFailed
				g.LastReason = err.Error()
			})
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return true
		}
		reloaded, err := loadConversation(s.dataDir, c.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusAccepted, s.viewConversation(reloaded))
		return true
	}
	return false
}

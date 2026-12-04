package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"
)

// conversationView is the API shape: the persisted thread plus live executor
// state while a turn is running.
type conversationView struct {
	Conversation
	ContextNote       string `json:"context_note"`
	ShareWarning      string `json:"share_warning,omitempty"`
	RunPhase          string `json:"run_phase,omitempty"`
	BackendActive     bool   `json:"backend_active,omitempty"`
	BackendStage      string `json:"backend_stage,omitempty"`
	LiveAssistant     string `json:"live_assistant,omitempty"`
	LiveAssistantHTML string `json:"live_assistant_html,omitempty"`
}

type createConversationRequest struct {
	WorkDir         string   `json:"workdir"`
	Backend         string   `json:"backend"`
	BackendFallback []string `json:"backend_fallback"`
	Title           string   `json:"title"`
}

func (s *Server) handleListConversations(w http.ResponseWriter, _ *http.Request) {
	list, err := listConversations(s.dataDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	views := make([]conversationView, 0, len(list))
	for _, c := range list {
		// Old task-tree/native conversations have no executor and cannot run
		// in the proxy anymore; keep them on disk but out of the picker.
		if backendName(c) == "" {
			continue
		}
		views = append(views, s.viewConversation(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": views})
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var req createConversationRequest
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	abs, err := resolveExistingDir(req.WorkDir)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	auto := s.autoRequested(req.Backend)
	name, fallbacks, berr := s.resolveBackendSelection(r.Context(), req.Backend, req.BackendFallback)
	if berr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": berr.Error()})
		return
	}
	c, err := newConversation(abs, req.Title, name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	c.BackendAuto = auto
	c.BackendFallback = fallbacks
	s.logger.Info("conversation create", "conv", c.ID, "workdir", abs, "backend", name, "auto", auto, "fallbacks", fallbacks)
	s.mu.Lock()
	err = saveConversation(s.dataDir, c)
	s.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, s.viewConversation(c))
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadConv(r.PathValue("id"))
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.viewConversation(c))
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := s.loadConv(id)
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	if s.backendRun(c.ID) != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "对话正在执行；请先中止再删除"})
		return
	}
	s.logger.Info("conversation delete", "conv", id, "workdir", c.WorkDir)
	if err := deleteConversationFile(s.dataDir, id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = os.Remove(workdirHandoffTranscriptPath(c.WorkDir, id))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// handleRenameConversation updates just the display title. The workdir and
// transcript are untouched, so renaming never changes the underlying thread.
func (s *Server) handleRenameConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "标题不能为空"})
		return
	}
	if utf8.RuneCountInString(title) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "标题不能超过 120 个字符"})
		return
	}
	id := r.PathValue("id")
	c, err := s.loadConv(id)
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	latest, err := loadConversation(s.dataDir, id)
	if err == nil {
		latest.Title = title
		err = saveConversation(s.dataDir, latest)
		c = latest
	}
	s.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.logger.Info("conversation rename", "conv", id, "title", title)
	writeJSON(w, http.StatusOK, s.viewConversation(c))
}

// handleExportConversation streams the upper transcript as Markdown. Filenames
// use only the validated conversation id so no user-controlled header injection
// is possible; the display title is written inside the document instead.
func (s *Server) handleExportConversation(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadConv(r.PathValue("id"))
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	data := conversationMarkdown(c)
	if data == "" {
		data = fmt.Sprintf("# %s\n\n（还没有消息）\n", c.Title)
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.md\"", c.ID))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(data))
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	c, err := s.loadConv(r.PathValue("id"))
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	s.logger.Info("message post", "conv", c.ID, "text_len", len(text), "backend", backendName(c))
	if cmd := parseGoalCommand(text); cmd.Kind != goalCmdNone {
		if s.handleGoalCommand(w, r, c, cmd) {
			return
		}
	}
	if s.backendRun(c.ID) != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "底层 Agent 正在执行本轮；请等待完成或先中止"})
		return
	}
	if err := s.startDelegateTurn(c, text, ""); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	reloaded, err := loadConversation(s.dataDir, c.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, s.viewConversation(reloaded))
}

func (s *Server) handleAbortConversation(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadConv(r.PathValue("id"))
	if err != nil {
		writeJSON(w, statusForConvErr(err), map[string]string{"error": err.Error()})
		return
	}
	if s.backendRun(c.ID) == nil {
		writeJSON(w, http.StatusOK, s.viewConversation(c))
		return
	}
	s.stopBackendRun(c.ID)
	if c.Goal != nil && c.Goal.Active {
		_ = s.mutateGoal(c.ID, func(_ *Conversation, g *GoalState) {
			if g.Active {
				g.Active = false
				g.Status = goalStatusStopped
				g.LastReason = "本轮被中止"
			}
		})
	}
	reloaded, lerr := loadConversation(s.dataDir, c.ID)
	if lerr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": lerr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.viewConversation(reloaded))
}

func (s *Server) loadConv(id string) (*Conversation, error) {
	if !validConversationID(id) {
		return nil, errConversationNotFound
	}
	c, err := loadConversation(s.dataDir, id)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errConversationNotFound
		}
		return nil, err
	}
	return c, nil
}

var errConversationNotFound = errors.New("conversation not found")

func statusForConvErr(err error) int {
	if errors.Is(err, errConversationNotFound) || os.IsNotExist(err) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func (s *Server) viewConversation(c *Conversation) conversationView {
	v := conversationView{
		Conversation: *c,
		ContextNote:  delegateContextNote(backendName(c)),
		ShareWarning: s.shareWarningFor(c),
	}
	if run := s.backendRun(c.ID); run != nil {
		stage, live, liveHTML := run.snapshotState()
		v.RunPhase = "running"
		v.BackendActive = true
		v.BackendStage = stage
		v.LiveAssistant = live
		v.LiveAssistantHTML = liveHTML
	}
	return v
}

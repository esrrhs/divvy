package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Conversation is one persistent upper-layer thread. divvy owns this
// transcript; the underlying agent app can change without losing it.
type Conversation struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	WorkDir   string    `json:"workdir"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Messages []ConvMessage `json:"messages"`
	WorkLog  []string      `json:"work_log"`

	// Backend is the external agent app that executes turns. Unlike the old
	// design there is no in-house/native executor anymore. BackendAuto means
	// divvy chose it and may fail over to another ready agent automatically.
	Backend     string `json:"backend"`
	BackendAuto bool   `json:"backend_auto,omitempty"`
	// BackendFallback is the ordered chain tried when the current app reports
	// an exhausted quota.
	BackendFallback []string        `json:"backend_fallback,omitempty"`
	BackendSwitches []BackendSwitch `json:"backend_switches,omitempty"`
	// NeedsHandoff asks the next turn to prepend the conversation brief.
	NeedsHandoff bool `json:"needs_handoff,omitempty"`
	// Goal is divvy's own execute/verify loop. It is independent of any
	// built-in goal mode in the underlying app.
	Goal *GoalState `json:"goal,omitempty"`
}

type GoalState struct {
	Active     bool      `json:"active"`
	Objective  string    `json:"objective"`
	Round      int       `json:"round"`
	MaxRounds  int       `json:"max_rounds"`
	Status     string    `json:"status"` // running | passed | failed | stopped
	LastReason string    `json:"last_reason,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// BackendSwitch is one recorded handover between underlying agents.
type BackendSwitch struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

// ConvMessage is one visible item in the conversation transcript.
type ConvMessage struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"` // user | system | assistant
	Kind      string    `json:"kind"` // user, run_started, run_finished, notice, model_reply
	Text      string    `json:"text"`
	HTML      string    `json:"html,omitempty"`
	Outcome   string    `json:"outcome,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	goalDefaultRounds = 30
	goalMaxRounds     = 200
	goalStatusRunning = "running"
	goalStatusPassed  = "passed"
	goalStatusFailed  = "failed"
	goalStatusStopped = "stopped"

	convMaxWorkLog     = 24
	memRecentTurns     = 6
	memRecentUserChars = 2000
	memRecentResChars  = 800
	memOldTurns        = 64
	memMaxBytes        = 32 << 10

	kindUser        = "user"
	kindRunStarted  = "run_started"
	kindRunFinished = "run_finished"
	kindNotice      = "notice"
	kindModelReply  = "model_reply"
)

func conversationsDir(dataDir string) string {
	return filepath.Join(dataDir, "conversations")
}

func conversationPath(dataDir, id string) string {
	return filepath.Join(conversationsDir(dataDir), id+".json")
}

func validConversationID(id string) bool {
	if !strings.HasPrefix(id, "conv_") {
		return false
	}
	if len(id) < 10 || len(id) > 80 {
		return false
	}
	for _, r := range id[5:] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func newConvID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "conv_" + time.Now().UTC().Format("20060102_150405") + "_" + hex.EncodeToString(b[:]), nil
}

func newMsgID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "msg_" + time.Now().UTC().Format("20060102_150405") + "_" + hex.EncodeToString(b[:])
}

func newConversation(workdir, title, backend string) (*Conversation, error) {
	id, err := newConvID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if strings.TrimSpace(title) == "" {
		title = filepath.Base(workdir)
	}
	return &Conversation{
		ID:              id,
		Title:           title,
		WorkDir:         workdir,
		CreatedAt:       now,
		UpdatedAt:       now,
		Messages:        []ConvMessage{},
		WorkLog:         []string{},
		Backend:         backend,
		BackendFallback: []string{},
		BackendSwitches: []BackendSwitch{},
	}, nil
}

func (c *Conversation) appendMessage(role, kind, text, outcome string) ConvMessage {
	msg := ConvMessage{
		ID:        newMsgID(),
		Role:      role,
		Kind:      kind,
		Text:      text,
		Outcome:   outcome,
		CreatedAt: time.Now().UTC(),
	}
	c.Messages = append(c.Messages, msg)
	c.UpdatedAt = msg.CreatedAt
	return msg
}

func (c *Conversation) appendMessageHTML(role, kind, text, outcome, html string) ConvMessage {
	msg := c.appendMessage(role, kind, text, outcome)
	if html != "" {
		msg.HTML = html
		c.Messages[len(c.Messages)-1].HTML = html
	}
	return msg
}

func (c *Conversation) appendWorkLog(entry string) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return
	}
	c.WorkLog = append(c.WorkLog, entry)
	if len(c.WorkLog) > convMaxWorkLog {
		c.WorkLog = append([]string(nil), c.WorkLog[len(c.WorkLog)-convMaxWorkLog:]...)
	}
}

func saveConversation(dataDir string, c *Conversation) error {
	if c == nil {
		return fmt.Errorf("cannot save nil conversation")
	}
	if !validConversationID(c.ID) {
		return fmt.Errorf("invalid conversation id")
	}
	c.UpdatedAt = time.Now().UTC()

	dir := conversationsDir(dataDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create conversations dir: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode conversation: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "conv_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp conversation file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write conversation: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		renameErr = os.Rename(tmpPath, conversationPath(dataDir, c.ID))
		if renameErr == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = os.Remove(tmpPath)
	return fmt.Errorf("replace conversation file: %w", renameErr)
}

func loadConversation(dataDir, id string) (*Conversation, error) {
	if !validConversationID(id) {
		return nil, fmt.Errorf("invalid conversation id")
	}
	path := conversationPath(dataDir, id)
	data, err := os.ReadFile(path)
	for attempt := 0; attempt < 5 && err != nil && !os.IsNotExist(err); attempt++ {
		time.Sleep(10 * time.Millisecond)
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	var c Conversation
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse conversation %s: %w", id, err)
	}
	if c.ID != id {
		return nil, fmt.Errorf("conversation id mismatch")
	}
	normalizeConversation(&c)
	return &c, nil
}

// normalizeConversation keeps the API shape stable: an empty conversation
// must expose [] rather than null for list fields.
func normalizeConversation(c *Conversation) {
	if c.Messages == nil {
		c.Messages = []ConvMessage{}
	}
	if c.WorkLog == nil {
		c.WorkLog = []string{}
	}
	if c.Goal != nil {
		c.Goal.Objective = strings.TrimSpace(c.Goal.Objective)
		if c.Goal.MaxRounds <= 0 {
			c.Goal.MaxRounds = goalDefaultRounds
		}
		if c.Goal.MaxRounds > goalMaxRounds {
			c.Goal.MaxRounds = goalMaxRounds
		}
		if c.Goal.Round <= 0 {
			c.Goal.Round = 1
		}
		if c.Goal.Status == "" {
			c.Goal.Status = goalStatusRunning
			c.Goal.Active = true
		}
	}
	if c.BackendFallback == nil {
		c.BackendFallback = []string{}
	}
	if c.BackendSwitches == nil {
		c.BackendSwitches = []BackendSwitch{}
	}
}

func listConversations(dataDir string) ([]*Conversation, error) {
	dir := conversationsDir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]*Conversation, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		c, err := loadConversation(dataDir, id)
		if err != nil {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func deleteConversationFile(dataDir, id string) error {
	if !validConversationID(id) {
		return fmt.Errorf("invalid conversation id")
	}
	err := os.Remove(conversationPath(dataDir, id))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(handoffTranscriptPath(dataDir, id))
	return nil
}

func handoffTranscriptPath(dataDir, id string) string {
	return filepath.Join(dataDir, "handoffs", id+".md")
}

func workdirHandoffTranscriptPath(workdir, id string) string {
	return filepath.Join(workdir, ".divvy", "handoffs", id+".md")
}

// writeHandoffTranscript exports the full upper transcript for the next app.
// The handoff brief is deliberately compressed; this file is the lossless
// fallback for long conversations and is only referenced by path.
// conversationMarkdown renders the full upper transcript as Markdown. It is
// shared by the handoff file and the user-facing /export endpoint so an
// exported conversation matches what the next agent receives.
func conversationMarkdown(c *Conversation) string {
	if c == nil || len(c.Messages) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# divvy 上层会话完整记录\n\n")
	fmt.Fprintf(&b, "- 对话：%s\n", c.ID)
	fmt.Fprintf(&b, "- 标题：%s\n", c.Title)
	fmt.Fprintf(&b, "- 工作目录：%s\n", c.WorkDir)
	fmt.Fprintf(&b, "- 导出时间：%s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- 总轮次：%d\n\n---\n\n", len(groupConvTurns(c)))
	for _, m := range c.Messages {
		label := m.Kind
		switch m.Kind {
		case kindUser:
			label = "用户"
		case kindModelReply:
			label = "助手"
		case kindRunStarted:
			label = "开始执行"
		case kindRunFinished:
			label = "执行结束"
		case kindNotice:
			label = "系统提示"
		}
		if m.Outcome != "" {
			label += "（" + m.Outcome + "）"
		}
		fmt.Fprintf(&b, "## %s · %s\n\n%s\n\n", m.CreatedAt.UTC().Format("2006-01-02 15:04:05Z"), label, m.Text)
	}
	return b.String()
}

func (s *Server) writeHandoffTranscript(c *Conversation) (string, error) {
	data := conversationMarkdown(c)
	if data == "" {
		return "", nil
	}
	var path string
	if c.WorkDir != "" {
		primary := workdirHandoffTranscriptPath(c.WorkDir, c.ID)
		if err := writeHandoffFile(primary, data); err == nil {
			path = primary
			ensureDivvyGitignore(c.WorkDir)
		}
	}
	if path == "" {
		secondary := handoffTranscriptPath(s.dataDir, c.ID)
		if err := writeHandoffFile(secondary, data); err != nil {
			return "", err
		}
		path = secondary
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return path, nil
}

// ensureDivvyGitignore keeps the handoff directory invisible to git in the
// user's project. It never overwrites an existing .gitignore.
func ensureDivvyGitignore(workdir string) {
	path := filepath.Join(workdir, ".divvy", ".gitignore")
	if _, err := os.Stat(path); err == nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte("*\n"), 0o644)
}

func writeHandoffFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "handoff_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// conversationMemory compresses the upper transcript for a handoff. Recent
// turns keep the user request and the final answer; older turns collapse to
// one line each. It is budgeted from the newest side: recent turns are always
// kept, then older turns are added newest-first until the byte budget is
// full. A long conversation therefore loses its earliest turns, never the
// context immediately before the takeover.
func conversationMemory(c *Conversation) string {
	if c == nil || len(c.Messages) == 0 {
		return ""
	}
	turns := groupConvTurns(c)
	if len(turns) == 0 {
		return ""
	}
	recentFrom := 0
	if len(turns) > memRecentTurns {
		recentFrom = len(turns) - memRecentTurns
	}

	var recent strings.Builder
	for i := recentFrom; i < len(turns); i++ {
		recent.WriteString(turns[i].detailed())
	}
	recentText := recent.String()
	// Reserve room for the headers and the omission note.
	budget := memMaxBytes - 512
	if len(recentText) > budget {
		recentText = truncateBytes(recentText, budget) + "\n...(最近轮次过长，已截断)\n"
	}
	oldBudget := budget - len(recentText)

	var old []string
	used := 0
	firstIncluded := recentFrom
	for i := recentFrom - 1; i >= 0 && len(old) < memOldTurns; i-- {
		text := fmt.Sprintf("%d. %s\n", i+1, turns[i].compact())
		if used+len(text) > oldBudget {
			break
		}
		old = append(old, text)
		used += len(text)
		firstIncluded = i
	}

	var b strings.Builder
	fmt.Fprintf(&b, "会话轮次：共 %d 轮；最近 %d 轮为完整记录，更早轮次为压缩摘要。\n", len(turns), len(turns)-recentFrom)
	if firstIncluded > 0 {
		fmt.Fprintf(&b, "最早的 %d 轮已省略；工作区文件才是事实来源。\n", firstIncluded)
	}
	for i := len(old) - 1; i >= 0; i-- {
		b.WriteString(old[i])
	}
	if recentFrom < len(turns) {
		b.WriteString("最近几轮完整记录：\n")
	}
	b.WriteString(recentText)
	return strings.TrimSpace(b.String())
}

type convTurn struct {
	user      string
	assistant string
	outcome   string
	result    string
}

func (t convTurn) compact() string {
	line := fmt.Sprintf("User: %s", oneLine(t.user, 200))
	if t.outcome != "" {
		line += " | Outcome: " + t.outcome
	}
	if t.assistant != "" {
		line += " | Assistant: " + oneLine(t.assistant, 160)
	} else if t.outcome != "completed" {
		if s := oneLine(t.result, 160); s != "" {
			line += " | Result: " + s
		}
	}
	return line
}

func (t convTurn) detailed() string {
	var b strings.Builder
	fmt.Fprintf(&b, "User: %s\n", oneLine(t.user, memRecentUserChars))
	if t.outcome != "" {
		fmt.Fprintf(&b, "Outcome: %s\n", t.outcome)
	}
	if t.assistant != "" {
		fmt.Fprintf(&b, "Assistant: %s\n", oneLine(t.assistant, memRecentResChars))
	}
	if t.outcome != "completed" {
		if s := oneLine(t.result, memRecentResChars); s != "" {
			fmt.Fprintf(&b, "Result: %s\n", s)
		}
	}
	return b.String()
}

func groupConvTurns(c *Conversation) []convTurn {
	var turns []convTurn
	for _, m := range c.Messages {
		switch m.Kind {
		case kindUser:
			turns = append(turns, convTurn{user: m.Text})
		case kindModelReply:
			if len(turns) == 0 || strings.TrimSpace(m.Text) == "" {
				continue
			}
			last := &turns[len(turns)-1]
			if last.assistant != "" {
				last.assistant += "\n" + m.Text
			} else {
				last.assistant = m.Text
			}
		case kindRunFinished:
			if len(turns) == 0 {
				continue
			}
			turns[len(turns)-1].outcome = m.Outcome
			turns[len(turns)-1].result = m.Text
		}
	}
	return turns
}

func oneLine(s string, max int) string {
	return truncateBytes(strings.Join(strings.Fields(s), " "), max)
}

// truncateBytes cuts at a UTF-8 boundary: transcripts regularly contain
// Chinese, and slicing at an arbitrary byte used to produce invalid UTF-8 in
// the handoff sent to the next app.
func truncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func lastUserText(c *Conversation) string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == "user" {
			return c.Messages[i].Text
		}
	}
	return ""
}

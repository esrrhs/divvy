package cdp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// cdpSurface maps the page actions onto backends.Surface: connect/open,
// baseline, composer, send button and assistant messages. Turn policy lives
// in backends.RunTurn.
type cdpSurface struct {
	driver   *Driver
	pg       page
	targetID string

	bodyMode          bool
	baselineAssistant assistantSnap
	baselineBody      string
	prompt            string
	freshTask         bool
	log               *slog.Logger
}

func (s *cdpSurface) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (s *cdpSurface) Open(ctx context.Context) error {
	if err := backends.RestoreWindowsByProcess(s.driver.profile.ProcessNames); err != nil {
		return err
	}
	pg, targetID, err := s.driver.connect(ctx)
	if err != nil {
		return err
	}
	s.pg, s.targetID = pg, targetID
	s.logger().Info("cdp open", "profile", s.driver.profile.Name, "target", targetID)
	ready, _ := pg.ComposerReady(ctx)
	if !ready && strings.TrimSpace(s.driver.profile.CDP.NewChatButton) != "" {
		s.logger().Info("cdp new chat", "profile", s.driver.profile.Name)
		_, _ = pg.Click(ctx, s.driver.profile.CDP.NewChatButton)
	}
	if err := s.driver.waitComposer(ctx, pg); err != nil {
		s.logger().Error("cdp composer unavailable", "profile", s.driver.profile.Name, "error", err)
		_ = pg.Close()
		return err
	}
	return nil
}

func (s *cdpSurface) Setup(ctx context.Context, req backends.Request) error {
	cfg := s.driver.profile.CDP.Setup
	if cfg == nil {
		return nil
	}
	key := req.ConversationID
	if key == "" {
		key = req.WorkDir
	}
	d := s.driver
	fresh := d.sessionConv != key || d.sessionTarget != s.targetID
	s.logger().Info("cdp setup", "profile", d.profile.Name, "fresh", fresh, "workdir", req.WorkDir)
	if fresh {
		started, err := s.startNewTask(ctx, cfg)
		if err != nil {
			s.logger().Warn("cdp setup new task failed; continuing", "profile", d.profile.Name, "error", err)
		}
		s.freshTask = started
		if err := s.ensureWorkspace(ctx, cfg, req.WorkDir); err != nil {
			// Workspace pickers are app-version sensitive. The prompt still
			// contains the absolute workdir and the app has full access, so do
			// not make the whole turn unusable when only the UI chip lags.
			s.logger().Warn("cdp setup workspace not applied; continuing with prompt workdir",
				"profile", d.profile.Name, "workdir", req.WorkDir, "error", err)
		}
		d.sessionConv = key
		d.sessionTarget = s.targetID
	}
	if err := s.ensurePermission(ctx, cfg); err != nil {
		s.logger().Error("cdp setup permission failed", "profile", d.profile.Name, "error", err)
		return err
	}
	return nil
}

func (s *cdpSurface) startNewTask(ctx context.Context, cfg *backends.SetupProfile) (bool, error) {
	if strings.TrimSpace(cfg.NewTaskButton) == "" && strings.TrimSpace(cfg.NewTaskText) == "" {
		return false, nil
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var ok bool
		var err error
		if strings.TrimSpace(cfg.NewTaskButton) != "" {
			ok, err = s.pg.Click(ctx, cfg.NewTaskButton)
		} else {
			ok, err = s.pg.ClickText(ctx, cfg.NewTaskText)
		}
		if err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("找不到新建任务按钮")
		}
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if err := s.driver.waitComposer(ctx, s.pg); err != nil {
		return false, err
	}
	return true, nil
}

func (s *cdpSurface) ensureWorkspace(ctx context.Context, cfg *backends.SetupProfile, workdir string) error {
	workdir = strings.TrimSpace(workdir)
	base := workspaceBase(workdir)
	if workdir == "" || base == "" {
		return nil
	}
	if strings.TrimSpace(cfg.WorkspaceButton) == "" && strings.TrimSpace(cfg.WorkspaceButtonText) == "" {
		return nil
	}
	if s.workspaceMatches(ctx, cfg, base) {
		s.logger().Debug("cdp workspace already set", "profile", s.driver.profile.Name, "base", base)
		return nil
	}
	s.logger().Info("cdp workspace switch", "profile", s.driver.profile.Name, "workdir", workdir)

	deadline := time.Now().Add(5 * time.Second)
	for {
		var ok bool
		var err error
		if strings.TrimSpace(cfg.WorkspaceButton) != "" {
			ok, err = s.pg.Click(ctx, cfg.WorkspaceButton)
		} else {
			ok, err = s.pg.ClickText(ctx, cfg.WorkspaceButtonText)
		}
		if err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("找不到工作区/文件夹选择器")
		}
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)

	if strings.TrimSpace(cfg.WorkspaceOption) == "" {
		return fmt.Errorf("未配置工作区选择项")
	}
	s.logger().Debug("cdp workspace option", "option", cfg.WorkspaceOption)
	ok := false
	deadline = time.Now().Add(3 * time.Second)
	for {
		var err error
		ok, err = s.pg.ClickText(ctx, cfg.WorkspaceOption)
		if err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("工作区菜单里没有找到 %q", cfg.WorkspaceOption)
		}
		time.Sleep(150 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if strings.TrimSpace(cfg.WorkspaceInput) != "" {
		if _, err := s.pg.FillInput(ctx, cfg.WorkspaceInput, base); err != nil {
			return fmt.Errorf("填写项目名失败：%w", err)
		}
	}
	if strings.TrimSpace(cfg.WorkspacePickButton) != "" {
		deadline = time.Now().Add(3 * time.Second)
		for {
			var err error
			ok, err = s.pg.ClickText(ctx, cfg.WorkspacePickButton)
			if err == nil && ok {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("没有找到 %q", cfg.WorkspacePickButton)
			}
			time.Sleep(150 * time.Millisecond)
		}
		time.Sleep(250 * time.Millisecond)
	}
	s.logger().Info("cdp native folder picker", "profile", s.driver.profile.Name, "workdir", workdir)
	if err := pickNativeFolder(ctx, workdir); err != nil {
		s.logger().Error("cdp native folder picker failed", "profile", s.driver.profile.Name, "workdir", workdir, "error", err)
		return err
	}
	if strings.TrimSpace(cfg.WorkspaceConfirm) != "" {
		deadline = time.Now().Add(4 * time.Second)
		for {
			var err error
			ok, err = s.pg.ClickText(ctx, cfg.WorkspaceConfirm)
			if err == nil && ok {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("没有找到 %q", cfg.WorkspaceConfirm)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if strings.TrimSpace(cfg.WorkspaceTrust) != "" {
		deadline = time.Now().Add(2 * time.Second)
		for {
			var err error
			ok, err = s.pg.ClickText(ctx, cfg.WorkspaceTrust)
			if err == nil && ok {
				s.logger().Info("cdp workspace trusted", "profile", s.driver.profile.Name)
				break
			}
			if time.Now().After(deadline) {
				// The folder may already be trusted, so the confirmation is not
				// shown. Continue and let the workspace verification decide.
				s.logger().Debug("cdp workspace trust prompt not shown", "profile", s.driver.profile.Name)
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	deadline = time.Now().Add(8 * time.Second)
	for {
		if s.workspaceMatches(ctx, cfg, base) {
			s.logger().Info("cdp workspace ready", "profile", s.driver.profile.Name, "base", base)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("工作区没有切换到 %s", workdir)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *cdpSurface) workspaceMatches(ctx context.Context, cfg *backends.SetupProfile, base string) bool {
	if strings.TrimSpace(cfg.WorkspaceButton) != "" {
		if text, err := s.pg.VisibleText(ctx, cfg.WorkspaceButton); err == nil && containsFold(text, base) {
			return true
		}
	}
	if strings.TrimSpace(cfg.WorkspaceButtonText) != "" {
		if text, err := s.pg.TextMatch(ctx, cfg.WorkspaceButtonText); err == nil && containsFold(text, base) {
			return true
		}
	}
	if body, err := s.pg.Body(ctx); err == nil && containsFold(body, base) {
		return true
	}
	return false
}

func (s *cdpSurface) ensurePermission(ctx context.Context, cfg *backends.SetupProfile) error {
	full := strings.TrimSpace(cfg.PermissionFull)
	if full == "" {
		return nil
	}
	re, err := regexp.Compile("(?m)" + full)
	if err != nil {
		return fmt.Errorf("permission_full 正则无效：%w", err)
	}
	_ = s.pg.PressKey(ctx, "Escape")
	time.Sleep(200 * time.Millisecond)
	if body, err := s.pg.Body(ctx); err == nil && re.MatchString(body) {
		s.logger().Debug("cdp permission already full", "profile", s.driver.profile.Name, "full", full)
		return nil
	}
	s.logger().Info("cdp permission switch", "profile", s.driver.profile.Name, "full", full)

	deadline := time.Now().Add(3 * time.Second)
	for {
		var ok bool
		var err error
		if strings.TrimSpace(cfg.PermissionButton) != "" {
			ok, err = s.pg.Click(ctx, cfg.PermissionButton)
		} else {
			ok, err = s.pg.ClickText(ctx, cfg.PermissionButtonText)
		}
		if err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("找不到权限设置")
		}
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)

	deadline = time.Now().Add(2 * time.Second)
	for {
		ok, err := s.pg.ClickText(ctx, full)
		if err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("权限菜单里没有找到 %q", full)
		}
		time.Sleep(150 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if body, err := s.pg.Body(ctx); err != nil || !re.MatchString(body) {
		return fmt.Errorf("权限没有切换到 %s", full)
	}
	s.logger().Info("cdp permission ready", "profile", s.driver.profile.Name, "full", full)
	return nil
}

func workspaceBase(path string) string {
	path = strings.TrimRight(path, `/\`)
	i := strings.LastIndexAny(path, `/\`)
	if i >= 0 {
		return path[i+1:]
	}
	return path
}

func containsFold(text, sub string) bool {
	return sub != "" && strings.Contains(strings.ToLower(text), strings.ToLower(sub))
}

func (s *cdpSurface) Begin(ctx context.Context) (bool, backends.Observation, error) {
	s.bodyMode = strings.TrimSpace(s.driver.profile.CDP.Assistant) == ""
	if s.bodyMode {
		body, err := s.pg.Body(ctx)
		if err != nil {
			return false, backends.Observation{}, err
		}
		s.baselineBody = body
	} else {
		snap, err := s.pg.Assistant(ctx)
		if err != nil {
			return false, backends.Observation{}, err
		}
		s.baselineAssistant = snap
	}
	buttons, chromeText, err := s.chrome(ctx)
	if err != nil {
		return false, backends.Observation{}, err
	}
	fresh := s.freshTask || s.driver.threadKey == "" || s.driver.threadKey != s.targetID
	return fresh, backends.Observation{
		Busy:   s.driver.busy.Match(buttons),
		Chrome: chromeText,
	}, nil
}

func (s *cdpSurface) Draft(ctx context.Context) (string, error) {
	if s.driver.profile.CDP.ReplaceDraft {
		return "", nil
	}
	return s.pg.ComposerText(ctx)
}

func (s *cdpSurface) Write(ctx context.Context, text string) error {
	s.prompt = text
	if s.driver.profile.CDP.EditorInput {
		s.logger().Debug("cdp editor input", "profile", s.driver.profile.Name, "text_len", len(text))
		ok, err := s.pg.EditorInsert(ctx, s.driver.profile.CDP.Composer, text)
		if err != nil {
			return err
		}
		if ok {
			probe := []rune(text)
			if len(probe) > 16 {
				probe = probe[:16]
			}
			if _, ok, err := s.waitComposerText(ctx, string(probe)); err != nil {
				return err
			} else if ok {
				s.logger().Info("cdp editor input applied", "profile", s.driver.profile.Name, "text_len", len(text))
				return nil
			}
		}
		s.logger().Warn("cdp editor input unavailable, falling back", "profile", s.driver.profile.Name)
	}
	if s.driver.profile.CDP.ReplaceDraft {
		if err := s.pg.SelectAllComposer(ctx); err != nil {
			return fmt.Errorf("找不到输入框：%w", err)
		}
	} else if err := s.pg.FocusComposer(ctx); err != nil {
		return fmt.Errorf("找不到输入框：%w", err)
	}
	if err := s.pg.InsertText(ctx, text); err != nil {
		return err
	}
	probe := []rune(text)
	if len(probe) > 16 {
		probe = probe[:16]
	}
	needle := string(probe)
	got, ok, err := s.waitComposerText(ctx, needle)
	if err != nil {
		return err
	}
	if !ok {
		// ProseMirror/Tiptap editors (MiniMax) can drop the first synthetic
		// insertion while the editor is still mounting. Replace once and
		// wait again instead of failing a turn that would have worked.
		if err := s.pg.SelectAllComposer(ctx); err != nil {
			return fmt.Errorf("输入框没有接受文本（当前内容：%q）", excerpt(got, 80))
		}
		if err := s.pg.InsertText(ctx, text); err != nil {
			return err
		}
		got, ok, err = s.waitComposerText(ctx, needle)
		if err != nil {
			return err
		}
	}
	if !ok {
		s.logger().Error("cdp composer rejected text", "profile", s.driver.profile.Name, "current", excerpt(got, 80))
		return fmt.Errorf("输入框没有接受文本（当前内容：%q）", excerpt(got, 80))
	}
	s.logger().Debug("cdp composer accepted text", "profile", s.driver.profile.Name, "text_len", len(text))
	return nil
}

// waitComposerText waits for the editor to apply an insertion. Chromium
// contenteditable widgets update their DOM asynchronously after
// Input.insertText, so an immediate read can race the editor's own state.
func (s *cdpSurface) waitComposerText(ctx context.Context, needle string) (string, bool, error) {
	var got string
	for attempt := 0; attempt < 20; attempt++ {
		text, err := s.pg.ComposerText(ctx)
		if err != nil {
			return got, false, err
		}
		got = text
		if strings.Contains(text, needle) {
			return text, true, nil
		}
		select {
		case <-ctx.Done():
			return got, false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return got, false, nil
}

func excerpt(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

func (s *cdpSurface) Submit(ctx context.Context) (bool, error) {
	if strings.TrimSpace(s.driver.profile.CDP.SendButton) != "" {
		ok, err := s.pg.ClickSend(ctx)
		if err == nil && ok {
			s.driver.threadKey = s.targetID
		}
		return ok, err
	}
	key := strings.TrimSpace(s.driver.profile.CDP.SubmitKey)
	if key == "" {
		key = "Enter"
	}
	if err := s.pg.PressKey(ctx, key); err != nil {
		return false, err
	}
	s.driver.threadKey = s.targetID
	return true, nil
}

func (s *cdpSurface) Observe(ctx context.Context) (backends.Observation, error) {
	reply := ""
	if s.bodyMode {
		body, err := s.pg.Body(ctx)
		if err != nil {
			return backends.Observation{}, err
		}
		reply = stripEcho(extractDelta(s.baselineBody, body), s.prompt)
	} else {
		snap, err := s.pg.Assistant(ctx)
		if err != nil {
			return backends.Observation{}, err
		}
		if snap.Count > s.baselineAssistant.Count || (snap.Last != "" && snap.Last != s.baselineAssistant.Last) {
			reply = snap.Last
		}
	}
	buttons, chromeText, err := s.chrome(ctx)
	if err != nil {
		return backends.Observation{}, err
	}
	return backends.Observation{
		Reply:  strings.TrimSpace(reply),
		Busy:   s.driver.busy.Match(buttons),
		Chrome: chromeText,
	}, nil
}

func (s *cdpSurface) chrome(ctx context.Context) (buttons, chrome string, err error) {
	snap, err := s.pg.Chrome(ctx)
	if err != nil {
		return "", "", err
	}
	buttons = strings.Join(snap.Buttons, "\n")
	native := backends.ScanNativeDialogs(s.driver.profile.ProcessNames)
	return buttons, backends.JoinChrome(buttons, native), nil
}

// RichHTML implements backends.RichRenderer for profiles that declare a
// ReplyRoot. Widgets (Mermaid diagrams and similar iframes) are captured as
// images and inlined.
func (s *cdpSurface) RichHTML(ctx context.Context) (string, error) {
	cfg := s.driver.profile.CDP
	if strings.TrimSpace(cfg.ReplyRoot) == "" {
		return "", nil
	}
	html, err := s.pg.RichReply(ctx, cfg.ReplyRoot, cfg.ReplyWidget)
	if err != nil {
		s.logger().Warn("cdp rich reply failed", "profile", s.driver.profile.Name, "error", err)
	} else {
		s.logger().Debug("cdp rich reply", "profile", s.driver.profile.Name, "html_len", len(html))
	}
	return html, err
}

func (s *cdpSurface) Close() error {
	if s.pg == nil {
		return nil
	}
	return s.pg.Close()
}

func stripEcho(delta, prompt string) string {
	delta = strings.TrimSpace(delta)
	prompt = strings.TrimSpace(prompt)
	if prompt != "" && strings.HasPrefix(delta, prompt) {
		return strings.TrimSpace(delta[len(prompt):])
	}
	return delta
}

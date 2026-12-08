package gui

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// setupPause is the short wait between UIA setup clicks. Tests may replace it.
var setupPause = func(d time.Duration) { time.Sleep(d) }

// pickFolder drives the native folder dialog. Tests may replace it.
var pickFolder = backends.PickNativeFolder

func (s *guiSurface) logger(req backends.Request) *slog.Logger {
	if req.Log != nil {
		return req.Log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (s *guiSurface) runSetup(ctx context.Context, req backends.Request) error {
	cfg := s.driver.profile.Setup
	if cfg == nil {
		return nil
	}
	key := strings.TrimSpace(req.ConversationID)
	if key == "" {
		key = strings.TrimSpace(req.WorkDir)
	}
	log := s.logger(req)
	winKey := windowKey(s.win)
	s.driver.stateMu.Lock()
	fresh := s.driver.sessionConv != key || s.driver.sessionWindow != winKey
	s.driver.stateMu.Unlock()
	log.Info("gui setup", "profile", s.driver.profile.Name, "fresh", fresh, "workdir", req.WorkDir)
	if fresh {
		if _, err := s.startNewTask(ctx, cfg); err != nil {
			log.Warn("gui setup new task failed; continuing", "profile", s.driver.profile.Name, "error", err)
		}
		if err := s.ensureWorkspace(ctx, cfg, req.WorkDir); err != nil {
			// Match CDP: workspace pickers are version-sensitive; the prompt
			// still carries the absolute workdir, so do not fail the turn.
			log.Warn("gui setup workspace not applied; continuing with prompt workdir",
				"profile", s.driver.profile.Name, "workdir", req.WorkDir, "error", err)
		}
		s.driver.stateMu.Lock()
		s.driver.sessionConv = key
		s.driver.sessionWindow = winKey
		s.driver.stateMu.Unlock()
	}
	if err := s.ensurePermission(ctx, cfg); err != nil {
		log.Error("gui setup permission failed", "profile", s.driver.profile.Name, "error", err)
		return err
	}
	return nil
}

func (s *guiSurface) startNewTask(ctx context.Context, cfg *backends.SetupProfile) (bool, error) {
	pattern := firstNonEmpty(cfg.NewTaskText, cfg.NewTaskButton)
	if pattern == "" {
		return false, nil
	}
	if err := s.clickNameDeadline(ctx, pattern, 5*time.Second); err != nil {
		return false, err
	}
	setupPause(300 * time.Millisecond)
	return true, nil
}

func (s *guiSurface) ensureWorkspace(ctx context.Context, cfg *backends.SetupProfile, workdir string) error {
	workdir = strings.TrimSpace(workdir)
	base := workspaceBase(workdir)
	if workdir == "" || base == "" {
		return nil
	}
	openPattern := firstNonEmpty(cfg.WorkspaceButtonText, cfg.WorkspaceButton)
	if openPattern == "" {
		return nil
	}
	if s.workspaceMatches(ctx, base) {
		return nil
	}
	if err := s.clickNameDeadline(ctx, openPattern, 5*time.Second); err != nil {
		return fmt.Errorf("找不到工作区/文件夹选择器：%w", err)
	}
	setupPause(400 * time.Millisecond)
	if opt := strings.TrimSpace(cfg.WorkspaceOption); opt != "" {
		if err := s.clickNameDeadline(ctx, opt, 3*time.Second); err != nil {
			return fmt.Errorf("工作区菜单里没有找到 %q：%w", opt, err)
		}
		setupPause(300 * time.Millisecond)
	}
	if input := strings.TrimSpace(cfg.WorkspaceInput); input != "" {
		ok, err := s.driver.auto.SetEdit(ctx, s.win.Hwnd, input, base)
		if err != nil {
			return fmt.Errorf("填写项目名失败：%w", err)
		}
		if !ok {
			return fmt.Errorf("填写项目名失败：找不到输入框")
		}
	}
	if pick := strings.TrimSpace(cfg.WorkspacePickButton); pick != "" {
		if err := s.clickNameDeadline(ctx, pick, 3*time.Second); err != nil {
			return fmt.Errorf("没有找到 %q：%w", pick, err)
		}
		setupPause(250 * time.Millisecond)
	}
	if err := pickFolder(ctx, workdir); err != nil {
		return err
	}
	if confirm := strings.TrimSpace(cfg.WorkspaceConfirm); confirm != "" {
		if err := s.clickNameDeadline(ctx, confirm, 4*time.Second); err != nil {
			return fmt.Errorf("没有找到 %q：%w", confirm, err)
		}
	}
	if trust := strings.TrimSpace(cfg.WorkspaceTrust); trust != "" {
		_ = s.clickNameDeadline(ctx, trust, 2*time.Second)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		if s.workspaceMatches(ctx, base) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("工作区没有切换到 %s", workdir)
		}
		setupPause(250 * time.Millisecond)
	}
}

func (s *guiSurface) workspaceMatches(ctx context.Context, base string) bool {
	snap, err := s.driver.auto.Dump(ctx, s.win.Hwnd)
	if err != nil || snap == nil {
		return false
	}
	hay := strings.ToLower(snap.Title + "\n" + snap.Flatten() + "\n" + strings.Join(snap.Buttons, "\n"))
	return strings.Contains(hay, strings.ToLower(base))
}

func (s *guiSurface) ensurePermission(ctx context.Context, cfg *backends.SetupProfile) error {
	full := strings.TrimSpace(cfg.PermissionFull)
	if full == "" {
		return nil
	}
	re, err := regexp.Compile("(?m)" + full)
	if err != nil {
		return fmt.Errorf("permission_full 正则无效：%w", err)
	}
	if s.permissionMatches(ctx, re) {
		return nil
	}
	openPattern := firstNonEmpty(cfg.PermissionButtonText, cfg.PermissionButton)
	if openPattern == "" {
		return fmt.Errorf("找不到权限设置")
	}
	if err := s.clickNameDeadline(ctx, openPattern, 3*time.Second); err != nil {
		return fmt.Errorf("找不到权限设置：%w", err)
	}
	setupPause(300 * time.Millisecond)
	if err := s.clickNameDeadline(ctx, full, 2*time.Second); err != nil {
		return fmt.Errorf("权限菜单里没有找到 %q：%w", full, err)
	}
	setupPause(300 * time.Millisecond)
	if !s.permissionMatches(ctx, re) {
		return fmt.Errorf("权限没有切换到 %s", full)
	}
	return nil
}

func (s *guiSurface) permissionMatches(ctx context.Context, re *regexp.Regexp) bool {
	snap, err := s.driver.auto.Dump(ctx, s.win.Hwnd)
	if err != nil || snap == nil {
		return false
	}
	hay := snap.Title + "\n" + snap.Flatten() + "\n" + strings.Join(snap.Buttons, "\n")
	return re.MatchString(hay)
}

func (s *guiSurface) clickNameDeadline(ctx context.Context, pattern string, wait time.Duration) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return fmt.Errorf("空的控件名正则")
	}
	deadline := time.Now().Add(wait)
	var last error
	for {
		ok, err := s.driver.auto.ClickName(ctx, s.win.Hwnd, pattern)
		if err != nil {
			last = err
		} else if ok {
			return nil
		} else {
			last = fmt.Errorf("未匹配到控件")
		}
		if time.Now().After(deadline) {
			if last == nil {
				last = fmt.Errorf("超时")
			}
			return last
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func workspaceBase(path string) string {
	path = strings.TrimRight(path, `/\`)
	return filepath.Base(path)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

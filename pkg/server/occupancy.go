package server

import (
	"fmt"
	"strings"

	"github.com/esrrhs/divvy/pkg/agent"
)

func windowShareNotice(backend, previous, current string) string {
	return fmt.Sprintf(
		"执行者 %s 的窗口刚被另一个对话 %s 使用。多个 divvy 对话共用同一应用窗口时无法彻底隔离底层线程，本轮会强制交接并附上隔离说明，避免把两个对话的上下文悄悄混在一起。当前对话是 %s。请尽量不要让多个对话同时指向同一个应用。",
		backend, previous, current,
	)
}

func windowShareWarning(backend, previous, current string) string {
	return fmt.Sprintf(
		"执行者 %s 的窗口最近被对话 %s 使用，与当前对话 %s 不是同一条底层线程。已强制交接并隔离；无法在同一窗口里做到完全隔离。",
		backend, previous, current,
	)
}

func backendBusyError(backend, owner string) error {
	return fmt.Errorf("执行者 %s 正被另一个对话占用（%s）。多个 divvy 对话不能同时操作同一应用窗口，否则上下文会串在一起。请等待或先中止那个对话", backend, owner)
}

// acquireBackendLocked marks backend as busy for convID. The caller must hold s.mu.
func (s *Server) acquireBackendLocked(backend, convID string) error {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" || convID == "" {
		return nil
	}
	if s.backendBusy == nil {
		s.backendBusy = map[string]string{}
	}
	if owner, ok := s.backendBusy[backend]; ok && owner != convID {
		return backendBusyError(backend, owner)
	}
	s.backendBusy[backend] = convID
	return nil
}

// releaseBackendLocked clears the busy mark and records the last occupant.
func (s *Server) releaseBackendLocked(backend, convID string) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" || s.backendBusy == nil {
		return
	}
	if s.backendBusy[backend] == convID {
		delete(s.backendBusy, backend)
		if s.backendLast == nil {
			s.backendLast = map[string]string{}
		}
		s.backendLast[backend] = convID
	}
}

func (s *Server) releaseBackend(backend, convID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseBackendLocked(backend, convID)
}

func (s *Server) previousBackendConvLocked(backend, convID string) string {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if s.backendLast == nil {
		return ""
	}
	prev := s.backendLast[backend]
	if prev == "" || prev == convID {
		return ""
	}
	return prev
}

func (s *Server) shareWarningFor(c *Conversation) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shareWarningForLocked(c)
}

func (s *Server) shareWarningForLocked(c *Conversation) string {
	name := backendName(c)
	if name == "" {
		return ""
	}
	if s.backendBusy != nil {
		if owner := s.backendBusy[name]; owner != "" && owner != c.ID {
			return windowShareWarning(name, owner, c.ID)
		}
	}
	if s.backendLast != nil {
		if prev := s.backendLast[name]; prev != "" && prev != c.ID {
			return windowShareWarning(name, prev, c.ID)
		}
	}
	return ""
}

func (s *Server) prepareSharedBackend(name, convID, handoff string, force bool) (string, bool, string, bool) {
	prev := s.previousBackendConvLocked(name, convID)
	if prev == "" {
		return handoff, force, "", false
	}
	fence := agent.IsolationFence(convID, prev, name)
	return agent.PrependIsolation(handoff, fence), true, prev, true
}

func (s *Server) transferBackend(convID, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))
	if to == "" || to == from {
		return s.acquireBackendLocked(from, convID)
	}
	// Acquire the target first so a busy fallback cannot drop the current lease.
	if err := s.acquireBackendLocked(to, convID); err != nil {
		return err
	}
	s.releaseBackendLocked(from, convID)
	return nil
}

func (s *Server) prepareSharedBackendUnlocked(name, convID, handoff string, force bool) (string, bool, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepareSharedBackend(name, convID, handoff, force)
}

func (s *Server) pickFreeFallback(convID string, tried map[string]bool) (string, agent.Executor) {
	for {
		next := s.pickFallbackBackend(convID, tried)
		if next == "" {
			return "", nil
		}
		s.mu.Lock()
		owner := ""
		if s.backendBusy != nil {
			owner = s.backendBusy[next]
		}
		s.mu.Unlock()
		if owner != "" && owner != convID {
			tried[next] = true
			continue
		}
		d, err := s.agents.Executor(next)
		if err != nil {
			tried[next] = true
			continue
		}
		return next, d
	}
}

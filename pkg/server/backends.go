package server

import (
	"net/http"
	"runtime"
	"strings"
)

// autoBackendName is the pseudo-agent the UI can pass to mean "all registered
// backends in priority order". Concrete priority lives behind the
// agent.Supervisor adapter.
const autoBackendName = "auto"

func isAutoBackend(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), autoBackendName)
}

func (s *Server) handleListBackends(w http.ResponseWriter, r *http.Request) {
	// Checkin marks agents whose profile declares a daily entry (registry
	// decides that), so the UI never offers a plain chat app to the one-click
	// check-in just because its driver type is capable.
	infos := s.agents.List(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"backends": infos,
		"platform": runtime.GOOS,
	})
}

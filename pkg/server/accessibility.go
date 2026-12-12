package server

import (
	"errors"
	"net/http"
)

var errAccessibilitySettingsUnsupported = errors.New("辅助功能设置仅支持 macOS")

var accessibilitySettingsOpener = openAccessibilitySettings

func (s *Server) handleOpenAccessibilitySettings(w http.ResponseWriter, r *http.Request) {
	if err := accessibilitySettingsOpener(r.Context()); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errAccessibilitySettingsUnsupported) {
			status = http.StatusNotImplemented
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "已打开辅助功能设置"})
}

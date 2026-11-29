package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// Settings are divvy-level preferences, independent of any backend app.
type Settings struct {
	GoalMaxRounds int `json:"goal_max_rounds"`
}

func defaultSettings() Settings {
	return Settings{GoalMaxRounds: goalDefaultRounds}
}

func normalizeSettings(s Settings) Settings {
	if s.GoalMaxRounds <= 0 {
		s.GoalMaxRounds = goalDefaultRounds
	}
	if s.GoalMaxRounds > goalMaxRounds {
		s.GoalMaxRounds = goalMaxRounds
	}
	return s
}

func settingsPath(dataDir string) string {
	return filepath.Join(dataDir, "settings.json")
}

func loadSettings(dataDir string) Settings {
	raw, err := os.ReadFile(settingsPath(dataDir))
	if err != nil {
		return defaultSettings()
	}
	var s Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return defaultSettings()
	}
	return normalizeSettings(s)
}

func saveSettings(dataDir string, s Settings) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, "settings_*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, settingsPath(dataDir)); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	settings := s.settings
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req Settings
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.GoalMaxRounds < 1 || req.GoalMaxRounds > goalMaxRounds {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "goal_max_rounds 必须在 1..200 之间",
		})
		return
	}
	if err := saveSettings(s.dataDir, req); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.logger.Info("settings update", "goal_max_rounds", req.GoalMaxRounds)
	s.mu.Lock()
	s.settings = req
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, req)
}

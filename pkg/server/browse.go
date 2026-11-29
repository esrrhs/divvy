package server

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type fsEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Type    string `json:"type"`
	Mode    uint32 `json:"mode,omitempty"`
	Escaped bool   `json:"escaped,omitempty"`
}

// resolveExistingDir requires an already-existing directory and returns its
// cleaned absolute path.
func resolveExistingDir(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("directory path is required")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("directory does not exist: %s", abs)
		}
		return "", fmt.Errorf("stat %s: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path is not a directory: %s", abs)
	}
	return canonicalPath(abs), nil
}

// canonicalPath resolves a path to its absolute, symlink-free form when it
// exists, and otherwise to its absolute lexical form.
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		if realAbs, err := filepath.Abs(real); err == nil {
			return realAbs
		}
		return real
	}
	return abs
}

// handleBrowse lists subdirectories for the folder picker.
func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("path"))
	if raw == "" {
		if strings.TrimSpace(s.workdir) != "" && s.workdir != "." {
			raw = s.workdir
		} else if home, err := os.UserHomeDir(); err == nil {
			raw = home
		} else {
			raw = "."
		}
	}
	abs, err := resolveExistingDir(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cannot list directory: " + err.Error()})
		return
	}

	const maxEntries = 500
	out := make([]fsEntry, 0, len(dirEntries))
	for _, e := range dirEntries {
		if !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		full := filepath.Join(abs, e.Name())
		fe := fsEntry{Name: e.Name(), Path: full, Type: "dir"}
		if e.Type()&fs.ModeSymlink != 0 {
			target, terr := filepath.EvalSymlinks(full)
			if terr != nil {
				fe.Escaped = true
			} else if info, serr := os.Stat(target); serr != nil || !info.IsDir() {
				fe.Escaped = true
			} else {
				fe.Path = target
			}
		}
		if li, ierr := e.Info(); ierr == nil {
			fe.Mode = uint32(li.Mode().Perm())
		}
		out = append(out, fe)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	truncated := false
	if len(out) > maxEntries {
		out = out[:maxEntries]
		truncated = true
	}

	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      abs,
		"parent":    parent,
		"entries":   out,
		"truncated": truncated,
	})
}

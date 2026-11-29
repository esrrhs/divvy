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

type ensureDirectoryRequest struct {
	Path   string `json:"path"`
	Parent string `json:"parent"`
	Name   string `json:"name"`
}

// handleEnsureDirectory creates the final directory if missing and returns
// its canonical path. Existing directories are a no-op. The parent must
// already exist so a typo cannot silently create a deep tree.
func (s *Server) handleEnsureDirectory(w http.ResponseWriter, r *http.Request) {
	var req ensureDirectoryRequest
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	var target string
	if name := strings.TrimSpace(req.Name); name != "" {
		if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "文件夹名不能包含路径分隔符"})
			return
		}
		parent, err := resolveExistingDir(req.Parent)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "父目录不可用：" + err.Error()})
			return
		}
		target = filepath.Join(parent, name)
	} else {
		raw := strings.TrimSpace(req.Path)
		if raw == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "directory path is required"})
			return
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "resolve path: " + err.Error()})
			return
		}
		target = filepath.Clean(abs)
	}

	info, err := os.Stat(target)
	if err == nil {
		if !info.IsDir() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is not a directory: " + target})
			return
		}
		s.logger.Info("directory ensure", "path", canonicalPath(target), "created", false)
		writeJSON(w, http.StatusOK, map[string]any{"path": canonicalPath(target), "created": false})
		return
	}
	if !os.IsNotExist(err) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "stat " + target + ": " + err.Error()})
		return
	}

	parent := filepath.Dir(target)
	parentInfo, perr := os.Stat(parent)
	if perr != nil || !parentInfo.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "父目录不存在，请先创建：" + parent})
		return
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "创建目录失败：" + err.Error()})
		return
	}
	s.logger.Info("directory ensure", "path", canonicalPath(target), "created", true)
	writeJSON(w, http.StatusOK, map[string]any{"path": canonicalPath(target), "created": true})
}

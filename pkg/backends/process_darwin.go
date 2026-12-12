//go:build darwin

package backends

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// procEntry is one row of the macOS process table.
type procEntry struct {
	PID  int
	Path string // executable path as reported by ps (comm)
}

// processCandidates returns the names a configured process_names entry may
// match: the executable's base name plus every .app bundle name in its path.
// Electron apps (Trae CN, WorkBuddy) name their executable "Electron", so the
// bundle name is the only stable identity; helpers live inside the same
// bundle and are matched (and closed) together with the main app.
func processCandidates(path string) []string {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	out := []string{filepath.Base(path)}
	rest := path
	for {
		i := strings.Index(rest, ".app/")
		if i < 0 {
			break
		}
		seg := rest[:i]
		if j := strings.LastIndexByte(seg, '/'); j >= 0 {
			seg = seg[j+1:]
		}
		if seg != "" {
			out = append(out, seg)
		}
		rest = rest[i+len(".app/"):]
	}
	return out
}

func parseProcessTable(out string) []procEntry {
	var entries []procEntry
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sp := strings.IndexAny(line, " \t")
		if sp < 0 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line[:sp]))
		if err != nil || pid <= 1 {
			continue
		}
		path := strings.TrimSpace(line[sp:])
		if path == "" {
			continue
		}
		entries = append(entries, procEntry{PID: pid, Path: path})
	}
	return entries
}

func matchProcess(names []string, e procEntry) bool {
	cands := processCandidates(e.Path)
	for _, raw := range names {
		want := strings.ToLower(strings.TrimSpace(raw))
		want = strings.TrimSuffix(want, ".exe")
		if want == "" {
			continue
		}
		for _, c := range cands {
			if strings.ToLower(c) == want {
				return true
			}
		}
	}
	return false
}

// matchMain reports whether the process is the app itself, not a helper,
// crashpad handler or updater living inside the bundle. Counting those as
// "running" makes StopProcesses fight respawning updater processes forever.
func matchMain(names []string, e procEntry) bool {
	// Only the outermost bundle's main executable counts; nested helper
	// bundles have their own Contents/MacOS segment.
	if i := strings.Index(e.Path, ".app/"); i >= 0 {
		if !strings.HasPrefix(e.Path[i+len(".app/"):], "Contents/MacOS/") {
			return false
		}
	}
	return matchProcess(names, e)
}

func processTable() ([]procEntry, error) {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return parseProcessTable(string(out)), nil
}

// ProcessRunning reports whether any configured process name is currently
// running. Electron apps are single-instance, so launching them again with
// --remote-debugging-port does not open the port when the normal instance
// already exists.
func ProcessRunning(names []string) (bool, error) {
	entries, err := processTable()
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if matchMain(names, e) {
			return true, nil
		}
	}
	return false, nil
}

// StopProcesses terminates all matching app processes (including helpers).
// It asks them to quit first and force-kills whatever is left, mirroring the
// Windows taskkill flow.
func StopProcesses(names []string) error {
	entries, err := processTable()
	if err != nil {
		return err
	}
	var pids []int
	for _, e := range entries {
		if matchProcess(names, e) && !strings.Contains(e.Path, "Squirrel.framework") {
			pids = append(pids, e.PID)
		}
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	start := time.Now()
	deadline := start.Add(12 * time.Second)
	killed := false
	for {
		time.Sleep(300 * time.Millisecond)
		running, _ := ProcessRunning(names)
		if !running {
			return nil
		}
		// Give the app a moment to quit cleanly before forcing it.
		if !killed && time.Since(start) > 2*time.Second {
			entries, err := processTable()
			if err == nil {
				for _, e := range entries {
					if matchProcess(names, e) && !strings.Contains(e.Path, "Squirrel.framework") {
						_ = syscall.Kill(e.PID, syscall.SIGKILL)
					}
				}
			}
			killed = true
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("进程仍在运行：%s", strings.Join(names, ", "))
		}
	}
}

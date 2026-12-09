//go:build windows

package backends

import (
	"encoding/csv"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ProcessRunning reports whether any configured process name is currently
// running. Electron apps are single-instance on Windows, so launching them
// again with --remote-debugging-port does not open the port when the normal
// instance already exists.
func ProcessRunning(names []string) (bool, error) {
	out, err := exec.Command("tasklist", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return false, err
	}
	r := csv.NewReader(strings.NewReader(string(out)))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return false, err
	}
	running := map[string]bool{}
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(row[0]))
		name = strings.TrimSuffix(name, ".exe")
		running[name] = true
	}
	for _, name := range names {
		if running[strings.ToLower(strings.TrimSpace(name))] {
			return true, nil
		}
	}
	return false, nil
}

// StopProcesses terminates all matching app processes (including helpers).
// It is used to close an app divvy launched for a check-in; callers must not
// pass processes the user had already opened for their own work.
//
// Electron apps sometimes keep helper processes around for a few seconds
// after the main window is gone, so the final check is retried instead of
// reporting a failure for a process that is already exiting.
func StopProcesses(names []string) error {
	var failed []string
	for _, name := range names {
		image := strings.TrimSpace(name)
		if image == "" {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(image), ".exe") {
			image += ".exe"
		}
		if err := exec.Command("taskkill", "/F", "/T", "/IM", image).Run(); err != nil {
			// taskkill returns non-zero when the image is not running; that is
			// not a failure for this helper. The retry below decides.
			failed = append(failed, image)
		}
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		time.Sleep(300 * time.Millisecond)
		running, _ := ProcessRunning(names)
		if !running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("进程仍在运行：%s", strings.Join(failed, ", "))
		}
	}
}

//go:build windows

package cdp

import (
	"encoding/csv"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// appRunning reports whether any configured process name is currently
// running. Electron apps are single-instance on Windows, so launching them
// again with --remote-debugging-port does not open the port when the normal
// instance already exists.
func appRunning(names []string) (bool, error) {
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

// stopAppProcesses terminates all matching app processes (including helpers).
func stopAppProcesses(names []string) error {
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
			// taskkill returns non-zero if the image is not running; that is
			// not a failure for this helper.
			failed = append(failed, fmt.Sprintf("%s: %v", image, err))
		}
	}
	time.Sleep(300 * time.Millisecond)
	if running, _ := appRunning(names); running {
		return fmt.Errorf("进程仍在运行：%s", strings.Join(failed, "; "))
	}
	return nil
}

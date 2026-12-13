//go:build windows

package backends

import (
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// stopProcessWait bounds how long StopProcesses keeps retrying. Electron
	// helpers can take a few seconds each to exit, and a hung window can make
	// the launcher respawn them; a shorter window (12s) produced false
	// "still running" failures for 豆包 even though the app was closing.
	stopProcessWait = 25 * time.Second
	// stopProcessPoll is the gap between process-list snapshots while closing.
	stopProcessPoll = 300 * time.Millisecond
)

// Win32 error codes used to explain a failed close. syscall does not export
// them on every Go release, so they are spelled out here.
const (
	errAccessDenied     = syscall.Errno(5)
	errInvalidParameter = syscall.Errno(87)
	errNotFound         = syscall.Errno(1168)
)

// processEntry is one image reported by tasklist.
type processEntry struct {
	PID  int
	Name string
}

// execTasklist runs the snapshot command. Its comma-separated output is what
// every caller here parses.
func execTasklist() (string, error) {
	// Absolute path: a GUI launcher can run with a PATH that has been trimmed
	// or shadowed, and then the bare name resolves to nothing or to a stub.
	out, err := exec.Command(systemExe("tasklist"), "/FO", "CSV", "/NH").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if msg := strings.TrimSpace(string(ee.Stderr)); msg != "" {
				return "", fmt.Errorf("tasklist：%w（%s）", err, msg)
			}
		}
		return "", fmt.Errorf("tasklist：%w", err)
	}
	return string(out), nil
}

// systemExe resolves a Windows utility by absolute path so a restricted PATH
// cannot shadow it.
func systemExe(name string) string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	p := filepath.Join(root, "System32", name+".exe")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return name
}

// listProcesses snapshots the running images and their PIDs.
func listProcesses() ([]processEntry, error) {
	entries, nerr := listProcessesNative()
	if nerr == nil && len(entries) > 0 {
		return entries, nil
	}
	out, err := execTasklist()
	if err != nil {
		if nerr != nil {
			return nil, fmt.Errorf("枚举进程失败：%v；tasklist 同样失败：%w", nerr, err)
		}
		return nil, err
	}
	return parseTasklist(out)
}

// parseTasklist reads `tasklist /FO CSV /NH` output. The PID column is what
// makes a precise kill and an accurate error message possible.
func parseTasklist(out string) ([]processEntry, error) {
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	entries := make([]processEntry, 0, len(rows))
	for _, row := range rows {
		if len(row) < 2 {
			continue
		}
		name := normalizeImageName(row[0])
		if name == "" {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(row[1]))
		if err != nil || pid <= 0 {
			continue
		}
		entries = append(entries, processEntry{PID: pid, Name: name})
	}
	return entries, nil
}

// normalizeImageName trims quotes/spaces and the .exe suffix so configured
// names and tasklist output compare equal.
func normalizeImageName(raw string) string {
	name := strings.ToLower(strings.TrimSpace(strings.Trim(raw, `"`)))
	name = strings.TrimSuffix(name, ".exe")
	return name
}

// processImageNames returns the configured names as unique, lowercase image
// names (without .exe). Duplicates used to make the failure list repeat
// itself and cost an extra process scan.
func processImageNames(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := normalizeImageName(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// matchProcessIDs returns the PIDs whose image matches any of images.
func matchProcessIDs(entries []processEntry, images []string) []int {
	if len(images) == 0 {
		return nil
	}
	want := make(map[string]bool, len(images))
	for _, name := range images {
		want[name] = true
	}
	pids := make([]int, 0, len(entries))
	for _, e := range entries {
		if want[e.Name] {
			pids = append(pids, e.PID)
		}
	}
	return pids
}

// ProcessRunning reports whether any configured process name is currently
// running. Electron apps are single-instance on Windows, so launching them
// again with --remote-debugging-port does not open the port when the normal
// instance already exists.
func ProcessRunning(names []string) (bool, error) {
	images := processImageNames(names)
	if len(images) == 0 {
		return false, nil
	}
	entries, err := listProcesses()
	if err != nil {
		return false, err
	}
	return len(matchProcessIDs(entries, images)) > 0, nil
}

// StopProcesses terminates all matching app processes (including helpers).
// It is used to close an app divvy launched for a check-in; callers must not
// pass processes the user had already opened for their own work.
//
// The first round asks taskkill for the whole tree, then the loop terminates
// the remaining PIDs directly and re-checks. The PID path reports the real
// Win32 error (for example "Access is denied" for an app started as
// administrator) instead of a bare "still running", and it also catches
// helpers that a watchdog relaunches during shutdown.
func StopProcesses(names []string) error {
	images := processImageNames(names)
	if len(images) == 0 {
		return nil
	}
	for _, image := range images {
		// taskkill also ends the children that do not share the image name
		// (GPU/renderer/repair helpers). Errors are ignored: the loop below
		// decides whether the app actually went away.
		_ = exec.Command(systemExe("taskkill"), "/F", "/T", "/IM", image+".exe").Run()
	}

	deadline := time.Now().Add(stopProcessWait)
	var lastPIDs []int
	var lastErr error
	for {
		entries, err := listProcesses()
		if err != nil {
			return fmt.Errorf("读取进程列表失败：%w", err)
		}
		pids := matchProcessIDs(entries, images)
		if len(pids) == 0 {
			return nil
		}
		lastPIDs = pids
		lastErr = nil
		for _, pid := range pids {
			if err := terminatePID(pid); err != nil && !processGone(err) {
				lastErr = err
			}
		}
		if time.Now().After(deadline) {
			return stillRunningError(images, lastPIDs, lastErr)
		}
		time.Sleep(stopProcessPoll)
	}
}

// terminatePID force-terminates one process. OpenProcess needs only
// PROCESS_TERMINATE, so it succeeds for processes where PROCESS_ALL_ACCESS
// (what os.FindProcess asks for) is denied.
func terminatePID(pid int) error {
	h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}

// processGone reports whether the error just means the process exited between
// the snapshot and the kill.
func processGone(err error) bool {
	return errors.Is(err, errInvalidParameter) || errors.Is(err, errNotFound)
}

// stillRunningError explains why the app is still open instead of only
// repeating its name: "拒绝访问" means it runs elevated, and anything else is
// a watchdog that relaunched it.
func stillRunningError(images []string, pids []int, lastErr error) error {
	pidText := make([]string, 0, len(pids))
	for _, pid := range pids {
		pidText = append(pidText, strconv.Itoa(pid))
	}
	hint := "；应用可能在关闭后自行重启，请手动退出后重试"
	if errors.Is(lastErr, errAccessDenied) {
		hint = "；进程拒绝访问，可能是以管理员身份运行，请手动退出后重试"
	} else if lastErr != nil {
		hint = "；" + lastErr.Error()
	}
	return fmt.Errorf("仍有 %d 个进程未退出（%s，PID %s）%s",
		len(pids), strings.Join(images, ", "), strings.Join(pidText, ", "), hint)
}

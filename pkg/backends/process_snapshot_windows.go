//go:build windows

package backends

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listProcessesNative snapshots every process through the toolhelp API.
//
// Spawning `tasklist` looked cheaper, but it is fragile: divvy is a GUI app and
// may inherit a trimmed PATH or a hardened token, and tasklist then exits with
// ERROR_ACCESS_DENIED ("exit status 5"). Callers cannot tell that apart from
// "app not running" — a check-in then started a second instance that died on
// the app's single-instance lock, and the run reported "进程立即退出" instead of
// the real cause. The snapshot has no such dependency.
func listProcessesNative() ([]processEntry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}
	out := make([]processEntry, 0, 256)
	for {
		if name := normalizeImageName(windows.UTF16ToString(entry.ExeFile[:])); name != "" && entry.ProcessID > 0 {
			out = append(out, processEntry{PID: int(entry.ProcessID), Name: name})
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return out, nil
			}
			return out, err
		}
	}
}

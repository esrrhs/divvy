//go:build windows

package backends

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed folder_pick.ps1
var folderPickScript string

// PickNativeFolder drives the Windows folder picker opened by an app:
// focus it, set the path into the address edit via Win32 messages, confirm,
// and restore the previous text clipboard. Shared by CDP and GUI setup.
func PickNativeFolder(ctx context.Context, workdir string) error {
	dir, err := os.MkdirTemp("", "divvy-folder-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "folder_pick.ps1")
	// PowerShell 5.1 reads UTF-8 only when a BOM is present.
	if err := os.WriteFile(script, []byte("\ufeff"+folderPickScript), 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-ExecutionPolicy", "Bypass",
		"-File", script, "-Path", workdir)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("选择文件夹失败：%v（%s）", err, text)
	}
	if text != "OK" {
		return fmt.Errorf("选择文件夹失败：%s", text)
	}
	return nil
}

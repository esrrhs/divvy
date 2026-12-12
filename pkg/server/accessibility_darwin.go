//go:build darwin

package server

import (
	"context"
	"fmt"
	"os/exec"
)

func openAccessibilitySettings(ctx context.Context) error {
	const uri = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	if err := exec.CommandContext(ctx, "open", uri).Run(); err != nil {
		return fmt.Errorf("打开辅助功能设置失败: %w", err)
	}
	return nil
}

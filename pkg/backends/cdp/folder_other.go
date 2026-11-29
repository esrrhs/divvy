//go:build !windows

package cdp

import (
	"context"
	"fmt"
)

func pickNativeFolder(context.Context, string) error {
	return fmt.Errorf("自动选择文件夹仅支持 Windows")
}

//go:build !windows

package cdp

import (
	"context"
	"errors"
)

// errFolderPickerUnsupported is the platform capability error returned on non-Windows systems.
var errFolderPickerUnsupported = errors.New("自动选择文件夹仅支持 Windows")

func pickNativeFolder(context.Context, string) error {
	return errFolderPickerUnsupported
}

//go:build !windows

package backends

import (
	"context"
	"errors"
)

// ErrFolderPickerUnsupported is returned when the host cannot drive the
// native Windows folder dialog.
var ErrFolderPickerUnsupported = errors.New("自动选择文件夹仅支持 Windows")

// PickNativeFolder is unavailable off Windows.
func PickNativeFolder(context.Context, string) error {
	return ErrFolderPickerUnsupported
}

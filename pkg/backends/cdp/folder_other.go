//go:build !windows

package cdp

import (
	"context"

	"github.com/esrrhs/divvy/pkg/backends"
)

var errFolderPickerUnsupported = backends.ErrFolderPickerUnsupported

func pickNativeFolder(ctx context.Context, workdir string) error {
	return backends.PickNativeFolder(ctx, workdir)
}

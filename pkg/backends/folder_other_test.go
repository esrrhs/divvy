//go:build !windows

package backends

import (
	"context"
	"errors"
	"testing"
)

func TestPickNativeFolderUnsupported(t *testing.T) {
	err := PickNativeFolder(context.Background(), "")
	if err == nil || !errors.Is(err, ErrFolderPickerUnsupported) {
		t.Fatalf("got %v, want ErrFolderPickerUnsupported", err)
	}
}

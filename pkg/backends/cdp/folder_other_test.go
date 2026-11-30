//go:build !windows

package cdp

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedPlatformError(t *testing.T) {
	err := pickNativeFolder(context.Background(), "")
	if err == nil || !errors.Is(err, errFolderPickerUnsupported) {
		t.Fatalf("got %v, want platform unsupported error", err)
	}
}

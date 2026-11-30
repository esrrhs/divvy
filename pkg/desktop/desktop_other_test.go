//go:build !windows

package desktop

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupportedPlatformError(t *testing.T) {
	err := Run(context.Background(), "", "", "", false)
	if err == nil || !errors.Is(err, errDesktopUnsupported) {
		t.Fatalf("got %v, want platform unsupported error", err)
	}
}

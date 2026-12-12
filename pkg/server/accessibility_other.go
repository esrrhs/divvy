//go:build !darwin

package server

import "context"

func openAccessibilitySettings(context.Context) error {
	return errAccessibilitySettingsUnsupported
}

//go:build !darwin

package gui

import "path/filepath"

func launchProgram(path string) (string, []string) {
	return filepath.Clean(path), nil
}

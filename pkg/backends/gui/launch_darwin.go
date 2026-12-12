//go:build darwin

package gui

import (
	"os"
	"path/filepath"
	"strings"
)

func launchProgram(path string) (string, []string) {
	const marker = ".app/Contents/MacOS/"
	if i := strings.Index(path, marker); i >= 0 {
		bundle := path[:i+len(".app")]
		if fi, err := os.Stat(bundle); err == nil && fi.IsDir() {
			return "/usr/bin/open", []string{"-a", bundle}
		}
	}
	return filepath.Clean(path), nil
}

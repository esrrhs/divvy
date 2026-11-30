//go:build !windows

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// errDesktopUnsupported is the platform capability error returned on non-Windows systems.
var errDesktopUnsupported = errors.New("桌面窗口仅支持 Windows；请使用 -web 在浏览器中打开")

func Run(context.Context, string, string, string, bool) error {
	return errDesktopUnsupported
}

func ShowError(title, message string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}

func SetAppID(string) {}

func ActivateExisting(string) bool { return false }

func WaitActivateExisting(string, time.Duration) bool { return false }

func AcquireSingleInstance(string) (func(), bool, error) {
	return func() {}, false, nil
}

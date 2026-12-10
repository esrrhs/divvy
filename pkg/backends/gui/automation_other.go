//go:build !windows && !darwin

package gui

import (
	"context"
	"fmt"

	"github.com/esrrhs/divvy/pkg/backends"
)

// unsupportedAutomation keeps the driver constructible on non-Windows
// systems so the registry can list it with a clear reason instead of
// pretending the backend exists.
type unsupportedAutomation struct{}

func newAutomation() (automation, error) { return &unsupportedAutomation{}, nil }

func (a *unsupportedAutomation) Available(context.Context) error {
	return fmt.Errorf("%w: GUI 驱动目前只支持 Windows（Qoder/WorkBuddy/Trae 等应用的窗口自动化依赖 Windows UI Automation）", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) ListWindows(context.Context) ([]Window, error) {
	return nil, fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) Dump(context.Context, int64) (*Snapshot, error) {
	return nil, fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) Type(context.Context, int64, string, backends.InputProfile) error {
	return fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) Submit(context.Context, int64, backends.InputProfile) (bool, error) {
	return false, fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) Restore(context.Context, int64) error {
	return fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) ClickName(context.Context, int64, string) (bool, error) {
	return false, fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

func (a *unsupportedAutomation) SetEdit(context.Context, int64, string, string) (bool, error) {
	return false, fmt.Errorf("%w: not supported on this platform", backends.ErrUnavailable)
}

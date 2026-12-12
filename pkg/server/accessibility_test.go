package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestOpenAccessibilitySettings(t *testing.T) {
	old := accessibilitySettingsOpener
	t.Cleanup(func() { accessibilitySettingsOpener = old })

	called := false
	accessibilitySettingsOpener = func(context.Context) error {
		called = true
		return nil
	}
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	_, ts := backendServer(t, drivers, "alpha")

	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/accessibility-settings?token=test-token", nil)
	if status != http.StatusOK || !called {
		t.Fatalf("status=%d resp=%v called=%t", status, resp, called)
	}
}

func TestOpenAccessibilitySettingsReportsFailure(t *testing.T) {
	old := accessibilitySettingsOpener
	t.Cleanup(func() { accessibilitySettingsOpener = old })
	accessibilitySettingsOpener = func(context.Context) error {
		return errors.New("open failed")
	}
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	_, ts := backendServer(t, drivers, "alpha")

	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/accessibility-settings?token=test-token", nil)
	if status != http.StatusInternalServerError || resp["error"] != "open failed" {
		t.Fatalf("status=%d resp=%v", status, resp)
	}
}

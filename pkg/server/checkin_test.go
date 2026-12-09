package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// plainDriver implements only the Executor interface, so it must not be
// offered by the one-click check-in.
type plainDriver struct{ name string }

func (d *plainDriver) Name() string                    { return d.name }
func (d *plainDriver) Available(context.Context) error { return nil }
func (d *plainDriver) Turn(context.Context, backends.Request, func(backends.Update)) (backends.Reply, error) {
	return backends.Reply{Backend: d.name}, nil
}

func waitCheckinDone(t *testing.T, ts *httptest.Server, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, job := apiDo(t, http.MethodGet, apiBase(ts)+"/checkin?token=test-token", nil)
		if status != http.StatusOK {
			t.Fatalf("get checkin status=%d resp=%v", status, job)
		}
		if running, _ := job["running"].(bool); !running {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("checkin did not finish within %s", timeout)
	return nil
}

func TestCheckinRunsInRequestedOrder(t *testing.T) {
	drivers := map[string]*backends.Scripted{
		"alpha": backends.NewScripted("alpha"),
		"beta":  backends.NewScripted("beta"),
	}
	_, ts := backendServer(t, drivers, "alpha")

	status, job := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"beta", "alpha"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d resp=%v", status, job)
	}

	done := waitCheckinDone(t, ts, 3*time.Second)
	items, _ := done["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items=%v", done)
	}
	first, _ := items[0].(map[string]any)
	second, _ := items[1].(map[string]any)
	if first["backend"] != "beta" || second["backend"] != "alpha" {
		t.Fatalf("order not preserved: %v", items)
	}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item["status"] != checkinOK {
			t.Fatalf("unexpected status: %v", item)
		}
	}
	if len(drivers["alpha"].Checkins()) != 1 || len(drivers["beta"].Checkins()) != 1 {
		t.Fatalf("each backend should be checked once: alpha=%d beta=%d",
			len(drivers["alpha"].Checkins()), len(drivers["beta"].Checkins()))
	}
}

func TestCheckinSkipsBusyBackend(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	s, ts := backendServer(t, drivers, "alpha")

	s.mu.Lock()
	s.backendBusy["alpha"] = "conv-1"
	s.mu.Unlock()

	status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"alpha"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	done := waitCheckinDone(t, ts, 2*time.Second)
	items, _ := done["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v", done)
	}
	item, _ := items[0].(map[string]any)
	if item["status"] != checkinSkipped {
		t.Fatalf("busy backend should be skipped: %v", item)
	}
	if len(drivers["alpha"].Checkins()) != 0 {
		t.Fatal("busy backend must not be driven by the check-in")
	}

	// The occupancy slot must be released after the job.
	s.mu.Lock()
	owner := s.backendBusy["alpha"]
	s.mu.Unlock()
	if owner != "conv-1" {
		t.Fatalf("check-in must not clear a conversation lock, got %q", owner)
	}
}

func TestCheckinRejectsUnknownOrUnsupported(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	// Register a driver without the optional check-in capability.
	profiles := []backends.Profile{{Name: "plain", Kind: "plain"}}
	reg := backends.NewRegistry(append(profiles, backends.DefaultProfiles()...), map[string]backends.Factory{
		"fake": func(p backends.Profile) (backends.Driver, error) {
			if d, ok := drivers[p.Name]; ok {
				return d, nil
			}
			return backends.NewScripted(p.Name), nil
		},
		"plain": func(p backends.Profile) (backends.Driver, error) {
			return &plainDriver{name: p.Name}, nil
		},
	})
	_, ts := newTestServer(t, WithToken("test-token"), WithAgents(reg, "alpha", nil))

	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"nope"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unknown backend status=%d resp=%v", status, resp)
	}
	status, resp = apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"plain"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unsupported backend status=%d resp=%v", status, resp)
	}
}

func TestCheckinRejectsConcurrentJob(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	s, ts := backendServer(t, drivers, "alpha")
	s.checkinMu.Lock()
	s.checkinJob = newCheckinJob([]string{"alpha"}, true)
	s.checkinMu.Unlock()

	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"alpha"},
	})
	if status != http.StatusConflict {
		t.Fatalf("concurrent start status=%d resp=%v", status, resp)
	}
	s.checkinJob.finish()
}

func TestBackendsExposeCheckinCapability(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	_, ts := backendServer(t, drivers, "alpha")
	status, resp := apiDo(t, http.MethodGet, apiBase(ts)+"/backends?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("backends status=%d", status)
	}
	list, _ := resp["backends"].([]any)
	if len(list) != 1 {
		t.Fatalf("backends=%v", resp)
	}
	info, _ := list[0].(map[string]any)
	if info["checkin"] != true {
		t.Fatalf("scripted backend should advertise checkin: %v", info)
	}
}

func TestCheckinCloseRunningFlag(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	_, ts := backendServer(t, drivers, "alpha")

	// Omitting the flag defaults to "close and relaunch running apps".
	status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"alpha"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	waitCheckinDone(t, ts, 2*time.Second)
	got := drivers["alpha"].Checkins()
	if len(got) != 1 || !got[0].CloseRunning {
		t.Fatalf("default should close running apps: %+v", got)
	}

	status, _ = apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends":      []string{"alpha"},
		"close_running": false,
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	waitCheckinDone(t, ts, 2*time.Second)
	got = drivers["alpha"].Checkins()
	if len(got) != 2 || got[1].CloseRunning {
		t.Fatalf("explicit false must be honored: %+v", got)
	}
}

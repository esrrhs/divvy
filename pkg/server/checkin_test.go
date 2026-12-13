package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	s, ts := backendServer(t, drivers, "alpha")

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

	// The first run claimed the reward, so a same-day rerun is skipped on
	// purpose; this test is about the flag, so clear the record.
	if path, err := s.claimPath("alpha"); err == nil {
		_ = os.Remove(path)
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

// A confirmed click is reported as ok, carries the clicked label, and stores a
// screenshot the UI can load as proof.
func TestCheckinStoresEvidenceScreenshot(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	drivers["alpha"].SetCheckin(nil, backends.CheckinResult{
		Launched:     true,
		Clicked:      true,
		ClickedLabel: "立即领取",
		Verified:     true,
		Detail:       "已点击「立即领取」，入口已消失",
		Evidence:     []byte("\x89PNG\r\n\x1a\nevidence"),
	})
	_, ts := backendServer(t, drivers, "alpha")

	status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"alpha"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	done := waitCheckinDone(t, ts, 3*time.Second)
	items, _ := done["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v", done)
	}
	item, _ := items[0].(map[string]any)
	if item["status"] != checkinOK || item["verified"] != true || item["clicked"] != "立即领取" {
		t.Fatalf("unexpected item: %v", item)
	}
	shot, _ := item["screenshot"].(string)
	if shot == "" {
		t.Fatalf("item has no screenshot: %v", item)
	}

	resp, err := http.Get(ts.URL + shot + "?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("evidence status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("evidence content-type=%q", ct)
	}
	body := make([]byte, 64)
	n, _ := resp.Body.Read(body)
	if string(body[:n]) != "\x89PNG\r\n\x1a\nevidence" {
		t.Fatalf("evidence body=%q", body[:n])
	}

	// The evidence endpoint is behind the API token like everything else.
	respNoToken, err := http.Get(ts.URL + shot)
	if err != nil {
		t.Fatal(err)
	}
	defer respNoToken.Body.Close()
	if respNoToken.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated evidence status=%d", respNoToken.StatusCode)
	}

	// Names outside the job-backend shape never resolve to a file.
	respBad, err := http.Get(ts.URL + "/api/checkin/evidence/divvy.log?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer respBad.Body.Close()
	if respBad.StatusCode != http.StatusNotFound {
		t.Fatalf("unexpected evidence name status=%d", respBad.StatusCode)
	}
}

// Opening the app without finding an entry must not be called a success.
func TestCheckinWithoutClickIsWarn(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	drivers["alpha"].SetCheckin(nil, backends.CheckinResult{
		Launched: true,
		Detail:   "未找到签到入口；页面上相近的控件：签到有礼",
	})
	_, ts := backendServer(t, drivers, "alpha")

	status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
		"backends": []string{"alpha"},
	})
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	done := waitCheckinDone(t, ts, 3*time.Second)
	items, _ := done["items"].([]any)
	item, _ := items[0].(map[string]any)
	if item["status"] != checkinWarn {
		t.Fatalf("no click should be warn, got %v", item)
	}
	if item["verified"] == true || item["clicked"] != nil {
		t.Fatalf("nothing was clicked: %v", item)
	}
}

// An app that says "already claimed today" is a finished check-in; an app that
// divvy simply cannot drive is a skip; an app it looked at without finding the
// entry is "not confirmed".
func TestCheckinStatusForAlreadyRunning(t *testing.T) {
	cases := []struct {
		name string
		res  backends.CheckinResult
		want string
	}{
		{
			name: "already claimed",
			res:  backends.CheckinResult{Already: true, Verified: true, Detail: "今日已签到（页面显示「已领取」），无需重复"},
			want: checkinDone,
		},
		{
			// Trae says 已领取 after a relaunch that opened the 每日签到 panel:
			// that is proof too, so it must not be downgraded to 未确认 just
			// because divvy restarted the app first.
			name: "already claimed after relaunch",
			res:  backends.CheckinResult{Launched: true, Already: true, Verified: true, Detail: "打开「账号」 → 点击「每日签到」，今日已签到（页面显示「已领取」）"},
			want: checkinDone,
		},
		{
			name: "cannot drive",
			res:  backends.CheckinResult{Already: true, Unreachable: true, Note: "已在运行且未开调试端口，跳过"},
			want: checkinSkipped,
		},
		{
			name: "entry missing",
			res:  backends.CheckinResult{Already: true, Detail: "未找到签到入口"},
			want: checkinWarn,
		},
	}
	for _, tc := range cases {
		drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
		drivers["alpha"].SetCheckin(nil, tc.res)
		_, ts := backendServer(t, drivers, "alpha")
		if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", map[string]any{
			"backends": []string{"alpha"},
		}); status != http.StatusAccepted {
			t.Fatalf("%s: start status=%d", tc.name, status)
		}
		done := waitCheckinDone(t, ts, 3*time.Second)
		items, _ := done["items"].([]any)
		item, _ := items[0].(map[string]any)
		if item["status"] != tc.want {
			t.Fatalf("%s: status=%v want %v (%v)", tc.name, item["status"], tc.want, item)
		}
	}
}

// startCheckin runs one job and returns the single item.
func startCheckinItem(t *testing.T, ts *httptest.Server, body map[string]any) map[string]any {
	t.Helper()
	status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/checkin?token=test-token", body)
	if status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	done := waitCheckinDone(t, ts, 3*time.Second)
	items, _ := done["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%v", done)
	}
	item, _ := items[0].(map[string]any)
	return item
}

// A reward divvy already claimed today must not restart the app: the second
// run reports "already claimed" instead of finding no entry and looking failed.
func TestCheckinSkipsRepeatedRunSameDay(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	drivers["alpha"].SetCheckin(nil, backends.CheckinResult{
		Launched: true, Clicked: true, ClickedLabel: "立即领取", Verified: true,
	})
	_, ts := backendServer(t, drivers, "alpha")

	first := startCheckinItem(t, ts, map[string]any{"backends": []string{"alpha"}})
	if first["status"] != checkinOK {
		t.Fatalf("first run should be ok: %v", first)
	}
	second := startCheckinItem(t, ts, map[string]any{"backends": []string{"alpha"}})
	if second["status"] != checkinDone {
		t.Fatalf("second run should be done, not %v", second["status"])
	}
	msg, _ := second["message"].(string)
	if !strings.Contains(msg, "今天已经领过") {
		t.Fatalf("second run message=%q", msg)
	}
	if got := drivers["alpha"].Checkins(); len(got) != 1 {
		t.Fatalf("the app must not be restarted for an already claimed reward: %d runs", len(got))
	}
}

// An unconfirmed click is not a claim: the next run has to try again.
func TestCheckinRetriesSameDayWhenUnverified(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	drivers["alpha"].SetCheckin(nil, backends.CheckinResult{
		Launched: true, Clicked: true, ClickedLabel: "立即领取", Verified: false,
	})
	_, ts := backendServer(t, drivers, "alpha")

	if item := startCheckinItem(t, ts, map[string]any{"backends": []string{"alpha"}}); item["status"] != checkinWarn {
		t.Fatalf("unverified click should warn: %v", item)
	}
	if item := startCheckinItem(t, ts, map[string]any{"backends": []string{"alpha"}}); item["status"] != checkinWarn {
		t.Fatalf("unverified click must be retried: %v", item)
	}
	if got := drivers["alpha"].Checkins(); len(got) != 2 {
		t.Fatalf("expected two attempts, got %d", len(got))
	}
}

// The record is per day: yesterday's claim must not silence today's run.
func TestCheckinClaimResetsNextDay(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	s, ts := backendServer(t, drivers, "alpha")

	path, err := s.claimPath("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().AddDate(0, 0, -1).Format(time.RFC3339)
	if err := os.WriteFile(path, []byte(yesterday), 0o644); err != nil {
		t.Fatal(err)
	}

	if item := startCheckinItem(t, ts, map[string]any{"backends": []string{"alpha"}}); item["status"] != checkinOK {
		t.Fatalf("yesterday's claim must not skip today: %v", item)
	}
}

func TestSameLocalDay(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	if !sameLocalDay(now, now.Add(11*time.Hour)) {
		t.Fatal("same day should match")
	}
	if sameLocalDay(now, now.AddDate(0, 0, 1)) {
		t.Fatal("next day must not match")
	}
}

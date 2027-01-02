package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestStaticUIHasProductLoopHooks(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	s, err := New(t.TempDir(), WithToken("test-token"), WithAgents(scriptedRegistry(map[string]*backends.Scripted{"alpha": alpha})))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("index Content-Type = %q", ct)
	}
	html := string(page)
	for _, needle := range []string{
		`id="app"`, `id="btn-checkin"`, `id="modal-checkin"`, `id="checkin-list"`,
		`id="btn-loop-gemini"`, `id="modal-loop-gemini"`, `id="loop-prompt"`,
		`id="loop-times"`, `id="loop-commit-every"`, `id="loop-commit-prompt"`,
		`id="loop-new-session-every"`, `id="btn-loop-start"`, `id="loop-log"`,
		`id="btn-loop-dumate"`, `id="modal-loop-dumate"`, `id="dumate-prompt"`,
		`id="dumate-times"`, `id="btn-dumate-start"`,
		`id="dumate-log"`, "Loop DuMate", "继续迭代这个项目，目标是完整实现JavaScript",
		`/app.css`, `/app.js`, "一键签到", "Loop Gemini",
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("index missing %q", needle)
		}
	}
	for _, removed := range []string{
		`id="conv-list"`, `id="composer"`, `id="backend-select"`, `id="btn-new"`,
		"新对话", "/goal",
	} {
		if strings.Contains(html, removed) {
			t.Fatalf("index still contains removed conversation hook %q", removed)
		}
	}

	fb, err := http.Get(ts.URL + "/conversation/does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	fbBody, _ := io.ReadAll(fb.Body)
	fb.Body.Close()
	if fb.StatusCode != http.StatusOK || !strings.Contains(string(fbBody), `id="app"`) {
		t.Fatalf("spa fallback status=%d body=%.200s", fb.StatusCode, fbBody)
	}

	css := mustGet(t, ts.URL+"/app.css")
	if !strings.Contains(css, "--bg") || !strings.Contains(css, ".modal") {
		t.Fatalf("css missing layout: %.200s", css)
	}
	js := mustGet(t, ts.URL+"/app.js")
	for _, needle := range []string{
		"/api/backends", "/api/checkin", "/api/accessibility-settings",
		"btn-checkin-start", "checkin-list", "/api/loop-gemini",
		"btn-loop-start", "loop-times", "loop-commit-every",
		"loop-commit-prompt", "loop-new-session-every", "loop-log",
		"/api/loop-dumate", "btn-dumate-start", "dumate-times",
		"dumate-log", "继续迭代这个项目，目标是完整实现JavaScript", "Bearer",
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing %q", needle)
		}
	}
	for _, removed := range []string{
		"/api/conversations", "/api/directories", "/api/browse", "/api/settings",
		"sanitizeHTML", "/goal", "新对话", "conv-list",
	} {
		if strings.Contains(js, removed) {
			t.Fatalf("app.js still contains removed conversation hook %q", removed)
		}
	}
}

func mustGet(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%.200s", url, resp.StatusCode, body)
	}
	return string(body)
}

func TestAuxiliaryAPIStillWorksAndConversationAPIRemoved(t *testing.T) {
	drivers := map[string]*backends.Scripted{"alpha": backends.NewScripted("alpha")}
	_, ts := backendServer(t, drivers)

	status, health := apiDo(t, http.MethodGet, apiBase(ts)+"/health?token=test-token", nil)
	if status != http.StatusOK || health["ok"] != true {
		t.Fatalf("health status=%d resp=%v", status, health)
	}

	status, backendsResp := apiDo(t, http.MethodGet, apiBase(ts)+"/backends?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("backends status=%d resp=%v", status, backendsResp)
	}
	if _, ok := backendsResp["backends"]; !ok {
		t.Fatalf("backends payload = %v", backendsResp)
	}

	status, snap := apiDo(t, http.MethodGet, apiBase(ts)+"/loop-gemini?token=test-token", nil)
	if status != http.StatusOK || snap["running"] != false {
		t.Fatalf("loop-gemini status=%d resp=%v", status, snap)
	}
	status, dsnap := apiDo(t, http.MethodGet, apiBase(ts)+"/loop-dumate?token=test-token", nil)
	if status != http.StatusOK || dsnap["running"] != false {
		t.Fatalf("loop-dumate status=%d resp=%v", status, dsnap)
	}

	removed := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/conversations", nil},
		{http.MethodPost, "/conversations", map[string]any{"workdir": t.TempDir(), "backend": "alpha"}},
		{http.MethodGet, "/settings", nil},
		{http.MethodPut, "/settings", map[string]any{"goal_max_rounds": 8}},
		{http.MethodGet, "/browse", nil},
		{http.MethodPost, "/directories", map[string]any{"path": t.TempDir()}},
	}
	for _, tc := range removed {
		status, resp := apiDo(t, tc.method, apiBase(ts)+tc.path+"?token=test-token", tc.body)
		if status != http.StatusNotFound {
			t.Fatalf("%s %s should be removed, status=%d resp=%v", tc.method, tc.path, status, resp)
		}
	}
}

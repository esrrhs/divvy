package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestStaticUIHasProductLoopHooks(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	s, err := New(t.TempDir(), WithToken("test-token"), WithAgents(scriptedRegistry(map[string]*backends.Scripted{"alpha": alpha}), "auto", nil))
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
	if strings.Contains(html, "当前窗口显示内置占位页") {
		t.Fatal("placeholder page is still being served")
	}
	for _, needle := range []string{
		`id="app"`, `id="conv-list"`, `id="composer"`, `id="backend-select"`,
		`id="btn-abort"`, `id="btn-settings"`, `id="goal-max"`, `id="btn-browse"`,
		`id="conv-search"`, `id="btn-rename"`, `id="btn-export"`, `id="modal-rename"`,
		`id="btn-checkin"`, `id="modal-checkin"`, `id="checkin-list"`,
		`id="btn-loop-gemini"`, `id="modal-loop-gemini"`, `id="loop-prompt"`,
		`id="loop-times"`, `id="loop-commit-every"`, `id="loop-commit-prompt"`,
		`id="loop-new-session-every"`,
		`id="btn-loop-start"`, `id="loop-log"`,
		`/app.css`, `/app.js`, "新对话",
	} {
		if !strings.Contains(html, needle) {
			t.Fatalf("index missing %q", needle)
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
	if !strings.Contains(css, "--bg") || !strings.Contains(css, ".sidebar") {
		t.Fatalf("css missing layout: %.200s", css)
	}
	js := mustGet(t, ts.URL+"/app.js")
	for _, needle := range []string{
		"/api/conversations", "/api/directories", "/api/browse",
		"/api/settings", "/api/backends", "/abort", "/backend",
		"/goal", "sanitizeHTML", "Bearer", "method: \"PATCH\"", "/export",
		`name.startsWith("on")`, "https?:|mailto:", "rel", "noopener noreferrer",
		"data:image\\/(?:png|jpe?g|gif|webp|bmp);base64,", "state.atBottom",
		"data-copy", "navigator.clipboard", "conv-search",
		"/api/checkin", "/api/accessibility-settings", "btn-checkin-start", "checkin-list",
		"/api/loop-gemini", "btn-loop-start", "loop-times", "loop-commit-every",
		"loop-commit-prompt", "loop-new-session-every", "loop-log",
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing %q", needle)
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

func TestUIProductLoopViaAPI(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "first reply", HTML: "<p>first</p><script>alert(1)</script>"},
	)
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta ok"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "alpha")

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

	status, settings := apiDo(t, http.MethodGet, apiBase(ts)+"/settings?token=test-token", nil)
	if status != http.StatusOK || settings["goal_max_rounds"] == nil {
		t.Fatalf("settings status=%d resp=%v", status, settings)
	}
	status, settings = apiDo(t, http.MethodPut, apiBase(ts)+"/settings?token=test-token", map[string]any{"goal_max_rounds": 8})
	if status != http.StatusOK || settings["goal_max_rounds"] != float64(8) {
		t.Fatalf("settings update status=%d resp=%v", status, settings)
	}

	parent := t.TempDir()
	status, browsed := apiDo(t, http.MethodGet, apiBase(ts)+"/browse?token=test-token&path="+parent, nil)
	if status != http.StatusOK {
		t.Fatalf("browse status=%d resp=%v", status, browsed)
	}
	status, createdDir := apiDo(t, http.MethodPost, apiBase(ts)+"/directories?token=test-token",
		map[string]any{"parent": parent, "name": "demo-proj"})
	if status != http.StatusOK || createdDir["created"] != true {
		t.Fatalf("mkdir status=%d resp=%v", status, createdDir)
	}
	dir := createdDir["path"].(string)
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}

	conv := createConv(t, ts, map[string]any{"workdir": dir, "backend": "alpha", "title": "UI loop"})
	id := conv["id"].(string)
	status, listed := apiDo(t, http.MethodGet, apiBase(ts)+"/conversations?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("list status=%d", status)
	}
	raw, _ := listed["conversations"].([]any)
	if len(raw) != 1 {
		t.Fatalf("list = %v", listed)
	}

	status, posted := postMessage(t, ts, id, "please work")
	if status != http.StatusAccepted {
		t.Fatalf("post status=%d resp=%v", status, posted)
	}
	final := waitFinished(t, ts, id)
	if !hasKind(convMsgs(final), kindModelReply, "first reply") {
		t.Fatalf("reply missing: %v", convMsgs(final))
	}
	foundHTML := false
	for _, m := range convMsgs(final) {
		if m["kind"] == kindModelReply && strings.Contains(fmtString(m["html"]), "<p>first</p>") {
			foundHTML = true
		}
	}
	if !foundHTML {
		t.Fatalf("expected rich html in reply: %v", convMsgs(final))
	}

	status, switched := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token",
		map[string]any{"backend": "beta"})
	if status != http.StatusOK || switched["backend"] != "beta" {
		t.Fatalf("switch status=%d resp=%v", status, switched)
	}
	if status, _ = postMessage(t, ts, id, "continue on beta"); status != http.StatusAccepted {
		t.Fatalf("beta post status=%d", status)
	}
	var after map[string]any
	waitFor(t, 10*time.Second, "beta reply", func() bool {
		after = convGet(t, ts, id)
		return hasKind(convMsgs(after), kindModelReply, "beta ok")
	})

	status, goal := postMessage(t, ts, id, "/goal help")
	if status != http.StatusBadRequest || !strings.Contains(fmtString(goal["error"]), "用法：/goal") {
		t.Fatalf("goal help status=%d resp=%v", status, goal)
	}

	slow := backends.NewScripted("slow", backends.ScriptedTurn{Reply: "too late", Delay: 3 * time.Second})
	_, ts2 := backendServer(t, map[string]*backends.Scripted{"slow": slow}, "slow")
	running := createConv(t, ts2, map[string]any{"workdir": t.TempDir(), "backend": "slow"})
	rid := running["id"].(string)
	if status, _ = postMessage(t, ts2, rid, "hold"); status != http.StatusAccepted {
		t.Fatalf("slow post status=%d", status)
	}
	status, aborted := apiDo(t, http.MethodPost, apiBase(ts2)+"/conversations/"+rid+"/abort?token=test-token", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("abort status=%d resp=%v", status, aborted)
	}
	waitFor(t, 5*time.Second, "aborted turn to settle", func() bool {
		view := convGet(t, ts2, rid)
		return view["run_phase"] != "running"
	})

	status, del := apiDo(t, http.MethodDelete, apiBase(ts)+"/conversations/"+id+"?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("delete status=%d resp=%v", status, del)
	}
	status, _ = apiDo(t, http.MethodGet, apiBase(ts)+"/conversations/"+id+"?token=test-token", nil)
	if status != http.StatusNotFound {
		t.Fatalf("deleted conv still visible, status=%d", status)
	}
	if _, err := os.Stat(filepath.Join(dir)); err != nil {
		t.Fatalf("deleting a conversation must not remove the workdir: %v", err)
	}
}

func fmtString(v any) string {
	s, _ := v.(string)
	return s
}

func TestUISanitizerContractInAppJS(t *testing.T) {
	raw, err := os.ReadFile("ui/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	if !strings.Contains(js, "function sanitizeHTML") {
		t.Fatal("sanitizeHTML missing")
	}
	for _, want := range []string{
		"IMG", "TABLE", "PRE",
		`name.startsWith("on")`,
		"https?:|mailto:",
		"data:image",
		"noopener noreferrer",
		"jpe?g|gif|webp|bmp",
		"!ALLOWED[tag]",
		"divvy.last_conversation",
		"live_assistant_html",
		"轮询失败",
		"restoreSession",
		"sanitizeHTML(c.live_assistant_html)",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("sanitizer contract missing %q", want)
		}
	}
	allowStart := strings.Index(js, "const ALLOWED")
	if allowStart < 0 {
		t.Fatal("ALLOWED list missing")
	}
	allowEnd := strings.Index(js[allowStart:], "};")
	if allowEnd < 0 {
		t.Fatal("ALLOWED list is unclosed")
	}
	allow := js[allowStart : allowStart+allowEnd]
	if strings.Contains(allow, "SCRIPT") {
		t.Fatal("SCRIPT must not be in the HTML allowlist")
	}
}

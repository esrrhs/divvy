package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/esrrhs/divvy/pkg/backends"
)

func newTestServer(t *testing.T, opts ...Option) (*Server, *httptest.Server) {
	t.Helper()
	if len(opts) == 0 {
		opts = []Option{WithToken("test-token")}
	}
	s, err := New(t.TempDir(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func apiBase(ts *httptest.Server) string { return ts.URL + "/api" }

func apiDo(t *testing.T, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func scriptedRegistry(drivers map[string]*backends.Scripted) *backends.Registry {
	names := make([]string, 0, len(drivers))
	for name := range drivers {
		names = append(names, name)
	}
	sort.Strings(names)
	profiles := make([]backends.Profile, 0, len(names))
	for _, name := range names {
		// A check-in entry has to be declared, exactly like a real app: the
		// driver type alone no longer advertises the capability.
		profiles = append(profiles, backends.Profile{
			Name:    name,
			Kind:    "fake",
			Checkin: backends.CheckinProfile{Enabled: true},
		})
	}
	return backends.NewRegistry(profiles, map[string]backends.Factory{
		"fake": func(p backends.Profile) (backends.Driver, error) {
			if d, ok := drivers[p.Name]; ok {
				return d, nil
			}
			return nil, fmt.Errorf("no scripted driver %q", p.Name)
		},
	})
}

func backendServer(t *testing.T, drivers map[string]*backends.Scripted, defaultBackend string) (*Server, *httptest.Server) {
	t.Helper()
	reg := scriptedRegistry(drivers)
	return newTestServer(t, WithToken("test-token"), WithAgents(reg, defaultBackend, nil))
}

func createConv(t *testing.T, ts *httptest.Server, body map[string]any) map[string]any {
	t.Helper()
	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations?token=test-token", body)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d resp=%v", status, resp)
	}
	return resp
}

func postMessage(t *testing.T, ts *httptest.Server, id, text string) (int, map[string]any) {
	t.Helper()
	return apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/messages?token=test-token", map[string]any{"text": text})
}

func convGet(t *testing.T, ts *httptest.Server, id string) map[string]any {
	t.Helper()
	status, got := apiDo(t, http.MethodGet, apiBase(ts)+"/conversations/"+id+"?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("get status=%d resp=%v", status, got)
	}
	return got
}

func convMsgs(got map[string]any) []map[string]any {
	raw, _ := got["messages"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func hasKind(msgs []map[string]any, kind, substr string) bool {
	for _, m := range msgs {
		if m["kind"] == kind && (substr == "" || strings.Contains(fmt.Sprint(m["text"]), substr)) {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitFinished(t *testing.T, ts *httptest.Server, id string) map[string]any {
	t.Helper()
	var last map[string]any
	waitFor(t, 10*time.Second, "turn to finish", func() bool {
		last = convGet(t, ts, id)
		return hasKind(convMsgs(last), kindRunFinished, "")
	})
	return last
}

func TestDelegateTurnStoresReply(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "alpha finished"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	work := t.TempDir()
	got := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	id := got["id"].(string)

	status, _ := postMessage(t, ts, id, "add a health endpoint")
	if status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitFinished(t, ts, id)
	msgs := convMsgs(final)
	if !hasKind(msgs, kindModelReply, "alpha finished") {
		t.Fatalf("missing assistant reply: %v", msgs)
	}
	if log, _ := final["work_log"].([]any); len(log) == 0 {
		t.Fatalf("work log missing: %v", final)
	}
	reqs := alpha.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if !strings.Contains(reqs[0].Prompt, "工作目录") || !strings.Contains(reqs[0].Prompt, "add a health endpoint") {
		t.Fatalf("prompt = %q", reqs[0].Prompt)
	}
	if reqs[0].Handoff != "" {
		t.Fatalf("a brand-new conversation should not need a handoff: %q", reqs[0].Handoff)
	}
}

func TestSwitchKeepsUpperConversation(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "alpha answer"})
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta continued"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	work := t.TempDir()
	got := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	id := got["id"].(string)
	if _, resp := postMessage(t, ts, id, "first request"); resp == nil {
		t.Fatal("post failed")
	}
	waitFinished(t, ts, id)

	status, switched := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token", map[string]any{"backend": "beta"})
	if status != http.StatusOK {
		t.Fatalf("switch status=%d resp=%v", status, switched)
	}
	if switched["backend"] != "beta" || switched["needs_handoff"] != true {
		t.Fatalf("switch view = %v", switched)
	}
	if !hasKind(convMsgs(switched), kindNotice, "alpha → beta") {
		t.Fatalf("switch notice missing: %v", convMsgs(switched))
	}

	if status, _ := postMessage(t, ts, id, "second request"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	waitFor(t, 10*time.Second, "beta reply", func() bool {
		return hasKind(convMsgs(convGet(t, ts, id)), kindModelReply, "beta continued")
	})
	view := convGet(t, ts, id)
	msgs := convMsgs(view)
	if !hasKind(msgs, kindUser, "first request") || !hasKind(msgs, kindModelReply, "alpha answer") {
		t.Fatalf("upper conversation lost: %v", msgs)
	}
	if nh, _ := view["needs_handoff"].(bool); nh {
		t.Fatalf("handoff should clear after success: %v", view)
	}
	reqs := beta.Requests()
	if len(reqs) != 1 || !reqs[0].ForceHandoff {
		t.Fatalf("beta requests = %+v", reqs)
	}
	if !strings.Contains(reqs[0].Handoff, "first request") || !strings.Contains(reqs[0].Handoff, "alpha answer") {
		t.Fatalf("handoff = %q", reqs[0].Handoff)
	}
}

func TestQuotaFallback(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Err: fmt.Errorf("%w: quota", backends.ErrQuotaExceeded)})
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta after failover"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	work := t.TempDir()
	got := createConv(t, ts, map[string]any{
		"workdir": work, "backend": "alpha", "backend_fallback": []string{"beta"},
	})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "finish the feature"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitFinished(t, ts, id)
	msgs := convMsgs(final)
	if !hasKind(msgs, kindNotice, "额度/套餐已用尽") {
		t.Fatalf("quota notice missing: %v", msgs)
	}
	if !hasKind(msgs, kindModelReply, "beta after failover") {
		t.Fatalf("fallback reply missing: %v", msgs)
	}
	if final["backend"] != "beta" {
		t.Fatalf("backend = %v", final["backend"])
	}
	reqs := beta.Requests()
	if len(reqs) != 1 || !reqs[0].ForceHandoff || !strings.Contains(reqs[0].Handoff, "finish the feature") {
		t.Fatalf("beta requests = %+v", reqs)
	}
}

func TestQuotaWithoutFallbackFails(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Err: fmt.Errorf("%w: quota", backends.ErrQuotaExceeded)})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "x"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitFinished(t, ts, id)
	if !hasKind(convMsgs(final), kindRunFinished, "执行失败") {
		t.Fatalf("failure missing: %v", convMsgs(final))
	}
}

func TestRunningRulesAndAbort(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "first done", Delay: 600 * time.Millisecond},
		backends.ScriptedTurn{Reply: "second done"},
	)
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "long turn"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	waitFor(t, 5*time.Second, "run active", func() bool {
		return convGet(t, ts, id)["run_phase"] == "running"
	})
	if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token", map[string]any{"backend": "alpha"}); status != http.StatusConflict {
		t.Fatalf("switch during run status=%d", status)
	}
	if status, _ := apiDo(t, http.MethodDelete, apiBase(ts)+"/conversations/"+id+"?token=test-token", nil); status != http.StatusConflict {
		t.Fatalf("delete during run status=%d", status)
	}
	if status, _ := postMessage(t, ts, id, "second"); status != http.StatusConflict {
		t.Fatalf("post during run status=%d", status)
	}
	status, aborted := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/abort?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("abort status=%d resp=%v", status, aborted)
	}
	if !hasKind(convMsgs(aborted), kindRunFinished, "已中止") {
		t.Fatalf("aborted message missing: %v", convMsgs(aborted))
	}
	if aborted["backend_active"] == true || aborted["run_phase"] == "running" {
		t.Fatalf("run still active after abort: %v", aborted)
	}
	if status, _ := postMessage(t, ts, id, "after abort"); status != http.StatusAccepted {
		t.Fatalf("post after abort status=%d", status)
	}
	waitFor(t, 10*time.Second, "second reply", func() bool {
		return hasKind(convMsgs(convGet(t, ts, id)), kindModelReply, "second done")
	})
}

func TestCreateRequiresKnownBackend(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	work := t.TempDir()
	if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations?token=test-token", map[string]any{"workdir": work}); status != http.StatusBadRequest {
		t.Fatalf("missing backend status=%d", status)
	}
	if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations?token=test-token", map[string]any{"workdir": work, "backend": "nope"}); status != http.StatusBadRequest {
		t.Fatalf("unknown backend status=%d", status)
	}
	if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations?token=test-token", map[string]any{"workdir": work, "backend": "alpha"}); status != http.StatusCreated {
		t.Fatalf("valid backend status=%d", status)
	}
}

func TestDefaultBackendApplies(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "alpha")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir()})
	if got["backend"] != "alpha" {
		t.Fatalf("default backend = %v", got["backend"])
	}
}

func TestEmptyConversationHasArrays(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha", "title": "空对话"})
	for _, key := range []string{"messages", "work_log"} {
		if _, ok := got[key].([]any); !ok {
			t.Fatalf("%s should be an array: %#v", key, got[key])
		}
	}
}

func TestConversationMemoryIncludesAssistantReply(t *testing.T) {
	c := &Conversation{Messages: []ConvMessage{
		{Kind: kindUser, Text: "记住口令 MIGRATE-42"},
		{Kind: kindModelReply, Text: "已记住 MIGRATE-42"},
		{Kind: kindRunFinished, Text: "底层 Agent workbuddy 已完成本轮。", Outcome: "completed"},
	}}
	mem := conversationMemory(c)
	if !strings.Contains(mem, "Assistant:") || !strings.Contains(mem, "已记住 MIGRATE-42") {
		t.Fatalf("memory = %q", mem)
	}
	if strings.Contains(mem, "Result:") {
		t.Fatalf("completed turns should not dump the redundant run_finished text: %q", mem)
	}
}

func TestListBackendsHasNoNative(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	status, resp := apiDo(t, http.MethodGet, apiBase(ts)+"/backends?token=test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("status=%d", status)
	}
	list, _ := resp["backends"].([]any)
	if len(list) != 1 {
		t.Fatalf("backends = %v", list)
	}
	m, _ := list[0].(map[string]any)
	if m["name"] != "alpha" || m["available"] != true {
		t.Fatalf("backend = %v", m)
	}
}

func TestWorkdirLockAcrossConversations(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "ok", Delay: 500 * time.Millisecond})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	work := t.TempDir()
	a := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	b := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	aid, bid := a["id"].(string), b["id"].(string)
	if status, _ := postMessage(t, ts, aid, "turn A"); status != http.StatusAccepted {
		t.Fatalf("post A status=%d", status)
	}
	waitFor(t, 5*time.Second, "run A active", func() bool {
		return convGet(t, ts, aid)["run_phase"] == "running"
	})
	status, resp := postMessage(t, ts, bid, "turn B")
	if status != http.StatusConflict || !strings.Contains(fmt.Sprint(resp["error"]), "工作区") {
		t.Fatalf("expected workdir conflict, status=%d resp=%v", status, resp)
	}
	waitFinished(t, ts, aid)
	if status, _ := postMessage(t, ts, bid, "turn B again"); status != http.StatusAccepted {
		t.Fatalf("post B after A status=%d", status)
	}
	waitFinished(t, ts, bid)
}

func TestBrowseListsDirectories(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, resp := apiDo(t, http.MethodGet, apiBase(ts)+"/browse?token=test-token&path="+url.QueryEscape(root), nil)
	if status != http.StatusOK {
		t.Fatalf("status=%d resp=%v", status, resp)
	}
	entries, _ := resp["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries = %v", entries)
	}
	m, _ := entries[0].(map[string]any)
	if m["name"] != "sub" || m["type"] != "dir" {
		t.Fatalf("entry = %v", m)
	}
}

func TestStaticServesUI(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	s, err := New(t.TempDir(), WithToken("test-token"), WithAgents(scriptedRegistry(map[string]*backends.Scripted{"alpha": alpha}), "", nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	page := string(body)
	if strings.Contains(page, `当前窗口显示内置占位页`) {
		t.Fatalf("placeholder page is still being served")
	}
	for _, needle := range []string{`id="app"`, `新对话`, `id="composer"`, `/app.js`} {
		if !strings.Contains(page, needle) {
			t.Fatalf("ui missing %q: %.240s", needle, page)
		}
	}

	css, err := http.Get(ts.URL + "/app.css")
	if err != nil {
		t.Fatal(err)
	}
	cssBody, _ := io.ReadAll(css.Body)
	css.Body.Close()
	if css.StatusCode != http.StatusOK || !strings.Contains(string(cssBody), "--bg") {
		t.Fatalf("css status=%d body=%.120s", css.StatusCode, cssBody)
	}
	js, err := http.Get(ts.URL + "/app.js")
	if err != nil {
		t.Fatal(err)
	}
	jsBody, _ := io.ReadAll(js.Body)
	js.Body.Close()
	if js.StatusCode != http.StatusOK || !strings.Contains(string(jsBody), "/api/conversations") {
		t.Fatalf("js status=%d body=%.120s", js.StatusCode, jsBody)
	}
}

func TestAuthAndHostGuards(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	s, _ := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/health?token=test-token", nil)
	req.Host = "evil.example.com"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad host status=%d", resp.StatusCode)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/health?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status=%d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestCreateAutoPicksReadyBackend(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	beta := backends.NewScripted("beta")
	beta.SetUnavailable(errors.New("offline"))
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "auto"})
	if got["backend"] != "alpha" {
		t.Fatalf("auto picked %v", got["backend"])
	}
	if got["backend_auto"] != true {
		t.Fatalf("backend_auto = %v", got["backend_auto"])
	}
	fb, _ := got["backend_fallback"].([]any)
	if len(fb) != 1 || fb[0] != "beta" {
		t.Fatalf("auto fallback = %v", fb)
	}
}

func TestCreateAutoWithoutReadyBackendFails(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	alpha.SetUnavailable(errors.New("offline"))
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations?token=test-token",
		map[string]any{"workdir": t.TempDir(), "backend": "auto"})
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d resp=%v", status, resp)
	}
}

func TestSwitchToAutoAndBack(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	beta := backends.NewScripted("beta")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)

	status, switched := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token",
		map[string]any{"backend": "auto"})
	if status != http.StatusOK {
		t.Fatalf("switch auto status=%d resp=%v", status, switched)
	}
	if switched["backend"] != "alpha" || switched["backend_auto"] != true {
		t.Fatalf("auto view = %v", switched)
	}
	if !hasKind(convMsgs(switched), kindNotice, "已开启自动选择") {
		t.Fatalf("auto notice missing: %v", convMsgs(switched))
	}

	status, fixed := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token",
		map[string]any{"backend": "beta"})
	if status != http.StatusOK {
		t.Fatalf("switch beta status=%d resp=%v", status, fixed)
	}
	if fixed["backend"] != "beta" || fixed["backend_auto"] == true {
		t.Fatalf("fixed view = %v", fixed)
	}
}

func TestAutoFailsOverWhenBackendUnavailable(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Err: fmt.Errorf("%w: offline", backends.ErrUnavailable)})
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta picked it up"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "auto"})
	id := got["id"].(string)

	if status, _ := postMessage(t, ts, id, "first request"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitFinished(t, ts, id)
	msgs := convMsgs(final)
	if !hasKind(msgs, kindNotice, "当前不可用") {
		t.Fatalf("unavailable notice missing: %v", msgs)
	}
	if !hasKind(msgs, kindModelReply, "beta picked it up") {
		t.Fatalf("fallback reply missing: %v", msgs)
	}
	if final["backend"] != "beta" || final["backend_auto"] != true {
		t.Fatalf("final = backend %v auto %v", final["backend"], final["backend_auto"])
	}
	reqs := beta.Requests()
	if len(reqs) != 1 || !reqs[0].ForceHandoff || !strings.Contains(reqs[0].Handoff, "first request") {
		t.Fatalf("beta requests = %+v", reqs)
	}
}

func TestAutoCandidatesPreferDedicatedAgents(t *testing.T) {
	drivers := map[string]*backends.Scripted{
		"qoder":     backends.NewScripted("qoder"),
		"minimax":   backends.NewScripted("minimax"),
		"workbuddy": backends.NewScripted("workbuddy"),
		"extra":     backends.NewScripted("extra"),
	}
	s, _ := backendServer(t, drivers, "")
	got := s.autoCandidates()
	want := []string{"workbuddy", "minimax", "qoder", "extra"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("auto candidates = %v, want %v", got, want)
	}
}

func waitReplies(t *testing.T, ts *httptest.Server, id string, want int) map[string]any {
	t.Helper()
	var last map[string]any
	waitFor(t, 30*time.Second, fmt.Sprintf("%d replies", want), func() bool {
		last = convGet(t, ts, id)
		if phase, _ := last["run_phase"].(string); phase != "" {
			return false
		}
		n := 0
		for _, m := range convMsgs(last) {
			if m["kind"] == kindModelReply {
				n++
			}
		}
		return n >= want
	})
	return last
}

func TestLongConversationHandoffKeepsEarlyAndRecentTurns(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta continued"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	work := t.TempDir()
	got := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	id := got["id"].(string)

	for i := 1; i <= 12; i++ {
		if status, _ := postMessage(t, ts, id, fmt.Sprintf("第 %02d 轮：保留决定 决策-%02d", i, i)); status != http.StatusAccepted {
			t.Fatalf("post %d status=%d", i, status)
		}
		waitReplies(t, ts, id, i)
	}

	status, switched := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token",
		map[string]any{"backend": "beta", "reason": "long migration"})
	if status != http.StatusOK {
		t.Fatalf("switch status=%d resp=%v", status, switched)
	}
	if status, _ := postMessage(t, ts, id, "继续第 13 轮"); status != http.StatusAccepted {
		t.Fatalf("post after switch status=%d", status)
	}
	waitReplies(t, ts, id, 13)

	reqs := beta.Requests()
	if len(reqs) != 1 || !reqs[0].ForceHandoff {
		t.Fatalf("beta requests = %+v", reqs)
	}
	handoff := reqs[0].Handoff
	if !utf8.ValidString(handoff) {
		t.Fatal("handoff is not valid UTF-8")
	}
	if !strings.Contains(reqs[0].Prompt, "继续第 13 轮") {
		t.Fatalf("new request missing from prompt: %q", reqs[0].Prompt)
	}
	for _, want := range []string{"共 12 轮", "最近 6 轮为完整记录", "决策-01", "决策-07", "决策-12", "完整上层对话记录"} {
		if !strings.Contains(handoff, want) {
			t.Fatalf("handoff missing %q:\n%.800s", want, handoff)
		}
	}
	transcript, err := os.ReadFile(workdirHandoffTranscriptPath(work, id))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(transcript), "决策-01") || !strings.Contains(string(transcript), "决策-12") {
		t.Fatalf("transcript is incomplete:\n%.800s", transcript)
	}
}

func TestVeryLongConversationHandoffUsesFullTranscript(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	beta := backends.NewScripted("beta", backends.ScriptedTurn{Reply: "beta continued"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	work := t.TempDir()
	got := createConv(t, ts, map[string]any{"workdir": work, "backend": "alpha"})
	id := got["id"].(string)

	for i := 1; i <= 40; i++ {
		text := fmt.Sprintf("第 %02d 轮：%s 末尾决定 尾标-%02d", i, strings.Repeat("上下文", 100), i)
		if status, _ := postMessage(t, ts, id, text); status != http.StatusAccepted {
			t.Fatalf("post %d status=%d", i, status)
		}
		waitReplies(t, ts, id, i)
	}

	if status, _ := apiDo(t, http.MethodPost, apiBase(ts)+"/conversations/"+id+"/backend?token=test-token",
		map[string]any{"backend": "beta", "reason": "very long migration"}); status != http.StatusOK {
		t.Fatalf("switch status=%d", status)
	}
	if status, _ := postMessage(t, ts, id, "继续基于之前的决定"); status != http.StatusAccepted {
		t.Fatalf("post after switch status=%d", status)
	}
	waitReplies(t, ts, id, 41)

	handoff := beta.Requests()[0].Handoff
	if strings.Contains(handoff, "尾标-01") {
		t.Fatal("test setup is wrong: compact summary should not keep the early turn's tail")
	}
	if !strings.Contains(handoff, "完整上层对话记录") {
		t.Fatalf("handoff has no transcript path:\n%.800s", handoff)
	}
	transcript, err := os.ReadFile(workdirHandoffTranscriptPath(work, id))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"尾标-01", "尾标-40", "总轮次：40"} {
		if !strings.Contains(string(transcript), want) {
			t.Fatalf("full transcript missing %q", want)
		}
	}
}

func TestDelegateTurnStoresRichHTML(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "rich answer", HTML: "<p><strong>rich</strong> answer</p>"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "rich please"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitFinished(t, ts, id)
	found := false
	for _, m := range convMsgs(final) {
		if m["kind"] == kindModelReply && m["html"] == "<p><strong>rich</strong> answer</p>" {
			found = true
		}
	}
	if !found {
		t.Fatalf("rich HTML missing from reply: %v", convMsgs(final))
	}
}

func waitGoalStatus(t *testing.T, ts *httptest.Server, id, want string) map[string]any {
	t.Helper()
	var last map[string]any
	waitFor(t, 30*time.Second, "goal "+want, func() bool {
		last = convGet(t, ts, id)
		if phase, _ := last["run_phase"].(string); phase != "" {
			return false
		}
		g, _ := last["goal"].(map[string]any)
		return g != nil && g["status"] == want
	})
	return last
}

func TestGoalPassesAfterFirstWorkerTurn(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "implemented"},
		backends.ScriptedTurn{Reply: "evidence\nGOAL_VERDICT: PASS\nGOAL_REASON: works"},
	)
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)

	status, _ := postMessage(t, ts, id, "/goal finish the feature")
	if status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitGoalStatus(t, ts, id, goalStatusPassed)
	g, _ := final["goal"].(map[string]any)
	if g["round"] != float64(1) || g["max_rounds"] != float64(goalDefaultRounds) || g["active"] == true {
		t.Fatalf("goal = %v", g)
	}
	msgs := convMsgs(final)
	if !hasKind(msgs, kindNotice, "Goal 已达成") {
		t.Fatalf("pass notice missing: %v", msgs)
	}
	replies := 0
	for _, m := range msgs {
		if m["kind"] == kindModelReply {
			replies++
		}
	}
	if replies != 1 {
		t.Fatalf("judge reply leaked into assistant messages: %d", replies)
	}
	reqs := alpha.Requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if !strings.Contains(reqs[0].Prompt, "finish the feature") || strings.Contains(reqs[0].Prompt, "/goal") {
		t.Fatalf("worker prompt = %q", reqs[0].Prompt)
	}
	if !strings.Contains(reqs[1].Prompt, "GOAL_VERDICT") || !strings.Contains(reqs[1].Prompt, "finish the feature") {
		t.Fatalf("judge prompt = %q", reqs[1].Prompt)
	}
}

func TestGoalRetriesUntilPass(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "first pass"},
		backends.ScriptedTurn{Reply: "GOAL_VERDICT: FAIL\nGOAL_REASON: tests missing"},
		backends.ScriptedTurn{Reply: "added tests"},
		backends.ScriptedTurn{Reply: "GOAL_VERDICT: PASS\nGOAL_REASON: tests pass"},
	)
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)

	if status, _ := postMessage(t, ts, id, "/goal finish and test"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitGoalStatus(t, ts, id, goalStatusPassed)
	g, _ := final["goal"].(map[string]any)
	if g["round"] != float64(2) || g["max_rounds"] != float64(goalDefaultRounds) {
		t.Fatalf("goal = %v", g)
	}
	msgs := convMsgs(final)
	if !hasKind(msgs, kindNotice, "tests missing") || !hasKind(msgs, kindNotice, "Goal 已达成") {
		t.Fatalf("goal notices missing: %v", msgs)
	}
	if !hasKind(msgs, kindModelReply, "first pass") || !hasKind(msgs, kindModelReply, "added tests") {
		t.Fatalf("worker replies missing: %v", msgs)
	}
	if len(alpha.Requests()) != 4 {
		t.Fatalf("requests = %d", len(alpha.Requests()))
	}
}

func TestGoalStopsAtMaxRounds(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "attempt"},
		backends.ScriptedTurn{Reply: "GOAL_VERDICT: FAIL\nGOAL_REASON: still broken"},
	)
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)

	if status, _ := apiDo(t, http.MethodPut, apiBase(ts)+"/settings?token=test-token", map[string]any{"goal_max_rounds": 1}); status != http.StatusOK {
		t.Fatalf("settings status=%d", status)
	}
	if status, _ := postMessage(t, ts, id, "/goal fix it"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	final := waitGoalStatus(t, ts, id, goalStatusFailed)
	if !hasKind(convMsgs(final), kindNotice, "达到最大轮次") {
		t.Fatalf("max-round notice missing: %v", convMsgs(final))
	}
	if len(alpha.Requests()) != 2 {
		t.Fatalf("requests = %d", len(alpha.Requests()))
	}
}

func TestParseGoalCommand(t *testing.T) {
	cases := []struct {
		text string
		kind string
		obj  string
	}{
		{"/goal", goalCmdStatus, ""},
		{"/goal stop", goalCmdStop, ""},
		{"/goal status", goalCmdStatus, ""},
		{"/goal help", goalCmdHelp, ""},
		{"/goal fix tests", goalCmdStart, "fix tests"},
		{"/goal 3 fix tests", goalCmdStart, "3 fix tests"},
		{"/goals", goalCmdNone, ""},
		{"hello /goal", goalCmdNone, ""},
	}
	for _, tc := range cases {
		got := parseGoalCommand(tc.text)
		if got.Kind != tc.kind || got.Objective != tc.obj {
			t.Fatalf("%q -> %+v", tc.text, got)
		}
	}
}

func TestGoalStopCommand(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "slow", Delay: 3 * time.Second})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "/goal slow goal"); status != http.StatusAccepted {
		t.Fatalf("start status=%d", status)
	}
	time.Sleep(150 * time.Millisecond)
	status, resp := postMessage(t, ts, id, "/goal stop")
	if status != http.StatusOK {
		t.Fatalf("stop status=%d resp=%v", status, resp)
	}
	g, _ := resp["goal"].(map[string]any)
	if g == nil || g["status"] != goalStatusStopped || g["active"] == true {
		t.Fatalf("goal = %v", g)
	}
	if !hasKind(convMsgs(resp), kindNotice, "Goal 已停止") {
		t.Fatalf("stop notice missing: %v", convMsgs(resp))
	}
	if len(alpha.Requests()) != 1 {
		t.Fatalf("judge must not run after stop: requests=%d", len(alpha.Requests()))
	}
}

func TestGoalStopWithoutGoalIsRejected(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "")
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	status, _ := postMessage(t, ts, id, "/goal stop")
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d", status)
	}
}

func TestSettingsDefaultsAndValidation(t *testing.T) {
	_, ts := newTestServer(t)
	status, got := apiDo(t, http.MethodGet, apiBase(ts)+"/settings?token=test-token", nil)
	if status != http.StatusOK || got["goal_max_rounds"] != float64(goalDefaultRounds) {
		t.Fatalf("default settings status=%d resp=%v", status, got)
	}
	status, got = apiDo(t, http.MethodPut, apiBase(ts)+"/settings?token=test-token", map[string]any{"goal_max_rounds": 12})
	if status != http.StatusOK || got["goal_max_rounds"] != float64(12) {
		t.Fatalf("update settings status=%d resp=%v", status, got)
	}
	for _, bad := range []int{0, -1, goalMaxRounds + 1} {
		status, _ := apiDo(t, http.MethodPut, apiBase(ts)+"/settings?token=test-token", map[string]any{"goal_max_rounds": bad})
		if status != http.StatusBadRequest {
			t.Fatalf("bad value %d status=%d", bad, status)
		}
	}
}

func TestDelegateLogsLifecycle(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "logged"})
	s, err := New(t.TempDir(), WithToken("test-token"), WithLogger(logger),
		WithAgents(scriptedRegistry(map[string]*backends.Scripted{"alpha": alpha}), "", nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	got := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha"})
	id := got["id"].(string)
	if status, _ := postMessage(t, ts, id, "log this"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	waitFinished(t, ts, id)
	logs := buf.String()
	for _, want := range []string{"conversation create", "delegate start", "delegate finish", "api"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("log missing %q: %s", want, logs)
		}
	}
	if strings.Contains(logs, "test-token") {
		t.Fatal("token leaked into logs")
	}
}

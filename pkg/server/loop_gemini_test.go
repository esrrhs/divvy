package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

func newLoopTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	alpha := backends.NewScripted("alpha")
	s, err := New(t.TempDir(), WithToken("test-token"), WithAgents(scriptedRegistry(map[string]*backends.Scripted{"alpha": alpha}), "auto", nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func postLoop(t *testing.T, ts *httptest.Server, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/loop-gemini?token=test-token", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestLoopGeminiEmptySnapshot(t *testing.T) {
	ts := newLoopTestServer(t)
	resp, err := http.Get(ts.URL + "/api/loop-gemini?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var snap loopGeminiSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if snap.Running || snap.ID != "" || snap.Log == nil {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestLoopGeminiValidatesRequest(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("loop gemini is darwin-only")
	}
	ts := newLoopTestServer(t)
	cases := []struct {
		name string
		body string
	}{
		{"empty prompt", `{"prompt":"   ","loops":3}`},
		{"negative loops", `{"prompt":"go","loops":-1}`},
		{"too many loops", `{"prompt":"go","loops":100000}`},
		{"negative commit every", `{"prompt":"go","loops":1,"commit_every":-1}`},
		{"too large commit every", `{"prompt":"go","loops":1,"commit_every":100000}`},
		{"negative new session every", `{"prompt":"go","loops":1,"new_session_every":-1}`},
		{"too large new session every", `{"prompt":"go","loops":1,"new_session_every":100000}`},
		{"unknown field", `{"prompt":"go","loops":1,"nope":true}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, out := postLoop(t, ts, c.body)
			if status != http.StatusBadRequest {
				t.Fatalf("status=%d out=%v", status, out)
			}
			if out["error"] == nil || out["error"] == "" {
				t.Fatal("expected an error message")
			}
		})
	}
}

func TestResolveLoopGeminiBin(t *testing.T) {
	// Isolate HOME and the override so no real installed helper is picked up.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DIVVY_GEMINI_LOOP_BIN", "")
	t.Setenv("PATH", t.TempDir())
	if _, err := resolveLoopGeminiBin(); err == nil {
		t.Fatal("expected an error when no helper exists")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "gemini-watchdog")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIVVY_GEMINI_LOOP_BIN", fake)
	got, err := resolveLoopGeminiBin()
	if err != nil || got != fake {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestLoopGeminiReadLogCountsRounds(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "watchdog.log")
	content := "[t] 🚀 启动\n[t] 📤 第 1 轮：发送\n[t] ✅ 第 1 轮已成功接上\n[t] 📤 第 2 轮：发送\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	job := &loopGeminiJob{logPath: logPath}
	lines, completed := job.readLog()
	if completed != 2 || len(lines) != 4 {
		t.Fatalf("completed=%d lines=%v", completed, lines)
	}
}

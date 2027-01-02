package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
)

type fakeDuMateLooper struct {
	mu      sync.Mutex
	calls   []agent.LoopRequest
	run     func(ctx context.Context, req agent.LoopRequest, onLog func(string)) error
	started chan struct{}
}

func (f *fakeDuMateLooper) Loop(ctx context.Context, req agent.LoopRequest, onLog func(string)) error {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if f.started != nil {
		close(f.started)
	}
	if f.run != nil {
		return f.run(ctx, req, onLog)
	}
	for i := 1; i <= req.Loops; i++ {
		onLog("📤 第 " + itoa(i) + " 轮：AI 已空闲，发送「" + req.Prompt + "」")
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func newDuMateLoopTestServer(t *testing.T, looper agent.Looper) *httptest.Server {
	t.Helper()
	opts := []Option{WithToken("test-token")}
	if looper != nil {
		opts = append(opts, WithDuMateLooper(looper))
	}
	_, ts := newTestServer(t, opts...)
	return ts
}

func postDuMateLoop(t *testing.T, ts *httptest.Server, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/loop-dumate?token=test-token", strings.NewReader(body))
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

func getDuMateLoop(t *testing.T, ts *httptest.Server) loopDuMateSnapshot {
	t.Helper()
	resp, err := http.Get(ts.URL + "/api/loop-dumate?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var snap loopDuMateSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	return snap
}

func waitDuMateDone(t *testing.T, ts *httptest.Server) loopDuMateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := getDuMateLoop(t, ts)
		if !snap.Running {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("loop dumate did not finish in time")
	return loopDuMateSnapshot{}
}

func TestLoopDuMateEmptySnapshot(t *testing.T) {
	ts := newDuMateLoopTestServer(t, nil)
	snap := getDuMateLoop(t, ts)
	if snap.Running || snap.ID != "" || snap.Log == nil {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.Loops != loopDuMateDefaultLoops {
		t.Fatalf("defaults = %+v", snap)
	}
}

func TestLoopDuMateRequiresLooper(t *testing.T) {
	ts := newDuMateLoopTestServer(t, nil)
	status, out := postDuMateLoop(t, ts, `{"prompt":"go","loops":1}`)
	if status != http.StatusBadRequest || out["error"] == nil {
		t.Fatalf("status=%d out=%v", status, out)
	}
}

func TestLoopDuMateValidatesRequest(t *testing.T) {
	ts := newDuMateLoopTestServer(t, &fakeDuMateLooper{})
	cases := []struct {
		name string
		body string
	}{
		{"empty prompt", `{"prompt":"   ","loops":3}`},
		{"negative loops", `{"prompt":"go","loops":-1}`},
		{"too many loops", `{"prompt":"go","loops":100000}`},
		{"unknown field", `{"prompt":"go","loops":1,"commit_every":5}`},
		{"removed new session field", `{"prompt":"go","loops":1,"new_session_every":3}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, out := postDuMateLoop(t, ts, c.body)
			if status != http.StatusBadRequest {
				t.Fatalf("status=%d out=%v", status, out)
			}
			if out["error"] == nil || out["error"] == "" {
				t.Fatal("expected an error message")
			}
		})
	}
}

func TestLoopDuMateRunsAndCountsRounds(t *testing.T) {
	looper := &fakeDuMateLooper{}
	ts := newDuMateLoopTestServer(t, looper)
	status, out := postDuMateLoop(t, ts, `{"prompt":"继续迭代","loops":2}`)
	if status != http.StatusAccepted {
		t.Fatalf("status=%d out=%v", status, out)
	}
	snap := waitDuMateDone(t, ts)
	if snap.Completed != 2 || snap.Loops != 2 || snap.Prompt != "继续迭代" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Error != "" {
		t.Fatalf("unexpected error %q", snap.Error)
	}
	if len(snap.Log) == 0 || !strings.Contains(snap.Log[0], "第 1 轮") {
		t.Fatalf("log = %v", snap.Log)
	}
	if len(looper.calls) != 1 || looper.calls[0].Prompt != "继续迭代" || looper.calls[0].Loops != 2 {
		t.Fatalf("looper calls = %+v", looper.calls)
	}
}

func TestLoopDuMateConflictAndStop(t *testing.T) {
	looper := &fakeDuMateLooper{
		started: make(chan struct{}),
		run: func(ctx context.Context, _ agent.LoopRequest, onLog func(string)) error {
			onLog("🚀 启动")
			<-ctx.Done()
			return ctx.Err()
		},
	}
	ts := newDuMateLoopTestServer(t, looper)
	status, out := postDuMateLoop(t, ts, `{"prompt":"go","loops":10}`)
	if status != http.StatusAccepted {
		t.Fatalf("status=%d out=%v", status, out)
	}
	<-looper.started
	status, out = postDuMateLoop(t, ts, `{"prompt":"go","loops":10}`)
	if status != http.StatusConflict {
		t.Fatalf("second start status=%d out=%v", status, out)
	}
	req, err := http.NewRequest(http.MethodDelete, ts.URL+"/api/loop-dumate?token=test-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop status=%d", resp.StatusCode)
	}
	snap := waitDuMateDone(t, ts)
	if snap.Running || snap.Error != "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Log) == 0 {
		t.Fatal("expected stop log")
	}
}

func TestLoopDuMateWritesLogFileAndErrors(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "watchdog.log")
	job := &loopDuMateJob{id: "j1", prompt: "p", loops: 3, logPath: logPath, running: true, started: time.Now()}
	job.appendLog("📤 第 1 轮：发送")
	job.appendLog("✅ 第 1 轮已成功接上")
	job.appendLog("📤 第 2 轮：发送")
	job.finish(context.Canceled)
	snap := job.snapshot()
	if snap.Completed != 2 || snap.Running || snap.Error != "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "第 2 轮") {
		t.Fatalf("log file = %q", data)
	}
}

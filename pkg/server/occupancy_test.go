package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
	"github.com/esrrhs/divvy/pkg/backends"
)

func TestSharedBackendBlocksConcurrentTurns(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "slow", Delay: 2 * time.Second})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "alpha")
	dirA := t.TempDir()
	dirB := t.TempDir()
	a := createConv(t, ts, map[string]any{"workdir": dirA, "backend": "alpha"})
	b := createConv(t, ts, map[string]any{"workdir": dirB, "backend": "alpha"})
	status, _ := postMessage(t, ts, a["id"].(string), "first")
	if status != http.StatusAccepted {
		t.Fatalf("first status=%d", status)
	}
	status, resp := postMessage(t, ts, b["id"].(string), "second")
	if status != http.StatusConflict {
		t.Fatalf("second status=%d resp=%v", status, resp)
	}
	errText, _ := resp["error"].(string)
	if !strings.Contains(errText, "占用") || !strings.Contains(errText, a["id"].(string)) {
		t.Fatalf("error = %q", errText)
	}
	if status != http.StatusConflict {
		t.Fatalf("expected 409, got %d", status)
	}
	waitFinished(t, ts, a["id"].(string))

	status, resp = postMessage(t, ts, b["id"].(string), "second-after")
	if status != http.StatusAccepted {
		t.Fatalf("after first turn finished, second should proceed: status=%d resp=%v", status, resp)
	}
	got := waitFinished(t, ts, b["id"].(string))
	if !hasKind(convMsgs(got), kindNotice, "窗口刚被另一个对话") && !hasKind(convMsgs(got), kindNotice, "无法彻底隔离") {
		t.Fatalf("expected isolation notice after serial reuse: %v", convMsgs(got))
	}
	reqs := alpha.Requests()
	if len(reqs) < 2 || !reqs[len(reqs)-1].ForceHandoff || !strings.Contains(reqs[len(reqs)-1].Handoff, "对话隔离") {
		t.Fatalf("serial reuse must force a visible fence, requests=%+v", reqs)
	}
}

func TestSharedBackendForcesHandoffAndFence(t *testing.T) {
	alpha := backends.NewScripted("alpha",
		backends.ScriptedTurn{Reply: "first done"},
		backends.ScriptedTurn{Reply: "second done"},
	)
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "alpha")
	dirA := t.TempDir()
	dirB := t.TempDir()
	a := createConv(t, ts, map[string]any{"workdir": dirA, "backend": "alpha", "title": "A"})
	b := createConv(t, ts, map[string]any{"workdir": dirB, "backend": "alpha", "title": "B"})
	if status, _ := postMessage(t, ts, a["id"].(string), "hello from A"); status != http.StatusAccepted {
		t.Fatalf("first status=%d", status)
	}
	waitFinished(t, ts, a["id"].(string))

	if status, _ := postMessage(t, ts, b["id"].(string), "hello from B"); status != http.StatusAccepted {
		t.Fatalf("second status=%d", status)
	}
	got := waitFinished(t, ts, b["id"].(string))
	if !hasKind(convMsgs(got), kindNotice, "无法彻底隔离") && !hasKind(convMsgs(got), kindNotice, "窗口刚被另一个对话") {
		t.Fatalf("expected window-share notice, msgs=%v", convMsgs(got))
	}
	// After B finishes it is the last occupant, so the warning now appears on A.
	aView := convGet(t, ts, a["id"].(string))
	if warn, _ := aView["share_warning"].(string); !strings.Contains(warn, b["id"].(string)) {
		t.Fatalf("share_warning on previous conv = %q", warn)
	}
	reqs := alpha.Requests()
	if len(reqs) < 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	second := reqs[len(reqs)-1]
	if !second.ForceHandoff {
		t.Fatalf("second turn should force handoff: %+v", second)
	}
	if !strings.Contains(second.Handoff, "对话隔离") || !strings.Contains(second.Handoff, a["id"].(string)) {
		t.Fatalf("handoff missing isolation fence: %q", second.Handoff)
	}
}

func TestIsolationHelpers(t *testing.T) {
	fence := agent.IsolationFence("conv_a", "conv_b", "qoder")
	if !strings.Contains(fence, "conv_a") || !strings.Contains(agent.PrependIsolation("BRIEF", fence), "BRIEF") {
		t.Fatalf("fence = %q", fence)
	}
}

func TestQuotaFallbackSkipsBusyBackend(t *testing.T) {
	busy := backends.NewScripted("busy", backends.ScriptedTurn{Reply: "busy-done", Delay: 2 * time.Second})
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Err: fmt.Errorf("%w: quota", backends.ErrQuotaExceeded)})
	gamma := backends.NewScripted("gamma", backends.ScriptedTurn{Reply: "gamma after skip"})
	_, ts := backendServer(t, map[string]*backends.Scripted{
		"busy": busy, "alpha": alpha, "gamma": gamma,
	}, "")
	dirA := t.TempDir()
	dirB := t.TempDir()
	a := createConv(t, ts, map[string]any{"workdir": dirA, "backend": "busy"})
	c := createConv(t, ts, map[string]any{
		"workdir": dirB, "backend": "alpha", "backend_fallback": []string{"busy", "gamma"},
	})
	if status, _ := postMessage(t, ts, a["id"].(string), "hold busy"); status != http.StatusAccepted {
		t.Fatalf("busy start status=%d", status)
	}
	if status, _ := postMessage(t, ts, c["id"].(string), "need fallback"); status != http.StatusAccepted {
		t.Fatalf("alpha start status=%d", status)
	}
	final := waitFinished(t, ts, c["id"].(string))
	if !hasKind(convMsgs(final), kindModelReply, "gamma after skip") {
		t.Fatalf("should skip busy fallback and use gamma: %v", convMsgs(final))
	}
	if final["backend"] != "gamma" {
		t.Fatalf("backend = %v", final["backend"])
	}
	if len(busy.Requests()) != 1 {
		t.Fatalf("busy backend should only serve its own conv, requests=%d", len(busy.Requests()))
	}
	waitFinished(t, ts, a["id"].(string))
}

func TestTransferBackendKeepsLeaseIfTargetBusy(t *testing.T) {
	alpha := backends.NewScripted("alpha")
	beta := backends.NewScripted("beta")
	s, _ := backendServer(t, map[string]*backends.Scripted{"alpha": alpha, "beta": beta}, "")
	s.mu.Lock()
	s.backendBusy["alpha"] = "conv_me"
	s.backendBusy["beta"] = "conv_other"
	s.mu.Unlock()

	err := s.transferBackend("conv_me", "alpha", "beta")
	if err == nil || !strings.Contains(err.Error(), "占用") || !strings.Contains(err.Error(), "conv_other") {
		t.Fatalf("err = %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backendBusy["alpha"] != "conv_me" {
		t.Fatalf("must keep current lease when target is busy: %v", s.backendBusy)
	}
	if s.backendBusy["beta"] != "conv_other" {
		t.Fatalf("must not steal the busy backend: %v", s.backendBusy)
	}
}

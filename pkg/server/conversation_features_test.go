package server

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestRenameConversation(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "hello"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "alpha")
	workdir := t.TempDir()
	// The server canonicalizes workdirs; on macOS t.TempDir() lives under
	// the /var -> /private/var symlink.
	if real, err := filepath.EvalSymlinks(workdir); err == nil {
		workdir = real
	}
	conv := createConv(t, ts, map[string]any{"workdir": workdir, "backend": "alpha", "title": "old title"})
	id := conv["id"].(string)

	status, renamed := apiDo(t, http.MethodPatch, apiBase(ts)+"/conversations/"+id+"?token=test-token",
		map[string]any{"title": "  新标题  "})
	if status != http.StatusOK || renamed["title"] != "新标题" {
		t.Fatalf("rename status=%d resp=%v", status, renamed)
	}
	if got := convGet(t, ts, id)["title"]; got != "新标题" {
		t.Fatalf("title not persisted: %v", got)
	}

	// Workdir and transcript are untouched.
	if got := convGet(t, ts, id)["workdir"]; got != workdir {
		t.Fatalf("rename changed workdir: %v", got)
	}

	for _, bad := range []any{
		map[string]any{"title": "   "},
		map[string]any{"title": strings.Repeat("长", 121)},
	} {
		status, _ = apiDo(t, http.MethodPatch, apiBase(ts)+"/conversations/"+id+"?token=test-token", bad)
		if status != http.StatusBadRequest {
			t.Fatalf("invalid title status=%d, want 400", status)
		}
	}

	status, _ = apiDo(t, http.MethodPatch, apiBase(ts)+"/conversations/conv_missing?token=test-token",
		map[string]any{"title": "x"})
	if status != http.StatusNotFound {
		t.Fatalf("rename missing conv status=%d, want 404", status)
	}
}

func TestExportConversationMarkdown(t *testing.T) {
	alpha := backends.NewScripted("alpha", backends.ScriptedTurn{Reply: "exported reply"})
	_, ts := backendServer(t, map[string]*backends.Scripted{"alpha": alpha}, "alpha")
	conv := createConv(t, ts, map[string]any{"workdir": t.TempDir(), "backend": "alpha", "title": "导出测试"})
	id := conv["id"].(string)
	if status, _ := postMessage(t, ts, id, "请导出"); status != http.StatusAccepted {
		t.Fatalf("post status=%d", status)
	}
	waitFinished(t, ts, id)

	resp, err := http.Get(apiBase(ts) + "/conversations/" + id + "/export?token=test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status=%d body=%.200s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("export Content-Type = %q", ct)
	}
	disposition := resp.Header.Get("Content-Disposition")
	if !strings.Contains(disposition, id+".md") {
		t.Fatalf("export Content-Disposition = %q", disposition)
	}
	text := string(body)
	for _, want := range []string{"# divvy 上层会话完整记录", "导出测试", "用户", "请导出", "exported reply"} {
		if !strings.Contains(text, want) {
			t.Fatalf("export missing %q: %.400s", want, text)
		}
	}

	status, _ := apiDo(t, http.MethodGet, apiBase(ts)+"/conversations/conv_missing/export?token=test-token", nil)
	if status != http.StatusNotFound {
		t.Fatalf("export missing conv status=%d, want 404", status)
	}
}

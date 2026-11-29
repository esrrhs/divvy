package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureDirectoryCreatesAndReuses(t *testing.T) {
	_, ts := newTestServer(t)
	parent := t.TempDir()
	target := filepath.Join(parent, "new-project")

	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/directories?token=test-token",
		map[string]any{"parent": parent, "name": "new-project"})
	if status != http.StatusOK || resp["created"] != true || resp["path"] != canonicalPath(target) {
		t.Fatalf("create status=%d resp=%v", status, resp)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("directory not created: %v %v", info, err)
	}

	status, resp = apiDo(t, http.MethodPost, apiBase(ts)+"/directories?token=test-token",
		map[string]any{"path": target})
	if status != http.StatusOK || resp["created"] != false {
		t.Fatalf("reuse status=%d resp=%v", status, resp)
	}
}

func TestEnsureDirectoryRejectsBadInputs(t *testing.T) {
	_, ts := newTestServer(t)
	parent := t.TempDir()

	cases := []map[string]any{
		{"parent": parent, "name": "../escape"},
		{"parent": filepath.Join(parent, "missing"), "name": "child"},
		{"path": filepath.Join(parent, "a", "b", "c")},
	}
	for _, body := range cases {
		status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/directories?token=test-token", body)
		if status != http.StatusBadRequest {
			t.Fatalf("body=%v status=%d resp=%v", body, status, resp)
		}
	}
}

func TestEnsureDirectoryRejectsFile(t *testing.T) {
	_, ts := newTestServer(t)
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, resp := apiDo(t, http.MethodPost, apiBase(ts)+"/directories?token=test-token",
		map[string]any{"path": file})
	if status != http.StatusBadRequest || !strings.Contains(resp["error"].(string), "not a directory") {
		t.Fatalf("status=%d resp=%v", status, resp)
	}
}

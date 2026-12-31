package cdp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/esrrhs/divvy/pkg/backends"
)

func TestManualRichReplyWorkBuddy(t *testing.T) {
	port := strings.TrimSpace(os.Getenv("DIVVY_TEST_WORKBUDDY_PORT"))
	if port == "" {
		t.Skip("set DIVVY_TEST_WORKBUDDY_PORT to read the live WorkBuddy page")
	}
	resp, err := http.Get("http://127.0.0.1:" + port + "/json/list")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var targets []Target
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		t.Fatal(err)
	}
	var wsURL string
	for _, target := range targets {
		if target.Type == "page" && strings.Contains(target.Title, "WorkBuddy") {
			wsURL = target.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		t.Fatal("no WorkBuddy page target")
	}
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg := backends.CDPProfile{
		Port:        9223,
		Composer:    `[contenteditable="true"]`,
		SendButton:  `button[aria-label="发送"]`,
		Assistant:   `.cr-markdown`,
		ReplyRoot:   `[data-assistant-content="true"]`,
		ReplyWidget: `iframe.cr-widget-iframe`,
	}
	pg := newWSPage(conn, cfg)
	defer pg.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	snap, err := pg.Assistant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.Last, "Roblox 上") || !strings.Contains(snap.Last, "项目概况") {
		t.Fatalf("joined assistant text is wrong: %.500s", snap.Last)
	}
	html, err := pg.RichReply(ctx, cfg.ReplyRoot, cfg.ReplyWidget)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rich HTML bytes=%d img=%v table=%v", len(html), strings.Contains(html, "data:image/png;base64,"), strings.Contains(html, "项目概况"))
	_ = os.WriteFile(filepath.Join(os.TempDir(), "divvy_rich.html"), []byte(html), 0o644)
	if !strings.Contains(html, "Roblox 上") {
		t.Fatalf("rich HTML missing the actual answer: %.500s", html)
	}
	if !strings.Contains(html, "data:image/png;base64,") {
		t.Fatalf("rich HTML has no captured widget image; placeholder=%v", strings.Contains(html, "divvy-widget"))
	}
	if !strings.Contains(html, "项目概况") {
		t.Fatalf("rich HTML missing the overview table")
	}
}

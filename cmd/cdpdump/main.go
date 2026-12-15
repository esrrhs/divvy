// Command cdpdump prints what a running Electron agent app actually shows on
// screen, so a failed check-in can be diagnosed without guessing.
//
// It attaches to an app that was started with --remote-debugging-port and, for
// every page target, reports the page URL plus the visible controls related to
// rewards ("签到/领取/打卡/积分/福利") with their tag, class and position.
//
//	go run ./cmd/cdpdump -port 9224
//	go run ./cmd/cdpdump -port 9224 -js "document.title"
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type target struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type rpc struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// probeJS lists reward related controls with enough context to build a
// selector or a click pattern. Runs in the page.
const probeJS = `(() => {
  const out = [];
  const re = /(签|领|打卡|奖励|每日|积分|福利|reward|claim|check)/i;
  const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    const r = roots[i];
    for (const el of r.querySelectorAll('*')) {
      if (el.shadowRoot) roots.push(el.shadowRoot);
    }
  }
  const seen = new Set();
  for (const r of roots) {
    for (const e of r.querySelectorAll('button,a,[role="button"],li,div,span,img,svg')) {
      const t = ((e.innerText || '') + ' ' + (e.getAttribute('aria-label') || '') + ' ' + (e.getAttribute('title') || '') + ' ' + (e.getAttribute('alt') || '')).trim();
      if (!t || t.length > 80 || !re.test(t)) continue;
      const rect = e.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) continue;
      const cs = getComputedStyle(e);
      if (cs.visibility === 'hidden' || cs.display === 'none' || cs.opacity === '0') continue;
      const key = e.tagName + '|' + t + '|' + Math.round(rect.x) + ',' + Math.round(rect.y);
      if (seen.has(key)) continue;
      seen.add(key);
      out.push({
        tag: e.tagName.toLowerCase(),
        text: t,
        cls: (typeof e.className === 'string' ? e.className : '').slice(0, 90),
        x: Math.round(rect.x + rect.width / 2),
        y: Math.round(rect.y + rect.height / 2),
        w: Math.round(rect.width),
        h: Math.round(rect.height),
        disabled: e.disabled === true || e.getAttribute('aria-disabled') === 'true'
      });
      if (out.length >= 40) return JSON.stringify(out);
    }
  }
  return JSON.stringify(out);
})()`

// bodyJS returns the page's visible text so the whole screen can be read.
const bodyJS = `(() => {
  const t = (document.body && document.body.innerText) || '';
  return t.replace(/\n{3,}/g, '\n\n').slice(0, 4000);
})()`

func main() {
	port := flag.Int("port", 0, "Chrome DevTools Protocol port of a running app")
	js := flag.String("js", "", "evaluate this expression instead of the reward probe")
	all := flag.Bool("all", false, "include non-page targets (workers, iframes)")
	timeout := flag.Duration("timeout", 15*time.Second, "overall timeout")
	flag.Parse()
	if *port == 0 {
		fmt.Fprintln(os.Stderr, "cdpdump: -port is required")
		os.Exit(2)
	}
	deadline := time.Now().Add(*timeout)

	list, err := targets(*port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cdpdump: %v\n", err)
		os.Exit(1)
	}
	if len(list) == 0 {
		fmt.Fprintln(os.Stderr, "cdpdump: no targets (app not started with --remote-debugging-port?)")
		os.Exit(1)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i].URL) > len(list[j].URL) })
	fmt.Printf("%d target(s)\n", len(list))
	for _, t := range list {
		if t.Type != "page" && !*all {
			continue
		}
		if t.WebSocketDebuggerURL == "" {
			continue
		}
		fmt.Printf("\n=== %s\n    %s\n", strings.TrimSpace(t.Title), t.URL)
		expr := probeJS
		if *js != "" {
			expr = *js
		}
		out, err := evaluate(t.WebSocketDebuggerURL, expr, time.Until(deadline))
		if err != nil {
			fmt.Printf("    ! %v\n", err)
			continue
		}
		printResult(out)
		if *js == "" {
			if text, err := evaluate(t.WebSocketDebuggerURL, bodyJS, time.Until(deadline)); err == nil {
				s, _ := text.(string)
				fmt.Printf("    --- page text ---\n%s\n", indent(s, "    "))
			}
		}
	}
}

func targets(port int) ([]target, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/list", port)
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list []target
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

// evaluate runs one expression in the page and returns its JSON decoded value.
func evaluate(wsURL, expr string, budget time.Duration) (any, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(budget))

	call := map[string]any{
		"id":     1,
		"method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expr,
			"returnByValue": true,
			"awaitPromise":  false,
		},
	}
	if err := conn.WriteJSON(call); err != nil {
		return nil, err
	}
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		var msg rpc
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ID != 1 {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("%s", msg.Error.Message)
		}
		var res struct {
			Result struct {
				Value any `json:"value"`
			} `json:"result"`
			ExceptionDetails *struct {
				Text string `json:"text"`
			} `json:"exceptionDetails"`
		}
		if err := json.Unmarshal(msg.Result, &res); err != nil {
			return nil, err
		}
		if res.ExceptionDetails != nil {
			return nil, fmt.Errorf("%s", res.ExceptionDetails.Text)
		}
		return res.Result.Value, nil
	}
}

// printResult renders the probe's JSON string as one line per control.
func printResult(v any) {
	s, _ := v.(string)
	if s == "" {
		fmt.Println("    (no value)")
		return
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(s), &rows); err != nil {
		fmt.Printf("    %s\n", strings.TrimSpace(s))
		return
	}
	if len(rows) == 0 {
		fmt.Println("    (no reward related controls visible)")
		return
	}
	for _, r := range rows {
		fmt.Printf("    %-7s %-28s x=%-5v y=%-5v %vx%v %s\n",
			r["tag"], quote(fmt.Sprint(r["text"])), r["x"], r["y"], r["w"], r["h"],
			strings.TrimSpace(fmt.Sprint(r["cls"])))
	}
}

func quote(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len([]rune(s)) > 26 {
		r := []rune(s)
		s = string(r[:26]) + "…"
	}
	return `"` + s + `"`
}

func indent(s, prefix string) string {
	if s == "" {
		return prefix + "(empty)"
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

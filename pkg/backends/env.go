package backends

import (
	"os"
	"strings"
)

// LaunchEnv is the environment used for app processes divvy starts.
//
// divvy is frequently launched from an IDE terminal or from another Electron
// app whose shell exports ELECTRON_RUN_AS_NODE=1 or NODE_OPTIONS. Inherited,
// those turn every freshly started Electron app into a plain Node process:
// it exits immediately, and Chromium switches such as
// --remote-debugging-port fail with "bad option". Strip them so the app
// starts as itself.
func LaunchEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch strings.ToUpper(name) {
		case "ELECTRON_RUN_AS_NODE", "NODE_OPTIONS":
			continue
		}
		out = append(out, kv)
	}
	return out
}

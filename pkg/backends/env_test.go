package backends

import (
	"os"
	"strings"
	"testing"
)

// A launch environment is an allowlist: variables that turn a fresh Electron
// app into a Node process, or that belong to the app divvy itself was started
// from, must not reach the app being opened.
func TestLaunchEnvIsAnAllowlist(t *testing.T) {
	t.Setenv("ELECTRON_RUN_AS_NODE", "1")
	t.Setenv("NODE_OPTIONS", "--require=shim.cjs")
	t.Setenv("NODE_EXTRA_CA_CERTS", `C:\Users\x\ca.pem`)
	t.Setenv("WORKBUDDY_CLIENT_USER_AGENT", "Electron/37")
	t.Setenv("DIVVY_TEST_KEEP", "yes")
	t.Setenv("TEMP", os.Getenv("TEMP"))
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")

	env := LaunchEnv()
	seen := map[string]string{}
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		seen[strings.ToUpper(name)] = kv
	}
	for _, banned := range []string{"ELECTRON_RUN_AS_NODE", "NODE_OPTIONS", "NODE_EXTRA_CA_CERTS",
		"WORKBUDDY_CLIENT_USER_AGENT", "DIVVY_TEST_KEEP"} {
		if kv, ok := seen[banned]; ok {
			t.Fatalf("LaunchEnv leaked %q", kv)
		}
	}
	for _, keep := range []string{"TEMP", "HTTP_PROXY"} {
		if _, ok := seen[keep]; !ok {
			t.Fatalf("LaunchEnv dropped %s", keep)
		}
	}
}

package backends

import (
	"strings"
	"testing"
)

func TestLaunchEnvStripsElectronNodeOverrides(t *testing.T) {
	t.Setenv("ELECTRON_RUN_AS_NODE", "1")
	t.Setenv("NODE_OPTIONS", "--require=shim.cjs")
	t.Setenv("DIVVY_TEST_KEEP", "yes")

	env := LaunchEnv()
	kept := false
	for _, kv := range env {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "ELECTRON_RUN_AS_NODE=") {
			t.Fatalf("LaunchEnv kept %q", kv)
		}
		if strings.HasPrefix(upper, "NODE_OPTIONS=") {
			t.Fatalf("LaunchEnv kept %q", kv)
		}
		if kv == "DIVVY_TEST_KEEP=yes" {
			kept = true
		}
	}
	if !kept {
		t.Fatal("LaunchEnv dropped an unrelated variable")
	}
}

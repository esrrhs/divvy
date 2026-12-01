package agent

import (
	"strings"
	"testing"
)

func TestIsolationFenceAndPrepend(t *testing.T) {
	got := IsolationFence("conv_a", "conv_b", "qoder")
	for _, sub := range []string{"conv_a", "conv_b", "qoder", "对话隔离"} {
		if !strings.Contains(got, sub) {
			t.Fatalf("fence missing %q: %s", sub, got)
		}
	}
	if PrependIsolation("", "FENCE") != "FENCE" {
		t.Fatalf("empty handoff")
	}
	if PrependIsolation("BRIEF", "") != "BRIEF" {
		t.Fatalf("empty fence")
	}
	if got := PrependIsolation("BRIEF", "FENCE"); got != "FENCE\n\nBRIEF" {
		t.Fatalf("prepend = %q", got)
	}
}

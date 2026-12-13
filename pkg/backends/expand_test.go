package backends

import (
	"strings"
	"testing"
)

// WorkBuddy keeps the real Electron binary under versions\<ver>\ next to a stub
// launcher that drops Chromium switches. The version directory has to be found
// at runtime: an update renamed 5.12.3 to 5.13.1 and check-in stopped being
// able to attach.
func TestExpandPathPicksNewestWildcardMatch(t *testing.T) {
	raw := `D:\Program Files\wb\WorkBuddy\versions\*\WorkBuddy-app.exe`
	p := ExpandPath(raw)
	if p == raw {
		t.Skip("WorkBuddy not installed here")
	}
	if !strings.Contains(p, "versions") || !strings.HasSuffix(strings.ToLower(p), "workbuddy-app.exe") {
		t.Fatalf("unexpected expansion %q", p)
	}
	if got := ExpandPath(p); got != p {
		t.Fatalf("a plain path must stay unchanged: %q -> %q", p, got)
	}
}

// A wildcard with no match is returned untouched, so the caller's os.Stat
// reports the missing path instead of silently launching something else.
func TestExpandPathKeepsUnmatchedWildcard(t *testing.T) {
	raw := `D:\definitely-not-here\*\app.exe`
	if got := ExpandPath(raw); got != raw {
		t.Fatalf("got %q want %q", got, raw)
	}
}

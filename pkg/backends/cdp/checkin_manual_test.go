package cdp

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// TestManualCheckin runs the real one-click check-in of one built-in CDP
// profile against the desktop: an app that is running is closed and launched
// again, exactly like the sidebar button. Never point it at an app you are
// working in. Enable with:
//
//	DIVVY_TEST_CHECKIN=workbuddy go test ./pkg/backends/cdp -run TestManualCheckin -v -count=1
//
// The progress log goes to stderr and the evidence screenshot is left in a
// temp directory that is logged at the end.
func TestManualCheckin(t *testing.T) {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("DIVVY_TEST_CHECKIN")))
	if name == "" {
		t.Skip("set DIVVY_TEST_CHECKIN=<profile> to run the real check-in")
	}
	var profile backends.Profile
	found := false
	for _, p := range backends.DefaultProfiles() {
		if p.Name == name {
			profile, found = p, true
			break
		}
	}
	if !found {
		t.Fatalf("unknown built-in profile %q", name)
	}
	driver, err := New(profile)
	if err != nil {
		t.Fatal(err)
	}
	checkiner, ok := driver.(backends.Checkiner)
	if !ok {
		t.Fatalf("%s cannot check in", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	started := time.Now()
	res, err := checkiner.Checkin(ctx, backends.CheckinRequest{
		CloseRunning: true,
		Log:          slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})),
	})
	if err != nil {
		t.Fatalf("checkin: %v (after %s)", err, time.Since(started).Round(time.Second))
	}
	t.Logf("checkin %s finished in %s: clicked=%q verified=%v already=%v detail=%q",
		name, time.Since(started).Round(time.Second), res.ClickedLabel, res.Verified, res.Already, res.Detail)
	if len(res.Evidence) > 0 {
		dir, derr := os.MkdirTemp("", "divvy-checkin-*")
		if derr != nil {
			t.Logf("evidence screenshot not saved: %v", derr)
			return
		}
		path := filepath.Join(dir, "evidence.png")
		if werr := os.WriteFile(path, res.Evidence, 0o644); werr != nil {
			t.Logf("evidence screenshot not saved: %v", werr)
			return
		}
		t.Logf("evidence screenshot: %s", path)
	}
}

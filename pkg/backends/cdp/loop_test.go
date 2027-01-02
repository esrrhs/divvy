package cdp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

func newLoopTestDriver(t *testing.T, pg *fakePage) *Driver {
	t.Helper()
	d := newFakeDriver(t, testProfile(".agent"), pg)
	d.loop = loopConfig{
		pollInterval:     5 * time.Millisecond,
		idleStable:       15 * time.Millisecond,
		startTimeout:     100 * time.Millisecond,
		minCycleInterval: 0,
	}
	return d
}

func TestLoopSendsRoundsUntilLimit(t *testing.T) {
	pg := &fakePage{loopBusy: 30 * time.Millisecond, loopAssistant: 1}
	d := newLoopTestDriver(t, pg)
	var logs []string
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := d.Loop(ctx, backends.LoopRequest{Prompt: "继续迭代", Loops: 2}, func(s string) {
		logs = append(logs, s)
	})
	if err != nil {
		t.Fatalf("Loop error: %v", err)
	}
	if pg.clicks != 2 {
		t.Fatalf("clicks = %d, want 2", pg.clicks)
	}
	if pg.lastInserted() != "继续迭代" {
		t.Fatalf("last inserted = %q", pg.lastInserted())
	}
	joined := strings.Join(logs, "\n")
	for _, needle := range []string{"第 1 轮", "第 2 轮", "已成功接上", "已达最大轮数 2"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("logs missing %q:\n%s", needle, joined)
		}
	}
}

func TestLoopStopsOnContextCancel(t *testing.T) {
	pg := &fakePage{loopAssistant: 1}
	d := newLoopTestDriver(t, pg)
	d.loop.idleStable = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	var logs []string
	done := make(chan error, 1)
	go func() {
		done <- d.Loop(ctx, backends.LoopRequest{Prompt: "go", Loops: 3}, func(s string) {
			logs = append(logs, s)
		})
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not stop after cancel")
	}
	if pg.clicks != 0 {
		t.Fatalf("clicks = %d, want 0", pg.clicks)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "已停止") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestLoopAutoStopsWhenSendNeverStarts(t *testing.T) {
	pg := &fakePage{loopAssistant: 1}
	d := newLoopTestDriver(t, pg)
	d.loop.idleStable = 5 * time.Millisecond
	d.loop.startTimeout = 15 * time.Millisecond
	d.loop.pollInterval = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := d.Loop(ctx, backends.LoopRequest{Prompt: "go", Loops: 5}, nil)
	if err == nil || !strings.Contains(err.Error(), "自动停止") {
		t.Fatalf("err = %v, want auto-stop error", err)
	}
	if pg.clicks != 2 {
		t.Fatalf("clicks = %d, want 2", pg.clicks)
	}
}

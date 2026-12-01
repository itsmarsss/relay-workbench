package catalog

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func TestProviderProbeOutlivesTheRequestThatStartedIt(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	c := &Catalog{run: func(ctx context.Context, _, _ string) Result {
		calls.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return Result{Status: "unchecked", Error: ctx.Err().Error()}
		}
		return Result{Status: "ready", Models: []Model{{ID: "m"}}, CheckedAt: now()}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := c.Provider(ctx, "claude", "claude", false); got.Status != "unchecked" {
		t.Fatalf("cancelled request = %+v", got)
	}
	close(release)
	if got := c.Provider(context.Background(), "claude", "claude", false); got.Status != "ready" {
		t.Fatalf("later request = %+v", got)
	}
	if again := c.Provider(context.Background(), "claude", "claude", false); again.Status != "ready" || calls.Load() != 1 {
		t.Fatalf("probe should run once and be cached: %+v, calls %d", again, calls.Load())
	}
}

func TestProviderNeverCachesInterruptedProbes(t *testing.T) {
	var calls atomic.Int32
	c := &Catalog{run: func(context.Context, string, string) Result {
		calls.Add(1)
		return Result{Status: "unchecked", CheckedAt: now()}
	}}
	c.Provider(context.Background(), "codex", "codex", false)
	c.Provider(context.Background(), "codex", "codex", false)
	if calls.Load() != 2 {
		t.Fatalf("an interrupted probe was cached; calls = %d", calls.Load())
	}
}

func TestProbeReportsAMissingCommandAsMissing(t *testing.T) {
	c := &Catalog{Environment: map[string]string{"PATH": t.TempDir()}}
	if got := c.probe(context.Background(), "claude", "claude"); got.Status != "missing" {
		t.Fatalf("missing command = %+v", got)
	}
}

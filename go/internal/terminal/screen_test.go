//go:build darwin || linux

package terminal

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/process"
)

func TestSnapshotRestoresWrappedHistoryAndAlternateScreen(t *testing.T) {
	// Keep a foreground program alive on its alternate screen when a viewer arrives.
	// The first physical row wraps at 120 cells. Other rows end with explicit newlines.
	wrapped := "start " + strings.Repeat("x", 130) + " end"
	script := `printf '%s\n' "$1"
 i=1; while [ "$i" -le 40 ]; do printf 'history-%s\n' "$i"; i=$((i+1)); done
 printf '\033[?1049h\033[2J\033[H\033[?25l\033[?1h\033[31mviewer-ready\033[0m'
 cat`
	spec, _, opts := testSpec(t, true, "/bin/sh", []string{"-c", script, "fixture", wrapped})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = process.Run(ctx, opts) }()
	defer func() { cancel(); <-done }()
	for {
		screen, _ := Capture(ctx, spec.Info)
		if strings.Contains(screen, "viewer-ready") {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("fixture did not enter alternate screen")
		}
		time.Sleep(25 * time.Millisecond)
	}
	viewer, stop := context.WithCancel(ctx)
	defer stop()
	var snapshot string
	err := Stream(viewer, spec.Info, func(frame map[string]any) error {
		if frame["type"] != "snapshot" {
			return nil
		}
		data, err := base64.StdEncoding.DecodeString(frame["data"].(string))
		snapshot = string(data)
		stop()
		return err
	})
	if snapshot == "" {
		t.Fatalf("no snapshot: %v", err)
	}
	for _, piece := range []string{wrapped, "history-1\r\n", "history-40\r\n", "\x1b[?1049h", "\x1b[31mviewer-ready", "\x1b[?25l", "\x1b[?1h"} {
		if strings.Count(snapshot, piece) != 1 {
			t.Fatalf("missing or repeated %q in %q", piece, snapshot)
		}
	}
	if strings.Index(snapshot, "history-40") > strings.Index(snapshot, "\x1b[?1049h") {
		t.Fatal("normal buffer was restored inside the alternate screen")
	}
}

func TestSnapshotRestoresInputModesAndMargins(t *testing.T) {
	pane := screenCapture{fields: map[string]int{
		"bracket_paste_flag": 1, "keypad_cursor_flag": 1, "mouse_sgr_flag": 1, "mouse_button_flag": 1,
		"scroll_region_upper": 2, "scroll_region_lower": 18, "origin_flag": 1, "cursor_y": 5, "cursor_x": 9,
	}, rows: 20, cols: 60}
	snapshot := string(pane.render([]string{"ready"}))
	if !strings.HasPrefix(snapshot, "\x1bc") {
		t.Fatal("previous pane modes were not reset")
	}
	for _, sequence := range []string{"\x1b[?2004h", "\x1b[?1h", "\x1b[?1006h", "\x1b[?1002h", "\x1b[3;19r\x1b[?6h\x1b[4;10H"} {
		if !strings.Contains(snapshot, sequence) {
			t.Errorf("missing %q in %q", sequence, snapshot)
		}
	}
}

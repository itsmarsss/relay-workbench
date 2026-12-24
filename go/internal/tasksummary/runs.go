package tasksummary

import (
	"context"
	"maps"
	"strings"

	"relay.local/relay/internal/process"
)

func cancellation(line string) bool {
	return line == process.ErrCancelled.Error() || line == context.Canceled.Error()
}

// StopNote is what a stopped run's error says beyond the stop itself, or "" when it says nothing.
func StopNote(failure string) string {
	rest := []string{}
	for _, line := range strings.Split(failure, "\n") {
		if !cancellation(line) {
			rest = append(rest, line)
		}
	}
	return strings.TrimSpace(strings.Join(rest, "\n"))
}

// Run is one recorded run as people and agents should read it. A run stopped by a pause, a redirect
// or a restart did not fail, but Relay used to store it as failed with the cancellation as its
// error. Those records read as interrupted, like the ones stored now. The input is never changed.
func Run(run map[string]any) map[string]any {
	failure := stringValue(run["error"])
	reason, _, _ := strings.Cut(failure, "\n")
	if stringValue(run["status"]) != "failed" || !cancellation(reason) {
		return run
	}
	out := maps.Clone(run)
	out["status"] = "interrupted"
	delete(out, "error")
	if note := StopNote(failure); note != "" {
		out["error"] = note
	}
	return out
}

// Runs applies Run to a list of runs.
func Runs(value any) []any {
	rows := array(value)
	if rows == nil {
		return nil
	}
	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = row
		if run := object(row); run != nil {
			out[i] = Run(run)
		}
	}
	return out
}

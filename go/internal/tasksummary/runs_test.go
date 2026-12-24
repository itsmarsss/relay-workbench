package tasksummary

import (
	"reflect"
	"testing"
)

func TestStoppedRunsDoNotReadAsFailed(t *testing.T) {
	run := func(status, failure string) map[string]any {
		return map[string]any{"id": "a", "stage": "implement", "status": status, "error": failure, "startedAt": "2026-01-01T00:00:00Z"}
	}
	for _, test := range []struct {
		name, status, failure, wantStatus string
		wantError                         any
	}{
		{"paused", "failed", "execution cancelled\ncontext canceled", "interrupted", nil},
		{"stopped before the agent started", "failed", "context canceled", "interrupted", nil},
		{"with more to say", "failed", "execution cancelled\ncould not read the log", "interrupted", "could not read the log"},
		{"agent failure", "failed", "exited 1: context canceled", "failed", "exited 1: context canceled"},
		{"failed first", "failed", "tests failed\ncontext canceled", "failed", "tests failed\ncontext canceled"},
		{"timeout", "failed", "execution timed out", "failed", "execution timed out"},
	} {
		stored := run(test.status, test.failure)
		got := Run(stored)
		if got["status"] != test.wantStatus || got["error"] != test.wantError {
			t.Errorf("%s: %v", test.name, got)
		}
		if !reflect.DeepEqual(stored, run(test.status, test.failure)) {
			t.Errorf("%s: the stored run changed", test.name)
		}
	}

	summary, err := FromTask(map[string]any{"id": "task", "status": "paused", "attempts": []any{run("failed", "execution cancelled")}})
	if err != nil || object(summary["currentRun"])["status"] != "interrupted" {
		t.Fatalf("summary: %v %v", summary, err)
	}
	if Runs(nil) != nil || len(Runs([]any{nil})) != 1 {
		t.Fatal("malformed runs")
	}
}

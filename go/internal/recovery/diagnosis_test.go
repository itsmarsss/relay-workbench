package recovery

import (
	"strings"
	"testing"
)

// When the verifier reports the blocker again after a debugger looked at it, the decision leads
// with the debugger's diagnosis and keeps the verifier's line as what it reported.
func TestBlockerDecisionLeadsWithTheDebuggersDiagnosis(t *testing.T) {
	task := map[string]any{"stage": "verify", "attempts": []any{
		map[string]any{"id": "implement-1", "stage": "implement", "handoff": map[string]any{"summary": "Done"}},
		map[string]any{"id": "verify-1", "stage": "verify", "role": "verifier"},
		map[string]any{"id": "debug-1", "stage": "verify", "role": "debug", "handoff": map[string]any{"summary": "The check needs a local Postgres on :5432; it fails on main too.", "details": "Port 5432 refuses connections."}},
		map[string]any{"id": "verify-2", "stage": "verify", "role": "verifier"},
	}}
	decision := BlockerDecision(task, map[string]any{"summary": "The integration check fails.", "details": "exit 1"})
	if decision["summary"] != "The check needs a local Postgres on :5432; it fails on main too." || decision["reported"] != "The integration check fails." || decision["diagnosisAttemptId"] != "debug-1" {
		t.Fatalf("diagnosis not first: %#v", decision)
	}
	if explanation := decision["explanation"].(string); !strings.HasPrefix(explanation, "Port 5432 refuses connections.") || !strings.Contains(explanation, "exit 1") {
		t.Fatalf("explanation: %q", explanation)
	}
	// A debugger from an earlier stage does not explain this one.
	task["attempts"] = []any{
		map[string]any{"id": "debug-0", "stage": "verify", "role": "debug", "handoff": map[string]any{"summary": "Old diagnosis"}},
		map[string]any{"id": "implement-2", "stage": "implement"},
		map[string]any{"id": "verify-3", "stage": "verify", "role": "verifier"},
	}
	if decision = BlockerDecision(task, map[string]any{"summary": "The integration check fails."}); decision["summary"] != "The integration check fails." || decision["reported"] != nil {
		t.Fatalf("stale diagnosis used: %#v", decision)
	}
}

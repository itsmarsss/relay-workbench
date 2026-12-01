//go:build darwin || linux

package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClassifyFailureSeparatesProviderTroubleFromRealFailures(t *testing.T) {
	for message, want := range map[string]bool{
		"Error: stream disconnected before completion: 529 Overloaded (provider error)": true,
		"API Error: 500 Internal Server Error":                                          true,
		"status code 503":                                                               true,
		"HTTP 502 Bad Gateway":                                                          true,
		"rate limit reached, Retry-After: 30":                                           true,
		"read ECONNRESET":                                                               true,
		"Too Many Requests":                                                             true,
		"Invalid API key provided":                                                      false,
		"401 Unauthorized":                                                              false,
		"You exceeded your current quota: insufficient_quota (429)":                     false,
		"prompt is too long: context length exceeded":                                   false,
		"TypeError: cannot read properties of undefined":                                false,
		"test failed at line 500":                                                       false,
		"codex exited 1: ":                                                              false,
	} {
		if got, _ := ClassifyFailure(message); got != want {
			t.Errorf("%q: transient %v, want %v", message, got, want)
		}
	}
	if _, delay := ClassifyFailure("429 Too Many Requests; retry-after: 30"); delay != 30*time.Second {
		t.Fatalf("retry-after: %v", delay)
	}
	if _, delay := ClassifyFailure("rate_limit_error, retry after 2 minutes"); delay != 2*time.Minute {
		t.Fatalf("retry-after minutes: %v", delay)
	}
}

func TestExecuteMarksProviderFailuresTransient(t *testing.T) {
	request, _ := fixture(t, "plan", "cat >/dev/null\necho 'Error: stream disconnected before completion: 529 Overloaded' >&2\nexit 3")
	_, err := Execute(context.Background(), request)
	var agent *AgentError
	if !errors.As(err, &agent) || !agent.Transient || agent.ExitCode != 3 || !strings.Contains(err.Error(), "529 Overloaded") {
		t.Fatalf("provider failure not classified: %#v %v", agent, err)
	}
	request, _ = fixture(t, "plan", "cat >/dev/null\necho 'SyntaxError: unexpected token' >&2\nexit 1")
	if _, err = Execute(context.Background(), request); !errors.As(err, &agent) || agent.Transient {
		t.Fatalf("ordinary failure called transient: %v", err)
	}
}

// An agent whose final message is not the schema is asked once to restate it; Relay accepts the
// restated result, still under the same workspace guard.
func TestExecuteAsksOnceToRestateAMalformedHandoff(t *testing.T) {
	dir := t.TempDir()
	marker, prompts := filepath.Join(dir, "asked"), filepath.Join(dir, "prompts")
	script := `cat >> "$RELAY_PROMPTS"
printf '%s\n' '{"type":"thread.started","thread_id":"thread-123"}'
if [ -e "$RELAY_MARKER" ]; then
  printf '%s\n' '` + validFinal() + `'
  printf 'args:%s\n' "$*" >> "$RELAY_PROMPTS"
else
  touch "$RELAY_MARKER"
  printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"I made the change. Everything looks good!"}}'
fi`
	request, _ := fixture(t, "plan", script)
	request.Environment["RELAY_MARKER"], request.Environment["RELAY_PROMPTS"] = marker, prompts
	events := []map[string]any{}
	request.OnEvent = func(_ context.Context, event map[string]any) error {
		events = append(events, event)
		return nil
	}
	result, err := Execute(context.Background(), request)
	if err != nil || result.Handoff == nil || result.SessionID != "thread-123" {
		t.Fatalf("restated handoff not accepted: %v %#v", err, result)
	}
	data, _ := os.ReadFile(prompts)
	if !strings.Contains(string(data), "Relay could not read your last reply") || !strings.Contains(string(data), "args:exec resume") || !strings.Contains(string(data), "thread-123") {
		t.Fatalf("restatement did not continue the session: %s", data)
	}
	found := false
	for _, event := range events {
		if event["type"] == "recovery" {
			found = true
		}
	}
	if !found {
		t.Fatal("restatement was not recorded")
	}
	if _, err = os.Stat(filepath.Join(result.ArtifactDirectory, "restate-stdout.jsonl")); err != nil {
		t.Fatal("restatement output was not kept")
	}
}

func TestExecuteBlocksWithTheFinalMessageWhenRestatingFails(t *testing.T) {
	request, _ := fixture(t, "plan", `cat >/dev/null
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"All done, the fix is in calc.py."}}'`)
	result, err := Execute(context.Background(), request)
	var handoff *HandoffError
	if !errors.As(err, &handoff) || !handoff.Restated || result.Handoff != nil {
		t.Fatalf("malformed handoff accepted: %v", err)
	}
	if !strings.Contains(err.Error(), "All done, the fix is in calc.py.") || result.FinalMessage != "All done, the fix is in calc.py." {
		t.Fatalf("final message not shown: %v %q", err, result.FinalMessage)
	}
}

func TestRestateInvocationResumesCodexAndClaude(t *testing.T) {
	codex, err := buildRestate("codex", Config{Command: "codex", Model: "m"}, "schema.json", "plan", "thread-1")
	if err != nil || strings.Join(codex.Args, " ") != "exec resume --json --dangerously-bypass-approvals-and-sandbox --output-schema schema.json --model m thread-1 -" {
		t.Fatalf("codex restate: %v %v", codex.Args, err)
	}
	claude, err := buildRestate("claude", Config{Command: "claude"}, "schema.json", "plan", "session-1")
	if err != nil || !strings.Contains(strings.Join(claude.Args, " "), "--resume session-1") {
		t.Fatalf("claude restate: %v %v", claude.Args, err)
	}
	if got := sessionFromLine("claude", `{"type":"system","subtype":"init","session_id":"abc-1"}`); got != "abc-1" {
		t.Fatalf("claude session: %q", got)
	}
	if got := sessionFromLine("codex", `{"type":"thread.started","thread_id":"$(bad)"}`); got != "" {
		t.Fatalf("unsafe session id accepted: %q", got)
	}
}

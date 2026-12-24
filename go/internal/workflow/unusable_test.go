//go:build darwin || linux

package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/verification"
	"relay.local/relay/internal/workspace"
)

func checkSession(t *testing.T) (*verificationSession, func(args ...string) int) {
	t.Helper()
	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	runner, err := verification.StartRunner(context.Background(), verification.RunnerOptions{WorkerExecutable: worker, WorkerArgs: []string{"-test.run=^TestStageWorker$", "--"}, Environment: map[string]string{"RELAY_STAGE_WORKER": "1"}, Repositories: []verification.Repository{{ID: "a", Root: root}}, SourceFingerprint: "snapshot", Timeout: 20 * time.Second, OnEvent: func(context.Context, map[string]any) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	run := func(args ...string) int {
		var stdout, stderr bytes.Buffer
		return verification.RunClient(append([]string{"--socket", runner.Socket(), "--token", runner.Token(), "--repository", "a", "--cwd", root, "--"}, args...), &stdout, &stderr)
	}
	return &verificationSession{runner: runner, fingerprint: "snapshot", entries: []any{map[string]any{"repository": map[string]any{"id": "a"}}}}, run
}

func sameGuard() workspace.GuardResult {
	return workspace.GuardResult{Before: workspace.FingerprintSnapshot{Combined: "snapshot"}, After: workspace.FingerprintSnapshot{Combined: "snapshot"}}
}

// Checks usually run through one wrapper, so the program name alone does not identify them.
func TestFailedCheckIsNamedWithItsOutput(t *testing.T) {
	session, run := checkSession(t)
	for _, script := range []string{"echo style: main.py >&2; exit 3", "exit 4", "exit 0"} {
		run("/bin/sh", "-c", script)
	}
	evidence, err := session.finish(harness.RunResult{Handoff: json.RawMessage(`{"verdict":"complete"}`), Guard: sameGuard()}, nil)
	var failure *verification.ValidationError
	if !errors.As(err, &failure) || failure.Code != "VERIFICATION_CHECK_FAILED" {
		t.Fatalf("failed check not classified: %v", err)
	}
	if !strings.Contains(err.Error(), "echo style: main.py") || !strings.Contains(err.Error(), "exited 3 (and 1 more check failed)") {
		t.Fatalf("failed check not named: %v", err)
	}
	task := map[string]any{"stage": "verify", "round": float64(1), "attempts": []any{map[string]any{"id": "v", "stage": "verify", "verificationEvidence": evidence}}}
	if queueRepair(task, err.Error(), 1) {
		t.Fatal("repair limit ignored")
	}
	shown := array(object(task["blockerDecision"])["evidence"])
	if len(shown) != 2 || !strings.HasSuffix(text(shown[0]), "exited 3:\nstyle: main.py") {
		t.Fatalf("the decision does not show why the checks failed: %#v", shown)
	}
}

func interruptedJournal(t *testing.T, verdict string, alsoFailed bool) error {
	t.Helper()
	session, run := checkSession(t)
	if alsoFailed {
		run("/bin/sh", "-c", "exit 5")
	}
	done := make(chan struct{})
	go func() { defer close(done); run("/bin/sh", "-c", "sleep 30") }()
	time.Sleep(700 * time.Millisecond)
	_ = session.runner.Close()
	<-done
	_, err := session.finish(harness.RunResult{Handoff: json.RawMessage(`{"verdict":"` + verdict + `"}`), Guard: sameGuard()}, nil)
	return err
}

func TestInterruptedCheckNeverPassesAndKeepsOtherVerdicts(t *testing.T) {
	var interrupted *CheckInterruptedError
	if err := interruptedJournal(t, "complete", false); !errors.As(err, &interrupted) || interrupted.Kind != "cancelled" || !strings.Contains(err.Error(), "sleep 30") {
		t.Fatalf("a stopped check counted as a pass: %v", err)
	}
	var failure *verification.ValidationError
	if err := interruptedJournal(t, "complete", true); !errors.As(err, &failure) || failure.Code != "VERIFICATION_CHECK_FAILED" {
		t.Fatalf("a failed check was hidden by a stopped one: %v", err)
	}
	if err := interruptedJournal(t, "changes_requested", false); err != nil {
		t.Fatalf("a stopped check discarded the requested changes: %v", err)
	}
}

// A report that lists a replaced run is refused, but the change is not sent for repair.
func TestReportListingAReplacedRunIsNotARepair(t *testing.T) {
	session, run := checkSession(t)
	marker := t.TempDir() + "/ran"
	script := "test -e " + marker + " || { touch " + marker + "; exit 6; }"
	run("/bin/sh", "-c", script)
	run("/bin/sh", "-c", script)
	cwd := session.runner.Records()[0].Cwd
	check := func(code int) map[string]any {
		return map[string]any{"repositoryId": "a", "cwd": cwd, "command": "/bin/sh", "args": []any{"-c", script}, "code": code, "summary": "Suite"}
	}
	handoff, _ := json.Marshal(map[string]any{"verdict": "complete", "verification": map[string]any{"checks": []any{check(6), check(0)}, "requirements": []any{map[string]any{"repositoryId": "a", "source": "guide", "requirement": "Run it", "checkIndices": []any{1}}}, "reuse": []any{}}})
	_, err := session.finish(harness.RunResult{Handoff: handoff, Guard: sameGuard()}, nil)
	var failure *verification.ValidationError
	if !errors.As(err, &failure) || failure.Code != "VERIFICATION_REPORT_INVALID" || !retryableVerification(err) {
		t.Fatalf("replaced run misclassified: %v", err)
	}
}

func TestUnusableVerificationRunsOnceMoreThenAsks(t *testing.T) {
	runner, options, _ := verificationFixture(t, "RELAY_VERIFY_LIE")
	options.MaxRecoveryAttempts, options.MaxRepairRounds = 2, 3
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatalf("verification was not repeated: %v", err)
	}
	value := readStageTask(t, runner.Store)
	if value["status"] != "queued" || value["stage"] != "verify" || value["verifiedFingerprint"] != nil || number(value["round"]) != 0 || value["blockerDecision"] != nil {
		t.Fatalf("unusable verification moved the task: %#v", value)
	}
	session := verificationSession{rejected: text(object(value["verificationRetry"])["reason"])}
	if session.rejected == "" {
		t.Fatal("the next verifier is not told what went wrong")
	}
	if err := runner.Run(context.Background(), stageTaskID, options); err == nil {
		t.Fatal("verification was repeated without a limit")
	}
	value = readStageTask(t, runner.Store)
	decision := object(value["blockerDecision"])
	if value["status"] != "blocked" || value["verifiedFingerprint"] != nil || decision["kind"] != "verification_unusable" || decision["waiver"] != false || len(array(decision["required"])) == 0 {
		t.Fatalf("a person was not asked: %#v", value)
	}
	// The same gate accepts a good run, which clears the retry.
	value["status"], value["blockerDecision"] = "queued", nil
	body, _ := json.Marshal(value)
	if err := runner.Store.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	delete(options.Environment, "RELAY_VERIFY_LIE")
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if value = readStageTask(t, runner.Store); value["stage"] != "review" || value["verificationRetry"] != nil {
		t.Fatalf("a good verification did not advance: %#v", value)
	}
}

func TestOnlyUnusableVerificationsAreRepeated(t *testing.T) {
	for _, item := range []struct {
		err  error
		want bool
	}{
		{&CheckInterruptedError{Kind: "cancelled"}, true},
		{&CheckInterruptedError{Kind: "timeout"}, false},
		{&CheckInterruptedError{Kind: "cleanup"}, false},
		{&verification.ValidationError{Code: "VERIFICATION_REPORT_INVALID"}, true},
		{&verification.ValidationError{Code: "VERIFICATION_REPORT_INVALID", Missing: map[string]any{"command": "node"}}, false},
		{&verification.ValidationError{Code: "VERIFICATION_CHECK_FAILED"}, false},
		{workspace.ErrReadOnlyChanged, false},
	} {
		if got := retryableVerification(item.err); got != item.want {
			t.Errorf("%#v: got %v", item.err, got)
		}
	}
}

func TestPromptsSayWhenWorkIsComplete(t *testing.T) {
	for stage, want := range map[string]string{"investigate": "enough to plan from", "implement": "Verification is a separate stage"} {
		prompt, err := stagePrompt(map[string]any{"attempts": []any{}}, stage, stageWorkspace{}, nil, false)
		if err != nil || !strings.Contains(prompt, want) {
			t.Fatalf("%s prompt: %v", stage, err)
		}
		if prompt, _ = stagePrompt(map[string]any{"attempts": []any{}}, stage, stageWorkspace{}, nil, true); strings.Contains(prompt, want) {
			t.Fatalf("the debugger was given the %s rules", stage)
		}
	}
	session, _ := checkSession(t)
	session.rejected = "A check was\nstopped."
	prompt, err := session.prompt("relay", nil)
	if err != nil || !strings.Contains(prompt, "last run of every check") || !strings.Contains(prompt, "A check was stopped. Avoid that") {
		t.Fatalf("verifier prompt: %v %s", err, prompt)
	}
}

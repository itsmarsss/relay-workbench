//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/tasksummary"
	"relay.local/relay/internal/verification"
	"relay.local/relay/internal/workspace"
)

// A verification that keeps failing ends at a decision a person can act on, not a dead end.
func TestVerifyRepairLimitOffersAWaiverDecision(t *testing.T) {
	guard := workspace.GuardResult{Before: workspace.FingerprintSnapshot{Combined: "same"}, After: workspace.FingerprintSnapshot{Combined: "same"}}
	handoff := map[string]any{"verdict": "changes_requested", "summary": "The integration check fails.", "verification": map[string]any{"checks": []any{map[string]any{"command": "node", "code": float64(1)}}}}
	value := map[string]any{"status": "running", "stage": "verify", "round": float64(1), "attempts": []any{map[string]any{"id": "verify-2", "stage": "verify"}}}
	if err := advanceStage(value, "verify", handoff, 1, 0, guard, nil, 1); err != nil {
		t.Fatal(err)
	}
	decision := object(value["blockerDecision"])
	if value["status"] != "blocked" || value["stage"] != "verify" || decision["kind"] != "repair_limit" || decision["waiver"] != true || decision["id"] != "verify-2" || decision["resolved"] != false {
		t.Fatalf("repair limit dead-ended: %#v", value)
	}
	if !strings.Contains(text(decision["summary"]), "after 1 repair round") || text(decision["explanation"]) != "The integration check fails." {
		t.Fatalf("decision does not explain itself: %#v", decision)
	}
	// Review has no waiver: its findings are about the change.
	value = map[string]any{"status": "running", "stage": "review", "round": float64(1), "verifiedFingerprint": "same", "attempts": []any{map[string]any{"id": "review-2"}}}
	if err := advanceStage(value, "review", map[string]any{"verdict": "changes_requested", "summary": "Missing test"}, 1, 0, guard, nil, 1); err != nil {
		t.Fatal(err)
	}
	if decision = object(value["blockerDecision"]); decision["kind"] != "repair_limit" || decision["waiver"] != false {
		t.Fatalf("review repair limit: %#v", value)
	}
}

func TestRepairLimitDecisionCanBeWaivedOrRetriedOnce(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	inspector := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	snapshot, err := inspector.Snapshot(context.Background(), []workspace.Workspace{{RepositoryID: "repo", Root: text(value["workspaceRoot"])}})
	if err != nil {
		t.Fatal(err)
	}
	value["chosenApproach"] = map[string]any{"id": "a"}
	object(value["routing"])["review"] = "codex"
	object(value["routing"])["implement"] = "codex"
	value["approvals"] = []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}}
	value["attempts"] = append(array(value["attempts"]), map[string]any{"id": "verify-4", "stage": "verify", "status": "complete", "beforeFingerprint": snapshot.Combined, "afterFingerprint": snapshot.Combined})
	value["stage"], value["round"] = "verify", float64(3)
	queueRepair(value, "The integration check fails.", 3)
	if value["status"] != "blocked" || object(value["blockerDecision"])["kind"] != "repair_limit" {
		t.Fatalf("repair limit did not create a decision: %#v", value)
	}
	saved(t, db, value)
	raw, _ := db.Get(id)
	if _, err = c.Resolve(context.Background(), id, store.TaskRevision(raw), "verify-4", "environmental", "", "It fails on main too: the integration service is down"); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "awaiting_final" || value["verifiedFingerprint"] != snapshot.Combined {
		t.Fatalf("waived repair limit did not reach review: %v %v", value["status"], value["error"])
	}
}

func TestRetryAfterRepairLimitAllowsOneMoreRound(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nsleep 30")
	value := coordinatorTask(t, db, id)
	dir := t.TempDir()
	value["status"], value["stage"], value["round"] = "blocked", "verify", float64(4)
	value["workspaceRoot"], value["workspace"], value["setupCompleted"] = dir, dir, true
	object(array(value["repositories"])[0])["workspaceRoot"], object(array(value["repositories"])[0])["workspace"], object(array(value["repositories"])[0])["setupCompleted"] = dir, dir, true
	value["chosenApproach"] = map[string]any{"id": "a"}
	value["approvals"] = []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}}
	value["attempts"] = []any{map[string]any{"id": "verify-4", "stage": "verify", "status": "complete", "handoff": map[string]any{"summary": "Fails"}}}
	value["blockerDecision"] = repairLimitDecision(value, "Fails", 3)
	saved(t, db, value)
	raw, _ := db.Get(id)
	result, err := c.Resolve(context.Background(), id, store.TaskRevision(raw), "verify-4", "retry", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if result["round"] != float64(2) || object(result["recovery"])["active"] != true {
		t.Fatalf("retry did not grant exactly one more round: %#v", result)
	}
	_ = c.Pause(id)
}

func TestResolveSaysWhenThereIsNoOpenDecision(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	value := coordinatorTask(t, db, id)
	value["status"], value["stage"], value["error"] = "blocked", "verify", "Repair limit reached."
	saved(t, db, value)
	raw, _ := db.Get(id)
	_, err := c.Resolve(context.Background(), id, store.TaskRevision(raw), "verify-1", "environmental", "", "It fails on main too, really")
	if err == nil || !strings.Contains(err.Error(), "no open decision") || strings.Contains(err.Error(), "Blocker changed") {
		t.Fatalf("missing decision misreported: %v", err)
	}
}

// A configured check that fails on the base commit too is offered for waiver before any repair.
func TestBaseFailureOffersTheWaiverBeforeRepairing(t *testing.T) {
	source := repositoryFixture(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	options := StageOptions{WorkerExecutable: executable, WorkerArgs: []string{"-test.run=^TestStageWorker$", "--"}, Environment: map[string]string{"RELAY_STAGE_WORKER": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1"}, Timeout: 30 * time.Second}
	head := strings.TrimSpace(gitOutput(t, source, "rev-parse", "HEAD"))
	entries := []stageWorkspace{{id: "repo", root: source, cwd: source, baseCommit: head}}
	failing := map[string]any{"command": "/bin/sh", "args": []any{"-c", "echo 'needs postgres on :5432' >&2; exit 1"}}
	value := map[string]any{"repository": map[string]any{"id": "repo", "checks": []any{failing}}, "round": float64(0)}
	journal := []any{map[string]any{"repositoryId": "repo", "cwd": source, "command": "/bin/sh", "args": failing["args"], "code": float64(1), "status": "complete", "purpose": "check"}}
	// The task's own uncommitted work must survive the comparison untouched.
	if err = os.WriteFile(filepath.Join(source, "file.txt"), []byte("work in progress\n"), 0600); err != nil {
		t.Fatal(err)
	}
	events := []string{}
	sink := func(_ context.Context, event map[string]any) error {
		events = append(events, text(event["summary"]))
		return nil
	}
	base := checkOnBase(context.Background(), value, entries, journal, options, sink)
	if base == nil || base.Code != 1 || !strings.Contains(base.Output, "needs postgres") || base.Commit != head {
		t.Fatalf("base failure not found: %#v %v", base, events)
	}
	if data, _ := os.ReadFile(filepath.Join(source, "file.txt")); string(data) != "work in progress\n" {
		t.Fatal("the base comparison touched the task's work")
	}
	if worktrees := gitOutput(t, source, "worktree", "list"); strings.Count(worktrees, "\n") != 0 {
		t.Fatalf("the base checkout was left behind: %s", worktrees)
	}
	// A check the verifier chose, or one that passes on the base, is not evidence.
	passing := map[string]any{"command": "/bin/sh", "args": []any{"-c", "grep -q base file.txt"}}
	value["repository"] = map[string]any{"id": "repo", "checks": []any{passing}}
	journal = []any{map[string]any{"repositoryId": "repo", "cwd": source, "command": "/bin/sh", "args": passing["args"], "code": float64(1), "status": "complete"}}
	if base := checkOnBase(context.Background(), value, entries, journal, options, sink); base != nil {
		t.Fatalf("a check that passes on the base was offered for waiver: %#v", base)
	}
	value["repository"] = map[string]any{"id": "repo", "checks": []any{}}
	if base := checkOnBase(context.Background(), value, entries, journal, options, sink); base != nil {
		t.Fatal("an unconfigured check was compared")
	}

	runner, _, db := stageFixture(t, "verify", 1, "exit 0")
	stored := readStageTask(t, db)
	stored["status"], stored["round"] = "running", float64(0)
	stored["attempts"] = []any{map[string]any{"id": "verify-1", "stage": "verify", "role": "verifier", "status": "running"}}
	saved(t, db, stored)
	failure := &verification.ValidationError{Code: "VERIFICATION_CHECK_FAILED", Message: "A supervised check failed: /bin/sh exited 1"}
	result := harness.RunResult{Guard: workspace.GuardResult{Before: workspace.FingerprintSnapshot{Combined: "snapshot"}, After: workspace.FingerprintSnapshot{Combined: "snapshot"}}}
	base = &baseCheck{RepositoryID: "a", Command: "node", Args: []string{"--test"}, Commit: head, Code: 1, Output: "needs postgres"}
	err = runner.finish(stageTaskID, "verify-1", "verify", "codex", 1, 0, result, failure, map[string]bool{"codex": true}, nil, 3, 2, base)
	stored = readStageTask(t, db)
	decision := object(stored["blockerDecision"])
	if err == nil || stored["status"] != "blocked" || stored["stage"] != "verify" || stored["round"] != float64(0) || decision["kind"] != "base_failure" || decision["waiver"] != true || !strings.Contains(text(decision["suggestedNote"]), "node --test") {
		t.Fatalf("base failure burned a repair round: %v %#v", err, stored)
	}
	if !strings.Contains(err.Error(), "also fails on the base commit") || text(stored["error"]) != err.Error() {
		t.Fatalf("the explanation was replaced: %v / %v", err, stored["error"])
	}
}

func TestConfiguredCheckMismatchAsksAPerson(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	inspector := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	snapshot, err := inspector.Snapshot(context.Background(), []workspace.Workspace{{RepositoryID: "repo", Root: text(value["workspaceRoot"])}})
	if err != nil {
		t.Fatal(err)
	}
	configured := map[string]any{"command": "python3", "args": []any{"test_calc.py"}}
	for _, profile := range []map[string]any{object(value["repository"]), object(object(array(value["repositories"])[0])["repository"])} {
		profile["checks"], profile["verificationMode"] = []any{configured}, "commands"
	}
	config, _ := (task.ConfigurationService{Store: db}).Read()
	object(array(config.Value["repositories"])[0])["checks"] = []any{configured}
	if _, err = (task.ConfigurationService{Store: db}).Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	value["status"], value["stage"] = "running", "verify"
	value["chosenApproach"] = map[string]any{"id": "a"}
	object(value["routing"])["review"] = "codex"
	value["approvals"] = []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}}
	value["attempts"] = append(array(value["attempts"]), map[string]any{"id": "verify-1", "stage": "verify", "role": "verifier", "status": "running"})
	saved(t, db, value)
	closest := map[string]any{"command": "python3", "args": []any{"-B", "test_calc.py"}, "cwd": "/w", "code": float64(0)}
	failure := &verification.ValidationError{Code: "VERIFICATION_REPORT_INVALID", Message: "Configured commands remain mandatory in mixed verification workspaces", RepositoryID: "repo", Missing: configured, Closest: closest}
	result := harness.RunResult{Guard: workspace.GuardResult{Before: workspace.FingerprintSnapshot{Combined: snapshot.Combined}, After: workspace.FingerprintSnapshot{Combined: snapshot.Combined}}}
	err = c.stages.finish(id, "verify-1", "verify", "codex", 1, 0, result, failure, map[string]bool{"codex": true}, nil, 3, 2, nil)
	value = coordinatorTask(t, db, id)
	decision := object(value["blockerDecision"])
	if err == nil || value["status"] != "blocked" || decision["kind"] != "configured_check" || decision["waiver"] != false || !strings.Contains(text(value["error"]), "`python3 test_calc.py`") || !strings.Contains(text(value["error"]), "`python3 -B test_calc.py`") {
		t.Fatalf("configured check mismatch not explained: %v %#v", err, value)
	}
	raw, _ := db.Get(id)
	if _, err = c.Resolve(context.Background(), id, store.TaskRevision(raw), "verify-1", "environmental", "", "It is the same command, honestly"); err == nil {
		t.Fatal("a configured check mismatch was waived as environmental")
	}
	if _, err = c.Resolve(context.Background(), id, store.TaskRevision(raw), "verify-1", "update_check", "", ""); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "awaiting_final" || value["verifiedFingerprint"] != snapshot.Combined {
		t.Fatalf("accepted equivalent did not reach review: %v %v", value["status"], value["error"])
	}
	approval := object(array(value["approvals"])[len(array(value["approvals"]))-1])
	if approval["type"] != "check_update" || object(approval["equivalent"])["command"] != "python3" {
		t.Fatalf("decision not recorded: %#v", approval)
	}
	config, _ = (task.ConfigurationService{Store: db}).Read()
	check := object(array(object(array(config.Value["repositories"])[0])["checks"])[0])
	if len(array(check["args"])) != 2 || array(check["args"])[0] != "-B" {
		t.Fatalf("configured check was not updated: %#v", check)
	}
}

// Provider and transport failures are retried with backoff up to the recovery limit, each retry
// recorded; then the task blocks and says so.
func TestProviderFailuresRetryWithBackoffThenBlock(t *testing.T) {
	delays := []int{}
	original := providerRetryDelay
	providerRetryDelay = func(attempt int, hint time.Duration) time.Duration {
		delays = append(delays, attempt)
		return 10 * time.Millisecond
	}
	t.Cleanup(func() { providerRetryDelay = original })
	runner, options, db := stageFixture(t, "investigate", 1, "cat >/dev/null\necho 'Error: stream disconnected before completion: 529 Overloaded' >&2\nexit 3")
	options.MaxRecoveryAttempts = 2
	for i := 1; i <= 2; i++ {
		if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
			t.Fatalf("retry %d not scheduled: %v", i, err)
		}
		value := readStageTask(t, db)
		if value["status"] != "queued" || number(object(value["providerRetry"])["attempts"]) != i || value["error"] != nil {
			t.Fatalf("retry %d: %#v", i, value)
		}
	}
	err := runner.Run(context.Background(), stageTaskID, options)
	value := readStageTask(t, db)
	if err == nil || value["status"] != "blocked" || !strings.Contains(text(value["error"]), "Relay retried 2 times") || len(array(value["attempts"])) != 3 || len(delays) != 2 || delays[1] != 1 {
		t.Fatalf("retries did not stop at the limit: %v %#v %v", err, value, delays)
	}
	events, _ := db.Events(stageTaskID, 0, 200)
	retries := 0
	for _, raw := range events {
		var event map[string]any
		_ = json.Unmarshal(raw, &event)
		if event["type"] == "recovery" && strings.Contains(text(event["summary"]), "retrying in") {
			retries++
		}
	}
	if retries != 2 {
		t.Fatalf("retries were not recorded: %d", retries)
	}
	// A real failure of the work is not retried.
	runner, options, db = stageFixture(t, "investigate", 1, "cat >/dev/null\necho 'SyntaxError' >&2\nexit 1")
	options.MaxRecoveryAttempts = 2
	if err := runner.Run(context.Background(), stageTaskID, options); err == nil || readStageTask(t, db)["status"] != "blocked" {
		t.Fatal("an ordinary failure was retried")
	}
}

// A debugger whose provider fails is retried as the debugger, not replaced by the stage it debugs.
func TestDebuggerProviderFailureRetriesTheDebugger(t *testing.T) {
	original := providerRetryDelay
	providerRetryDelay = func(int, time.Duration) time.Duration { return time.Millisecond }
	t.Cleanup(func() { providerRetryDelay = original })
	runner, options, db := stageFixture(t, "investigate", 1, "cat >/dev/null\nprintf '%s\\n' '"+stageHandoff("blocked")+"'")
	options.MaxRecoveryAttempts = 1
	options.Harnesses = map[string]harness.Config{"codex": options.Config}
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options.Config.Command, []byte("#!/bin/sh\ncat >/dev/null\necho 'HTTP 503 Service Unavailable' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	value := readStageTask(t, db)
	recovery := object(value["recovery"])
	if value["status"] != "queued" || recovery["active"] != true || recovery["phase"] != "debug" || object(array(value["attempts"])[1])["role"] != "debug" {
		t.Fatalf("debugger retry lost its recovery: %#v", value)
	}
}

func TestProviderRetryWaitsAndCanBeCancelled(t *testing.T) {
	value := map[string]any{"providerRetry": map[string]any{"retryAt": timestamp(time.Now().Add(time.Hour))}}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := waitForProviderRetry(ctx, value); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("backoff ignored cancellation: %v", err)
	}
	if delay := providerRetryDelay(0, 0); delay != 15*time.Second {
		t.Fatalf("first backoff %v", delay)
	}
	if delay := providerRetryDelay(5, 0); delay != 5*time.Minute {
		t.Fatalf("capped backoff %v", delay)
	}
	if delay := providerRetryDelay(0, 90*time.Second); delay != 90*time.Second {
		t.Fatalf("retry-after ignored: %v", delay)
	}
}

func TestMalformedHandoffBlocksWithTheAgentsFinalMessage(t *testing.T) {
	runner, options, db := stageFixture(t, "investigate", 1, `cat >/dev/null
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"I made the change. Everything looks good!"}}'`)
	if err := runner.Run(context.Background(), stageTaskID, options); err == nil {
		t.Fatal("malformed handoff passed")
	}
	value := readStageTask(t, db)
	attempt := object(array(value["attempts"])[0])
	if value["status"] != "blocked" || !strings.Contains(text(value["error"]), "Everything looks good!") || text(attempt["finalMessage"]) != "I made the change. Everything looks good!" {
		t.Fatalf("final message not kept: %#v", value)
	}
}

// Relay shutting down leaves its work interrupted, named as a restart, for a person to resume.
func TestRestartInterruptsRunningWorkForAPersonToResume(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	c, db, id, _ := coordinatorFixture(t, "touch \"$RELAY_MARKER\"\nsleep 30")
	c.env["RELAY_MARKER"] = marker
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.Close()
	value := coordinatorTask(t, db, id)
	interruption := object(value["interruption"])
	if value["status"] != "interrupted" || interruption["reason"] != "restart" || text(interruption["at"]) == "" || !strings.Contains(text(value["error"]), "Relay restart") {
		t.Fatalf("restart not recorded: %#v", value)
	}
	raw, _ := db.Get(id)
	summary, err := tasksummary.Summarize(raw)
	if err != nil || object(summary["interruption"])["reason"] != "restart" {
		t.Fatalf("banner data missing: %#v %v", summary, err)
	}
	worker, _ := os.Executable()
	restarted, err := NewCoordinator(db, worker, []string{"-test.run=^TestStageWorker$", "--"}, map[string]string{"RELAY_STAGE_WORKER": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.Running() != 0 || coordinatorTask(t, db, id)["status"] != "interrupted" {
		t.Fatal("interrupted work resumed on its own")
	}
	config, _ := (task.ConfigurationService{Store: db}).Read()
	program := text(object(object(config.Value["harnesses"])["codex"])["command"])
	if err = os.WriteFile(program, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.Resume(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, restarted, id)
	if value = coordinatorTask(t, db, id); value["interruption"] != nil || value["status"] != "awaiting_plan" {
		t.Fatalf("resume did not clear the interruption: %#v", value)
	}
}

// A crash leaves running work for the next start, which records it the same way.
func TestStartupNamesWorkACrashInterrupted(t *testing.T) {
	value := map[string]any{"status": "running", "stage": "implement"}
	markRestartInterrupted(value, time.Date(2026, 12, 1, 15, 4, 0, 0, time.UTC))
	if value["status"] != "interrupted" || object(value["interruption"])["at"] != "2026-12-01T15:04:00.000Z" || object(value["interruption"])["stage"] != "implement" {
		t.Fatalf("interruption: %#v", value)
	}
}

func TestReviewRepairLimitListsWhatIsLeft(t *testing.T) {
	handoff := map[string]any{"verdict": "complete", "summary": "Ready.", "findings": []any{map[string]any{"severity": "minor", "file": "a.md", "description": "Document the flag"}}}
	task := map[string]any{"stage": "review", "status": "running", "round": float64(1), "verifiedFingerprint": "snapshot", "attempts": []any{map[string]any{"id": "r", "stage": "review", "handoff": handoff}}}
	if err := advanceStage(task, "review", handoff, 1, 0, sameGuard(), nil, 1); err != nil {
		t.Fatal(err)
	}
	decision := object(task["blockerDecision"])
	if task["status"] != "blocked" || !strings.HasPrefix(text(decision["summary"]), "Review passed but still lists 1 finding after 1 repair round") || len(array(decision["evidence"])) != 1 || array(decision["evidence"])[0] != "minor: a.md: Document the flag" {
		t.Fatalf("the decision does not say what is left: %#v", task)
	}
}

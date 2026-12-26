//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/workspace"
)

func coordinatorFixture(t *testing.T, script string) (*Coordinator, *store.Store, string, string) {
	t.Helper()
	source := repositoryFixture(t)
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("local changes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// Small disposable fixtures use byte limits, independent of the host volume size.
	policyService := storage.PolicyService{Store: db}
	policy, err := policyService.Read()
	if err != nil {
		t.Fatal(err)
	}
	policy.Policy.WarningPercent, policy.Policy.CriticalPercent = 0, 0
	policy.Policy.WarningBytes, policy.Policy.CriticalBytes = 4*storage.GiB, 2*storage.GiB
	if _, err = policyService.Replace(policy.Revision, policy.Policy); err != nil {
		t.Fatal(err)
	}
	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "agent")
	if err = os.WriteFile(program, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	configService := task.ConfigurationService{Store: db}
	config, err := configService.Read()
	if err != nil {
		t.Fatal(err)
	}
	object(object(config.Value["harnesses"])["codex"])["command"] = program
	object(object(config.Value["harnesses"])["claude"])["enabled"] = false
	object(object(config.Value["harnesses"])["pi"])["enabled"] = false
	config.Value["repositories"] = []any{map[string]any{"id": "repo", "name": "Fixture", "path": source, "cwd": ".", "strategy": "worktree", "setup": []any{map[string]any{"command": "/bin/sh", "args": []any{"-c", "printf setup > setup.txt"}}}}}
	if _, err = configService.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	created, err := configService.CreateTask(map[string]any{"title": "Investigate", "repositoryId": "repo", "routing": map[string]any{"investigate": "codex", "plan": "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	id := text(created["id"])
	// A stage launches many short-lived copies of this test binary. Under -race
	// the default one-second exit delay per worker can exhaust the stage timeout.
	coordinator, err := NewCoordinator(db, worker, []string{"-test.run=^TestStageWorker$", "--"}, map[string]string{
		"RELAY_STAGE_WORKER":  "1",
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GORACE":              strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { coordinator.Close(); _ = db.Close() })
	return coordinator, db, id, source
}

func coordinatorTask(t *testing.T, db *store.Store, id string) map[string]any {
	t.Helper()
	raw, err := db.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err = json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func waitCoordinator(t *testing.T, c *Coordinator, id string) {
	t.Helper()
	c.mu.Lock()
	job := c.jobs[id]
	c.mu.Unlock()
	if job == nil {
		return
	}
	select {
	case <-job.done:
	case <-time.After(90 * time.Second):
		t.Fatal("workflow did not finish")
	}
}

func TestInboxDiffSkipsUnrelatedCheckoutsAndFileContents(t *testing.T) {
	c, db, id, source := coordinatorFixture(t, "exit 1")
	task := coordinatorTask(t, db, id)
	base := strings.TrimSpace(gitOutput(t, source, "rev-parse", "HEAD"))
	entry := func(name, root string) map[string]any {
		return map[string]any{"repository": map[string]any{"id": name, "name": name}, "workspaceRoot": root, "baseCommit": base}
	}
	task["repositories"] = []any{entry("published", t.TempDir()), entry("pending", source)}
	saved(t, db, task)
	if err := os.WriteFile(filepath.Join(source, "new.txt"), []byte("private content"), 0600); err != nil {
		t.Fatal(err)
	}
	diff, err := c.InboxDiff(context.Background(), id, []string{"pending"})
	if err != nil {
		t.Fatal(err)
	}
	rows := diff["repositories"].([]map[string]any)
	if len(rows) != 1 || rows[0]["repositoryId"] != "pending" {
		t.Fatal("incorrect repository selection")
	}
	preview := rows[0]["diff"].(workspace.DiffPreview)
	if !strings.Contains(preview.Stat, "file.txt") || preview.Text != "" || len(preview.Untracked) != 1 || preview.Untracked[0].Content != "" {
		t.Fatal("inbox should only collect change statistics")
	}
	if _, err := c.InboxDiff(context.Background(), id, []string{""}); err == nil {
		t.Fatal("final review must include the unavailable checkout")
	}
}

func TestCoordinatorCreatesWorkspaceAndStopsAtPlanApproval(t *testing.T) {
	line := stageFinal()
	c, db, id, source := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+line+"'")
	result, err := c.Start(id)
	if err != nil || result["status"] != "queued" {
		t.Fatalf("start failed: %#v %v", result, err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	if value["status"] != "awaiting_plan" || value["chosenApproach"] != nil || len(array(value["attempts"])) != 2 {
		t.Fatalf("workflow did not stop at approval: %#v", value)
	}
	root := text(value["workspaceRoot"])
	if root == "" || root == source {
		t.Fatalf("workspace not isolated: %q", root)
	}
	if data, err := os.ReadFile(filepath.Join(root, "setup.txt")); err != nil || string(data) != "setup" {
		t.Fatal("configured setup did not run in workspace")
	}
	if data, err := os.ReadFile(filepath.Join(source, "file.txt")); err != nil || string(data) != "local changes\n" {
		t.Fatal("source checkout was modified")
	}
	if _, err := (Service{Store: db}).Approve(id, "a", "", Authorization{Human: true}); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinatorRequiresApprovalAndBlocksUnsupervisedVerification(t *testing.T) {
	line := stageFinal()
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+line+"'")
	configService := task.ConfigurationService{Store: db}
	config, err := configService.Read()
	if err != nil {
		t.Fatal(err)
	}
	object(config.Value["harnesses"])["claude"] = object(config.Value["harnesses"])["codex"]
	if _, err = configService.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	if value := coordinatorTask(t, db, id); value["status"] != "awaiting_plan" {
		t.Fatalf("plan gate missing: %#v", value)
	}
	gate := coordinatorTask(t, db, id)
	planID := text(completedPlanAttempt(gate)["id"])
	gateRaw, _ := db.Get(id)
	revision := store.TaskRevision(gateRaw)
	if _, err = c.Approve(context.Background(), id, "missing", "", planID, revision); err == nil {
		t.Fatal("unknown approach accepted")
	}
	if value := coordinatorTask(t, db, id); value["status"] != "awaiting_plan" || len(array(value["approvals"])) != 0 {
		t.Fatal("invalid approval changed task")
	}
	if _, err = c.Approve(context.Background(), id, "a", "", planID, revision); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	if value["status"] != "blocked" || value["stage"] != "verify" || value["verifiedFingerprint"] != nil || len(array(value["approvals"])) != 1 {
		t.Fatalf("unverified work advanced: %#v", value)
	}
	if !strings.Contains(text(value["error"]), "supervised check") {
		t.Fatalf("missing evidence not reported: %#v", value["error"])
	}
}

func TestCoordinatorRejectsUnsupportedAndUnavailableBeforeMutation(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	value := coordinatorTask(t, db, id)
	object(value["repository"])["strategy"] = "invalid"
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(id); err == nil || !strings.Contains(err.Error(), "strategy") {
		t.Fatalf("unsupported strategy accepted: %v", err)
	}
	if value = coordinatorTask(t, db, id); value["status"] != "draft" || value["workspaceRoot"] != nil {
		t.Fatalf("preflight changed task: %#v", value)
	}
}

func TestCoordinatorStartupMarksInterruptedWorkWithoutDeletingWorkspace(t *testing.T) {
	line := stageFinal()
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+line+"'")
	c.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("work"), 0600); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	value["status"], value["workspaceRoot"], value["workspace"] = "running", dir, dir
	value["attempts"] = []any{map[string]any{"id": "attempt", "status": "running", "stage": "investigate"}}
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := NewCoordinator(db, worker, []string{"-test.run=^TestStageWorker$", "--"}, map[string]string{"RELAY_STAGE_WORKER": "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	value = coordinatorTask(t, db, id)
	if value["status"] != "interrupted" || object(array(value["attempts"])[0])["status"] != "interrupted" || recovered.Running() != 0 {
		t.Fatalf("unsafe restart recovery: %#v", value)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "keep")); err != nil || string(data) != "work" {
		t.Fatal("restart recovery removed work")
	}
}

func TestCoordinatorPauseStopsAgentAndKeepsWorkspace(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	c, db, id, source := coordinatorFixture(t, "touch \"$RELAY_MARKER\"\nsleep 30")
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
	if err := c.Pause(id); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	if value["status"] != "paused" || text(value["workspaceRoot"]) == "" || c.Running() != 0 {
		t.Fatalf("pause did not preserve work: %#v", value)
	}
	if run := object(array(value["attempts"])[0]); run["status"] != "interrupted" || run["error"] != nil {
		t.Fatalf("a paused run reads as %v: %v", run["status"], run["error"])
	}
	if data, err := os.ReadFile(filepath.Join(source, "file.txt")); err != nil || string(data) != "local changes\n" {
		t.Fatal("pause changed the source checkout")
	}
	workspaceRoot := text(value["workspaceRoot"])
	if err := os.WriteFile(filepath.Join(workspaceRoot, "setup.txt"), []byte("preserve my changes"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := (task.ConfigurationService{Store: db}).Read()
	if err != nil {
		t.Fatal(err)
	}
	program := text(object(object(config.Value["harnesses"])["codex"])["command"])
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resume(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "awaiting_plan" || text(value["workspaceRoot"]) != workspaceRoot {
		t.Fatalf("resume did not reuse workspace: %#v", value)
	}
	if data, err := os.ReadFile(filepath.Join(workspaceRoot, "setup.txt")); err != nil || string(data) != "preserve my changes" {
		t.Fatal("resume reran setup or discarded work")
	}
}

func TestCoordinatorRefusesResumeWithIncompleteSetup(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	value := coordinatorTask(t, db, id)
	value["status"], value["stage"], value["workspaceRoot"], value["setupRunning"] = "blocked", "investigate", t.TempDir(), true
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resume(id); err == nil || !strings.Contains(err.Error(), "setup is incomplete") {
		t.Fatalf("uncertain setup was rerun: %v", err)
	}
	if value = coordinatorTask(t, db, id); value["status"] != "blocked" || value["setupRunning"] != true {
		t.Fatal("failed resume modified the task")
	}
}

// A setup command that fails runs again on resume; nothing has happened in the workspace yet.
func TestCoordinatorRetriesFailedSetupOnResume(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "failed-once")
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	c.env["RELAY_SETUP_MARKER"] = marker
	value := coordinatorTask(t, db, id)
	setup := []any{map[string]any{"command": "/bin/sh", "args": []any{"-c", `if [ -e "$RELAY_SETUP_MARKER" ]; then printf setup > setup.txt; else touch "$RELAY_SETUP_MARKER"; exit 3; fi`}}}
	object(value["repository"])["setup"] = setup
	object(object(array(value["repositories"])[0])["repository"])["setup"] = setup
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "blocked" || value["setupRunning"] != nil || !strings.HasPrefix(text(value["setupFailed"]), "Setup for Fixture failed: `/bin/sh -c ") || !strings.HasSuffix(text(value["setupFailed"]), "` exited 3") || object(value["setupFailure"])["repository"] != "Fixture" || len(array(value["attempts"])) != 0 {
		t.Fatalf("failed setup was not recorded as retryable: %#v", value)
	}
	root := text(value["workspaceRoot"])
	if _, err := c.Resume(id); err != nil {
		t.Fatalf("failed setup could not be retried: %v", err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "awaiting_plan" || text(value["workspaceRoot"]) != root || value["setupFailed"] != nil || value["setupCompleted"] != true {
		t.Fatalf("retried setup did not continue in the same workspace: %#v", value)
	}
	if data, err := os.ReadFile(filepath.Join(root, "setup.txt")); err != nil || string(data) != "setup" {
		t.Fatal("setup did not run again")
	}
}

// A setup command that floods its output is stopped, says why, and can run again.
func TestCoordinatorRetriesNoisySetupOnResume(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "flooded-once")
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	c.env["RELAY_SETUP_MARKER"] = marker
	value := coordinatorTask(t, db, id)
	setup := []any{map[string]any{"command": "/bin/sh", "args": []any{"-c", `if [ ! -e "$RELAY_SETUP_MARKER" ]; then touch "$RELAY_SETUP_MARKER"; yes flood | head -c 12000000; fi`}}}
	object(value["repository"])["setup"] = setup
	object(object(array(value["repositories"])[0])["repository"])["setup"] = setup
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "blocked" || value["setupRunning"] != nil || !strings.Contains(text(value["error"]), "printed more output than Relay can record") {
		t.Fatalf("noisy setup was not explained: %v %v", value["status"], value["error"])
	}
	if _, err := c.Resume(id); err != nil {
		t.Fatalf("noisy setup could not be retried: %v", err)
	}
	waitCoordinator(t, c, id)
	if value = coordinatorTask(t, db, id); value["status"] != "awaiting_plan" || value["setupCompleted"] != true {
		t.Fatalf("retried setup did not continue: %v %v", value["status"], value["error"])
	}
}

// A preparation that failed before leaving a checkout starts again; one that left files does not.
func TestCoordinatorRetriesPreparationThatLeftNothing(t *testing.T) {
	c, db, id, source := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	head, err := exec.Command("git", "-C", source, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	kept := t.TempDir()
	value := coordinatorTask(t, db, id)
	value["status"], value["stage"] = "blocked", "investigate"
	value["workspaceDraft"] = map[string]any{"root": kept, "cwd": kept, "branch": "relay/" + id, "baseCommit": strings.TrimSpace(string(head)), "sourceRoot": source}
	body, _ := json.Marshal(value)
	if err = db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Resume(id); err == nil || !strings.Contains(err.Error(), "left a partial checkout") {
		t.Fatalf("a preparation that left files was retried: %v", err)
	}
	value = coordinatorTask(t, db, id)
	object(value["workspaceDraft"])["root"] = filepath.Join(kept, "gone")
	body, _ = json.Marshal(value)
	if err = db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Resume(id); err != nil {
		t.Fatalf("an abandoned preparation could not be retried: %v", err)
	}
	waitCoordinator(t, c, id)
	if value = coordinatorTask(t, db, id); value["status"] != "awaiting_plan" || value["workspaceDraft"] != nil || text(value["workspaceRoot"]) == "" {
		t.Fatalf("preparation did not start again: %#v", value)
	}
}

func TestCoordinatorPreservesSpecificBlocker(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	value := coordinatorTask(t, db, id)
	value["status"], value["error"] = "blocked", "Repair limit reached. Inspect the failed check."
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	c.finishError(id, &RepairLimitError{Message: "Repair limit reached. Inspect the failed check.", Cause: errors.New("generic check error")})
	value = coordinatorTask(t, db, id)
	if value["error"] != "Repair limit reached. Inspect the failed check." {
		t.Fatalf("specific blocker was overwritten: %#v", value["error"])
	}
}

func TestCoordinatorDoesNotRepeatInterruptedSetup(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "setup-started")
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	c.env["RELAY_SETUP_MARKER"] = marker
	value := coordinatorTask(t, db, id)
	setup := []any{map[string]any{"command": "/bin/sh", "args": []any{"-c", `touch "$RELAY_SETUP_MARKER"; sleep 30`}}}
	object(value["repository"])["setup"] = setup
	object(object(array(value["repositories"])[0])["repository"])["setup"] = setup
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("setup did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := c.Pause(id); err != nil {
		t.Fatal(err)
	}
	value = coordinatorTask(t, db, id)
	if value["status"] != "paused" || value["setupRunning"] != true || text(value["workspaceRoot"]) == "" {
		t.Fatalf("interrupted setup was not recorded: %#v", value)
	}
	if _, err := c.Resume(id); err == nil || !strings.Contains(err.Error(), "setup is incomplete") {
		t.Fatalf("uncertain setup was repeated: %v", err)
	}
}

func TestCoordinatorRunsTasksSharingRepositoryTogether(t *testing.T) {
	dir := t.TempDir()
	marker, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	line := stageFinal()
	c, db, first, source := coordinatorFixture(t, "touch \"$RELAY_MARKER\"\nwhile [ ! -f \"$RELAY_RELEASE\" ]; do sleep 0.05; done\ncat >/dev/null\nprintf '%s\\n' '"+line+"'")
	c.env["RELAY_MARKER"], c.env["RELAY_RELEASE"] = marker, release
	created, err := (task.ConfigurationService{Store: db}).CreateTask(map[string]any{"title": "Second", "repositoryId": "repo", "routing": map[string]any{"investigate": "codex", "plan": "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	second := text(created["id"])
	if _, err = c.Start(first); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err = os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first agent did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	common, err := runner.CommonDirectory(context.Background(), workspace.Profile{Path: source})
	if err != nil {
		t.Fatal(err)
	}
	// A stage holds its own checkout, not the repository: the repository lock is free meanwhile,
	// and a second task in the same repository gets its own worktree and runs beside it.
	lease, err := c.repos.Acquire(second, []string{common})
	if err != nil {
		t.Fatalf("a running stage held the whole repository: %v", err)
	}
	lease.Release()
	setConcurrency(t, db, 2)
	if _, err = c.Start(second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		value := coordinatorTask(t, db, second)
		return value["status"] == "running" && text(value["workspaceRoot"]) != ""
	})
	if err = os.WriteFile(release, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, first)
	waitCoordinator(t, c, second)
	one, two := coordinatorTask(t, db, first), coordinatorTask(t, db, second)
	if one["status"] != "awaiting_plan" || two["status"] != "awaiting_plan" || one["workspaceRoot"] == two["workspaceRoot"] {
		t.Fatalf("queued workflows did not finish in separate workspaces: %#v %#v", one, two)
	}
}

func TestCoordinatorResolvesBlockerWithoutRestartingTask(t *testing.T) {
	blocked := stageHandoff("blocked")
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+blocked+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	decision := object(value["blockerDecision"])
	if value["status"] != "blocked" || decision == nil {
		t.Fatalf("missing blocker: %#v", value)
	}
	raw, _ := db.Get(id)
	revision := store.TaskRevision(raw)
	decisionID := text(decision["id"])
	if _, err := c.Resolve(context.Background(), id, strings.Repeat("0", 64), decisionID, "retry", "a", ""); err == nil {
		t.Fatal("stale blocker was accepted")
	}
	if _, err := c.Resolve(context.Background(), id, revision, decisionID, "retry", "missing", ""); err == nil {
		t.Fatal("unknown debugger option was accepted")
	}
	config, err := (task.ConfigurationService{Store: db}).Read()
	if err != nil {
		t.Fatal(err)
	}
	program := text(object(object(config.Value["harnesses"])["codex"])["command"])
	if err = os.WriteFile(program, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Resolve(context.Background(), id, revision, decisionID, "retry", "a", "Try another diagnostic"); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value = coordinatorTask(t, db, id)
	if value["status"] != "awaiting_plan" || value["stage"] != "plan" || len(array(value["attempts"])) < 5 {
		t.Fatalf("targeted recovery did not continue: %#v", value)
	}
	messages := array(value["messages"])
	if len(messages) == 0 || !strings.Contains(text(object(messages[len(messages)-1])["text"]), "Try another diagnostic") || object(messages[len(messages)-1])["delivery"] != "delivered" {
		t.Fatal("human direction was lost")
	}
}

func TestCoordinatorCanPauseAtBlockerDecision(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	value := coordinatorTask(t, db, id)
	value["status"], value["stage"] = "blocked", "investigate"
	value["blockerDecision"] = map[string]any{"id": "decision", "summary": "Need input", "options": []any{}, "resolved": false}
	value["debugVerificationRequests"] = map[string]any{"fingerprint": "same", "count": 2}
	body, _ := json.Marshal(value)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Get(id)
	result, err := c.Resolve(context.Background(), id, store.TaskRevision(raw), "decision", "pause", "", "")
	if err != nil || result["status"] != "paused" || object(result["blockerDecision"])["resolved"] != true || result["debugVerificationRequests"] != nil || c.Running() != 0 {
		t.Fatalf("blocker pause failed: %#v %v", result, err)
	}
}

func TestCoordinatorContinuesFromCommitsMadeOutsideRelay(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	root, base := text(value["workspaceRoot"]), text(value["baseCommit"])
	if root == "" || base == "" {
		t.Fatalf("fixture has no workspace: %#v", value["error"])
	}
	guard, err := c.storageGuard()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.prepare(context.Background(), id, guard, time.Second); err != nil {
		t.Fatal("untouched workspace refused:", err)
	}
	// Someone commits the task's work by hand.
	if err = os.WriteFile(filepath.Join(root, "file.txt"), []byte("committed by hand\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, root, "commit", "-q", "-am", "by hand")
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	head, err := runner.Head(context.Background(), root)
	if err != nil || head == base {
		t.Fatalf("fixture commit missing: %v", err)
	}
	if err = c.prepare(context.Background(), id, guard, time.Second); err != nil {
		t.Fatal("branch ahead of its recorded commit refused:", err)
	}
	if value = coordinatorTask(t, db, id); text(value["workspaceHead"]) != head || text(value["baseCommit"]) != base {
		t.Fatalf("new head not recorded: head=%v base=%v", value["workspaceHead"], value["baseCommit"])
	}
	// The mainline moves on and the task branch is rebased onto it: Relay follows, and its
	// recorded base moves to the new fork point.
	source := text(object(value["repository"])["path"])
	gitFixture(t, source, "stash", "-q", "--include-untracked")
	if err = os.WriteFile(filepath.Join(source, "mainline.txt"), []byte("newer mainline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, source, "add", "mainline.txt")
	gitFixture(t, source, "commit", "-q", "-m", "mainline moves")
	mainline, err := runner.Head(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	// Record the pre-rebase head as an ancestor by merging rather than rewriting it away.
	gitFixture(t, root, "merge", "-q", "--no-edit", mainline)
	merged, err := runner.Head(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.prepare(context.Background(), id, guard, time.Second); err != nil {
		t.Fatal("branch brought up to the newer mainline refused:", err)
	}
	if value = coordinatorTask(t, db, id); text(value["workspaceHead"]) != merged || text(value["baseCommit"]) != mainline {
		t.Fatalf("base did not follow the mainline: head=%v base=%v want base %v", value["workspaceHead"], value["baseCommit"], mainline)
	}
	// Rewriting the commits on the same starting point is still the task's branch.
	gitFixture(t, root, "commit", "-q", "--amend", "-m", "rewritten")
	if err = c.prepare(context.Background(), id, guard, time.Second); err != nil {
		t.Fatal("branch rewritten on its recorded base refused:", err)
	}
	// A branch that no longer grows from the recorded base is refused.
	gitFixture(t, root, "reset", "-q", "--hard", base)
	if err = c.prepare(context.Background(), id, guard, time.Second); err == nil || !strings.Contains(err.Error(), "base changed") {
		t.Fatalf("branch moved behind its recorded base accepted: %v", err)
	}
}

func TestCoordinatorFollowsABranchFastForwardedToTheMainline(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	root, base := text(value["workspaceRoot"]), text(value["baseCommit"])
	source := text(object(value["repository"])["path"])
	gitFixture(t, source, "update-ref", "refs/remotes/origin/main", base)
	gitFixture(t, source, "stash", "-q", "--include-untracked")
	gitFixture(t, source, "commit", "-q", "--allow-empty", "-m", "mainline moves")
	gitFixture(t, source, "branch", "-f", "trunk")
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	mainline, err := runner.Head(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	gitFixture(t, root, "reset", "-q", "--hard")
	gitFixture(t, root, "merge", "-q", "--ff-only", mainline)
	// Only a local mainline has these commits: they may be the task's own, not published yet.
	if fork, err := runner.ForkPoint(context.Background(), root, mainline); err != nil || fork != base {
		t.Fatalf("unpublished work dropped: fork=%v want %v (%v)", fork, base, err)
	}
	// The remote has them too, so the branch now starts there.
	gitFixture(t, source, "update-ref", "refs/remotes/origin/main", mainline)
	guard, err := c.storageGuard()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.prepare(context.Background(), id, guard, time.Second); err != nil {
		t.Fatal(err)
	}
	if value = coordinatorTask(t, db, id); text(value["workspaceHead"]) != mainline || text(value["baseCommit"]) != mainline {
		t.Fatalf("base did not follow: head=%v base=%v want %v", value["workspaceHead"], value["baseCommit"], mainline)
	}
}

func TestPartialWorkspaceSaysWhatToRemove(t *testing.T) {
	root := t.TempDir()
	entry := map[string]any{"workspaceDraft": map[string]any{"root": root}}
	if err := partialWorkspace(entry); err == nil || !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "remove that folder, then resume") {
		t.Fatalf("partial checkout not explained: %v", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := partialWorkspace(entry); err != nil {
		t.Fatalf("a removed checkout still blocks: %v", err)
	}
}

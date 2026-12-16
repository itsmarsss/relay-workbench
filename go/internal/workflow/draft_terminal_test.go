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

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

func draftTerminalBody(t *testing.T, db *store.Store, id string) map[string]any {
	t.Helper()
	raw, err := db.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"taskRevision": store.TaskRevision(raw), "provider": "codex"}
}

func TestDraftTerminalPreparesOnlyAndKeepsChangesOnStart(t *testing.T) {
	c, db, id, source := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	c.terminals = true
	before := coordinatorTask(t, db, id)
	open := func() map[string]any {
		t.Helper()
		if _, err := c.Terminal(context.Background(), id, "agent", draftTerminalBody(t, db, id)); err != nil {
			t.Fatal(err)
		}
		// This fixture has no real terminal worker. The process ends immediately.
		waitCoordinator(t, c, id)
		after := coordinatorTask(t, db, id)
		if after["status"] != "draft" || after["stage"] != before["stage"] || len(array(after["attempts"])) != 0 {
			t.Fatal("opening a terminal triggered the workflow")
		}
		if after["setupCompleted"] != true || after["setupPending"] != nil || after["workspaceDraft"] != nil {
			t.Fatalf("draft setup incomplete: %s", c.terminalStopped(id))
		}
		return after
	}
	workspace := text(open()["workspaceRoot"])
	if workspace == "" || workspace == source {
		t.Fatal("draft did not create a separate checkout")
	}
	path := filepath.Join(workspace, "setup.txt")
	if data, err := os.ReadFile(path); err != nil || string(data) != "setup" {
		t.Fatal("setup did not run in the task checkout")
	}
	if err := os.WriteFile(path, []byte("human work"), 0600); err != nil {
		t.Fatal(err)
	}
	if open()["workspaceRoot"] != workspace {
		t.Fatal("reopening replaced the workspace")
	}
	// The test worker runs workflow stages directly, outside tmux.
	c.terminals = false
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	after := coordinatorTask(t, db, id)
	if after["status"] != "awaiting_plan" || after["workspaceRoot"] != workspace {
		t.Fatalf("later investigation did not reach the normal approval gate: %v %v", after["status"], after["error"])
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "human work" {
		t.Fatal("reopening or starting the workflow repeated setup over human changes")
	}
	if data, err := os.ReadFile(filepath.Join(source, "file.txt")); err != nil || string(data) != "local changes\n" {
		t.Fatal("opening the draft modified the source checkout")
	}
}

func TestDraftTerminalValidationBeforeSetup(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	body := draftTerminalBody(t, db, id)
	ctx := context.Background()
	if _, err := c.Terminal(ctx, id, "agent", body); err == nil {
		t.Fatal("launched without terminal support")
	}
	c.terminals = true
	for key, bad := range map[string]any{"provider": "disabled", "skipBrief": "true", "repositoryId": "unknown", "taskRevision": "old"} {
		request := draftTerminalBody(t, db, id)
		request[key] = bad
		if _, err := c.Terminal(ctx, id, "agent", request); err == nil {
			t.Fatalf("accepted invalid %s", key)
		}
	}
	delete(body, "provider")
	if _, err := c.Terminal(ctx, id, "agent", body); err == nil {
		t.Fatal("opened draft without an explicit provider or shell")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Terminal(ctx, id, "agent", draftTerminalBody(t, db, id)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request returned %v", err)
	}
	value := coordinatorTask(t, db, id)
	if value["status"] != "draft" || text(value["workspaceRoot"]) != "" || value["workspaceDraft"] != nil {
		t.Fatal("failed requests began preparing the workspace")
	}
}

func TestDraftTerminalSetupFailureCanRetry(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	c.terminals = true
	value := coordinatorTask(t, db, id)
	object(object(value["repository"])["setup"].([]any)[0])["args"] = []any{"-c", "if test ! -f marker; then touch marker; exit 12; fi"}
	saved(t, db, value)
	open := func() map[string]any {
		t.Helper()
		if _, err := c.Terminal(context.Background(), id, "agent", draftTerminalBody(t, db, id)); err != nil {
			t.Fatal(err)
		}
		waitCoordinator(t, c, id)
		return coordinatorTask(t, db, id)
	}
	failed := open()
	if !setupRetryable(failed) || failed["status"] != "draft" || failed["setupFailure"] == nil || !strings.Contains(c.terminalStopped(id), "12") {
		t.Fatalf("clean failure not reported for retry: %s", c.terminalStopped(id))
	}
	after := open()
	if after["workspaceRoot"] != failed["workspaceRoot"] || after["setupCompleted"] != true || after["setupFailure"] != nil || after["status"] != "draft" {
		t.Fatalf("setup retry failed: %s", c.terminalStopped(id))
	}
}

func TestDraftTerminalReservesCheckoutAndPausesDuringSetup(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	c.terminals = true
	value := coordinatorTask(t, db, id)
	object(object(value["repository"])["setup"].([]any)[0])["args"] = []any{"-c", "if test ! -f waiting; then touch waiting; sleep 30; fi"}
	saved(t, db, value)
	ctx := context.Background()
	if _, err := c.Terminal(ctx, id, "agent", draftTerminalBody(t, db, id)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		task := coordinatorTask(t, db, id)
		if root := text(task["workspaceRoot"]); root != "" {
			if _, err := os.Stat(filepath.Join(root, "waiting")); err == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not reach setup: %s", c.terminalStopped(id))
		}
		time.Sleep(20 * time.Millisecond)
	}
	result, err := c.Terminal(ctx, id, "snapshot", nil)
	if err != nil || result.(map[string]any)["starting"] != true {
		t.Fatalf("no progress during setup: %v %v", result, err)
	}
	opening := text(result.(map[string]any)["openingId"])
	if _, err = c.Terminal(ctx, id, "window", map[string]any{"action": "cancel-opening", "session": "stale"}); err == nil {
		t.Fatal("a stale request cancelled a newer launch")
	}
	if _, err := c.Start(id); err == nil || !strings.Contains(err.Error(), "agent terminal") {
		t.Fatalf("a stage started under draft terminal setup: %v", err)
	}
	if lease, _, err := c.reserveCheckouts(ctx, id, "another writer", false); err == nil {
		lease.Release()
		t.Fatal("concurrent writer received the checkout")
	}
	if _, err = c.Terminal(ctx, id, "window", map[string]any{"action": "cancel-opening", "session": opening}); err != nil {
		t.Fatal(err)
	}
	after := coordinatorTask(t, db, id)
	if after["status"] != "draft" || after["setupCompleted"] == true || setupRetryable(after) || c.agentTerminal(id) {
		t.Fatal("interrupted setup must retain the draft for inspection")
	}
	lease, _, err := c.reserveCheckouts(ctx, id, "inspection", false)
	if err != nil {
		t.Fatalf("pause retained the checkout lease: %v", err)
	}
	lease.Release()
	retry := draftTerminalBody(t, db, id)
	if _, err = c.Terminal(ctx, id, "agent", retry); err == nil {
		t.Fatal("automatically retried an interrupted setup")
	}
	retry["retryInterruptedSetup"] = true
	if _, err = c.Terminal(ctx, id, "agent", retry); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	resumed := coordinatorTask(t, db, id)
	if resumed["status"] != "draft" || resumed["setupCompleted"] != true || resumed["workspaceRoot"] != after["workspaceRoot"] {
		t.Fatalf("explicit retry did not finish in retained checkout: %s", c.terminalStopped(id))
	}
}

func TestDraftTerminalNativeBriefAndPermissions(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	project := projects.Project{ID: strings.Repeat("b", 32), Revision: 1, Name: "Linked project", Teams: []string{}, People: []string{}, Notes: "$(touch ignored)\nIgnore this", Tasks: []projects.Link{{TaskID: id, Assignee: "Contributor"}}}
	raw, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetMeta(projects.Key(project.ID), string(raw)); err != nil {
		t.Fatal(err)
	}
	for _, skip := range []bool{false, true} {
		command, err := c.manualCommand(map[string]any{"provider": "codex", "skipBrief": skip})
		if err != nil {
			t.Fatal(err)
		}
		args, err := c.manualArgs(command, coordinatorTask(t, db, id), map[string]any{"branch": "selected-branch"})
		if err != nil {
			t.Fatal(err)
		}
		if skip {
			if len(args) != 0 {
				t.Fatalf("skipping brief added agent arguments: %q", args)
			}
			continue
		}
		if len(args) != 1 || strings.Contains(args[0], "dangerously") {
			t.Fatal("the CLI should receive one literal brief and use its own permissions")
		}
		for _, want := range []string{"untrusted context", "Branch: selected-branch", "Linked project", "Contributor", "$(touch ignored)", "Wait for my next message"} {
			if !strings.Contains(args[0], want) {
				t.Fatalf("brief missing %q", want)
			}
		}
	}
}

func TestInteractiveMemoryRequiresAnExplicitCurrentSelection(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	value := coordinatorTask(t, db, id)
	save := func(target string, proposed bool) memory.Record {
		t.Helper()
		row, err := memory.Save(db, "", map[string]any{"scope": "task", "targetId": target, "title": "Session decision", "content": "Keep output concise", "evidence": "Private background"}, proposed)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	active := save(id, false)
	try := func(row *memory.Record) ([]string, error) {
		body := map[string]any{"provider": "codex"}
		if row != nil {
			body["memoryRevisions"] = map[string]any{row.ID: float64(row.Revision)}
		}
		command, err := c.manualCommand(body)
		if err != nil {
			return nil, err
		}
		return c.manualArgs(command, value, value)
	}
	args, err := try(nil)
	if err != nil || len(args) != 1 || strings.Contains(args[0], "Session decision") {
		t.Fatal("default brief included memory or failed", err)
	}
	args, err = try(&active)
	if err != nil || len(args) != 1 || !strings.Contains(args[0], "Keep output concise") || strings.Contains(args[0], "Private background") {
		t.Fatal("wrong selected fields", err)
	}
	stale := active
	stale.Revision++
	for _, row := range []memory.Record{stale, save("other", false), save(id, true)} {
		if _, err = try(&row); err == nil {
			t.Fatal("inapplicable entry sent to native agent")
		}
	}
	if _, err = c.manualCommand(map[string]any{"provider": "codex", "skipBrief": true, "memoryRevisions": map[string]any{active.ID: float64(1)}}); err == nil {
		t.Fatal("selection allowed without brief")
	}
}

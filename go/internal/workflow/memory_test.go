//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workspace"
)

func memorySuggestion(scope, repo, content string) map[string]any {
	return map[string]any{"scope": scope, "repositoryId": repo, "kind": "observation", "title": "Review this", "content": content, "evidence": "Fixture evidence", "expiresAt": ""}
}

func suggestingAgent(t *testing.T, path, line string, items ...any) {
	t.Helper()
	var event, handoff map[string]any
	if json.Unmarshal([]byte(line), &event) != nil || json.Unmarshal([]byte(text(object(event["item"])["text"])), &handoff) != nil {
		t.Fatal("invalid fixture")
	}
	handoff["memorySuggestions"] = items
	object(event["item"])["text"] = string(mustJSON(handoff))
	script := "#!/bin/sh\ncat > \"$RELAY_MEMORY_PROMPT\"\nprintf '%s\\n' '" + string(mustJSON(event)) + "'\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestStageMemoryProposalsAreAtomicInactiveAndScoped(t *testing.T) {
	runner, options, db := stageFixture(t, "investigate", 2, "")
	prompt := filepath.Join(t.TempDir(), "prompt")
	options.Environment["RELAY_MEMORY_PROMPT"] = prompt
	suggestingAgent(t, options.Config.Command, stageFinal(), memorySuggestion("task", "", "task-only"), memorySuggestion("project", "b", "project-only"), memorySuggestion("global", "", "global-only"))
	for range 2 {
		if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := memory.List(db)
	if err != nil || len(rows) != 3 {
		t.Fatalf("duplicate or missing proposals: %v %v", rows, err)
	}
	expected := map[string]string{"task": stageTaskID, "project": "b", "global": ""}
	value := readStageTask(t, db)
	first := object(array(value["attempts"])[0])
	for _, row := range rows {
		if row.Status != "proposed" || row.ApprovedRevision != 0 || row.Revision != 1 || row.TargetID != expected[row.Scope] || row.Source["type"] != "agent" || row.Source["taskId"] != stageTaskID || row.Source["stage"] != "investigate" || row.Source["provider"] != "codex" || row.Source["attemptId"] != first["id"] {
			t.Fatalf("unexpected proposal %+v", row)
		}
	}
	if active, err := memory.Select(db, stageTaskID, []string{"a", "b"}); err != nil || len(active) != 0 {
		t.Fatal("proposal became active")
	}
	if value["stage"] != "plan" || value["status"] != "queued" {
		t.Fatal("memory changed task progression")
	}
	raw, err := os.ReadFile(prompt)
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"task-only", "global-only", "project-only"} {
		if strings.Contains(string(raw), content) || strings.Contains(string(mustJSON(value)), content) {
			t.Fatal("proposal was replayed or copied into task")
		}
	}
}

func TestFailedTransitionDoesNotProposeMemory(t *testing.T) {
	runner, options, db := stageFixture(t, "review", 1, "")
	options.Environment["RELAY_MEMORY_PROMPT"] = filepath.Join(t.TempDir(), "prompt")
	value := readStageTask(t, db)
	value["chosenApproach"] = map[string]any{"id": "a"}
	value["approvals"] = []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}}
	value["verifiedFingerprint"] = "changed"
	saved(t, db, value)
	suggestingAgent(t, options.Config.Command, stageFinal(), memorySuggestion("task", "", "no-review"))
	if err := runner.Run(context.Background(), stageTaskID, options); err == nil {
		t.Fatal("review passed a modified workspace")
	}
	if rows, err := memory.List(db); err != nil || len(rows) != 0 {
		t.Fatalf("failed handoff persisted suggestions: %v %v", rows, err)
	}
}

type memoryInspector struct {
	stageInspector
	db  *store.Store
	row memory.Record
}

func (m *memoryInspector) Snapshot(ctx context.Context, entries []workspace.Workspace) (workspace.FingerprintSnapshot, error) {
	if m.row.ID != "" {
		if err := memory.Delete(m.db, m.row.ID, m.row.Revision); err != nil {
			return workspace.FingerprintSnapshot{}, err
		}
		m.row = memory.Record{}
		if _, err := memory.Save(m.db, "", map[string]any{"title": "Current", "content": "Newly approved"}, false); err != nil {
			return workspace.FingerprintSnapshot{}, err
		}
	}
	return m.stageInspector.Snapshot(ctx, entries)
}

func TestVerificationReadsMemoryAfterWorkspaceSetup(t *testing.T) {
	runner, options, _ := verificationFixture(t, "")
	row, err := memory.Save(runner.Store, "", map[string]any{"title": "Old", "content": "Outdated"}, false)
	if err != nil {
		t.Fatal(err)
	}
	options.Inspector = &memoryInspector{db: runner.Store, row: row}
	if err = runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	receipts := array(readStageTask(t, runner.Store)["memorySnapshot"])
	if len(receipts) != 1 || object(receipts[0])["title"] != "Current" || object(receipts[0])["content"] != nil {
		t.Fatalf("wrong receipt %+v", receipts)
	}
}

func TestFollowupRefreshesMemoryAndDoesNotReplayOlderSuggestions(t *testing.T) {
	c, db, id, _, program := acceptedPublicationFixture(t)
	prompt := filepath.Join(t.TempDir(), "prompt")
	c.env["RELAY_MEMORY_PROMPT"] = prompt
	if _, err := memory.Save(db, "", map[string]any{"title": "Current", "content": "Approved convention", "scope": "task", "targetId": id}, false); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	value["memorySnapshot"] = []any{map[string]any{"content": "Stale convention"}}
	value["deliveryRuns"] = []any{map[string]any{"id": "previous", "stage": "followup", "status": "complete", "handoff": map[string]any{"details": "Keep diagnostic", "memorySuggestions": []any{memorySuggestion("global", "", "Pending convention")}}}}
	saved(t, db, value)
	suggestingAgent(t, program, followupFinal("complete"), memorySuggestion("project", "repo", "Proposed convention"))
	raw, _ := db.Get(id)
	if _, err := c.Followup(context.Background(), id, map[string]any{"taskRevision": store.TaskRevision(raw), "message": "Explain", "provider": "codex"}); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	contents, err := os.ReadFile(prompt)
	if err != nil {
		t.Fatal(err)
	}
	input := string(contents)
	if !strings.Contains(input, "Approved convention") || !strings.Contains(input, memory.Rules) || !strings.Contains(input, "Keep diagnostic") || strings.Contains(input, "Stale convention") || strings.Contains(input, "Pending convention") {
		t.Fatal("follow-up memory was stale or incomplete")
	}
	rows, err := memory.List(db)
	if err != nil || len(rows) != 2 || rows[0].Status != "proposed" || rows[0].Source["stage"] != "followup" {
		t.Fatalf("unexpected follow-up proposal %+v %v", rows, err)
	}
	task := coordinatorTask(t, db, id)
	if task["status"] != "completed" || strings.Contains(string(mustJSON(task)), "Approved convention") || strings.Contains(string(mustJSON(task)), "Proposed convention") {
		t.Fatal("follow-up changed acceptance or copied memory content")
	}
}

func TestFailedTaskCASDoesNotInsertProposals(t *testing.T) {
	_, _, db := stageFixture(t, "investigate", 1, "")
	task := readStageTask(t, db)
	raw, _ := db.Get(stageTaskID)
	task["title"] = "Edited"
	saved(t, db, task)
	attempt := map[string]any{"id": "a", "status": "complete", "handoff": map[string]any{"verdict": "complete"}}
	event := map[string]any{"type": "handoff", "stage": "investigate", "harness": "codex"}
	if err := commitHandoff(db, raw, task, attempt, event, handoffExtras{suggestions: []any{memorySuggestion("task", "", "discard")}, brief: map[string]any{"state": "discard"}}); !errors.Is(err, store.ErrTaskChanged) {
		t.Fatalf("wrong error %v", err)
	}
	if rows, err := memory.List(db); err != nil || len(rows) != 0 {
		t.Fatal("stale task inserted a proposed memory")
	}
}

func TestMemoryCapacityPreservesHandoffAndReportsSkippedSuggestions(t *testing.T) {
	runner, options, db := stageFixture(t, "investigate", 1, "")
	options.Environment["RELAY_MEMORY_PROMPT"] = filepath.Join(t.TempDir(), "prompt")
	// One space remains. Two suggestions must roll back as a batch.
	seed := map[string]string{}
	for i := range 499 {
		id := strconv.Itoa(i)
		seed["memory:"+id] = string(mustJSON(memory.Record{ID: id, Revision: 1, Scope: "global", Kind: "observation", Title: "Fixture", Content: "Already stored", Status: "disabled"}))
	}
	raw, _ := db.Get(stageTaskID)
	if _, err := db.CompareAndSwapMetadata(stageTaskID, raw, raw, nil, nil, seed); err != nil {
		t.Fatal(err)
	}
	suggestingAgent(t, options.Config.Command, stageFinal(), memorySuggestion("task", "", "first"), memorySuggestion("global", "", "second"))
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	rows, err := memory.List(db)
	if err != nil || len(rows) != 499 {
		t.Fatal("partial proposals committed", err)
	}
	current := readStageTask(t, db)
	if current["stage"] != "plan" || current["status"] != "queued" {
		t.Fatal("completed investigation was lost")
	}
	events, err := db.Events(stageTaskID, 0, 100)
	if err != nil || !strings.Contains(string(mustJSON(events)), "library is full") {
		t.Fatal("missing capacity notice", err)
	}
}

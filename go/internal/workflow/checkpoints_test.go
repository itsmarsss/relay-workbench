//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"relay.local/relay/internal/workspace"
	"testing"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/store"
)

func revisionBody(t *testing.T, db *store.Store, id string) map[string]any {
	t.Helper()
	raw, err := db.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"taskRevision": store.TaskRevision(raw)}
}

func TestCheckpointContinuationPreservesIndexAndDirtySource(t *testing.T) {
	c, db, id, source := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	root := text(value["workspaceRoot"])
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("staged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, root, "add", "file.txt")
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("unstaged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("untracked\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := c.update(id, func(value map[string]any) error {
		attempts := array(value["attempts"])
		object(attempts[len(attempts)-1])["id"] = "dirty-checkpoint"
		delete(object(attempts[len(attempts)-1]), "afterFingerprint")
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.captureCheckpoint(context.Background(), id, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	rows, err := c.checkpointRecords(id)
	if err != nil || len(rows) != 3 {
		t.Fatalf("checkpoints: %d %v", len(rows), err)
	}
	if err = c.captureCheckpoint(context.Background(), id, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	// Later changes must survive both capture and restoration.
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("later edits\n"), 0600); err != nil {
		t.Fatal(err)
	}
	learn := func(update map[string]any, at time.Time) {
		t.Helper()
		if _, err := brief.Update(db, id, update, brief.Author{Stage: "investigate"}, at); err != nil {
			t.Fatal(err)
		}
	}
	learn(map[string]any{"state": "Halfway", "facts": []any{"The parser drops NOT"}, "questions": []any{"Keep the flag?"}}, time.Now().Add(-time.Hour))
	learn(map[string]any{"facts": []any{"The new helper is in new.txt"}, "ruledOut": []any{map[string]any{"text": "A cache bug", "why": "the cache is off"}}}, time.Now().Add(time.Hour))
	// Where the earlier task was put on the board, and its pull request, say nothing about this one.
	object(rows[2].Snapshot)["statusOverride"] = map[string]any{"value": "completed", "lane": "done"}
	object(rows[2].Snapshot)["pullRequestLink"] = map[string]any{"url": "https://example.test/pull/7", "state": "merged"}
	if err = db.SetMeta("checkpoints:"+id, string(mustJSON(rows))); err != nil {
		t.Fatal(err)
	}
	body := revisionBody(t, db, id)
	body["checkpointId"], body["stage"] = rows[2].ID, "approach"
	fork, err := c.ForkCheckpoint(context.Background(), id, body)
	if err != nil {
		t.Fatal(err)
	}
	forkID := text(object(fork)["id"])
	waitCoordinator(t, c, forkID)
	continued := coordinatorTask(t, db, forkID)
	newRoot := text(continued["workspaceRoot"])
	if object(continued["checkpointRestore"])["status"] != "complete" || continued["status"] != "awaiting_plan" || newRoot == root {
		t.Fatalf("continuation failed: %#v", continued)
	}
	if continued["chosenApproach"] != nil || continued["verifiedFingerprint"] != nil || continued["reviewedFingerprint"] != nil || continued["automation"] != nil {
		t.Fatal("stale approval or verification inherited")
	}
	if continued["statusOverride"] != nil || continued["pullRequestLink"] != nil {
		t.Fatal("the earlier task's board place or pull request was inherited")
	}
	notes, _, err := brief.Read(db, forkID)
	if err != nil || notes.State != "" || len(notes.Questions) != 0 || len(notes.Facts) != 1 || len(notes.RuledOut) != 1 {
		t.Fatalf("carried brief: %#v %v", notes, err)
	}
	if fact, ruled := notes.Facts[0], notes.RuledOut[0]; fact.Text != "The parser drops NOT" || fact.FromTask != id || ruled.Why != "the cache is off" || ruled.FromTask != id {
		t.Fatalf("carried notes: %#v", notes)
	}
	for path, expected := range map[string]string{filepath.Join(newRoot, "file.txt"): "unstaged\n", filepath.Join(newRoot, "new.txt"): "untracked\n", filepath.Join(root, "file.txt"): "later edits\n", filepath.Join(source, "file.txt"): "local changes\n"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != expected {
			t.Fatalf("%s: %q %v", path, got, err)
		}
	}
	cmd := exec.Command("git", "-C", newRoot, "show", ":file.txt")
	got, err := cmd.Output()
	if err != nil || string(got) != "staged\n" {
		t.Fatalf("index lost: %q %v", got, err)
	}
	if _, err = c.Resume(forkID); err == nil {
		t.Fatal("approach gate bypassed by resume")
	}
	if _, err = c.ForkCheckpoint(context.Background(), id, body); err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointRejectsStaleAndInvalidContinuations(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	rows, err := c.checkpointRecords(id)
	if err != nil || len(rows) != 2 {
		t.Fatalf("checkpoints missing: %v", err)
	}
	body := revisionBody(t, db, id)
	body["checkpointId"], body["stage"] = rows[1].ID, "implement"
	if _, err = c.ForkCheckpoint(context.Background(), id, body); err == nil {
		t.Fatal("unapproved implementation allowed")
	}
	body["stage"] = "decision"
	if _, err = c.ForkCheckpoint(context.Background(), id, body); err == nil {
		t.Fatal("nonexistent debugger decision allowed")
	}
	body["stage"], body["taskRevision"] = "saved", "stale"
	if _, err = c.ForkCheckpoint(context.Background(), id, body); err == nil {
		t.Fatal("stale continuation allowed")
	}
}

func TestCheckpointIndexLimitBlocksOnlyOversizedIndexes(t *testing.T) {
	c, _, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	before, err := c.checkpointRecords(id)
	if err != nil || len(before) == 0 {
		t.Fatalf("checkpoints missing: %v", err)
	}
	if _, err = c.update(id, func(value map[string]any) error {
		attempts := array(value["attempts"])
		object(attempts[len(attempts)-1])["id"] = "large-index"
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	limit := maxCheckpointIndexBytes
	t.Cleanup(func() { maxCheckpointIndexBytes = limit })
	if limit < 1<<30 {
		t.Fatalf("limit rejects monorepo indexes: %d", limit)
	}
	maxCheckpointIndexBytes = 1
	if err = c.captureCheckpoint(context.Background(), id, func() error { return nil }); err == nil {
		t.Fatal("oversized index copied")
	}
	// A refused capture must not leave a record or refs behind.
	rows, err := c.checkpointRecords(id)
	if err != nil || len(rows) != len(before) {
		t.Fatalf("refused capture recorded: %d %v", len(rows), err)
	}
	maxCheckpointIndexBytes = limit
	if err = c.captureCheckpoint(context.Background(), id, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if rows, err = c.checkpointRecords(id); err != nil || len(rows) != len(before)+1 {
		t.Fatalf("checkpoint not captured: %d %v", len(rows), err)
	}
}

func TestAutomationDelegationIsAtomicAndRevocable(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	body := revisionBody(t, db, id)
	body["enabled"], body["scope"] = true, "reviewed"
	if _, err := c.setAutomation(id, body); err != nil {
		t.Fatal(err)
	}
	if _, err := c.setAutomation(id, body); err == nil {
		t.Fatal("stale authorization accepted")
	}
	body = revisionBody(t, db, id)
	body["enabled"], body["scope"] = false, "reviewed"
	if _, err := c.setAutomation(id, body); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	if coordinatorTask(t, db, id)["status"] != "awaiting_plan" {
		t.Fatal("revoked Auto implemented changes")
	}
	raw, _, err := db.GetMeta("automation:" + id)
	var state map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &state) != nil || state["enabled"] != false {
		t.Fatal("revocation not persisted")
	}
	// Historical checkpoints do not confer authority to a new task.
	rows, _ := c.checkpointRecords(id)
	body = revisionBody(t, db, id)
	body["checkpointId"], body["stage"] = rows[1].ID, "approach"
	fork, err := c.ForkCheckpoint(context.Background(), id, body)
	if err != nil {
		t.Fatal(err)
	}
	forkID := text(object(fork)["id"])
	waitCoordinator(t, c, forkID)
	if _, exists, _ := db.GetMeta("automation:" + forkID); exists {
		t.Fatal("fork inherited delegation")
	}
}

func TestCheckpointRetentionPinsContinuations(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 0")
	rows := []Checkpoint{}
	for i := 0; i < 105; i++ {
		rows = append(rows, Checkpoint{ID: fmt.Sprintf("snapshot-%d", i)})
	}
	raw, _ := json.Marshal(rows)
	if err := db.SetMeta("checkpoints:"+id, string(raw)); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	value["id"] = "550e8400-e29b-41d4-a716-446655440099"
	value["fork"] = map[string]any{"sourceTaskId": id, "checkpointId": "snapshot-1"}
	raw, _ = json.Marshal(value)
	if _, err := db.InsertTask(raw, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.pruneCheckpoints(context.Background(), id, workspace.Runner{}); err != nil {
		t.Fatal(err)
	}
	kept, err := c.checkpointRecords(id)
	if err != nil || len(kept) != 101 || kept[0].ID != "snapshot-1" || kept[1].ID != "snapshot-5" {
		t.Fatalf("retention: %#v %v", kept, err)
	}
}

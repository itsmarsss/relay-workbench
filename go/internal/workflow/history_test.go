package workflow

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"relay.local/relay/internal/store"
)

func TestHistoryFollowsCheckpointsAndContinuations(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := &Coordinator{store: db}
	save := func(value map[string]any) {
		raw, _ := json.Marshal(value)
		if err := db.Save(raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(id string, checkpoints, forks int) {
		t.Helper()
		for range 2 {
			history, err := c.History(id)
			if err != nil {
				t.Fatal(err)
			}
			if a, b := len(history["checkpoints"].([]map[string]any)), len(history["forks"].([]any)); a != checkpoints || b != forks {
				t.Fatalf("%s: %d checkpoints and %d continuations, want %d and %d", id, a, b, checkpoints, forks)
			}
		}
	}
	save(map[string]any{"id": "source"})
	save(map[string]any{"id": "other", "title": "mentions source"})
	expect("source", 0, 0)
	rows := []Checkpoint{}
	for count := 1; count < 4; count++ {
		rows = append(rows, Checkpoint{ID: "checkpoint", Stage: "plan"})
		raw, _ := json.Marshal(rows)
		if err = db.SetMeta("checkpoints:source", string(raw)); err != nil {
			t.Fatal(err)
		}
		expect("source", count, 0)
		expect("other", 0, 0)
	}
	save(map[string]any{"id": "next", "fork": map[string]any{"sourceTaskId": "source"}})
	expect("source", 3, 1)
}

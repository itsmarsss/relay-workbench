package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

const taskID = "c91c1ecb-bf51-403a-a7f4-25c23a4059b7"

func TestProjectContextBoundedAndSpecific(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 34; i++ {
		links := []Link{{"1cccff65-59c0-44aa-beb6-ac92a4001a8f", "another assignee"}}
		if i != 1 {
			links = append(links, Link{taskID, "Riley"})
		}
		row := Project{ID: fmt.Sprintf("%032x", i), Revision: 1, Name: fmt.Sprintf("P%02d", i), Archived: i == 0, Tasks: links,
			Goal: strings.Repeat("界", 500), Notes: strings.Repeat("界", 1500), Teams: []string{"Team"}, People: []string{"Morgan"}}
		if i == 1 {
			row.Notes = taskID
		}
		data, _ := json.Marshal(row)
		if err := db.SetMeta(Key(row.ID), string(data)); err != nil {
			t.Fatal(err)
		}
	}
	guards := map[string]store.MetaSnapshot{}
	result, err := GuardedForTask(db, taskID, guards)
	if err != nil || len(result) == 0 || len(guards) != len(result) || result[0].Omitted != 32-len(result) || result[0].Name != "P02" {
		t.Fatalf("incomplete project selection: %v %d entries, %d guards", err, len(result), len(guards))
	}
	data, _ := json.Marshal(result)
	if len(data) > ContextBudget || strings.Contains(string(data), "another assignee") {
		t.Fatalf("context leaked or over budget (%d bytes)", len(data))
	}
	for _, c := range result {
		guard := guards[Key(c.ID)]
		if !guard.Exists || guard.Value == "" || !c.Truncated || !utf8.ValidString(c.Notes+c.Goal) || c.Assignee != "Riley" {
			t.Fatalf("invalid context %s", c.ID)
		}
	}
}

func TestProjectSaveAndConcurrentEditors(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	link := map[string]any{"taskId": taskID, "assignee": "Morgan"}
	if _, err = Save(db, "", map[string]any{"name": "New", "tasks": []any{link}}); !errors.Is(err, store.ErrMissingProjectTask) {
		t.Fatalf("missing task accepted: %v", err)
	}
	for _, bad := range []map[string]any{
		{"name": " "}, {"name": strings.Repeat("a", 161)}, {"name": "P", "tasks": []any{link, link}}, {"name": "P", "goal": strings.Repeat("界", 4001)},
		{"name": "P", "notes": strings.Repeat("a", 16001)}, {"name": "P", "owner": "a\nb"}, {"name": "P", "teams": []string{""}}, {"name": "P", "tasks": nil},
		{"name": "P", "other": "field"}, {"name": "P", "revision": 1},
	} {
		if _, err = Save(db, "", bad); err == nil {
			t.Error("invalid project accepted")
		}
	}
	created, err := Save(db, "", map[string]any{"name": "New"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Save(db, created.ID, map[string]any{"revision": 1, "name": "Partial"}); err == nil {
		t.Fatal("partial replacement accepted")
	}
	encoded, _ := json.Marshal(created)
	var edit map[string]any
	json.Unmarshal(encoded, &edit)
	delete(edit, "id")
	edit["name"] = "Changed"
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func() { _, err := Save(db, created.ID, edit); results <- err }()
	}
	saved := 0
	for i := 0; i < cap(results); i++ {
		err := <-results
		if err == nil {
			saved++
		} else if !errors.Is(err, ErrStale) {
			t.Fatal(err)
		}
	}
	if saved != 1 {
		t.Fatalf("%d simultaneous saves succeeded", saved)
	}
}

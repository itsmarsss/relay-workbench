package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"relay.local/relay/internal/store"
)

type listCoordinator struct {
	fakeCoordinator
	terminal string
	waiting  bool
}

func (f *listCoordinator) DirectTerminal(string) string { return f.terminal }
func (f *listCoordinator) WaitingFor(string) map[string]any {
	if f.waiting {
		return map[string]any{"reason": "slot"}
	}
	return nil
}

func TestTaskListRefreshesLiveAndPersistedState(t *testing.T) {
	app, db := setup(t)
	c := &listCoordinator{terminal: "opening", waiting: true}
	app.SetCoordinator(c)
	save := func(title string) {
		t.Helper()
		if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"`+title+`","status":"draft","workspaceRoot":"/example/checkout"}`), nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		rows, err := app.taskSummaries()
		if err != nil || len(rows) != 1 {
			t.Fatalf("list length %d, error %v", len(rows), err)
		}
		return rows[0]
	}
	save("First")
	first := read()
	if first["directTerminal"] != "opening" || first["waitingFor"] == nil || first["workspaceRoot"] != nil || first["terminalWorkspace"] != true {
		t.Fatal("incorrect initial summary")
	}
	c.terminal, c.waiting = "", false
	second := read()
	if second["waitingFor"] != nil || second["directTerminal"] != nil || second["taskRevision"] != first["taskRevision"] {
		t.Fatal("live fields leaked into cached summary")
	}
	save("Updated")
	updated := read()
	raw, err := db.Get(id)
	if err != nil || updated["title"] != "Updated" || updated["taskRevision"] == first["taskRevision"] || updated["taskRevision"] != store.TaskRevision(raw) || len(app.taskList.byID) != 1 {
		t.Fatal("wrong task revision after edit")
	}
	if err := db.DeleteTask(id); err != nil {
		t.Fatal(err)
	}
	if rows, err := app.taskSummaries(); err != nil || len(rows) != 0 || len(app.taskList.byID) != 0 {
		t.Fatal("deleted task still present")
	}
}

func TestConcurrentTaskListAndSizeSnapshots(t *testing.T) {
	app, db := setup(t)
	const count = 12
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		if err := db.Save(json.RawMessage(fmt.Sprintf(`{"id":"%s","title":"Task %d","status":"draft","workspaceRoot":"/example/checkout"}`, id, i)), nil); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := app.taskSummaries()
			if err != nil || len(list) != 1 || list[0]["id"] != id {
				t.Errorf("invalid concurrent task list: %v", err)
			}
			rows, err := app.taskProjections()
			if err != nil || len(rows) != 1 || len(rows[0].usage.Paths) != 1 {
				t.Errorf("invalid concurrent size targets: %v", err)
			}
		}()
	}
	wg.Wait()
}

func BenchmarkRepeatedTaskSummaries(b *testing.B) {
	db, err := store.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	app := &Server{store: db}
	for i := 0; i < 40; i++ {
		row := json.RawMessage(fmt.Sprintf(`{"id":"550e8400-e29b-41d4-a716-%012d","title":"Task","status":"blocked","attempts":[{"id":"attempt","status":"failed","output":"%s"}]}`, i, strings.Repeat("x", 100000)))
		if err := db.Save(row, nil); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := app.taskSummaries(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := app.taskSummaries(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestTaskPageReadsStoredStopsAsStopped(t *testing.T) {
	app, db := setup(t)
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"T","status":"paused","stage":"implement","attempts":[{"id":"a","stage":"implement","status":"failed","error":"execution cancelled\ncontext canceled"},{"id":"b","stage":"implement","status":"failed","error":"No disk space"}]}`), nil); err != nil {
		t.Fatal(err)
	}
	response := request(app, "GET", "/api/tasks/"+id, app.host, "", "")
	var task map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil || response.Code != 200 {
		t.Fatalf("%d %v", response.Code, err)
	}
	stopped, failed := object(list(task["attempts"])[0]), object(list(task["attempts"])[1])
	if stopped["status"] != "interrupted" || stopped["error"] != nil || failed["status"] != "failed" || failed["error"] != "No disk space" {
		t.Fatalf("runs: %v", task["attempts"])
	}
	raw, _ := db.Get(id)
	if task["taskRevision"] != store.TaskRevision(raw) {
		t.Fatal("the revision no longer matches the stored task")
	}
}

package httpapi

import (
	"encoding/json"
	"testing"

	"relay.local/relay/internal/memory"
)

func TestTaskMemoryPreviewMatchesStageScope(t *testing.T) {
	app, db := setup(t)
	path := "/api/tasks/" + id + "/memories"
	call := func(method string) (int, string) {
		w := request(app, method, path, "127.0.0.1:4311", "", "")
		return w.Code, w.Body.String()
	}
	if status, _ := call("GET"); status != 404 {
		t.Fatalf("missing task %d", status)
	}
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Pair","status":"draft","repositories":[{"repository":{"id":"a"}},{"repository":{"id":"b"}}]}`), nil); err != nil {
		t.Fatal(err)
	}
	if status, _ := call("POST"); status != 405 {
		t.Fatalf("method %d", status)
	}
	for _, item := range []struct {
		scope, target string
		agent         bool
	}{
		{"task", id, false}, {"project", "b", false}, {"project", "c", false}, {"global", "", false}, {"global", "", true}, {"task", "other", false},
	} {
		if _, err := memory.Save(db, "", map[string]any{"title": "Rule", "content": "Check", "scope": item.scope, "targetId": item.target}, item.agent); err != nil {
			t.Fatal(err)
		}
	}
	status, body := call("GET")
	var rows []memory.Record
	if status != 200 || json.Unmarshal([]byte(body), &rows) != nil || len(rows) != 3 || rows[0].TargetID != id || rows[1].TargetID != "b" || rows[2].Scope != "global" {
		t.Fatalf("unexpected snapshot %d %s", status, body)
	}
}

func TestReviewCountAndUnavailableMemoryTarget(t *testing.T) {
	app, db := setup(t)
	row, err := memory.Save(db, "", map[string]any{"scope": "task", "targetId": id, "title": "Proposal", "content": "Keep this decision."}, true)
	if err != nil {
		t.Fatal(err)
	}
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var inbox struct{ Count, MemoryReview int }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &inbox) != nil || inbox.Count != 0 || inbox.MemoryReview != 1 {
		t.Fatalf("review count %d %s", w.Code, w.Body.String())
	}
	if app.checkMemoryEdit(row.ID, map[string]any{"revision": 1.0, "status": "active"}) == nil {
		t.Fatal("a proposal targeting a removed task was approvable")
	}
	if err := app.checkMemoryEdit(row.ID, map[string]any{"revision": 1.0, "status": "disabled"}); err != nil {
		t.Fatal(err)
	}
	if err := app.checkMemoryEdit(row.ID, map[string]any{"revision": 1.0, "scope": "global", "targetId": "", "status": "active"}); err != nil {
		t.Fatal(err)
	}
	if app.checkMemoryEdit(row.ID, map[string]any{"revision": 1.0, "scope": "project", "targetId": "missing", "status": "active"}) == nil {
		t.Fatal("unavailable project accepted")
	}
}

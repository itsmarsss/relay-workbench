package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/task"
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
	for index, item := range []struct {
		scope, target string
		agent         bool
	}{
		{"task", id, false}, {"project", "b", false}, {"project", "c", false}, {"global", "", false}, {"global", "", true}, {"task", "other", false},
	} {
		if _, err := memory.Save(db, "", map[string]any{"title": "Rule", "content": "Check " + strconv.Itoa(index), "scope": item.scope, "targetId": item.target}, item.agent); err != nil {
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

func TestMemoryChecksReachPeopleAndAgentsDifferently(t *testing.T) {
	app, db := setup(t)
	folder := t.TempDir()
	guide := filepath.Join(folder, "guide.md")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(guide, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	config := task.ConfigurationService{Store: db}
	current, err := config.Read()
	if err != nil {
		t.Fatal(err)
	}
	current.Value["repositories"] = []any{map[string]any{"id": "docs", "name": "Docs", "path": folder}}
	if _, err := config.Replace(current.Revision, current.Value); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Test","status":"draft","repository":{"id":"docs"}}`), nil); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(app.token[:])
	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:4311"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}
	send := func(method, path, key, body string, want int) memory.Record {
		t.Helper()
		w := call(method, path, key, body)
		var row memory.Record
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		_ = json.Unmarshal(w.Body.Bytes(), &row)
		return row
	}
	row := send("POST", "/api/memories", token, `{"scope":"project","targetId":"docs","title":"Guide","content":"Follow the guide.","evidence":"guide.md:1"}`, 200)
	if len(row.Citations) != 1 || row.Citations[0].Hash == "" || row.ConfirmedAt == "" {
		t.Fatalf("not cited: %+v", row)
	}
	for _, field := range []string{"citations", "check", "confirmedAt"} {
		send("PATCH", "/api/memories/"+row.ID, token, `{"revision":1,"`+field+`":null}`, 409)
	}
	write("two")
	read := func(path string) (memory.Record, string) {
		t.Helper()
		w := request(app, "GET", path, "127.0.0.1:4311", "", "")
		var page struct{ Entries []memory.Record }
		if json.Unmarshal(w.Body.Bytes(), &page) != nil {
			_ = json.Unmarshal(w.Body.Bytes(), &page.Entries)
		}
		if w.Code != 200 || len(page.Entries) != 1 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return page.Entries[0], w.Body.String()
	}
	base := "/api/tasks/" + id + "/memories"
	for _, path := range []string{"/api/memories", base + "?details=1&review=1"} {
		got, _ := read(path)
		if got.Content != "Follow the guide." || got.Check == nil || got.Check.State != "changed" || got.Check.Files[0] != (memory.CitedFile{Path: "guide.md", Problem: "changed"}) {
			t.Fatalf("%s: %+v", path, got)
		}
	}
	for _, path := range []string{base, base + "?details=1"} {
		got, body := read(path)
		if !strings.HasPrefix(got.Content, "[Unverified.") || !strings.Contains(got.Content, "guide.md changed") || strings.Contains(body, row.Citations[0].Hash) {
			t.Fatalf("%s: %s", path, body)
		}
	}
	confirm := `{"revision":1,"status":"active"}`
	send("PATCH", "/api/memories/"+row.ID, "", confirm, 403)
	before := time.Now()
	confirmed := send("PATCH", "/api/memories/"+row.ID, token, confirm, 200)
	if at, err := time.Parse(time.RFC3339Nano, confirmed.ConfirmedAt); err != nil || at.Before(before) {
		t.Fatal("confirmation date was not refreshed")
	}
	send("PATCH", "/api/memories/"+row.ID, token, confirm, 409)
	if got, _ := read(base); got.Content != "Follow the guide." {
		t.Fatalf("still marked: %q", got.Content)
	}
	if w := call("POST", "/api/memory-proposals", token, `{"scope":"project","targetId":"docs","title":"Again","content":"follow  the `+"`guide`"+`"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "already in memory") {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body.String())
	}
}

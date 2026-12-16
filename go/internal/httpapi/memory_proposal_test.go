package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/task"
)

func TestMemoryProposalsAreScopedAndInactive(t *testing.T) {
	app, db := setup(t)
	config := task.ConfigurationService{Store: db}
	current, err := config.Read()
	if err != nil {
		t.Fatal(err)
	}
	current.Value["repositories"] = []any{map[string]any{"id": "docs", "name": "Docs", "path": t.TempDir()}}
	if _, err := config.Replace(current.Revision, current.Value); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Test","status":"draft"}`), nil); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(app.token[:])
	do := func(method, key, fields string, want int) {
		t.Helper()
		body := `{"title":"Tests","content":"Run the docs check",` + fields + `}`
		req := httptest.NewRequest(method, "http://127.0.0.1:4311/api/memory-proposals", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("proposal %s got %d, expected %d: %s", fields, w.Code, want, w.Body.String())
		}
	}
	do("POST", "", `"scope":"global"`, 403)
	do("PATCH", token, `"scope":"global"`, 405)
	for _, invalid := range []string{
		`"scope":"global","targetId":"docs"`, `"scope":"global","status":"active"`,
		`"scope":"global","revision":1`, `"scope":"global","source":{"type":"user"}`,
		`"scope":"project","targetId":"missing"`, `"scope":"task","targetId":"00000000-0000-4000-8000-000000000000"`,
		`"scope":"task"`, `"scope":null`, `"kind":"observation"`,
	} {
		do("POST", token, invalid, 400)
	}
	do("POST", token, `"scope":"task","targetId":"`+id+`"`, 201)
	do("POST", token, `"scope":"project","targetId":"docs"`, 201)
	do("POST", token, `"scope":"global"`, 201)
	rows, err := memory.List(db)
	if err != nil || len(rows) != 3 {
		t.Fatalf("wrong record count: %d %v", len(rows), err)
	}
	for _, row := range rows {
		if row.Status != "proposed" || row.Source["type"] != "agent" || row.ApprovedRevision != 0 {
			t.Fatalf("proposal with authority: %#v", row)
		}
	}
	if active, err := memory.Select(db, id, []string{"docs"}); err != nil || len(active) != 0 {
		t.Fatalf("proposals leaked into active memory: %#v %v", active, err)
	}
}

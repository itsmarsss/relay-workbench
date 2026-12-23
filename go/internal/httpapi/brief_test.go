package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"relay.local/relay/internal/store"
)

func TestTaskBriefHTTP(t *testing.T) {
	app, db := setup(t)
	token := hex.EncodeToString(app.token[:])
	const id = "11111111-1111-4111-8111-111111111111"
	task := `{"id":"` + id + `","title":"Brief","status":"running","stage":"implement","attempts":[{"id":"run-1","stage":"implement","status":"running"}],"messages":[{"id":"m1","role":"user","text":"Keep the API","delivery":"pending"}]}`
	if err := db.Save(json.RawMessage(task), nil); err != nil {
		t.Fatal(err)
	}
	const path = "/api/tasks/" + id + "/brief"
	const missing = "/api/tasks/22222222-2222-4222-8222-222222222222/brief"
	const valid = `{"state":"Halfway","facts":[{"text":"Tests exist","evidence":"a_test.go:1"}]}`
	for _, tc := range []struct {
		method, path, token, body string
		status                    int
	}{
		{"GET", path, "", "", 200}, {"POST", path, "", valid, 403}, {"PUT", path, token, valid, 405},
		{"POST", path, token, `[]`, 400}, {"POST", missing, token, valid, 404}, {"GET", missing, "", "", 404},
		{"POST", path, token, valid, 200}, {"GET", path, "", "", 200},
	} {
		w := requestBody(app, tc.method, tc.path, tc.token, "", "", "application/json", tc.body)
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	w := requestBody(app, "GET", path, "", "", "", "", "")
	var view struct {
		State, TaskRevision string
		Facts               []struct{ Text, Stage, AttemptID string }
		Directions          []struct{ State string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	raw, err := db.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "Halfway" || view.TaskRevision != store.TaskRevision(raw) || len(view.Facts) != 1 || view.Facts[0].AttemptID != "run-1" || view.Facts[0].Stage != "implement" || len(view.Directions) != 1 || view.Directions[0].State != "queued" {
		t.Fatalf("view: %s", w.Body.String())
	}
	if strings.Contains(string(raw), "Halfway") {
		t.Fatal("brief stored in the task record")
	}
}

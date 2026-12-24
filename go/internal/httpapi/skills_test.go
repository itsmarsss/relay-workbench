package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"relay.local/relay/internal/task"
)

func TestSkillApprovalBoundaryAndTaskChoice(t *testing.T) {
	app, db := setup(t)
	config := task.ConfigurationService{Store: db}
	current, err := config.Read()
	if err != nil {
		t.Fatal(err)
	}
	current.Value["repositories"] = []any{map[string]any{"id": "docs", "name": "Docs", "path": t.TempDir()}}
	if _, err = config.Replace(current.Revision, current.Value); err != nil {
		t.Fatal(err)
	}
	if err = db.Save(json.RawMessage(`{"id":"`+id+`","title":"Test","status":"running","stage":"implement","repository":{"id":"docs"},"attempts":[{"id":"run","stage":"implement","status":"running"}]}`), nil); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(app.token[:])
	do := func(method, path, key, body string, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:4311"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Relay-Token", key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s %s: got %d, want %d: %s", method, path, body, w.Code, want, w.Body.String())
		}
		var value map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &value)
		return value
	}
	do("POST", "/api/skill-proposals", "", `{}`, 403)
	for _, bad := range []string{
		`{"name":"x","description":"d","content":"c","reason":"r","enabled":true}`,
		`{"name":"x","description":"d","content":"c","reason":"r","repositoryId":"missing"}`,
		`{"name":"x","description":"d","content":"c"}`,
	} {
		do("POST", "/api/skill-proposals", token, bad, 409)
	}
	proposal := do("POST", "/api/skill-proposals", token, `{"name":"build-docs","description":"Docs work","content":"Build them.","reason":"Worked","repositoryId":"docs","taskId":"`+id+`"}`, 201)
	do("POST", "/api/skill-reads", token, `{"name":"build-docs"}`, 409)
	if count := do("GET", "/api/inbox", "", "", 200)["skillReview"]; count != 1.0 {
		t.Fatal("review count", count)
	}
	row := do("POST", "/api/skills", token, `{"kind":"skill","name":"build-docs","description":"Docs work","content":"Build them.","scope":"repository","targetId":"docs","enabled":true,"proposalId":"`+proposal["id"].(string)+`"}`, 200)
	do("POST", "/api/skills", token, `{"kind":"instruction","name":"Gone","content":"x","scope":"repository","targetId":"missing","enabled":true}`, 409)
	if read := do("POST", "/api/skill-reads", token, `{"name":"build-docs","taskId":"`+id+`"}`, 200); read["content"] != "Build them." {
		t.Fatal(read)
	}
	events, err := db.Events(id, 0, 10)
	if err != nil || len(events) == 0 || !strings.Contains(string(events[len(events)-1]), "Read the skill build-docs") {
		t.Fatalf("reading left no trace: %s %v", events, err)
	}
	preview := do("PUT", "/api/tasks/"+id+"/skills", token, `{"required":["`+row["id"].(string)+`"]}`, 200)
	if !strings.Contains(preview["prompt"].(string), "Build them.") || len(preview["required"].([]any)) != 1 {
		t.Fatal(preview)
	}
	do("PUT", "/api/tasks/"+id+"/skills", token, `{"required":["missing"]}`, 409)
	created := do("POST", "/api/tasks", token, `{"title":"With a skill","demo":true,"requiredSkills":["`+row["id"].(string)+`"]}`, 201)
	next := do("GET", "/api/tasks/"+created["id"].(string)+"/skills", "", "", 200)
	if len(next["required"].([]any)) != 1 {
		t.Fatal("the new task lost its required skill")
	}
	do("POST", "/api/tasks", token, `{"title":"Bad","demo":true,"requiredSkills":["missing"]}`, 400)
	do("PATCH", "/api/skills/"+row["id"].(string), token, `{"revision":1,"enabled":false}`, 200)
	do("POST", "/api/skill-reads", token, `{"name":"build-docs","taskId":"`+id+`"}`, 409)
	do("DELETE", "/api/skills/"+row["id"].(string), token, `{"revision":2}`, 200)
}

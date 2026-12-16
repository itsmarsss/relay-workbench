package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestProjectLifecycleAndCache(t *testing.T) {
	app, db := setup(t)
	token := hex.EncodeToString(app.token[:])
	list := func(previous string, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", "http://127.0.0.1:4311/api/projects", nil)
		req.Header.Set("If-None-Match", previous)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		tag := w.Header().Get("ETag")
		if w.Code != status || tag == "" || w.Header().Get("Cache-Control") != "private, no-cache" || (status == 304) != (previous == tag) || (status == 304) != (w.Body.Len() == 0) {
			t.Fatalf("project revalidation: %d %s %s", w.Code, tag, w.Body.String())
		}
		return tag
	}
	write := func(method, path string, body map[string]any, status int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := requestBody(app, method, path, token, "", "", "application/json", string(raw))
		var row map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &row) != nil {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return row
	}
	empty := list("", 200)
	list(empty, 304)
	if w := requestBody(app, "POST", "/api/projects", "", "", "", "application/json", `{"name":"Example"}`); w.Code != 403 {
		t.Fatalf("anonymous write: %d", w.Code)
	}
	row := write("POST", "/api/projects", map[string]any{"name": "Example"}, 201)
	created := list(empty, 200)
	id := row["id"].(string)
	path := "/api/projects/" + id
	delete(row, "id")
	task := write("POST", "/api/tasks", map[string]any{"title": "Demo", "demo": true, "projectId": id, "projectRevision": 1}, 201)
	linked := list(created, 200)
	write("PATCH", path, row, 409)
	list(linked, 304)
	taskID := task["id"].(string)
	if err := db.DeleteTask(taskID); err != nil {
		t.Fatal(err)
	}
	link := map[string]any{"taskId": taskID, "assignee": "New"}
	row["revision"] = 2
	row["tasks"] = []any{link}
	write("PATCH", path, row, 409)
	link["assignee"] = ""
	row["notes"] = "Preserve old links"
	write("PATCH", path, row, 200)
	edited := list(linked, 200)
	row["tasks"] = []any{}
	row["revision"] = 3
	write("PATCH", path, row, 200)
	list(edited, 200)
}

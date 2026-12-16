package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"relay.local/relay/internal/assistant"
	"relay.local/relay/internal/projects"
)

type fakeAssistant struct{ calls int }

func (a *fakeAssistant) Handle(_ context.Context, method, id, op string, body map[string]any) (any, error) {
	a.calls++
	return map[string]any{"id": id, "operation": op}, nil
}
func TestConversationHTTPBoundary(t *testing.T) {
	app, _ := setup(t)
	a := &fakeAssistant{}
	app.SetAssistant(a)
	token := hex.EncodeToString(app.token[:])
	for _, entry := range []struct {
		method, path, body, key, origin string
		status                          int
	}{
		{"GET", "/api/chats", "", "", "", 403},
		{"POST", "/api/chats", `{"name":"New"}`, token, "https://example.invalid", 403},
		{"POST", "/api/chats", `{} {}`, token, "", 400},
		{"GET", "/api/chats/id/send", "", token, "", 405},
		{"POST", "/api/chats/id/unknown", `{}`, token, "", 405},
		{"POST", "/api/chats/id/send", `{}`, token, "", 200},
		{"GET", "/api/chats", "", "" + token, "", 200},
		// Inline confirmations and the queue: POST only, with the session token.
		{"POST", "/api/chats/id/permission", `{"approvalId":"a","decision":"allow"}`, "", "", 403},
		{"POST", "/api/chats/id/permission", `{"approvalId":"a","decision":"allow"}`, token, "https://example.invalid", 403},
		{"GET", "/api/chats/id/permission", "", token, "", 405},
		{"PATCH", "/api/chats/id/permission", `{}`, token, "", 405},
		{"POST", "/api/chats/id/permission", `{"approvalId":"a","decision":"allow"}`, token, "", 200},
		{"POST", "/api/chats/id/unqueue", `{"messageId":"m"}`, token, "", 200},
		{"DELETE", "/api/chats/id/unqueue", `{}`, token, "", 405},
	} {
		r := httptest.NewRequest(entry.method, "http://127.0.0.1:4311"+entry.path, strings.NewReader(entry.body))
		r.Header.Set("X-Relay-Token", entry.key)
		r.Header.Set("Origin", entry.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != entry.status {
			t.Fatalf("%s: %d %s", entry.path, w.Code, w.Body.String())
		}
	}
	if a.calls != 4 {
		t.Fatalf("unexpected invocations %d", a.calls)
	}
}

func TestOrchestratorHTTP(t *testing.T) {
	app, db := setup(t)
	s, err := assistant.New(db, "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app.SetAssistant(s)
	token := hex.EncodeToString(app.token[:])
	project, err := projects.Save(db, "", map[string]any{"name": "Planning"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := requestBody(app, method, "/api/chats"+path, token, "", "", "application/json", body)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	request := `{"orchestrator":true,"projectId":"` + project.ID + `"}`
	var chat assistant.Chat
	first := call("POST", "", request, 200)
	if json.Unmarshal([]byte(first), &chat) != nil || chat.ID == "" || chat.ProjectID != project.ID || !chat.Orchestrator || chat.Mode != "operator" {
		t.Fatalf("project chat: %s", first)
	}
	if again := call("POST", "", request, 200); again != first {
		t.Fatal("opening mutated the conversation")
	}
	relay := call("POST", "", `{"orchestrator":true}`, 200)
	if again := call("POST", "", `{"orchestrator":true}`, 200); again != relay || relay == first || s.Active() != 0 {
		t.Fatal("orchestrators were duplicated or launched work")
	}
	if workspace := call("GET", "", "", 200); strings.Contains(workspace, chat.ID) || !strings.Contains(workspace, "Relay orchestrator") {
		t.Fatalf("workspace: %s", workspace)
	}
	if selected := call("GET", "?projectId="+project.ID, "", 200); !strings.Contains(selected, chat.ID) || strings.Contains(selected, "Relay orchestrator") {
		t.Fatalf("project: %s", selected)
	}
	call("GET", "?projectId="+project.ID+"&taskId=x", "", 409)
	call("GET", "?taskId=*", "", 409)
	call("GET", "?projectId=", "", 400)
	call("POST", "", `{"orchestrator":true,"mode":"ask"}`, 409)
	call("POST", "", `{"projectId":"`+project.ID+`"}`, 409)
	call("POST", "", `{"orchestrator":true,"taskId":"task"}`, 409)
	call("POST", "", `{"orchestrator":true,"projectId":null}`, 409)
}

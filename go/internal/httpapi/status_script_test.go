package httpapi

import (
	"context"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type scriptCoordinator struct {
	fakeCoordinator
	decisions []map[string]any
}

func (c *scriptCoordinator) StatusScript(_ context.Context, repositoryID, _ string) (map[string]any, error) {
	return map[string]any{"repositoryId": repositoryID}, nil
}
func (c *scriptCoordinator) DecideStatusScript(_ context.Context, body map[string]any) (map[string]any, error) {
	c.decisions = append(c.decisions, body)
	return map[string]any{}, nil
}
func (c *scriptCoordinator) PendingStatusScripts() ([]map[string]any, error) {
	return []map[string]any{{"kind": "status-script", "id": "status-script:repo", "at": "2026-12-01T00:00:00Z"}}, nil
}

func TestStatusScriptDecisionsComeOnlyFromRelaysOwnPage(t *testing.T) {
	app, _ := setup(t)
	coordinator := &scriptCoordinator{}
	app.SetCoordinator(coordinator)
	token := hex.EncodeToString(app.token[:])
	call := func(method, path, token, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:4311"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:4311"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", token)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		return out
	}
	path := "/api/status-script"
	approve := `{"action":"approve","repositoryId":"repo","taskId":"` + id + `","hash":"` + strings.Repeat("a", 64) + `"}`
	page := "http://127.0.0.1:4311"
	for name, test := range map[string]struct {
		token, origin, body string
		status              int
	}{
		"no token":     {"", page, approve, 403},
		"no page":      {token, "", approve, 403}, // How Relay's MCP server and a script call it.
		"another page": {token, "http://example.test", approve, 403},
		"no task":      {token, page, `{"action":"approve","repositoryId":"repo"}`, 400},
	} {
		if out := call("POST", path, test.token, test.origin, test.body); out.Code != test.status || len(coordinator.decisions) != 0 {
			t.Fatalf("%s: %d %s", name, out.Code, out.Body)
		}
	}
	if out := call("POST", path, token, page, approve); out.Code != 200 || len(coordinator.decisions) != 1 || coordinator.decisions[0]["action"] != "approve" {
		t.Fatalf("the person's decision: %d %s", out.Code, out.Body)
	}
	if out := call("GET", path+"?repositoryId=repo&taskId="+id, "", "", ""); out.Code != 403 {
		t.Fatalf("read without the session: %d", out.Code)
	}
	if out := call("GET", path+"?repositoryId=repo&taskId="+id, token, "", ""); out.Code != 200 {
		t.Fatalf("read: %d %s", out.Code, out.Body)
	}
	if out := call("GET", "/api/inbox", token, "", ""); !strings.Contains(out.Body.String(), "status-script:repo") {
		t.Fatalf("the inbox does not list it: %s", out.Body)
	}
	// The task actions agents can reach have no such decision.
	if out := call("POST", "/api/tasks/"+id+"/status-script", token, page, approve); out.Code == 200 {
		t.Fatal("a task action decides on scripts")
	}
	// Nor do the tools Relay gives its assistant and MCP clients.
	for _, directory := range []string{"../agentmcp", "../assistant"} {
		files, err := filepath.Glob(filepath.Join(directory, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal("no tool sources found", err)
		}
		for _, file := range files {
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(source), path) || strings.Contains(string(source), "DecideStatusScript") {
				t.Fatalf("%s reaches the script decision", file)
			}
		}
	}
}

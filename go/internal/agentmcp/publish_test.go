package agentmcp

import (
	"net/http"
	"strings"
	"testing"
)

func TestPublishSendsThePreviewedPlanWithChanges(t *testing.T) {
	plan := map[string]any{"branch": "relay/first-0a1b2c3d", "commitMessage": "First", "title": "First", "body": "Drafted", "base": "main", "draft": true}
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/tasks/"+idA:
			return 200, map[string]any{"id": idA, "title": "First", "status": "completed", "taskRevision": strings.Repeat("1", 64), "repository": map[string]any{"id": "repo"}}
		case r.Method == "GET" && r.URL.Path == "/api/tasks/"+idA+"/publish-preview":
			return 200, map[string]any{"plan": plan, "remote": "origin"}
		case r.Method == "POST" && r.URL.Path == "/api/tasks/"+idA+"/publish":
			return 202, map[string]any{"id": idA, "title": "First", "status": "completed"}
		}
		return 404, map[string]string{"error": "unexpected " + r.Method + " " + r.URL.Path}
	})
	if _, summary, failed := callTool(t, s, "publish_preview", map[string]any{"taskId": idA}); failed || !strings.Contains(summary, "origin/relay/first-0a1b2c3d") {
		t.Fatalf("preview: %s", summary)
	}
	if len(fake.sent("POST", "/")) != 0 {
		t.Fatal("the preview changed something")
	}
	if _, message, failed := callTool(t, s, "publish_pull_request", map[string]any{"taskId": idA, "title": "Better title", "draft": false}); failed {
		t.Fatal(message)
	}
	sent := fake.sent("POST", "/api/tasks/"+idA+"/publish")
	if len(sent) != 1 {
		t.Fatalf("publish requests: %d", len(sent))
	}
	confirmed := object(sent[0].Body["confirmed"])
	if confirmed["title"] != "Better title" || confirmed["draft"] != false || confirmed["branch"] != "relay/first-0a1b2c3d" || confirmed["body"] != "Drafted" || sent[0].Body["repositoryId"] != "repo" {
		t.Fatalf("confirmed plan: %#v", sent[0].Body)
	}
}

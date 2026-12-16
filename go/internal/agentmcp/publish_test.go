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
			return 200, map[string]any{"taskId": idA, "taskRevision": strings.Repeat("1", 64), "repository": map[string]any{"id": "repo"}, "ready": true, "plan": plan, "remote": "origin"}
		case r.Method == "POST" && r.URL.Path == "/api/tasks/"+idA+"/publish":
			return 202, map[string]any{"id": idA, "title": "First", "status": "completed"}
		}
		return 404, map[string]string{"error": "unexpected " + r.Method + " " + r.URL.Path}
	})
	args := map[string]any{"taskId": idA, "title": "Better title", "draft": false}
	value, summary, failed := callTool(t, s, "publish_preview", args)
	preview := object(value)
	if failed || !strings.Contains(summary, "origin/relay/first-0a1b2c3d") || object(preview["plan"])["title"] != "Better title" || object(preview["plan"])["draft"] != false {
		t.Fatalf("preview: %s", summary)
	}
	if len(fake.sent("POST", "/")) != 0 {
		t.Fatal("the preview changed something")
	}
	args["previewDigest"], args["taskRevision"] = preview["previewDigest"], preview["taskRevision"]
	if _, message, failed := callTool(t, s, "publish_pull_request", args); failed {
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

func TestPushAcceptedUpdateSendsThePreviewedPlan(t *testing.T) {
	head := strings.Repeat("b", 40)
	plan := map[string]any{"remoteBranch": "team/first", "remoteHead": head, "commitMessage": "Address review feedback: tests", "updateDescription": false, "body": "Drafted"}
	blockers := []any{}
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/tasks/"+idA:
			return 200, map[string]any{"id": idA, "title": "First", "status": "completed", "taskRevision": strings.Repeat("1", 64), "repository": map[string]any{"id": "repo"}}
		case r.Method == "GET" && r.URL.Path == "/api/tasks/"+idA+"/push-update-preview":
			return 200, map[string]any{"taskId": idA, "taskRevision": strings.Repeat("1", 64), "repository": map[string]any{"id": "repo"}, "ready": len(blockers) == 0, "remoteHead": head, "plan": plan, "remote": "origin", "remoteBranch": "team/first", "ahead": 0, "uncommitted": true, "blockers": blockers}
		case r.Method == "POST" && r.URL.Path == "/api/tasks/"+idA+"/push-update":
			return 200, map[string]any{"id": idA, "title": "First", "status": "completed"}
		}
		return 404, map[string]string{"error": "unexpected " + r.Method + " " + r.URL.Path}
	})
	args := map[string]any{"taskId": idA, "updateDescription": true, "body": "New description"}
	value, summary, failed := callTool(t, s, "push_update_preview", args)
	preview := object(value)
	if failed || !strings.Contains(summary, "origin/team/first") || object(preview["plan"])["body"] != "New description" || object(preview["plan"])["updateDescription"] != true {
		t.Fatalf("preview: %s", summary)
	}
	if len(fake.sent("POST", "/")) != 0 {
		t.Fatal("the preview changed something")
	}
	args["previewDigest"], args["taskRevision"] = preview["previewDigest"], preview["taskRevision"]
	if _, message, failed := callTool(t, s, "push_accepted_update", args); failed {
		t.Fatal(message)
	}
	sent := fake.sent("POST", "/api/tasks/"+idA+"/push-update")
	if len(sent) != 1 {
		t.Fatalf("push requests: %d", len(sent))
	}
	confirmed := object(sent[0].Body["confirmed"])
	if confirmed["remoteHead"] != head || confirmed["remoteBranch"] != "team/first" || confirmed["updateDescription"] != true || confirmed["body"] != "New description" || confirmed["commitMessage"] != "Address review feedback: tests" || sent[0].Body["repositoryId"] != "repo" {
		t.Fatalf("confirmed plan: %#v", sent[0].Body)
	}
	// A preview that is not ready is not pushed.
	blockers = []any{"Update the branch first."}
	if _, message, failed := callTool(t, s, "push_accepted_update", args); !failed || !strings.Contains(message, "Update the branch first") {
		t.Fatalf("blocked push: %s", message)
	}
	if len(fake.sent("POST", "/api/tasks/"+idA+"/push-update")) != 1 {
		t.Fatal("a blocked push reached Relay")
	}
}

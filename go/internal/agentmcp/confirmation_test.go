package agentmcp

import (
	"net/http"
	"strings"
	"testing"
)

func TestConfirmationPinsPreviewIncludingRemoteState(t *testing.T) {
	for _, tc := range []struct{ preview, confirm, endpoint string }{
		{"publish_preview", "publish_pull_request", "publish-preview"},
		{"push_update_preview", "push_accepted_update", "push-update-preview"},
	} {
		t.Run(tc.confirm, func(t *testing.T) {
			revision := strings.Repeat("1", 64)
			head := strings.Repeat("a", 40)
			changed := strings.Repeat("b", 40)
			repo := map[string]any{"id": "lib"}
			task := map[string]any{"id": idA, "taskRevision": revision, "repository": repo}
			plan := map[string]any{"branch": "topic", "title": "First", "body": "Drafted", "base": "main", "draft": true, "commitMessage": "Tests"}
			if tc.confirm == "push_accepted_update" {
				plan = map[string]any{"remoteBranch": "topic", "remoteHead": head, "commitMessage": "Tests", "body": "Drafted", "updateDescription": false}
			}
			preview := map[string]any{"taskId": idA, "taskRevision": revision, "repository": repo, "remote": "origin", "ready": true, "plan": plan, "remoteBranch": "topic", "remoteHead": head}
			fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
				if r.Method == "POST" {
					return 409, map[string]any{"error": "task changed since it was inspected"}
				}
				if r.URL.Path == "/api/tasks/"+idA {
					return 200, task
				}
				if r.URL.Path == "/api/tasks/"+idA+"/"+tc.endpoint {
					return 200, preview
				}
				return 404, map[string]string{"error": "unexpected endpoint"}
			})
			read := func() map[string]any {
				t.Helper()
				row, message, failed := callTool(t, s, tc.preview, map[string]any{"taskId": idA})
				if failed {
					t.Fatal(message)
				}
				return object(row)
			}
			args := map[string]any{"taskId": idA}
			refuse := func(reason string) {
				t.Helper()
				if _, msg, failed := callTool(t, s, tc.confirm, args); !failed || !strings.Contains(msg, reason) {
					t.Fatalf("expected %q, got %q", reason, msg)
				}
			}
			refuse("taskRevision")
			args["taskRevision"] = revision
			refuse("previewDigest")
			preview["ready"] = false
			if read()["previewDigest"] != nil {
				t.Fatal("blocked preview issued a digest")
			}
			preview["ready"] = true
			args["previewDigest"] = read()["previewDigest"]
			if len(text(args["previewDigest"])) != 64 {
				t.Fatal("ready preview did not issue a digest")
			}
			// Same task revision, different plan text or remote state.
			args["commitMessage"] = "Other"
			refuse("preview changed")
			delete(args, "commitMessage")
			preview["remote"] = "other"
			refuse("preview changed")
			preview["remote"] = "origin"
			if tc.confirm == "push_accepted_update" {
				preview["remoteHead"], plan["remoteHead"] = changed, changed
				refuse("preview changed")
				preview["remoteHead"], plan["remoteHead"] = head, head
			}
			task["taskRevision"] = changed
			refuse("task changed")
			task["taskRevision"] = revision
			preview["taskRevision"] = changed
			refuse("does not match")
			preview["taskRevision"] = revision
			if len(fake.sent("POST", "")) != 0 {
				t.Fatal("stale confirmation reached Relay")
			}
			// A race after rechecking the preview must surface the API refusal.
			refuse("task changed since")
			sent := fake.sent("POST", "")
			if len(sent) != 1 || sent[0].Body["taskRevision"] != revision || len(sent[0].Body) != 3 {
				t.Fatalf("unexpected confirmation requests: %v", sent)
			}
		})
	}
}

func TestBranchDecisionRequiresReviewedRevision(t *testing.T) {
	revision := strings.Repeat("1", 64)
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		if r.Method == "GET" {
			return 200, map[string]any{"id": idA, "taskRevision": revision, "repository": map[string]any{"id": "lib"}}
		}
		return 200, map[string]any{"id": idA, "title": "First"}
	})
	for _, action := range []string{"push", "discard"} {
		args := map[string]any{"taskId": idA, "action": action}
		before := len(fake.sent("POST", ""))
		if _, message, failed := callTool(t, s, "update_branch", args); !failed || !strings.Contains(message, "taskRevision") {
			t.Fatal(message)
		}
		args["taskRevision"] = strings.Repeat("0", 64)
		if _, message, failed := callTool(t, s, "update_branch", args); !failed || !strings.Contains(message, "changed") {
			t.Fatal(message)
		}
		args["taskRevision"] = revision
		if _, message, failed := callTool(t, s, "update_branch", args); failed {
			t.Fatal(message)
		}
		sent := fake.sent("POST", "")
		if len(sent) != before+1 || sent[before].Body["taskRevision"] != revision || sent[before].Body["action"] != action {
			t.Fatalf("unexpected branch actions: %v", sent)
		}
	}
}

func TestGenericTaskConflictDoesNotRepeatDecisions(t *testing.T) {
	for _, name := range []string{"approve_plan", "accept_task", "resolve_blocker", "delete_task", "edit_task"} {
		t.Run(name, func(t *testing.T) {
			task := map[string]any{"id": idA, "taskRevision": strings.Repeat("1", 64), "status": "awaiting_final"}
			args := map[string]any{"taskId": idA}
			switch name {
			case "approve_plan":
				task["status"] = "awaiting_plan"
				task["attempts"] = []any{map[string]any{"id": "current", "status": "complete", "stage": "plan", "handoff": map[string]any{"verdict": "complete", "recommendedOptionId": "a", "options": []any{map[string]any{"id": "a", "title": "A"}}}}}
			case "resolve_blocker":
				task["status"] = "blocked"
				task["blockerDecision"] = map[string]any{"id": "current"}
				args["resolution"] = "pause"
			case "edit_task":
				args["changes"] = map[string]any{"title": "New title"}
			}
			fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
				if r.Method == "GET" {
					return 200, task
				}
				return 409, map[string]string{"error": "task changed since it was inspected"}
			})
			if _, message, failed := callTool(t, s, name, args); !failed || !strings.Contains(message, "task changed since") || len(fake.sent("GET", "/api/tasks/")) != 1 {
				t.Fatalf("expected a single unpinned attempt: %s", message)
			}
		})
	}
}

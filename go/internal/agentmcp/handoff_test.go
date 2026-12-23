package agentmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestQueueOverlapAlwaysIdentifiesVisibleTasks(t *testing.T) {
	tasks := []any{}
	for i := 0; i < 10; i++ {
		tasks = append(tasks, map[string]any{
			"id":     fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			"status": "running", "repository": map[string]any{"id": "lib"},
			"ticket": "ONE", "taskRevision": strings.Repeat("1", 64),
		})
	}
	_, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) { return 200, tasks })
	value, msg, failed := callTool(t, s, "work_queue", map[string]any{"offset": 7.0, "limit": 2.0})
	if failed {
		t.Fatal(msg)
	}
	out := object(value)
	if len(array(out["overlaps"])) != 2 {
		t.Fatalf("missing groups: %v", out)
	}
	for _, group := range array(out["overlaps"]) {
		ids := array(object(group)["taskIds"])
		if len(ids) > 6 || object(group)["count"] != 10.0 {
			t.Fatalf("bad sample: %v", group)
		}
		for _, card := range array(out["tasks"]) {
			found := false
			for _, id := range ids {
				if id == object(card)["id"] {
					found = true
				}
			}
			if !found {
				t.Fatalf("overlap sample excludes visible member: %v", group)
			}
		}
	}
}

func TestTwoClientsHandoffAfterDirectionAndMemoryChange(t *testing.T) {
	revision := strings.Repeat("1", 64)
	task := map[string]any{"id": idA, "title": "Profiles", "status": "awaiting_plan", "taskRevision": revision}
	rows := []any{}
	for i := 0; i < 9; i++ {
		rows = append(rows, map[string]any{"id": fmt.Sprint(i), "status": "active", "revision": 1, "approvedRevision": 1, "scope": "global", "content": "Example"})
	}
	_, first := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch r.URL.Path {
		case "/api/tasks":
			return 200, []any{task}
		case "/api/tasks/" + idA:
			return 200, task
		case "/api/tasks/" + idA + "/brief":
			return 200, map[string]any{"taskRevision": task["taskRevision"]}
		case "/api/tasks/" + idA + "/memories":
			return 200, map[string]any{"taskRevision": task["taskRevision"], "entries": rows, "omitted": 0}
		case "/api/tasks/" + idA + "/message":
			task["messages"] = []any{map[string]any{"text": body["message"], "delivery": "pending"}}
			task["taskRevision"] = strings.Repeat("2", 64)
			return 200, task
		}
		return 404, map[string]string{"error": "unexpected endpoint"}
	})
	client, err := NewClient(first.Client.base, nil)
	if err != nil {
		t.Fatal(err)
	}
	second := NewServer(client)
	value, msg, failed := callTool(t, first, "work_queue", map[string]any{})
	if failed {
		t.Fatal(msg)
	}
	card := object(array(object(value)["tasks"])[0])
	if card["taskRevision"] != revision {
		t.Errorf("missing task revision in queue: %v", card)
	}
	value, msg, failed = callTool(t, first, "task_brief", map[string]any{"taskId": idA})
	if failed {
		t.Fatal(msg)
	}
	page := object(value)
	continuation := map[string]any{"taskId": idA, "memoryOffset": page["nextMemoryOffset"], "memoryRevision": page["memoryRevision"]}
	if _, msg, failed = callTool(t, second, "task_brief", continuation); failed {
		t.Fatalf("unchanged continuation: %s", msg)
	}
	// An edit to the library changes ordering without touching the task.
	rows[0], rows[8] = rows[8], rows[0]
	if _, msg, failed = callTool(t, second, "task_brief", continuation); !failed || !strings.Contains(msg, "changed") {
		t.Fatalf("reordered memory pages mixed: %s", msg)
	}
	if _, msg, failed = callTool(t, first, "send_direction", map[string]any{"taskId": idA, "message": "Revise the approach."}); failed {
		t.Fatal(msg)
	}
	if _, msg, failed = callTool(t, second, "task_brief", map[string]any{"taskId": idA, "taskRevision": revision}); !failed || !strings.Contains(msg, "changed") {
		t.Fatalf("accepted stale handoff: %s", msg)
	}
	value, msg, failed = callTool(t, second, "task_brief", map[string]any{"taskId": idA})
	if failed || object(value)["pendingDirectionCount"] != 1.0 || object(value)["taskRevision"] == revision {
		t.Fatalf("lost direction: %s", msg)
	}
}

func TestFollowupHandoffDoesNotOfferPublicationWhileBusy(t *testing.T) {
	for _, state := range []string{"queued", "running", "complete"} {
		task := map[string]any{
			"id": idA, "status": "completed",
			"currentRun":   map[string]any{"id": "follow", "stage": "followup", "status": state},
			"deliveryRuns": []any{map[string]any{"id": "follow", "stage": "followup", "request": "Check the new intent", "status": state, "handoff": map[string]any{"summary": "Follow-up result", "details": "excluded"}}},
		}
		brief := resumeBrief(task)
		raw, _ := json.Marshal(brief)
		if !strings.Contains(string(raw), "Check the new intent") || strings.Contains(string(raw), "excluded") {
			t.Errorf("%s: missing follow-up or extra private details", state)
		}
		if state != "complete" && strings.Contains(string(raw), "publish_pull_request") {
			t.Errorf("%s: offered publication during follow-up", state)
		}
		if state == "complete" && !strings.Contains(string(raw), "Follow-up result") {
			t.Error("lost follow-up result")
		}
	}
}

package agentmcp

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// Exercise a complete handoff through the HTTP API. The MCP client may only
// suggest a memory. A separate request models the person reviewing it in the UI.
func TestLiveQueueAndScopedMemoryHandoff(t *testing.T) {
	s := liveRelay(t)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		value, message, failed := callTool(t, s, name, args)
		if failed {
			t.Fatalf("%s: %s", name, message)
		}
		return object(value)
	}
	human := func(method, path string, body map[string]any) map[string]any {
		t.Helper()
		result, err := s.Client.Call(context.Background(), method, path, body, nil)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return object(result)
	}
	checkBrief := func(id string, want ...string) map[string]any {
		t.Helper()
		brief := call("task_brief", map[string]any{"taskId": id})
		var contents []string
		for _, row := range array(brief["memory"]) {
			contents = append(contents, text(object(row)["content"]))
		}
		if brief["id"] != id || brief["memoryCount"] != float64(len(want)) || !reflect.DeepEqual(contents, want) {
			t.Fatalf("memory for %s: got %q, want %q", id, contents, want)
		}
		return brief
	}

	// Simulated work exercises real scheduling and decision gates without
	// launching providers or touching any repository.
	var demos []string
	for _, title := range []string{"Check reproduction", "Review reproduction"} {
		task := call("create_task", map[string]any{"title": title, "demo": true, "ticket": "BUG-12", "allowDuplicate": true})
		id := text(task["id"])
		demos = append(demos, id)
		call("start_task", map[string]any{"taskId": id})
	}
	for _, id := range demos {
		call("wait_for_task", map[string]any{"taskId": id, "timeoutSeconds": 20.0})
	}
	call("set_board_lane", map[string]any{"taskId": demos[0], "lane": "done"})
	queue := call("work_queue", map[string]any{"repositoryId": "demo", "limit": 1.0})
	if object(queue["counts"])["decision"] != 2.0 || queue["nextOffset"] != 1.0 {
		t.Fatalf("overridden task disappeared from queue: %v", queue)
	}
	overlap := map[string]any{}
	for _, item := range array(queue["overlaps"]) {
		group := object(item)
		overlap[text(group["shared"])] = group["count"]
	}
	if overlap["ticket"] != 2.0 || overlap["repository"] != 2.0 {
		t.Fatalf("missing queue overlap: %v", overlap)
	}
	plan := checkBrief(demos[0])
	if object(plan["decision"])["kind"] != "plan" || len(array(plan["latestHandoffs"])) == 0 {
		t.Fatalf("brief lost the plan: %v", plan)
	}

	// Real drafts exercise configured repository IDs, including a secondary
	// repository in a cross-project task. No real task is started.
	call("update_config", map[string]any{"changes": map[string]any{"repositories": []any{
		map[string]any{"id": "api", "name": "API", "path": t.TempDir()},
		map[string]any{"id": "web", "name": "Web", "path": t.TempDir()},
	}}})
	api := text(call("create_task", map[string]any{"title": "API tests", "repositoryId": "api"})["id"])
	web := text(call("create_task", map[string]any{"title": "Web tests", "repositoryId": "web"})["id"])
	both := text(call("create_task", map[string]any{"title": "Contract tests", "repositoryIds": []any{"web", "api"}, "preset": "cross-repo"})["id"])
	human("POST", "/api/memories", map[string]any{"title": "Defaults", "content": "Use small fixtures."})
	human("POST", "/api/memories", map[string]any{"title": "Old", "content": "Expired.", "expiresAt": "2001-01-01T00:00:00Z"})
	human("POST", "/api/memories", map[string]any{"title": "Contract", "content": "Assert response types.", "scope": "task", "targetId": both})
	proposal := call("propose_memory", map[string]any{"scope": "project", "targetId": "api", "title": "Schema", "content": "Check the schema.", "evidence": "Project guide"})
	if proposal["status"] != "proposed" {
		t.Fatalf("unexpected proposal: %v", proposal)
	}
	checkBrief(api, "Use small fixtures.")
	checkBrief(both, "Assert response types.", "Use small fixtures.")
	path := "/api/memories/" + text(proposal["id"])
	approved := human("PATCH", path, map[string]any{"status": "active", "revision": proposal["revision"]})
	checkBrief(api, "Check the schema.", "Use small fixtures.")
	checkBrief(web, "Use small fixtures.")
	checkBrief(both, "Assert response types.", "Check the schema.", "Use small fixtures.")
	checkBrief(demos[0], "Use small fixtures.")

	disabled := human("PATCH", path, map[string]any{"status": "disabled", "revision": approved["revision"]})
	_, err := s.Client.Call(context.Background(), "PATCH", path, map[string]any{"status": "active", "revision": approved["revision"]}, nil)
	var conflict *APIError
	if !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatalf("stale reactivation should have conflicted: %v", err)
	}
	checkBrief(both, "Assert response types.", "Use small fixtures.")
	human("DELETE", path, map[string]any{"revision": disabled["revision"]})
	checkBrief(api, "Use small fixtures.")
}

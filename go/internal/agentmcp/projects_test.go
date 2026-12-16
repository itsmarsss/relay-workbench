package agentmcp

import (
	"context"
	"strings"
	"testing"

	"relay.local/relay/internal/projects"
)

func TestProjectHandoffAndQueue(t *testing.T) {
	s := liveRelay(t)
	must := func(name string, args map[string]any) map[string]any {
		t.Helper()
		value, summary, failed := callTool(t, s, name, args)
		if failed {
			t.Fatalf("%s: %s", name, summary)
		}
		return object(value)
	}
	refuse := func(name string, args map[string]any) {
		t.Helper()
		if _, _, failed := callTool(t, s, name, args); !failed {
			t.Fatalf("%s unexpectedly succeeded", name)
		}
	}
	api := func(method, path string, body map[string]any) any {
		t.Helper()
		value, err := s.Client.Call(context.Background(), method, path, body, nil)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	const path = "/api/projects"
	project := object(api("POST", path, map[string]any{"name": "Release", "teams": []string{"Design"}, "notes": "Read the checklist"}))
	id := text(project["id"])
	result := must("list_projects", map[string]any{"query": "design"})
	found := array(result["projects"])
	if len(found) != 1 || object(found[0])["notes"] != nil || object(found[0])["id"] != id {
		t.Fatalf("project discovery: %v", result)
	}
	create := map[string]any{"title": "Demo", "demo": true, "projectId": id}
	refuse("create_task", create)
	create["projectRevision"] = project["revision"]
	taskID := text(must("create_task", create)["id"])
	refuse("create_task", create)
	if board := must("board", map[string]any{}); board["tasks"] != 1.0 {
		t.Fatalf("extra task after stale create: %v", board)
	}
	args := map[string]any{"taskId": taskID, "projectId": id}
	initial := must("task_brief", args)
	linked := array(initial["projects"])
	if len(linked) != 1 || object(linked[0])["notes"] != project["notes"] || object(linked[0])["tasks"] != nil {
		t.Fatalf("initial context: %v", initial)
	}
	latest := object(array(api("GET", path, nil))[0])
	delete(latest, "id")
	latest["notes"] = "Check the release"
	object(array(latest["tasks"])[0])["assignee"] = "Riley"
	updated := object(api("PATCH", path+"/"+id, latest))
	refuse("task_brief", map[string]any{"taskId": taskID, "memoryRevision": initial["memoryRevision"]})
	after := must("task_brief", args)
	if after["taskRevision"] != initial["taskRevision"] || after["memoryRevision"] == initial["memoryRevision"] || object(array(after["projects"])[0])["assignee"] != "Riley" {
		t.Fatalf("project-only change not reflected in brief: %v", after)
	}
	must("start_task", map[string]any{"taskId": taskID})
	must("wait_for_task", map[string]any{"taskId": taskID, "timeoutSeconds": 20.0})
	queue := must("work_queue", map[string]any{"projectId": id})
	cards := array(queue["tasks"])
	if len(cards) != 1 || object(cards[0])["id"] != taskID || object(cards[0])["assignee"] != "Riley" || object(queue["project"])["revision"] != updated["revision"] {
		t.Fatalf("project queue: %v", queue)
	}
	delete(updated, "id")
	updated["archived"] = true
	archived := object(api("PATCH", path+"/"+id, updated))
	create["projectRevision"] = archived["revision"]
	refuse("create_task", create)
	refuse("task_brief", args)
	refuse("work_queue", map[string]any{"projectId": id})
	if list := must("list_projects", map[string]any{}); list["total"] != 0.0 {
		t.Fatalf("archived project visible: %v", list)
	}
	if list := must("list_projects", map[string]any{"includeArchived": true}); list["total"] != 1.0 {
		t.Fatalf("archived project missing: %v", list)
	}
}

func TestProjectBriefRejectsMalformedContext(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, change := range []map[string]any{
		{"archived": true}, {"people": []any{map[string]any{"unrelated": true}}},
		{"notes": strings.Repeat("a", projects.ContextBudget)},
		{"id": "invalid"}, {"revision": 0},
	} {
		row := map[string]any{"id": id, "revision": 1, "name": "P"}
		for key, value := range change {
			row[key] = value
		}
		if _, err := briefProjects(map[string]any{"projects": []any{row}}, ""); err == nil {
			t.Fatal("accepted malformed project context")
		}
	}
}

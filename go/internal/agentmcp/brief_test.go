package agentmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestTaskBriefResumesOnlyScopedApprovedContext(t *testing.T) {
	content := strings.Repeat("a", 7000) + " except in tests"
	task := map[string]any{
		"id": idC, "taskRevision": strings.Repeat("c", 64), "status": "awaiting_final", "stage": "review",
		"description": strings.Repeat("z", 20000), "chosenApproach": map[string]any{"id": "focused", "title": "Focused repair"},
		"repositories": []any{
			map[string]any{"repository": map[string]any{"id": "client", "path": "excluded-fixture-private"}},
			map[string]any{"repository": map[string]any{"id": "docs", "instructions": "excluded-fixture-private"}},
		},
		"attempts": []any{
			map[string]any{"id": "check", "stage": "verify", "handoff": map[string]any{"summary": "Checks passed."}},
			map[string]any{"id": "review", "stage": "review", "handoff": map[string]any{"summary": "Reviewed.", "transcript": "excluded-fixture-private"}},
			map[string]any{"id": "incomplete"},
		},
		"messages":       []any{map[string]any{"text": "Recheck the edge cases.", "delivery": "pending"}},
		"reviewComments": []any{map[string]any{"status": "open"}},
		"memorySnapshot": []any{"excluded-fixture-private"},
	}
	rows := []any{
		map[string]any{"scope": "task", "targetId": idC, "status": "active", "revision": 2, "approvedRevision": 2, "content": content, "source": map[string]any{"secret": "excluded-fixture-private"}},
		map[string]any{"scope": "project", "targetId": "docs", "status": "active", "revision": 1, "approvedRevision": 1, "content": content},
		map[string]any{"scope": "global", "status": "active", "revision": 1, "approvedRevision": 1, "content": "Keep examples small."},
	}
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch r.URL.Path {
		case "/api/tasks":
			return 200, summaries
		case "/api/tasks/" + idC:
			return 200, task
		case "/api/tasks/" + idC + "/brief":
			return 200, map[string]any{"taskRevision": task["taskRevision"], "state": "Checks passed.", "directions": []any{map[string]any{"number": 1, "state": "queued"}}}
		case "/api/tasks/" + idC + "/memories":
			return 200, map[string]any{"entries": rows, "taskRevision": task["taskRevision"], "omitted": 2}
		}
		return 404, map[string]any{"error": "unexpected endpoint"}
	})
	value, message, failed := callTool(t, s, "task_brief", map[string]any{"taskId": short(idC)})
	out := object(value)
	if failed || out["taskRevision"] != task["taskRevision"] || object(out["decision"])["kind"] != "final" || out["openReviewComments"] != 1.0 || out["pendingDirectionCount"] != 1.0 {
		t.Fatalf("missing gate state: %s", message)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "excluded-fixture-private") || strings.Contains(string(raw), "accept_task") || len(raw) > 16000 {
		t.Fatal("unexpected fields, premature actions or unbounded response")
	}
	page := object(out["brief"])
	if page["state"] != "Checks passed." || len(array(page["directions"])) != 1 || page["taskRevision"] != nil || out["recentDirection"] != nil {
		t.Fatalf("missing brief or repeated direction: %v", page)
	}
	latest := array(out["latestHandoffs"])
	if len(latest) != 2 || object(latest[0])["summary"] != "Reviewed." || object(out["chosenApproach"])["id"] != "focused" {
		t.Fatal("missing recent handoffs or approved approach")
	}
	memories := array(out["memory"])
	if out["omittedMemories"] != 2.0 || len(memories) != 1 || object(memories[0])["content"] != content || out["nextMemoryOffset"] != 1.0 || out["memoryCount"] != 3.0 {
		t.Fatal("memory split or missing")
	}
	value, message, failed = callTool(t, s, "task_brief", map[string]any{"taskId": idC, "memoryOffset": 1.0, "memoryRevision": out["memoryRevision"]})
	rest := array(object(value)["memory"])
	if failed || len(rest) != 2 || object(rest[0])["targetId"] != "docs" || object(rest[1])["scope"] != "global" || object(value)["nextMemoryOffset"] != nil {
		t.Fatalf("bad memory continuation: %s", message)
	}
	if len(fake.sent("GET", "/api/memories")) != 0 || len(fake.sent("POST", "")) != 0 {
		t.Fatal("brief read the entire library or mutated state")
	}
}

func TestTaskBriefRejectsInvalidSnapshots(t *testing.T) {
	for _, change := range []map[string]any{
		{"scope": "project", "targetId": "other"}, {"targetId": idA}, {"revision": 2.0},
		{"status": "proposed"}, {"expiresAt": "2000-01-01T00:00:00Z"}, {"expiresAt": "invalid"},
	} {
		row := map[string]any{"scope": "task", "targetId": idC, "status": "active", "revision": 1.0, "approvedRevision": 1.0, "content": "never show this"}
		for key, value := range change {
			row[key] = value
		}
		out := map[string]any{}
		if err := addMemoryPage(out, []any{row}, 0, idC, []string{"docs"}); err == nil || out["memory"] != nil {
			t.Fatalf("accepted invalid snapshot: %v", change)
		}
	}
	if err := addMemoryPage(map[string]any{}, nil, 5, idC, nil); err == nil {
		t.Fatal("accepted missing page")
	}
}

func TestMemoryProposalsViaRealAPI(t *testing.T) {
	s := liveRelay(t)
	draft, message, failed := callTool(t, s, "create_task", map[string]any{"title": "Check docs", "demo": true})
	if failed {
		t.Fatal(message)
	}
	id := text(object(draft)["id"])
	args := map[string]any{"title": "Examples", "content": "Use compact examples.", "scope": "task", "targetId": short(id)}
	result, message, failed := callTool(t, s, "propose_memory", args)
	if failed || object(result)["targetId"] != id || object(result)["status"] != "proposed" {
		t.Fatalf("proposal: %s %v", message, result)
	}
	args["status"] = "active"
	if _, _, failed := callTool(t, s, "propose_memory", args); !failed {
		t.Fatal("accepted activation")
	}
	delete(args, "status")
	for _, change := range []struct{ scope, target string }{{"global", id}, {"task", ""}, {"project", ""}, {"project", "missing"}} {
		args["scope"], args["targetId"] = change.scope, change.target
		if _, _, failed := callTool(t, s, "propose_memory", args); !failed {
			t.Fatalf("invalid target accepted: %+v", change)
		}
	}
}

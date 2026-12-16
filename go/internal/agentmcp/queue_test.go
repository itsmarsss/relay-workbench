package agentmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWorkQueueSeesOffPageWorkAndRealGates(t *testing.T) {
	repo := func(id string) map[string]any {
		return map[string]any{"repository": map[string]any{"id": id, "instructions": "unrelated"}, "workspaceRoot": "hidden-path", "branch": "topic"}
	}
	tasks := []any{
		map[string]any{"id": idA, "status": "completed", "currentRun": map[string]any{"stage": "publish", "status": "running", "harness": "codex", "details": "unrelated"}, "repositories": []any{repo("docs")}, "ticket": "T-1"},
		map[string]any{"id": idB, "status": "queued", "stage": "plan", "waitingFor": map[string]any{"reason": "an agent slot"}, "repositories": []any{repo("client"), repo("docs")}, "ticket": "T-1"},
		map[string]any{"id": idC, "status": "awaiting_plan", "statusOverride": map[string]any{"lane": "done"}, "repository": map[string]any{"id": "docs"}},
		map[string]any{"id": "00000000", "status": "draft", "statusOverride": map[string]any{"lane": "attention"}, "repository": map[string]any{"id": "docs"}},
		map[string]any{"id": "11111111", "status": "running", "title": "unrelated", "repository": map[string]any{"id": "other"}},
		map[string]any{"id": "22222222", "status": "completed", "repository": map[string]any{"id": "docs"}},
	}
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch r.URL.Path {
		case "/api/tasks":
			return 200, tasks
		case "/api/health":
			return 200, map[string]any{"running": 2, "queued": 1}
		}
		return 404, map[string]any{}
	})
	args := map[string]any{"repositoryId": "docs", "limit": 1.0}
	value, message, failed := callTool(t, s, "work_queue", args)
	out := object(value)
	counts := object(out["counts"])
	cards := array(out["tasks"])
	if failed || out["total"] != 3.0 || counts["decision"] != 1.0 || counts["running"] != 1.0 || counts["queued"] != 1.0 || len(cards) != 1 || out["nextOffset"] != 1.0 {
		t.Fatalf("queue: %s %v", message, out)
	}
	if object(cards[0])["id"] != idB || object(object(cards[0])["waitingFor"])["reason"] != "an agent slot" {
		t.Fatal("missing live wait reason")
	}
	matches := map[string]any{}
	for _, item := range array(out["overlaps"]) {
		group := object(item)
		matches[text(group["shared"])] = group["count"]
	}
	if matches["repository"] != 3.0 || matches["checkout"] != 2.0 || matches["branch"] != 2.0 || matches["ticket"] != 2.0 {
		t.Fatalf("missing off-page overlaps: %v", matches)
	}
	raw, _ := json.Marshal(out)
	for _, private := range []string{"unrelated", "client", "hidden-path"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("unexpected context %s", private)
		}
	}
	args["offset"] = 1.0
	value, _, failed = callTool(t, s, "work_queue", args)
	cards = array(object(value)["tasks"])
	if failed || len(cards) != 1 || object(object(cards[0])["agent"])["stage"] != "publish" {
		t.Fatal("lost running publication")
	}
	args["offset"] = 100.0
	value, _, failed = callTool(t, s, "work_queue", args)
	if failed || len(array(object(value)["tasks"])) != 0 || object(value)["nextOffset"] != nil {
		t.Fatal("bad past-end cursor")
	}
	value, _, failed = callTool(t, s, "board", map[string]any{})
	waiting := array(object(value)["needsAttention"])
	if failed || object(value)["queued"] != 1.0 || len(waiting) != 1 || object(waiting[0])["status"] != "awaiting_plan" {
		t.Fatal("manual lane placement changed the decisions list")
	}
	if len(fake.sent("POST", "")) != 0 {
		t.Fatal("queue report mutated state")
	}
}

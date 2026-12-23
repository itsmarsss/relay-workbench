package agentmcp

import (
	"net/http"
	"testing"
)

func TestCatchUpIsReadOnlyAndBounded(t *testing.T) {
	item := func(id string) any {
		return map[string]any{"taskId": id, "title": "T", "moreChanges": []any{map[string]any{"text": "older"}}}
	}
	fake, s := newFake(t, func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"at": "2026-01-01T00:00:00.000Z", "groups": []any{
			map[string]any{"id": "needsYou", "items": []any{item(idA), item(idB)}}, map[string]any{"id": "changed", "items": []any{item(idC)}},
			map[string]any{"id": "working", "items": []any{}}, map[string]any{"id": "quiet", "items": []any{}},
		}}
	})
	value, summary, failed := callTool(t, s, "catch_up", map[string]any{"group": "needsYou", "limit": 1.0})
	groups := array(object(value)["groups"])
	if failed || summary != "2 need the person, 1 changed, 0 being worked on, 0 look stuck." || len(groups) != 1 {
		t.Fatalf("%s: %v", summary, value)
	}
	group := object(groups[0])
	tasks := array(group["tasks"])
	if len(tasks) != 1 || group["omitted"] != 1.0 || object(tasks[0])["moreChanges"] != nil {
		t.Fatalf("group: %v", group)
	}
	if len(fake.sent("POST", "/")) != 0 {
		t.Fatal("reading marked something as seen")
	}
	for _, tool := range definitions() {
		if tool.Name == "catch_up" && !tool.ReadOnly {
			t.Fatal("catch_up must be read-only")
		}
	}
}

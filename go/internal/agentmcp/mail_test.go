package agentmcp

import (
	"context"
	"testing"
)

func TestTaskAgentCoordination(t *testing.T) {
	owner := liveRelay(t)
	call := func(s *Server, name string, args map[string]any) map[string]any {
		t.Helper()
		v, summary, failed := callTool(t, s, name, args)
		if failed {
			t.Fatalf("%s: %s", name, summary)
		}
		return object(v)
	}
	api := func(method, path string, body map[string]any) any {
		t.Helper()
		value, err := owner.Client.Call(context.Background(), method, path, body, nil)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	const path = "/api/projects"
	project := object(api("POST", path, map[string]any{"name": "Release"}))
	id := text(project["id"])
	makeTask := func(title string, linked bool) string {
		args := map[string]any{"title": title, "demo": true}
		if linked {
			args["projectId"] = id
			args["projectRevision"] = object(array(api("GET", path, nil))[0])["revision"]
		}
		return text(call(owner, "create_task", args)["id"])
	}
	first, second, other := makeTask("First", true), makeTask("Second", true), makeTask("Other", false)
	agent := func(id string) *Server {
		s := NewServer(owner.Client)
		if err := s.scopeToTask("task:" + id); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := agent(first), agent(second)
	deny := func(name string, args map[string]any) {
		t.Helper()
		if _, _, failed := callTool(t, a, name, args); !failed {
			t.Fatalf("unexpected success: %s", name)
		}
	}
	if len(a.tools) != 11 {
		t.Fatalf("unexpected task tool surface: %d", len(a.tools))
	}
	deny("start_task", map[string]any{"taskId": first})
	deny("task_brief", map[string]any{"taskId": other})
	call(a, "task_brief", map[string]any{"taskId": first})
	if result := call(a, "agent_directory", map[string]any{}); result["total"] != 4.0 {
		t.Fatalf("directory: %v", result)
	}
	send := func(target string) map[string]any {
		return map[string]any{"message": "Check the launch", "target": target}
	}
	deny("message_agent", send("task:"+other))
	for _, target := range []string{"relay", "project:" + id, "task:" + second} {
		call(a, "message_agent", send(target))
	}
	for _, s := range []*Server{owner, b} {
		received := array(call(s, "agent_inbox", map[string]any{})["messages"])
		if len(received) != 1 || object(received[0])["from"] != "task:"+first {
			t.Fatalf("inbox: %v", received)
		}
	}
	written := call(a, "update_brief", map[string]any{"state": "Launch blocked on a flag.", "ruledOut": []any{map[string]any{"text": "Cache", "why": "Misses were normal"}}})
	if written["state"] != "Launch blocked on a flag." {
		t.Fatalf("brief: %v", written)
	}
	seen := object(call(owner, "task_brief", map[string]any{"taskId": first})["brief"])
	if seen["state"] != "Launch blocked on a flag." || len(array(seen["ruledOut"])) != 1 {
		t.Fatalf("brief not shared: %v", seen)
	}
	if untouched := object(call(owner, "task_brief", map[string]any{"taskId": second})["brief"]); untouched["state"] == "Launch blocked on a flag." {
		t.Fatal("brief written to another task")
	}
	deny("update_brief", map[string]any{"taskId": second, "state": "x"})
	deny("read_run", map[string]any{"runId": "missing"})
	call(owner, "send_direction", map[string]any{"taskId": second, "message": "Keep the old API.", "standing": true})
	directions := array(object(call(owner, "task_brief", map[string]any{"taskId": second})["brief"])["directions"])
	if len(directions) != 1 || object(directions[0])["standing"] != true || object(directions[0])["state"] != "queued" {
		t.Fatalf("direction: %v", directions)
	}
	call(owner, "end_direction", map[string]any{"taskId": second, "directionId": object(directions[0])["id"]})
	directions = array(object(call(owner, "task_brief", map[string]any{"taskId": second})["brief"])["directions"])
	if len(directions) != 1 || object(directions[0])["state"] != "ended" {
		t.Fatalf("direction not ended: %v", directions)
	}
	empty := call(a, "read_notebook", map[string]any{})
	update := map[string]any{"markdown": "# Launch", "links": []any{"https://example.invalid/review"}, "revision": empty["revision"]}
	call(a, "update_notebook", update)
	deny("update_notebook", update)
	if call(a, "read_notebook", map[string]any{})["markdown"] != "# Launch" || call(b, "read_notebook", map[string]any{})["markdown"] != "" {
		t.Fatal("wrong notebook scope")
	}
	changed := object(array(api("GET", path, nil))[0])
	delete(changed, "id")
	changed["archived"] = true
	api("PATCH", path+"/"+id, changed)
	deny("message_agent", send("task:"+second))
	deny("message_agent", send("project:"+id))
	call(a, "message_agent", send("relay"))
}

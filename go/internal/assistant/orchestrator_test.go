//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/agentmail"
	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
)

const (
	linkedID = "550e8400-e29b-41d4-a716-446655440000"
	otherID  = "550e8400-e29b-41d4-a716-446655440001"
)

func fixtureOrchestrator(t *testing.T) (*Service, *store.Store, Chat, projects.Project) {
	t.Helper()
	s, db, _ := fixture(t)
	for id, title := range map[string]string{linkedID: "In scope", otherID: "Other private task"} {
		raw := json.RawMessage(`{"id":"` + id + `","title":"` + title + `","status":"running","stage":"verify","attempts":[{"finishedAt":"2026-01-01","handoff":{"summary":"old output","transcript":"private transcript"}}],"deliveryRuns":[{"finishedAt":"2026-01-02","handoff":{"summary":"latest handoff"}}]}`)
		if err := db.Save(raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	p, err := projects.Save(db, "", map[string]any{"name": "Project A", "notes": "Use fixtures", "tasks": []any{map[string]any{"taskId": linkedID, "assignee": "Riley"}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.openOrchestrator(map[string]any{"projectId": p.ID})
	if err != nil {
		t.Fatal(err)
	}
	return s, db, c, p
}
func updateProject(t *testing.T, db *store.Store, p projects.Project) projects.Project {
	t.Helper()
	data, _ := json.Marshal(p)
	var body map[string]any
	json.Unmarshal(data, &body)
	delete(body, "id")
	saved, err := projects.Save(db, p.ID, body)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}
func TestOrchestratorScopeAndMessaging(t *testing.T) {
	s, db, chat, p := fixtureOrchestrator(t)
	ctx := context.Background()
	_, err := projects.Save(db, "", map[string]any{"name": "Other private project", "notes": "Unrelated notes", "tasks": []any{map[string]any{"taskId": linkedID, "assignee": "Other assignee"}}})
	if err != nil {
		t.Fatal(err)
	}
	input := Message{Mentions: []string{linkedID}}
	raw, err := s.context(chat, input)
	if err != nil || strings.Contains(string(raw), "Unrelated notes") || strings.Contains(string(raw), "configuration") {
		t.Fatalf("unrelated context: %s %v", raw, err)
	}
	if _, err := s.context(chat, Message{Mentions: []string{otherID}}); err == nil {
		t.Fatal("accepted outside mention")
	}
	if _, err := s.Send(chat.ID, map[string]any{"question": "Hi", "mentions": []any{otherID}, "revision": float64(chat.Revision)}); err == nil {
		t.Fatal("sent outside mention")
	}
	for _, test := range []struct {
		name string
		body map[string]any
	}{
		{"read_configuration", nil}, {"read_storage", nil}, {"get_task", map[string]any{"taskId": otherID}},
		{"message_agent", map[string]any{"target": "task:" + otherID, "message": "hello"}},
		{"message_agent", map[string]any{"target": "project:" + p.ID, "message": "hello"}},
		{"run_task_action", map[string]any{"taskIds": []any{linkedID, otherID}, "action": "approve_plan"}},
		{"run_task_action", map[string]any{"taskId": otherID, "action": "start"}},
	} {
		if _, err := s.call(ctx, chat, test.name, test.body); err == nil {
			t.Fatalf("accepted out-of-scope %s", test.name)
		}
	}
	listed, err := s.call(ctx, chat, "list_tasks", nil)
	if err != nil || len(array(listed)) != 1 || obj(array(listed)[0])["id"] != linkedID {
		t.Fatalf("wrong task list: %v %v", listed, err)
	}
	relay, err := s.openOrchestrator(nil)
	if err != nil {
		t.Fatal(err)
	}
	mail := func(chat Chat, target string) {
		t.Helper()
		result, err := s.call(ctx, chat, "message_agent", map[string]any{"target": target, "message": "Check the handoff"})
		if err != nil || result.(agentmail.Message).From != agentAddress(chat) {
			t.Fatalf("send: %v %v", result, err)
		}
	}
	for _, check := range []struct {
		scope Chat
		count int
	}{{chat, 0}, {relay, 1}} {
		page, err := s.call(ctx, check.scope, "agent_directory", map[string]any{"query": otherID})
		if err != nil || obj(page)["total"] != check.count {
			t.Fatalf("wrong directory scope: %v %v", page, err)
		}
	}
	mail(relay, agentAddress(chat))
	mail(chat, "task:"+linkedID)
	mail(chat, "relay")
	received, err := s.call(ctx, chat, "agent_inbox", nil)
	if err != nil || len(received.([]agentmail.Message)) != 1 {
		t.Fatalf("inbox: %v %v", received, err)
	}
	ordinary, _ := s.CreateMode("Standard", "", operatorMode)
	if _, err := s.call(ctx, ordinary, "agent_inbox", nil); err == nil {
		t.Fatal("ordinary conversation read the orchestrator's inbox")
	}
	state, err := s.orchestratorState(chat, input)
	data, _ := json.Marshal(state)
	if err != nil || state["address"] != "project:"+p.ID || len(array(state["board"])) != 1 {
		t.Fatalf("state: %s %v", data, err)
	}
	for _, required := range []string{"latest handoff", "Check the handoff", "Use fixtures", "task:" + linkedID, "Riley"} {
		if !strings.Contains(string(data), required) {
			t.Fatalf("missing %q: %s", required, data)
		}
	}
	for _, excluded := range []string{"private transcript", "old output", "Other private", "Other assignee", "Unrelated notes", otherID} {
		if strings.Contains(string(data), excluded) {
			t.Fatalf("leaked %q: %s", excluded, data)
		}
	}
	if s.Active() != 0 || s.Actions.(*actions).calls != 0 {
		t.Fatal("messaging started work")
	}
	if _, err := s.call(ctx, chat, "run_task_action", map[string]any{"action": "message", "taskId": linkedID, "message": "User request"}); err != nil || s.Actions.(*actions).calls != 1 {
		t.Fatalf("direction not routed separately: %v", err)
	}
	p.Tasks = []projects.Link{}
	updateProject(t, db, p)
	if _, err := s.call(ctx, chat, "get_task", map[string]any{"taskId": linkedID}); err == nil {
		t.Fatal("detached task still available")
	}
	if _, err := s.orchestratorState(chat, input); err == nil {
		t.Fatal("accepted detached queued mention")
	}
}

func TestOrchestratorWorkspaceBounds(t *testing.T) {
	s, db, _, p := fixtureOrchestrator(t)
	relay, err := s.openOrchestrator(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 70; i++ {
		raw := fmt.Sprintf(`{"id":"f50e8400-e29b-41d4-a716-%012d","title":"%s","attempts":[{"handoff":{"summary":"%s"}}]}`, i, strings.Repeat("界", 300), strings.Repeat("!", 2048))
		if err := db.Save(json.RawMessage(raw), nil); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.orchestratorState(relay, Message{Mentions: []string{linkedID}})
	data, _ := json.Marshal(state)
	if err != nil || len(data) > 96*1024 || state["omittedTasks"] == 0 || obj(array(state["board"])[0])["id"] != linkedID || !strings.Contains(string(data), "project:"+p.ID) {
		t.Fatalf("workspace state: %d bytes %v", len(data), err)
	}
}

func TestOrchestratorStopsWhenArchived(t *testing.T) {
	s, db, chat, p := fixtureOrchestrator(t)
	script := filepath.Join(t.TempDir(), "fake-operator")
	marker := filepath.Join(t.TempDir(), "current")
	source := "#!/bin/sh\ncat > " + marker + "\nprintf '%s\\n' \"$*\" >> " + marker + "\nwhile :; do sleep 0.1; done\n"
	if err := os.WriteFile(script, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	config := task.ConfigurationService{Store: db}
	value, _ := config.Read()
	obj(obj(value.Value["harnesses"])["claude"])["command"] = script
	if _, err := config.Replace(value.Revision, value.Value); err != nil {
		t.Fatal(err)
	}
	send := func(q string) error {
		_, err := s.Send(chat.ID, map[string]any{"question": q, "revision": float64(chat.Revision)})
		return err
	}
	if err := send("Inspect this project"); err != nil {
		t.Fatal(err)
	}
	if err := send("Then summarize"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(marker)
		data := string(raw)
		if strings.Contains(data, "--strict-mcp-config") {
			if !strings.Contains(data, "--tools ") || !strings.Contains(data, "message_agent") || !strings.Contains(data, agentmail.Rules) || strings.Contains(data, otherID) {
				t.Fatal("operator started without project scope")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("operator did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.Archived = true
	p = updateProject(t, db, p)
	for s.Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("archive left a turn running")
		}
		time.Sleep(20 * time.Millisecond)
	}
	latest, err := s.Get(chat.ID)
	if err != nil || len(latest.Messages) != 2 || latest.Messages[0].Status == "complete" || latest.Messages[1].Status == "complete" {
		t.Fatalf("archive lost history or ran a queued message: %v %v", latest, err)
	}
	if _, err := s.openOrchestrator(map[string]any{"projectId": p.ID}); err == nil {
		t.Fatal("opened archived project")
	}
	chat = latest
	if err := send("new"); err == nil {
		t.Fatal("archived project accepted response")
	}
	if _, err := s.call(context.Background(), chat, "agent_inbox", nil); err == nil {
		t.Fatal("archived project read mail")
	}
	p.Archived = false
	updateProject(t, db, p)
	reopened, err := s.openOrchestrator(map[string]any{"projectId": p.ID})
	if err != nil || reopened.ID != chat.ID || s.Active() != 0 {
		t.Fatal("restoring project did not preserve history or implicitly launched a provider")
	}
}

func TestNotebookToolScopes(t *testing.T) {
	s, _, chat, _ := fixtureOrchestrator(t)
	ctx := context.Background()
	update := map[string]any{"revision": 0.0, "markdown": "Keep the release small", "links": []any{}}
	if _, err := s.call(ctx, chat, "update_notebook", update); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call(ctx, chat, "update_notebook", update); err == nil {
		t.Fatal("stale agent edit accepted")
	}
	state := map[string]any{}
	if err := s.addNotebook(chat, state); err != nil || state["notebook"] == nil || state["notebookAddress"] != agentAddress(chat) {
		t.Fatal("missing scoped notes")
	}
	for _, other := range []string{"relay", "task:" + otherID} {
		if _, err := s.call(ctx, chat, "read_notebook", map[string]any{"address": other}); err == nil {
			t.Fatal("outside notebook read")
		}
	}
	if _, err := s.call(ctx, chat, "read_notebook", map[string]any{"address": "task:" + linkedID}); err != nil {
		t.Fatal(err)
	}
	side, _ := s.Create("Side", linkedID)
	if _, err := s.call(ctx, side, "update_notebook", update); err == nil {
		t.Fatal("Ask chat changed notes")
	}
	if _, err := s.call(ctx, side, "read_notebook", map[string]any{"address": "relay"}); err == nil {
		t.Fatal("task chat read global notebook")
	}
}

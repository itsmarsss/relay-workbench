package agentmcp

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay.local/relay/internal/httpapi"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/workflow"
)

// liveRelay starts Relay's real HTTP API and workflow coordinator on a loopback port, with no
// agent providers enabled, and returns an MCP server connected to it.
func liveRelay(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	configService := task.ConfigurationService{Store: db}
	config, err := configService.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"codex", "claude", "pi"} {
		agent := object(object(config.Value["harnesses"])[provider])
		agent["enabled"], agent["command"] = false, "/does-not-exist"
	}
	if _, err = configService.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	worker, _ := os.Executable()
	coordinator, err := workflow.NewCoordinator(db, worker, []string{"--invalid-worker-must-never-run"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	web := t.TempDir()
	if err = os.WriteFile(filepath.Join(web, "index.html"), []byte("<h1>relay</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := httpapi.NewWithCoordinator(db, port, web, coordinator)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Close()
		coordinator.Close()
		db.Close()
	})
	client, err := NewClient(fmt.Sprintf("http://127.0.0.1:%d", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(client)
}

func TestDrivesATaskThroughRelay(t *testing.T) {
	s := liveRelay(t)
	must := func(name string, args map[string]any) map[string]any {
		t.Helper()
		value, summary, failed := callTool(t, s, name, args)
		if failed {
			t.Fatalf("%s: %s", name, summary)
		}
		return object(value)
	}
	refused := func(name string, args map[string]any, message string) {
		t.Helper()
		if _, text, failed := callTool(t, s, name, args); !failed || !strings.Contains(text, message) {
			t.Fatalf("%s: want %q, got %s", name, message, text)
		}
	}

	// Without a configured repository, a real task needs one; a simulated one does not.
	refused("create_task", map[string]any{"title": "Real"}, "no repositories are configured")
	created := must("create_task", map[string]any{"title": "Demo task", "description": "Show the workflow.", "demo": true, "ticket": "DEMO-1"})
	id := text(created["id"])
	prefix := id[:8]
	if again := must("create_task", map[string]any{"title": "Again", "demo": true, "ticket": "DEMO-1"}); object(again["existingTask"])["id"] != id {
		t.Fatalf("duplicate ticket: %v", again)
	}
	board := must("board", map[string]any{})
	if board["tasks"] != 1.0 || object(array(board["columns"])[0])["lane"] != "backlog" {
		t.Fatalf("board: %v", board)
	}

	// Edit the draft, then start it and wait for the approach gate.
	if edited := must("edit_task", map[string]any{"taskId": prefix, "changes": map[string]any{"title": "Demo task, edited"}}); edited["title"] != "Demo task, edited" {
		t.Fatalf("edit: %v", edited)
	}
	refused("resume_task", map[string]any{"taskId": prefix}, "Relay refused (409 Conflict)")
	must("start_task", map[string]any{"taskId": prefix})
	waited := must("wait_for_task", map[string]any{"taskId": prefix, "timeoutSeconds": 20.0})
	if waited["status"] != "awaiting_plan" {
		t.Fatalf("plan gate: %v", waited)
	}
	decision := object(waited["decision"])
	if decision["kind"] != "plan" || decision["recommendedOptionId"] != "focused" || len(array(decision["options"])) != 2 || text(decision["planAttemptId"]) == "" {
		t.Fatalf("decision: %v", decision)
	}
	attention := array(must("board", map[string]any{})["needsAttention"])
	if len(attention) != 1 || !strings.Contains(text(object(attention[0])["needs"]), "approve_plan") {
		t.Fatalf("attention: %v", attention)
	}
	refused("accept_task", map[string]any{"taskId": prefix}, "not awaiting final approval")
	refused("approve_plan", map[string]any{"taskId": prefix, "taskRevision": strings.Repeat("0", 64)}, "Proposal changed; refresh before approving")

	// Approval, then final acceptance.
	must("approve_plan", map[string]any{"taskId": prefix, "note": "Go ahead."})
	final := must("wait_for_task", map[string]any{"taskId": prefix, "timeoutSeconds": 20.0})
	if final["status"] != "awaiting_final" || object(final["decision"])["kind"] != "final" {
		t.Fatalf("final gate: %v", final)
	}
	accepted := must("accept_task", map[string]any{"taskId": prefix})
	if accepted["status"] != "completed" {
		t.Fatalf("accept: %v", accepted)
	}
	activity := array(must("task_activity", map[string]any{"taskId": prefix, "limit": 50.0})["events"])
	if len(activity) < 3 {
		t.Fatalf("activity: %v", activity)
	}

	// Board placement: park it, order the column, then return it to its automatic column.
	second := text(must("create_task", map[string]any{"title": "Second", "demo": true})["id"])
	must("send_direction", map[string]any{"taskId": second[:8], "message": "Keep the change small."})
	if direction := array(must("get_task", map[string]any{"taskId": second[:8]})["recentDirection"]); len(direction) != 1 {
		t.Fatalf("direction: %v", direction)
	}
	must("set_board_lane", map[string]any{"taskId": prefix, "lane": "backlog"})
	must("order_board_lane", map[string]any{"lane": "backlog", "taskIds": []any{prefix, second[:8]}})
	backlog := array(object(array(must("board", map[string]any{"lane": "backlog"})["columns"])[0])["cards"])
	if len(backlog) != 2 || object(backlog[0])["id"] != prefix || object(backlog[0])["placedByHand"] != true {
		t.Fatalf("ordered backlog: %v", backlog)
	}
	refused("order_board_lane", map[string]any{"lane": "done", "taskIds": []any{prefix}}, "is in backlog, not done")
	must("set_board_lane", map[string]any{"taskId": prefix, "lane": "automatic"})
	if done := must("board", map[string]any{"lane": "done"}); done["tasks"] != 1.0 {
		t.Fatalf("automatic column: %v", done)
	}

	// Configuration and storage through their revision checks.
	if section := must("read_config", map[string]any{"section": "concurrency"}); section["concurrency"] == nil || len(text(section["configRevision"])) != 64 {
		t.Fatalf("config: %v", section)
	}
	if dry := must("update_config", map[string]any{"changes": map[string]any{"concurrency": 2.0}, "dryRun": true}); object(dry["config"])["concurrency"] != 2.0 || dry["saved"] != false {
		t.Fatalf("dry run: %v", dry)
	}
	must("update_config", map[string]any{"changes": map[string]any{"concurrency": 2.0}})
	if after := must("read_config", map[string]any{"section": "concurrency"}); after["concurrency"] != 2.0 {
		t.Fatalf("saved config: %v", after)
	}
	refused("update_config", map[string]any{"changes": map[string]any{"concurrency": 99.0}}, "Relay refused (400")
	refused("update_config", map[string]any{"changes": map[string]any{"concurrency": 3.0}, "configRevision": strings.Repeat("0", 64)}, "Configuration changed; refresh before saving")
	if storage := must("read_storage", map[string]any{}); storage["policy"] == nil {
		t.Fatalf("storage: %v", storage)
	}

	// Deleting needs no active work; the deleted task is gone.
	must("delete_task", map[string]any{"taskId": second[:8]})
	refused("get_task", map[string]any{"taskId": second[:8]}, "no task id starts with")
	refused("get_task", map[string]any{"taskId": second}, "Relay refused (404 Not Found): Task not found")
}

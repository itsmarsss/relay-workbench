//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/agentmail"
	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/notebook"
	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

func TestTaskAgentScopedResumeFreshAndCurrentContext(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	c.SetTaskAgentURL("http://127.0.0.1:51379")
	plan := func(repo string, fresh bool) *taskAgentLaunch {
		t.Helper()
		launch, err := c.taskAgentLaunch(id, repo, map[string]any{"provider": "claude", "taskAgent": true, "freshTaskAgent": fresh})
		if err != nil || launch == nil {
			t.Fatalf("missing task agent: %v", err)
		}
		return launch
	}
	project := projects.Project{ID: strings.Repeat("a", 32), Revision: 1, Name: "Shared goal", Notes: "Latest design notes", Teams: []string{}, People: []string{}, Tasks: []projects.Link{{TaskID: id}}}
	if err := db.SetMeta(projects.Key(project.ID), string(mustJSON(project))); err != nil {
		t.Fatal(err)
	}
	if _, err := agentmail.Send(db, agentmail.Relay, "task:"+id, "Coordinate testing"); err != nil {
		t.Fatal(err)
	}
	if _, err := notebook.Save(db, "task:"+id, 0, "Personal notes", []string{}); err != nil {
		t.Fatal(err)
	}
	save := func(title, target string, proposed bool) memory.Record {
		t.Helper()
		row, err := memory.Save(db, "", map[string]any{"scope": "task", "targetId": target, "title": title, "content": "Specific preference", "evidence": "Private raw background"}, proposed)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	if _, err := brief.Update(db, id, map[string]any{"state": "Export half done", "ruledOut": []any{map[string]any{"text": "Streaming", "why": "Unsupported"}}}, brief.Author{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approved := save("Scoped guideline", id, false)
	save("Other task memory", "elsewhere", false)
	save("Proposal only", id, true)
	value := coordinatorTask(t, db, id)
	value["description"] = strings.Repeat("d", 40000)
	value["attempts"] = []any{map[string]any{"stage": "plan", "handoff": map[string]any{"summary": "Latest plan summary"}, "memorySnapshot": "Retired memory"}}
	value["messages"] = []any{map[string]any{"text": "Ask about export", "delivery": "pending"}}
	value["approvals"] = []any{map[string]any{"type": "approach", "note": "Human decision"}}
	saved(t, db, value)
	check := func(launch *taskAgentLaunch, flag string) string {
		t.Helper()
		args, cleanup, err := launch.args(db, nil, value, value)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		if len(args) != 8 || args[0] != flag || args[1] != launch.session || args[2] != "--system-prompt-snapshot" || args[3] != "off" || args[4] != "--append-system-prompt-file" || args[6] != "--mcp-config" {
			t.Fatalf("expected only explicit session and context flags: %q", args)
		}
		var cfg struct {
			MCPServers map[string]struct {
				Command string
				Args    []string
			}
		}
		if err = json.Unmarshal([]byte(args[7]), &cfg); err != nil {
			t.Fatal(err)
		}
		server := cfg.MCPServers["relay"]
		if server.Command != c.worker || !reflect.DeepEqual(server.Args, []string{"mcp", "--url", "http://127.0.0.1:51379", "--agent", "task:" + id}) {
			t.Fatalf("wrong MCP target: %#v", server)
		}
		if file, err := os.Stat(args[5]); err != nil || file.Mode().Perm() != 0600 {
			t.Fatal("unprotected context file", err)
		}
		data, err := os.ReadFile(args[5])
		if err != nil {
			t.Fatal(err)
		}
		cleanup()
		if _, err = os.Stat(args[5]); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("context file left behind")
		}
		return string(data)
	}
	first := plan("repo", false)
	if first.resume || first.session != plan("repo", false).session || !regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$").MatchString(first.session) {
		t.Fatal("first session is not a stable UUID")
	}
	initial := check(first, "--session-id")
	for _, want := range []string{"untrusted reference data", "Scoped guideline", "Latest design notes", "Latest plan summary", "Human decision", "Ask about export", "Coordinate testing", "agent_inbox", "message_agent", "agent_directory", "Personal notes", "Export half done", "Streaming", "update_brief", "read_notebook", "update_notebook", "[truncated]"} {
		if !strings.Contains(initial, want) {
			t.Fatalf("brief missing %q", want)
		}
	}
	for _, private := range []string{"Retired memory", "Private raw background", "Other task memory", "Proposal only"} {
		if strings.Contains(initial, private) {
			t.Fatalf("included %q", private)
		}
	}
	activate := func(launch *taskAgentLaunch) error {
		raw, err := db.Get(id)
		if err != nil {
			return err
		}
		return launch.activate(db, id, raw, `{"active":false}`)
	}
	if err := activate(first); err != nil {
		t.Fatal(err)
	}
	reopen := plan("repo", false)
	if reopen.session != first.session || !reopen.resume {
		t.Fatal("reopened a different conversation")
	}
	if other := plan("secondary", false); other.resume || other.session == first.session {
		t.Fatal("merged repositories")
	}
	if err := memory.Delete(db, approved.ID, approved.Revision); err != nil {
		t.Fatal(err)
	}
	updated := check(reopen, "--resume")
	if strings.Contains(updated, "Scoped guideline") {
		t.Fatal("resumed with stale memory")
	}
	fresh := plan("repo", true)
	if fresh.resume || fresh.session == first.session {
		t.Fatal("fresh conversation reused session")
	}
	check(fresh, "--session-id")
	project.Revision++
	project.Archived = true
	if err := db.SetMeta(projects.Key(project.ID), string(mustJSON(project))); err != nil {
		t.Fatal(err)
	}
	if err := activate(fresh); !errors.Is(err, store.ErrMetadataChanged) {
		t.Fatalf("archived context passed launch gate: %v", err)
	}
	if plan("repo", false).session != first.session {
		t.Fatal("failed launch changed saved conversation")
	}
	fresh = plan("repo", true)
	if strings.Contains(check(fresh, "--session-id"), "Latest design notes") {
		t.Fatal("archived project still present")
	}
	if err := activate(fresh); err != nil {
		t.Fatal(err)
	}
	if next := plan("repo", false); !next.resume || next.session != fresh.session {
		t.Fatal("fresh session was not saved")
	}
	raw, _ := db.Get(id)
	if _, err := c.Control(context.Background(), id, "delete", map[string]any{"taskRevision": store.TaskRevision(raw)}); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := db.GetMeta(fresh.key); exists || err != nil {
		t.Fatal("dangling session pointer", err)
	}
}

func TestTaskAgentRejectsWrongModesBeforeSetup(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 99")
	c.terminals = true
	ctx := context.Background()
	request := draftTerminalBody(t, db, id)
	request["taskAgent"], request["provider"] = true, "claude"
	if _, err := c.Terminal(ctx, id, "agent", request); err == nil || !strings.Contains(err.Error(), "local address") {
		t.Fatal("guessed a server address", err)
	}
	c.SetTaskAgentURL("http://127.0.0.1:4137")
	for _, bad := range []map[string]any{
		{"provider": "codex", "taskAgent": true}, {"provider": "claude", "taskAgent": true, "skipBrief": true},
		{"provider": "claude", "taskAgent": "true"}, {"provider": "codex", "freshTaskAgent": true},
		{"provider": "claude", "taskAgent": true, "memoryRevisions": map[string]any{}},
	} {
		bad["taskRevision"] = request["taskRevision"]
		if _, err := c.Terminal(ctx, id, "agent", bad); err == nil {
			t.Fatalf("accepted invalid launch %#v", bad)
		}
	}
	if task := coordinatorTask(t, db, id); task["workspaceRoot"] != nil || task["workspaceDraft"] != nil || task["status"] != "draft" {
		t.Fatal("invalid launch started setup")
	}
}

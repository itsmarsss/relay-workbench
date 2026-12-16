package agentmcp

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"relay.local/relay/internal/httpapi"
	"relay.local/relay/internal/store"
)

// Use the actual task list projection. A branch update lives on the repository
// and does not change the last completed workflow run or the task status.
func TestAcceptedTaskUpdatesReachQueueAndBrief(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	api := httptest.NewUnstartedServer(nil)
	defer api.Close()
	handler, err := httpapi.New(db, api.Listener.Addr().(*net.TCPAddr).Port, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api.Config.Handler = handler
	api.Start()
	client, err := NewClient(api.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(client)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		value, message, failed := callTool(t, server, name, args)
		if failed {
			t.Fatalf("%s: %s", name, message)
		}
		raw, _ := json.Marshal(value)
		if strings.Contains(string(raw), "unrelated") {
			t.Fatal("reported private plan or profile fields")
		}
		return object(value)
	}
	profile := map[string]any{"id": "lib", "name": "Library", "instructions": "unrelated"}
	other := map[string]any{"id": "app", "name": "Application"}
	for _, tc := range []struct {
		kind, status, phase, state string
		multi                      bool
	}{
		{"pushUpdate", "queued", "pushing", "queued", false},
		{"pushUpdate", "running", "pushing", "running", true},
		{"branchUpdate", "running", "resolving", "running", false},
		{"branchUpdate", "review", "resolving", "decision", true},
		{"branchUpdate", "complete", "push", "", false},
	} {
		t.Run(tc.kind+"/"+tc.status, func(t *testing.T) {
			entry := map[string]any{"repository": profile}
			task := map[string]any{
				"id": idA, "title": "Contract changes", "status": "completed", "stage": "review",
				"attempts":   []any{map[string]any{"id": "old", "stage": "review", "status": "complete"}},
				"repository": profile, "repositories": []any{entry},
			}
			record := map[string]any{"id": "update", "status": tc.status, "phase": tc.phase, "harness": "codex", "plan": map[string]any{"body": "unrelated"}}
			if tc.multi {
				task["repository"] = other
				task["repositories"] = []any{map[string]any{"repository": other}, entry}
				entry[tc.kind] = record
			} else {
				task[tc.kind] = record
			}
			data, err := json.Marshal(task)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Save(data, nil); err != nil {
				t.Fatal(err)
			}
			queue := call("work_queue", map[string]any{"repositoryId": "lib"})
			brief := call("task_brief", map[string]any{"taskId": idA})
			if tc.state == "" {
				if queue["total"] != 0.0 || brief["updates"] != nil {
					t.Fatalf("finished update retained: %v %v", queue, brief)
				}
				return
			}
			cards := array(queue["tasks"])
			if len(cards) != 1 || object(cards[0])["state"] != tc.state || object(cards[0])["status"] != "completed" {
				t.Fatalf("queue: %v", queue)
			}
			for _, out := range []map[string]any{brief, object(cards[0])} {
				updates := array(out["updates"])
				if len(updates) != 1 || object(updates[0])["kind"] != tc.kind || object(updates[0])["repositoryId"] != "lib" || object(updates[0])["status"] != tc.status {
					t.Fatalf("missing update: %v", out)
				}
			}
			if tc.state == "decision" && (object(brief["decision"])["kind"] != "branchUpdate" || text(object(cards[0])["needs"]) == "") {
				t.Fatalf("missing review decision: %v %v", queue, brief)
			}
			if tc.multi && call("work_queue", map[string]any{"repositoryId": "app"})["total"] != 0.0 {
				t.Fatal("secondary update attributed to the primary project")
			}
		})
	}
}

func TestQueuedFollowupIsUnfinishedWork(t *testing.T) {
	task := map[string]any{"status": "completed", "currentRun": map[string]any{"status": "queued", "stage": "followup", "auxiliary": true}}
	if queueState(task, nil) != "queued" {
		t.Fatal("queued follow-up not listed")
	}
}

//go:build darwin || linux

package steering

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
)

const (
	taskID    = "550e8400-e29b-41d4-a716-446655440000"
	attemptID = "550e8400-e29b-41d4-a716-446655440001"
)

func fixture(t *testing.T) (*Bridge, *store.Store) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	raw, _ := json.Marshal(map[string]any{"id": taskID, "status": "running", "stage": "implement", "attempts": []any{map[string]any{"id": attemptID, "status": "running"}}})
	if err = db.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
	b, err := Start(db, taskID, attemptID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, db
}

func load(t *testing.T, db *store.Store) map[string]any {
	t.Helper()
	raw, err := db.Get(taskID)
	var task map[string]any
	if err != nil || json.Unmarshal(raw, &task) != nil {
		t.Fatalf("task unreadable: %v", err)
	}
	return task
}

func change(t *testing.T, db *store.Store, edit func(map[string]any)) {
	t.Helper()
	task := load(t, db)
	edit(task)
	raw, _ := json.Marshal(task)
	if err := db.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
}

func send(t *testing.T, db *store.Store, id, text, when string, standing bool) {
	t.Helper()
	change(t, db, func(task map[string]any) {
		if err := direction.Append(task, id, text, when, standing, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
}

// hook runs the client exactly as a CLI would and returns what it printed.
func hook(t *testing.T, b *Bridge, input string) string {
	t.Helper()
	return client(t, []string{b.socket(), b.capability}, strings.NewReader(input))
}

func client(t *testing.T, args []string, input io.Reader) string {
	t.Helper()
	var out bytes.Buffer
	if code := HookClient(args, input, &out); code != 0 {
		t.Fatalf("the hook exited %d; it must never fail a step", code)
	}
	return out.String()
}

const toolCall = `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"tool_response":"a file"}`

func contextOf(t *testing.T, output, name string) string {
	t.Helper()
	var reply struct {
		Specific map[string]string `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(output), &reply) != nil || reply.Specific["hookEventName"] != name {
		t.Fatalf("unexpected hook output: %q", output)
	}
	return reply.Specific["additionalContext"]
}

func TestADirectionReachesTheRunOnceWithAReceipt(t *testing.T) {
	b, db := fixture(t)
	if out := hook(t, b, toolCall); out != "" {
		t.Fatalf("spoke with nothing waiting: %q", out)
	}
	send(t, db, "a", "Use the \"small\" parser\nnot the big one", direction.Now, true)
	send(t, db, "b", "Only for the next run", direction.Next, false)
	message := contextOf(t, hook(t, b, toolCall), "PostToolUse")
	for _, want := range []string{b.marker, "Direction 1 (standing", "Use the \"small\" parser\nnot the big one", "directionAnswers"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message lacks %q: %s", want, message)
		}
	}
	if strings.Contains(message, "Only for the next run") {
		t.Fatal("delivered a direction meant for the next run")
	}
	rows := direction.List(load(t, db))
	if rows[0].State != direction.Shown || !rows[0].Live || rows[0].AttemptID != attemptID || rows[0].ShownAt == "" || rows[1].State != direction.Queued {
		t.Fatalf("receipts: %#v", rows)
	}
	events, err := db.Events(taskID, 0, 10)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0]), "Direction 1 reached the running agent.") {
		t.Fatalf("activity: %s %v", events, err)
	}
	if out := hook(t, b, toolCall); out != "" {
		t.Fatalf("delivered twice: %q", out)
	}
}

func TestParallelToolCallsDeliverOnce(t *testing.T) {
	b, db := fixture(t)
	send(t, db, "a", "Once only", direction.Now, false)
	var wait sync.WaitGroup
	outputs := make(chan string, 12)
	for range 12 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			// The task keeps changing under the bridge, as it does in a real run.
			for range 3 {
				raw, _ := db.Get(taskID)
				_, _ = db.CompareAndSwap(taskID, raw, raw, nil)
			}
			var out bytes.Buffer
			HookClient([]string{b.socket(), b.capability}, strings.NewReader(toolCall), &out)
			outputs <- out.String()
		}()
	}
	wait.Wait()
	close(outputs)
	delivered := 0
	for out := range outputs {
		if out != "" {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("delivered %d times", delivered)
	}
}

func TestFinishingAgentIsHeldForADirection(t *testing.T) {
	b, db := fixture(t)
	send(t, db, "a", "One more thing", direction.Now, false)
	var stop struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(hook(t, b, `{"hook_event_name":"Stop","stop_hook_active":false}`)), &stop); err != nil || stop.Decision != "block" || !strings.Contains(stop.Reason, "One more thing") || !strings.Contains(stop.Reason, "complete structured result again") {
		t.Fatalf("stop: %#v %v", stop, err)
	}
	if out := hook(t, b, `{"hook_event_name":"Stop","stop_hook_active":true}`); out != "" {
		t.Fatalf("held twice: %q", out)
	}

	// Claude ends its turn with its structured result, so that call is held back instead.
	send(t, db, "b", "And another", direction.Now, false)
	final := `{"hook_event_name":"PreToolUse","tool_name":"StructuredOutput","tool_input":{}}`
	var reply struct {
		Specific map[string]string `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(hook(t, b, final)), &reply); err != nil || reply.Specific["permissionDecision"] != "deny" || !strings.Contains(reply.Specific["permissionDecisionReason"], "And another") {
		t.Fatalf("structured result: %#v %v", reply, err)
	}
	if out := hook(t, b, final); out != "" {
		t.Fatalf("structured result held twice: %q", out)
	}

	// After the result is in, nothing reaches the agent, so nothing may be recorded as shown.
	hook(t, b, `{"hook_event_name":"PostToolUse","tool_name":"StructuredOutput"}`)
	send(t, db, "c", "Too late", direction.Now, false)
	if out := hook(t, b, `{"hook_event_name":"Stop"}`); out != "" {
		t.Fatalf("spoke after the result: %q", out)
	}
	if rows := direction.List(load(t, db)); rows[2].State != direction.Queued {
		t.Fatalf("late direction: %#v", rows[2])
	}
}

func TestCompactionRestatesWhatStillBinds(t *testing.T) {
	b, db := fixture(t)
	send(t, db, "a", "Keep the API stable", direction.Now, true)
	send(t, db, "b", "Ended rule", direction.Now, true)
	hook(t, b, toolCall)
	send(t, db, "c", "Not seen yet", direction.Now, false)
	send(t, db, "d", "Next run only", direction.Next, false)
	change(t, db, func(task map[string]any) { _ = direction.End(task, "b", time.Now()) })
	compact := `{"hook_event_name":"SessionStart","source":"compact"}`
	for range 2 {
		message := contextOf(t, hook(t, b, compact), "SessionStart")
		if !strings.Contains(message, "Keep the API stable") || !strings.Contains(message, "Not seen yet") || strings.Contains(message, "Ended rule") || strings.Contains(message, "Next run only") {
			t.Fatalf("after compaction: %s", message)
		}
	}
	if rows := direction.List(load(t, db)); rows[2].State != direction.Shown || rows[3].State != direction.Queued {
		t.Fatalf("receipts: %#v", rows)
	}
	if out := hook(t, b, `{"hook_event_name":"SessionStart","source":"startup"}`); out != "" {
		t.Fatalf("spoke at startup: %q", out)
	}
}

func TestLongDirectionIsHandedOverAsAFile(t *testing.T) {
	b, db := fixture(t)
	body := strings.Repeat("é long ", 2000) + "THE END"
	send(t, db, "a", body, direction.Now, false)
	message := contextOf(t, hook(t, b, toolCall), "PostToolUse")
	if len(message) > maxInline || !strings.HasPrefix(message, b.marker) {
		t.Fatalf("message is %d bytes", len(message))
	}
	files, _ := filepath.Glob(filepath.Join(b.directory, "directions-*.txt"))
	if len(files) != 1 || !strings.Contains(message, files[0]) {
		t.Fatalf("files %v", files)
	}
	if data, err := os.ReadFile(files[0]); err != nil || !strings.Contains(string(data), body) {
		t.Fatalf("file does not hold the direction: %v", err)
	}
	b.Close()
	if _, err := os.Stat(b.directory); !os.IsNotExist(err) {
		t.Fatal("private files outlived the run")
	}
}

// Every path that cannot deliver prints nothing, exits 0 and leaves the direction queued.
func TestUndeliveredDirectionsStayQueued(t *testing.T) {
	b, db := fixture(t)
	send(t, db, "a", "Wait for me", direction.Now, false)
	args := []string{b.socket(), b.capability}
	for name, run := range map[string]func() string{
		"wrong capability": func() string { return client(t, []string{b.socket(), "guess"}, strings.NewReader(toolCall)) },
		"missing socket": func() string {
			return client(t, []string{filepath.Join(b.directory, "gone.sock"), b.capability}, strings.NewReader(toolCall))
		},
		"no arguments":  func() string { return client(t, nil, strings.NewReader(toolCall)) },
		"malformed":     func() string { return client(t, args, strings.NewReader(`{"hook_event_name":`)) },
		"empty":         func() string { return client(t, args, strings.NewReader("")) },
		"unknown event": func() string { return client(t, args, strings.NewReader(`{"hook_event_name":"Notification"}`)) },
		"subagent": func() string {
			return client(t, args, strings.NewReader(`{"hook_event_name":"PostToolUse","tool_name":"Bash","agent_id":"sub"}`))
		},
	} {
		if out := run(); out != "" {
			t.Errorf("%s printed %q", name, out)
		}
		if rows := direction.List(load(t, db)); rows[0].State != direction.Queued {
			t.Errorf("%s recorded a delivery", name)
		}
	}
	change(t, db, func(task map[string]any) { task["status"] = "paused" })
	if out := hook(t, b, toolCall); out != "" {
		t.Errorf("paused task got %q", out)
	}
	change(t, db, func(task map[string]any) { task["status"] = "running" })
	b.Close()
	if out := hook(t, b, toolCall); out != "" {
		t.Errorf("closed bridge said %q", out)
	}
}

func TestNothingIsSaidWhenTheReceiptCannotBeSaved(t *testing.T) {
	b, db := fixture(t)
	send(t, db, "a", "Unrecorded", direction.Now, false)
	raw, _ := db.Get(taskID)
	_ = db.Close()
	if out := hook(t, b, toolCall); out != "" {
		t.Fatalf("closed store: %q", out)
	}
	// The write itself failing, after a good read, must not deliver either.
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	if err := b.record(context.Background(), raw, task, direction.Waiting(task, attemptID)); err == nil || errors.Is(err, store.ErrTaskChanged) {
		t.Fatalf("failed write reported %v", err)
	}
}

func TestAStuckRelayCostsLittle(t *testing.T) {
	previous := hookPatience
	hookPatience = 150 * time.Millisecond
	t.Cleanup(func() { hookPatience = previous })
	directory, err := os.MkdirTemp("", "relay-steer-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	// Accepts connections and never answers.
	listener, err := net.Listen("unix", filepath.Join(directory, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	silent, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	started := time.Now()
	for _, input := range []io.Reader{strings.NewReader(toolCall), silent} {
		if out := client(t, []string{listener.Addr().String(), "x"}, input); out != "" {
			t.Fatalf("printed %q", out)
		}
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("held the run for %s", took)
	}
}

func TestCommandQuotesAwkwardPaths(t *testing.T) {
	b := &Bridge{directory: `/tmp/a "b" $(c)`, capability: "key"}
	worker := `/Applications/It's Relay/relay "go" $HOME`
	out, err := exec.Command("/bin/sh", "-c", "printf '%s\\n' "+b.Command(worker)).Output()
	want := strings.Join([]string{worker, HookFlag, `/tmp/a "b" $(c)/steer.sock`, "key"}, "\n") + "\n"
	if err != nil || string(out) != want {
		t.Fatalf("shell saw %q, %v", out, err)
	}
}

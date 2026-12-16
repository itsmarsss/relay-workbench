//go:build darwin || linux

package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/task"
)

func TestQueuedMessagesWaitTheirTurnAndStopDropsThem(t *testing.T) {
	s, db, _ := fixture(t)
	gate := filepath.Join(t.TempDir(), "gate")
	log := filepath.Join(t.TempDir(), "args")
	script := filepath.Join(t.TempDir(), "claude")
	source := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$*\" >> " + log + "\nwhile [ ! -e " + gate + " ]; do sleep 0.02; done\nrm -f " + gate + "\n" +
		"printf '%s\\n' '" + `{"type":"system","subtype":"init","session_id":"sess-q"}` + "' '" + `{"type":"result","is_error":false,"result":"Done.","session_id":"sess-q"}` + "'\n"
	if err := os.WriteFile(script, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	service := task.ConfigurationService{Store: db}
	config, _ := service.Read()
	obj(obj(config.Value["harnesses"])["claude"])["command"] = script
	if _, err := service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	chat, _ := s.CreateMode("Operator", "", operatorMode)
	if _, err := s.Send(chat.ID, map[string]any{"revision": float64(chat.Revision), "question": "First"}); err != nil {
		t.Fatal(err)
	}
	// While the first answer runs, more messages queue (no revision needed: the chat is streaming).
	second, err := s.Send(chat.ID, map[string]any{"revision": float64(0), "question": "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if m := second.Messages[1]; m.Status != "queued" {
		t.Fatalf("a message sent during a turn was not queued: %#v", m)
	}
	stale := map[string]any{"messageId": second.Messages[0].ID, "queuedIds": []any{second.Messages[1].ID}}
	third, err := s.Send(chat.ID, map[string]any{"revision": float64(0), "question": "Third"})
	if err != nil {
		t.Fatal(err)
	}
	// A different tab queued the third question after the stopping tab last refreshed.
	if _, err = s.Handle(context.Background(), "POST", chat.ID, "stop", stale); err == nil {
		t.Fatal("a stale stop dropped a new queued question")
	}
	if current, _ := s.Get(chat.ID); len(current.Messages) != 3 || current.Messages[0].Status != "running" || current.Messages[1].Status != "queued" || current.Messages[2].Status != "queued" {
		t.Fatalf("a rejected stop changed the conversation: %#v", current.Messages)
	}
	if _, err = s.Send(chat.ID, map[string]any{"revision": float64(0), "question": "Edit", "revisionOf": third.Messages[0].ID}); err == nil {
		t.Fatal("a question was edited while a turn ran")
	}
	if _, err = s.Handle(context.Background(), "POST", chat.ID, "unqueue", map[string]any{"messageId": third.Messages[2].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Handle(context.Background(), "POST", chat.ID, "unqueue", map[string]any{"messageId": third.Messages[0].ID}); err == nil {
		t.Fatal("a running message was removed")
	}
	if err = os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitMessage(t, s, chat.ID, 0)
	// The queued message starts by itself once the first ends.
	deadline := time.Now().Add(5 * time.Second)
	for {
		current, _ := s.Get(chat.ID)
		if len(current.Messages) == 2 && current.Messages[1].Status == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the queued message did not start: %#v", current.Messages)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = s.Handle(context.Background(), "POST", chat.ID, "stop", stale); err == nil {
		t.Fatal("a late stop cancelled the next turn")
	}
	if err = os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if m := waitMessage(t, s, chat.ID, 1); m.Status != "complete" || m.Question != "Second" {
		t.Fatalf("queued message failed: %#v", m)
	}
	data, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "--resume sess-q") || !strings.Contains(lines[0], "--internal-assistant-hook") {
		t.Fatalf("the queued message did not continue the session with the hook: %q", lines)
	}
	// Stop ends the turn and drops what was queued behind it.
	current, _ := s.Get(chat.ID)
	for _, after := range []string{"", current.Messages[0].ID} {
		if _, err = s.Send(chat.ID, map[string]any{"revision": float64(0), "appendAfter": after, "question": "Stale"}); err == nil {
			t.Fatal("accepted a stale tail")
		}
	}
	if _, err = s.Send(chat.ID, map[string]any{"revision": float64(0), "appendAfter": current.Messages[1].ID, "question": "Long one"}); err != nil {
		t.Fatal(err)
	}
	if current, err = s.Send(chat.ID, map[string]any{"revision": float64(0), "question": "After"}); err != nil {
		t.Fatal(err)
	}
	stop := map[string]any{"messageId": current.Messages[2].ID, "queuedIds": []any{current.Messages[3].ID}}
	if _, err = s.Handle(context.Background(), "POST", chat.ID, "stop", stop); err != nil {
		t.Fatal(err)
	}
	current, _ = s.Get(chat.ID)
	if len(current.Messages) != 3 || current.Messages[2].Status != "interrupted" {
		t.Fatalf("stop did not end the turn and drop the queue: %#v", current.Messages)
	}
}

func TestRestartEndsQueuedMessagesAndWaitingSteps(t *testing.T) {
	s, db, _ := fixture(t)
	chat, _ := s.CreateMode("Operator", "", operatorMode)
	_, _ = s.update(chat.ID, func(c *Chat) error {
		c.Messages = append(c.Messages,
			Message{ID: "a", Status: "running", Approvals: []Approval{{ID: "p", Status: "pending"}}},
			Message{ID: "b", Status: "queued"})
		return nil
	})
	again, err := New(db, s.Worker, s.WorkerArgs, s.Environment, s.Actions)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := again.Get(chat.ID)
	if current.Messages[0].Status != "interrupted" || current.Messages[0].Approvals[0].Status != "cancelled" || current.Messages[1].Status != "interrupted" {
		t.Fatalf("restart left work hanging: %#v", current.Messages)
	}
}

func TestOperatorTranscriptKeepsStepsInOrder(t *testing.T) {
	saved := []Part{}
	output := newStream(func(_ string, _ []ToolCall, parts []Part) error { saved = parts; return nil })
	checked := map[string]bool{"t1": true}
	output.unchecked = func(id string) bool { return !checked[id] }
	lines := []string{
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Checking "}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"status."}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"t1","name":"Bash"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"t1","message":{"content":[{"type":"tool_use","id":"sub","name":"Read","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"On branch main"}]}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Clean."}}}`,
		`{"type":"result","is_error":false,"result":"Clean."}`,
	}
	for _, line := range lines {
		if err := output.consume(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := output.finish(); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 3 || saved[0].Text != "Checking status." || saved[1].ToolID != "t1" || saved[2].Text != "Clean." {
		t.Fatalf("steps out of order: %#v", saved)
	}
	if output.calls[0].Output != "On branch main" || output.calls[1].Parent != "t1" {
		t.Fatalf("tool output or nesting lost: %#v", output.calls)
	}
	// A call that ran without passing Relay's check stops the turn.
	_ = output.consume(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"git push"}}]}}`)
	if err := output.consume(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"pushed"}]}}`); err == nil {
		t.Fatal("an unchecked tool call was accepted")
	}
}

func TestFailuresSayWhatToDo(t *testing.T) {
	cases := map[string]string{
		"could not launch claude: exec: \"claude\": executable file not found in $PATH": "could not start the Claude CLI",
		"Invalid API key · Please run /login":                                           "not signed in",
		"API Error: 429 rate_limit_error":                                               "rate limit",
		"Claude AI usage limit reached|1760000000":                                      "usage or rate limit",
	}
	for detail, want := range cases {
		if err := explainFailure("claude", 1, detail); !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", detail, err)
		}
	}
	if err := explainFailure("/opt/claude", 127, ""); !strings.Contains(err.Error(), "/opt/claude") {
		t.Errorf("missing CLI: %v", err)
	}
}

//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/task"
)

func formFixture(t *testing.T, provider, body string) (*Service, string) {
	t.Helper()
	s, db, _ := fixture(t)
	dir := t.TempDir()
	command := filepath.Join(dir, provider)
	s.Environment["FORM_FIXTURE"] = dir
	script := `#!/bin/sh
set -eu
pwd > "$FORM_FIXTURE/cwd"
printf '%s\n' "$@" > "$FORM_FIXTURE/args"
` + body
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	service := task.ConfigurationService{Store: db}
	config, err := service.Read()
	if err != nil {
		t.Fatal(err)
	}
	settings := obj(config.Value["workspaceAgent"])
	settings["provider"], settings["model"], settings["effort"] = provider, "test-model", "medium"
	agent := obj(obj(config.Value["harnesses"])[provider])
	agent["enabled"], agent["command"] = true, command
	if _, err := service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestFillFormStreamsDisposableAgentTurns(t *testing.T) {
	for _, provider := range []string{"claude", "pi", "codex"} {
		t.Run(provider, func(t *testing.T) {
			const first = `{"field":"title","value":"Repair pagination"}`
			const second = `{"field":"description","value":"Keep filters.\nCheck the last page."}`
			event := func(value any) string {
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				return "printf '%s\\n' '" + string(raw) + "'\n"
			}
			// If a provider waits for completion before delivering a complete line,
			// this turn times out waiting for the first field's callback.
			const gate = `while [ ! -f "$FORM_FIXTURE/first" ]; do sleep 0.01; done
`
			body := `cat > "$FORM_FIXTURE/input"
`
			answer := first + "\n" + second
			var flags []string
			switch provider {
			case "claude":
				delta := func(value string) string {
					return event(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": value}}})
				}
				body += delta(first[:10]) + delta(first[10:]+"\n") + gate + delta(second+"\n") + event(map[string]any{"type": "result", "result": answer})
				flags = []string{"--tools\n\n", "--no-session-persistence", "--strict-mcp-config", `{"mcpServers":{}}`, `"disableAllHooks":true`, "--restricted", "--effort\nmedium"}
			case "pi":
				body += event(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": first + "\n"}}) + gate +
					event(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": answer}}}}) + event(map[string]any{"type": "agent_end"})
				flags = []string{"--no-session", "--no-builtin-tools", "--no-extensions", "--no-skills", "--no-mcp", "--no-context-files", "--thinking\nmedium"}
			case "codex":
				body = `read_request() { IFS= read -r line; printf '%s\n' "$line" >> "$FORM_FIXTURE/input"; }
read_request
echo '{"id":1,"result":{}}'
read_request
read_request
echo '{"id":2,"result":{"thread":{"id":"fixture"}}}'
read_request
` + event(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "fixture", "delta": first + "\n"}}) + gate +
					event(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "fixture", "item": map[string]any{"type": "agentMessage", "phase": "final_answer", "text": answer}}}) +
					event(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "fixture", "turn": map[string]any{"status": "completed"}}})
				flags = []string{"app-server", "mcp_servers={}", "features.shell_tool=false", "features.apps=false", "features.memories=false", "features.skills=false"}
			}
			s, dir := formFixture(t, provider, body)
			_, err := s.Create("unrelated-conversation", "")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var got []string
			err = s.FillForm(ctx, "task", "source-marker\nKeep filters.", func(key, value string) error {
				got = append(got, key+"="+value)
				if len(got) == 1 {
					return os.WriteFile(filepath.Join(dir, "first"), nil, 0600)
				}
				return nil
			})
			if err != nil || strings.Join(got, "|") != "title=Repair pagination|description=Keep filters.\nCheck the last page." {
				t.Fatalf("unexpected suggestions %q, %v", got, err)
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			input, args := read("input"), read("args")
			if strings.Contains(args, "source-marker") || strings.Contains(input+args, "unrelated-conversation") || !strings.Contains(input, "source-marker") || !strings.Contains(input+args, "test-model") {
				t.Fatal("unexpected form context or provider configuration")
			}
			for _, flag := range flags {
				if !strings.Contains(args, flag) {
					t.Errorf("missing %s", flag)
				}
			}
			if provider == "codex" {
				for _, field := range []string{`"dynamicTools":[]`, `"ephemeral":true`, `"sandbox":"read-only"`, `"environments":[]`, `"effort":"medium"`} {
					if !strings.Contains(input, field) {
						t.Errorf("missing thread option %s", field)
					}
				}
			}
			if _, err = os.Stat(strings.TrimSpace(read("cwd"))); !os.IsNotExist(err) {
				t.Fatal("temporary directory survived the turn")
			}
			if rows, err := s.List("*"); err != nil || len(rows) != 1 || len(rows[0].Messages) != 0 {
				t.Fatal("form fill persisted a conversation")
			}
		})
	}
}

func TestFillFormValidation(t *testing.T) {
	for _, tc := range []struct {
		kind, key, value string
		valid            bool
	}{
		{"task", "title", strings.Repeat("😀", 120), true},
		{"task", "title", strings.Repeat("😀", 121), false},
		{"task", "description", strings.Repeat("x", 50001), false},
		{"task", "ticket", "one\ntwo", false},
		{"task", "owner", "Someone", false},
		{"project", "teams", "One, Two", true},
		{"project", "people", strings.Repeat("x,", 500) + "x", false},
		{"project", "owner", strings.Repeat("x", 161), false},
		{"project", "goal", "goal\x00", false},
		{"project", "notes", strings.Repeat("x", 16001), false},
		{"memory", "evidence", strings.Repeat("😀", 2000), true},
		{"memory", "content", strings.Repeat("😀", 2001), false},
		{"memory", "title", strings.Repeat("x", 481), false},
		{"memory", "scope", "global", false},
	} {
		if validFormField(tc.kind, tc.key, tc.value) != tc.valid {
			t.Errorf("unexpected %s/%s validation", tc.kind, tc.key)
		}
	}
	for _, line := range []string{`{"field":"scope","value":"global"}`, `{"field":"title","value":2}`, `{"field":"title","value":"hello","approve":"yes"}`, `{"field":"title","value":null}`, "invalid"} {
		out := formOutput{kind: "memory", seen: map[string]string{}, emit: func(string, string) error { t.Fatal("invalid field emitted"); return nil }}
		if out.write(line, true) == nil {
			t.Error("invalid output accepted")
		}
	}
	count := 0
	out := formOutput{kind: "project", seen: map[string]string{}, emit: func(string, string) error { count++; return nil }}
	const row = "{\"field\":\"name\",\"value\":\"Example\"}\n"
	if out.write(row, false) != nil || out.write(row+row, false) == nil || count != 1 {
		t.Error("duplicate fields were emitted")
	}
}

func TestFillFormRejectsToolsAndProviderErrors(t *testing.T) {
	for provider, body := range map[string]string{
		"codex": `read -r init
echo '{"id":8,"method":"item/tool/call","params":{"tool":"list_tasks"}}'
`,
		"claude": `cat >/dev/null
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"list_tasks","id":"t1"}]}}'
echo '{"type":"result","result":"sensitive-source"}'
`,
		"pi": `cat >/dev/null
echo sensitive-source >&2
exit 1
`,
	} {
		t.Run(provider, func(t *testing.T) {
			s, _ := formFixture(t, provider, body)
			err := s.FillForm(context.Background(), "memory", "sensitive-source", func(string, string) error { t.Error("unexpected output"); return nil })
			if err == nil || strings.Contains(err.Error(), "sensitive-source") {
				t.Fatal("provider failure was accepted or disclosed")
			}
		})
	}
}

func TestFillFormCancellation(t *testing.T) {
	s, _ := formFixture(t, "claude", `cat >/dev/null
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"{\"field\":\"name\",\"value\":\"Example\"}\n"}}}'
sleep 60
`)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err := s.FillForm(ctx, "project", "Example", func(string, string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

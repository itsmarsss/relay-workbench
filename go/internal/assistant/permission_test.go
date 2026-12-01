//go:build darwin || linux

package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/task"
)

// runningTurn makes the chat look like it is answering a message, as launchLocked does.
func runningTurn(t *testing.T, s *Service) (Chat, string) {
	t.Helper()
	chat, err := s.CreateMode("Operator", "", operatorMode)
	if err != nil {
		t.Fatal(err)
	}
	chat, err = s.update(chat.ID, func(c *Chat) error {
		c.Messages = append(c.Messages, Message{ID: "m1", Question: "Ship it", Status: "running", ToolCalls: []ToolCall{}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.turns[chat.ID] = "m1"
	s.mu.Unlock()
	return chat, "m1"
}

func bash(command string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}, "tool_use_id": "toolu_" + strings.ReplaceAll(command, " ", "_")}
}

type outcome struct {
	decision, reason string
}

func ask(s *Service, ctx context.Context, chat Chat, params map[string]any) chan outcome {
	done := make(chan outcome, 1)
	go func() {
		result, err := s.permission(ctx, chat, params)
		if err != nil {
			done <- outcome{"error", err.Error()}
			return
		}
		done <- outcome{text(obj(result)["decision"]), text(obj(result)["reason"])}
	}()
	return done
}

func pending(t *testing.T, s *Service, chatID string) Approval {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		chat, _ := s.Get(chatID)
		for _, m := range chat.Messages {
			for _, a := range m.Approvals {
				if a.Status == "pending" {
					return a
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no step is waiting for the person")
	return Approval{}
}

func approval(t *testing.T, s *Service, chatID, id string) Approval {
	t.Helper()
	chat, _ := s.Get(chatID)
	for _, m := range chat.Messages {
		for _, a := range m.Approvals {
			if a.ID == id {
				return a
			}
		}
	}
	t.Fatalf("approval %s not recorded", id)
	return Approval{}
}

func answered(t *testing.T, done chan outcome) outcome {
	t.Helper()
	select {
	case o := <-done:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("the turn is still waiting")
		return outcome{}
	}
}

func TestPermissionRoundTrip(t *testing.T) {
	s, _, _ := fixture(t)
	chat, _ := runningTurn(t, s)
	ctx := context.Background()

	// Reads run without asking and leave nothing to confirm.
	if o := answered(t, ask(s, ctx, chat, bash("git status && git diff"))); o.decision != "allow" {
		t.Fatalf("a read asked: %#v", o)
	}
	if !s.wasChecked(chat.ID, "toolu_git_status_&&_git_diff") {
		t.Fatal("an allowed call was not recorded as checked")
	}

	// Allow: the step waits, the person allows it, the turn goes on.
	done := ask(s, ctx, chat, bash("git push origin feature"))
	step := pending(t, s, chat.ID)
	if step.Command != "git push origin feature" || step.Rule != "git push" || step.Reason == "" {
		t.Fatalf("the card does not show what will run: %#v", step)
	}
	select {
	case <-done:
		t.Fatal("the step ran before the person answered")
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := s.Handle(ctx, "POST", chat.ID, "permission", map[string]any{"approvalId": step.ID, "decision": "allow", "extra": true}); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if _, err := s.Handle(ctx, "POST", chat.ID, "permission", map[string]any{"approvalId": step.ID, "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, done); o.decision != "allow" {
		t.Fatalf("an allowed step was denied: %#v", o)
	}
	if a := approval(t, s, chat.ID, step.ID); a.Status != "allowed" || a.DecidedAt == "" {
		t.Fatalf("decision not recorded: %#v", a)
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"}); err == nil {
		t.Fatal("a step was answered twice")
	}

	// Deny with a reason: the agent is told why.
	done = ask(s, ctx, chat, bash("gh pr create --title x"))
	step = pending(t, s, chat.ID)
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "maybe"}); err == nil {
		t.Fatal("an unknown decision was accepted")
	}
	if _, err := s.DecidePermission("other-chat", map[string]any{"approvalId": step.ID, "decision": "allow"}); err == nil {
		t.Fatal("another chat answered this step")
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny", "reason": "Run the checks first"}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, done); o.decision != "deny" || !strings.Contains(o.reason, "Run the checks first") {
		t.Fatalf("the denial did not reach the agent: %#v", o)
	}
	if a := approval(t, s, chat.ID, step.ID); a.Status != "denied" || a.Note != "Run the checks first" {
		t.Fatalf("denial not recorded: %#v", a)
	}

	// Allow for this chat: the same rule runs without asking again.
	done = ask(s, ctx, chat, bash("git push"))
	step = pending(t, s, chat.ID)
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "always"}); err != nil {
		t.Fatal(err)
	}
	answered(t, done)
	current, _ := s.Get(chat.ID)
	if len(current.Allowed) != 1 || current.Allowed[0] != "git push" {
		t.Fatalf("the rule was not remembered: %v", current.Allowed)
	}
	if o := answered(t, ask(s, ctx, current, bash("git push -u origin other"))); o.decision != "allow" {
		t.Fatalf("an allowed rule asked again: %#v", o)
	}
	// A different rule still asks.
	done = ask(s, ctx, current, bash("gh pr ready"))
	step = pending(t, s, chat.ID)
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"}); err != nil {
		t.Fatal(err)
	}
	answered(t, done)

	// Blocked steps never wait and cannot be allowed.
	if o := answered(t, ask(s, ctx, current, bash("git push --force"))); o.decision != "deny" || !strings.Contains(o.reason, "blocks") {
		t.Fatalf("a force push was not blocked: %#v", o)
	}

	// No answer in time: the step is denied and marked expired.
	previous := permissionTimeout
	permissionTimeout = 60 * time.Millisecond
	t.Cleanup(func() { permissionTimeout = previous })
	done = ask(s, ctx, current, bash("gh pr comment 3 --body hi"))
	step = pending(t, s, chat.ID)
	if o := answered(t, done); o.decision != "deny" {
		t.Fatalf("an unanswered step ran: %#v", o)
	}
	if a := approval(t, s, chat.ID, step.ID); a.Status != "expired" {
		t.Fatalf("timeout not recorded: %#v", a)
	}
	permissionTimeout = previous

	// Stopping the turn denies the waiting step.
	cancelled, cancel := context.WithCancel(ctx)
	done = ask(s, cancelled, current, bash("gh issue comment 1 -b x"))
	step = pending(t, s, chat.ID)
	cancel()
	if o := answered(t, done); o.decision != "deny" {
		t.Fatalf("a stopped turn ran the step: %#v", o)
	}
	if a := approval(t, s, chat.ID, step.ID); a.Status != "cancelled" {
		t.Fatalf("cancellation not recorded: %#v", a)
	}

	// No running turn: nothing runs.
	s.mu.Lock()
	delete(s.turns, chat.ID)
	s.mu.Unlock()
	if o := answered(t, ask(s, ctx, current, bash("git status"))); o.decision != "deny" {
		t.Fatalf("a step ran outside a turn: %#v", o)
	}
}

func TestSettingsAddConfirmationRules(t *testing.T) {
	s, db, _ := fixture(t)
	service := task.ConfigurationService{Store: db}
	config, _ := service.Read()
	obj(config.Value["workspaceAgent"])["confirmCommands"] = []any{"deploytool ship", "!wipe everything"}
	if _, err := service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	chat, _ := runningTurn(t, s)
	if o := answered(t, ask(s, context.Background(), chat, bash("wipe everything now"))); o.decision != "deny" {
		t.Fatalf("a blocked setting ran: %#v", o)
	}
	done := ask(s, context.Background(), chat, bash("deploytool ship --prod"))
	step := pending(t, s, chat.ID)
	if step.Rule != "deploytool ship" {
		t.Fatalf("configured rule not applied: %#v", step)
	}
	_, _ = s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
	answered(t, done)
	config, _ = service.Read()
	obj(config.Value["workspaceAgent"])["confirmCommands"] = []any{"bad\nline"}
	if _, err := service.Replace(config.Revision, config.Value); err == nil {
		t.Fatal("a multi-line rule was accepted")
	}
}

// The hook binary talks to Relay over the turn's socket and prints the CLI's hook decision.
func TestHookClientAsksRelayOverTheTurnSocket(t *testing.T) {
	s, _, _ := fixture(t)
	chat, _ := runningTurn(t, s)
	directory, err := os.MkdirTemp("", "relay-hook-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "tools.sock")
	stop, err := s.serveTools(context.Background(), socket, "secret", chat, "m1")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	hook := func(capability string, event map[string]any) map[string]any {
		raw, _ := json.Marshal(event)
		var out, diag bytes.Buffer
		if code := HookClient([]string{socket, capability}, bytes.NewReader(raw), &out, &diag); code != 0 {
			t.Fatalf("hook exited %d", code)
		}
		if strings.TrimSpace(out.String()) == "" {
			return nil
		}
		var decision map[string]any
		if err := json.Unmarshal(out.Bytes(), &decision); err != nil {
			t.Fatalf("hook printed %q", out.String())
		}
		return obj(decision["hookSpecificOutput"])
	}
	event := func(command string) map[string]any {
		return map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": command}, "tool_use_id": "toolu_1"}
	}
	if out := hook("secret", event("git log --oneline")); out != nil {
		t.Fatalf("a read was not let through: %v", out)
	}
	if out := hook("secret", event("git push -f")); out["permissionDecision"] != "deny" {
		t.Fatalf("a force push was let through: %v", out)
	}
	if out := hook("wrong", event("git status")); out["permissionDecision"] != "deny" {
		t.Fatalf("a bad capability was let through: %v", out)
	}
	var out, diag bytes.Buffer
	HookClient([]string{filepath.Join(directory, "missing.sock"), "secret"}, strings.NewReader(`{"tool_name":"Bash"}`), &out, &diag)
	if !strings.Contains(out.String(), `"deny"`) {
		t.Fatal("an unreachable Relay let the step through")
	}
	// The pending path works end to end: the hook waits until the person answers.
	done := make(chan map[string]any, 1)
	go func() { done <- hook("secret", event("git push origin main")) }()
	step := pending(t, s, chat.ID)
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result != nil {
			t.Fatalf("an allowed push was denied: %v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hook did not return")
	}
}

func TestOperatorInstallsTheConfirmationHook(t *testing.T) {
	s, _, _ := fixture(t)
	settings := s.hookSettings("/tmp/it's here/tools.sock", "cap")
	var value map[string]any
	if err := json.Unmarshal([]byte(settings), &value); err != nil {
		t.Fatal(err)
	}
	if value["disableAllHooks"] != false {
		t.Fatal("hooks can be switched off")
	}
	hook := obj(array(obj(array(obj(value["hooks"])["PreToolUse"])[0])["hooks"])[0])
	if !strings.Contains(text(hook["command"]), `--internal-assistant-hook '/tmp/it'\''s here/tools.sock' 'cap'`) || hook["timeout"] != float64(hookTimeoutSeconds) {
		t.Fatalf("hook command is not quoted: %v", hook)
	}
}

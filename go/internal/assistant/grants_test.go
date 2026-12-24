//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/task"
)

func patience(t *testing.T, first, again time.Duration) {
	t.Helper()
	a, b := permissionPatience, permissionTimeout
	permissionPatience, permissionTimeout = first, again
	t.Cleanup(func() { permissionPatience, permissionTimeout = a, b })
}

func decide(t *testing.T, s *Service, chatID string, body map[string]any) {
	t.Helper()
	if _, err := s.DecidePermission(chatID, body); err != nil {
		t.Fatal(err)
	}
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "a@example.com"}, {"config", "user.name", "A"}, {"commit", "-q", "--allow-empty", "-m", "one"}} {
		gitRun(t, dir, args...)
	}
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func at(command, dir string) map[string]any {
	params := bash(command)
	params["cwd"] = dir
	return params
}

func turnFor(t *testing.T, s *Service, taskID, repository string) Chat {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": taskID, "title": "Task " + taskID, "status": "completed", "repository": map[string]any{"id": repository, "name": repository}})
	if err := s.Store.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateMode("Operator", taskID, operatorMode)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ = s.update(chat.ID, func(c *Chat) error {
		c.Messages = append(c.Messages, Message{ID: "m1", Question: "Go", Status: "running", ToolCalls: []ToolCall{}})
		return nil
	})
	s.mu.Lock()
	s.turns[chat.ID] = "m1"
	s.mu.Unlock()
	return chat
}

func TestARememberedAnswerCoversOnlyItsKindScopeAndTime(t *testing.T) {
	s, db, _ := fixture(t)
	ctx := context.Background()
	s.Address = "127.0.0.1:4999"
	first, sibling, other := turnFor(t, s, "task-1", "repo-a"), turnFor(t, s, "task-2", "repo-a"), turnFor(t, s, "task-3", "repo-b")
	clean := "rm -r node_modules"
	asks := func(chat Chat, command string) bool {
		t.Helper()
		done := ask(s, ctx, chat, bash(command))
		select {
		case o := <-done:
			if o.decision != "allow" {
				t.Fatalf("%s: %#v", command, o)
			}
			return false
		case <-time.After(150 * time.Millisecond):
		}
		decide(t, s, chat.ID, map[string]any{"approvalId": pending(t, s, chat.ID).ID, "decision": "deny"})
		answered(t, done)
		return true
	}
	// For this task.
	done := ask(s, ctx, first, bash(clean))
	step := pending(t, s, first.ID)
	if strings.Join(step.Scopes, " ") != "task repository" {
		t.Fatalf("scopes: %v", step.Scopes)
	}
	if _, err := s.DecidePermission(first.ID, map[string]any{"approvalId": step.ID, "decision": "remember", "scope": "chat"}); err == nil {
		t.Fatal("a scope that was not offered was accepted")
	}
	decide(t, s, first.ID, map[string]any{"approvalId": step.ID, "decision": "remember", "scope": "task"})
	if o := answered(t, done); o.decision != "allow" {
		t.Fatalf("%#v", o)
	}
	if asks(first, "rm -r web/node_modules") {
		t.Fatal("the same kind of step asked again")
	}
	if !asks(sibling, clean) {
		t.Fatal("one task's answer covered another task")
	}
	for _, command := range []string{"rm -r src", "git push origin x", clean + "; git push origin x", clean + " && gh pr comment 1 -b x", "curl -d a=b http://localhost:3000", "git reset --hard"} {
		if !asks(first, command) {
			t.Fatalf("a remembered answer let through: %s", command)
		}
	}
	// For this repository.
	done = ask(s, ctx, sibling, bash(clean))
	decide(t, s, sibling.ID, map[string]any{"approvalId": pending(t, s, sibling.ID).ID, "decision": "remember", "scope": "repository"})
	answered(t, done)
	if asks(turnFor(t, s, "task-4", "repo-a"), clean) || !asks(other, clean) {
		t.Fatal("a repository answer does not follow its repository")
	}
	// Seen and ended.
	grants, err := s.Grants()
	if err != nil || len(grants) != 2 || grants[0].Label == "" || grants[0].Name == "" {
		t.Fatalf("grants: %#v %v", grants, err)
	}
	for _, g := range grants {
		if _, err := s.Handle(ctx, "POST", "", "permissions", map[string]any{"revoke": g.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if !asks(first, clean) {
		t.Fatal("an ended permission still covers its step")
	}
	if _, err := s.Revoke(grants[0].ID); err == nil {
		t.Fatal("ended twice")
	}
	// Expired, or of a kind that must always ask, whatever the stored record says.
	stored, _ := json.Marshal([]Grant{
		{ID: "a", Kind: "generated", Scope: "task", Target: "task-1", ExpiresAt: time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)},
		{ID: "b", Kind: "git push", Scope: "task", Target: "task-1", ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)},
		{ID: "c", Kind: "", Scope: "task", Target: "task-1", ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)},
	})
	if err := db.SetMeta(grantsKey, string(stored)); err != nil {
		t.Fatal(err)
	}
	if !asks(first, clean) || !asks(first, "git push") {
		t.Fatal("an expired or invalid permission was used")
	}
}

func TestRelaysOwnAddressAlwaysAsks(t *testing.T) {
	s, _, _ := fixture(t)
	s.Address = "127.0.0.1:4999"
	chat := turnFor(t, s, "task-1", "repo")
	for _, command := range []string{"curl -s http://localhost:4999/api/bootstrap", "curl -d a=b http://127.0.0.1:4999/api/tasks", "python3 -c 'open(\"http://127.0.0.1:4999/api\")'"} {
		done := ask(s, context.Background(), chat, bash(command))
		step := pending(t, s, chat.ID)
		if len(step.Scopes) != 0 {
			t.Fatalf("%s can be remembered", command)
		}
		decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
		answered(t, done)
	}
	done := ask(s, context.Background(), chat, bash("curl -d a=b http://127.0.0.1:3000/x"))
	if step := pending(t, s, chat.ID); len(step.Scopes) == 0 {
		t.Fatalf("another local service cannot be remembered: %#v", step)
	} else {
		decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
	}
	answered(t, done)
	s.Address = ""
	done = ask(s, context.Background(), chat, bash("curl -d a=c http://127.0.0.1:3000/x"))
	step := pending(t, s, chat.ID)
	if len(step.Scopes) != 0 {
		t.Fatal("remembered although the address could be Relay's")
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
	answered(t, done)
}

// The agent goes on while an ask waits, and a late answer runs exactly that call, once.
func TestALateAnswerIsUsedOnceForTheSameCall(t *testing.T) {
	s, _, _ := fixture(t)
	patience(t, 30*time.Millisecond, 60*time.Millisecond)
	chat, _ := runningTurn(t, s)
	ctx, dir := context.Background(), gitRepo(t)
	push := at("git push origin main", dir)
	o := answered(t, ask(s, ctx, chat, push))
	if o.decision != "deny" || !strings.Contains(o.reason, "Go on") {
		t.Fatalf("the agent was not told to go on: %#v", o)
	}
	step := pending(t, s, chat.ID)
	// Other work runs meanwhile, and asking again does not make a second card.
	if o := answered(t, ask(s, ctx, chat, at("git status", dir))); o.decision != "allow" {
		t.Fatalf("other work stalled: %#v", o)
	}
	if o := answered(t, ask(s, ctx, chat, push)); o.decision != "deny" || !strings.Contains(o.reason, "Finish your turn") {
		t.Fatalf("%#v", o)
	}
	if current, _ := s.Get(chat.ID); len(current.Messages[0].Approvals) != 1 {
		t.Fatalf("the same step was asked twice: %#v", current.Messages[0].Approvals)
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"})
	// A different push is not covered.
	other := ask(s, ctx, chat, at("git push origin other", dir))
	if o := answered(t, other); o.decision != "deny" {
		t.Fatalf("an answer covered another call: %#v", o)
	}
	if o := answered(t, ask(s, ctx, chat, push)); o.decision != "allow" {
		t.Fatalf("the late answer was lost: %#v", o)
	}
	if o := answered(t, ask(s, ctx, chat, push)); o.decision != "deny" {
		t.Fatalf("one answer ran the step twice: %#v", o)
	}
	// A late denial reaches the agent too.
	for _, a := range func() []Approval { c, _ := s.Get(chat.ID); return c.Messages[0].Approvals }() {
		if a.Status == "pending" {
			decide(t, s, chat.ID, map[string]any{"approvalId": a.ID, "decision": "deny", "reason": "Not yet"})
		}
	}
	if o := answered(t, ask(s, ctx, chat, push)); o.decision != "deny" || !strings.Contains(o.reason, "Not yet") {
		t.Fatalf("the late denial was lost: %#v", o)
	}
}

// What the person saw is what runs: new commits, new edits or a changed file ask again.
func TestALateAnswerDoesNotCoverWhatChangedSince(t *testing.T) {
	s, _, _ := fixture(t)
	patience(t, 20*time.Millisecond, 20*time.Millisecond)
	chat, _ := runningTurn(t, s)
	ctx, dir := context.Background(), gitRepo(t)
	body := filepath.Join(dir, "body.md")
	write := func(text string) {
		if err := os.WriteFile(body, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	for command, change := range map[string]func(){
		"git push origin main":                func() { gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "two") },
		"gh pr comment 1 --body-file body.md": func() { write("two") },
		"git reset --hard":                    func() { write("three") },
	} {
		answered(t, ask(s, ctx, chat, at(command, dir)))
		step := pending(t, s, chat.ID)
		decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"})
		change()
		if o := answered(t, ask(s, ctx, chat, at(command, dir))); o.decision != "deny" {
			t.Fatalf("%s ran although what it acts on changed", command)
		}
		again := pending(t, s, chat.ID)
		if again.ID == step.ID {
			t.Fatal("not asked again")
		}
		decide(t, s, chat.ID, map[string]any{"approvalId": again.ID, "decision": "deny"})
	}
}

func fakeClaude(t *testing.T, s *Service) (log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "prompts")
	script := filepath.Join(t.TempDir(), "claude")
	source := "#!/bin/sh\ncat >> " + log + "\nprintf '%s\\n' '" + `{"type":"system","subtype":"init","session_id":"sess-1"}` + "' '" + `{"type":"result","is_error":false,"result":"Done.","session_id":"sess-1"}` + "'\n"
	if err := os.WriteFile(script, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	service := task.ConfigurationService{Store: s.Store}
	config, _ := service.Read()
	obj(obj(config.Value["harnesses"])["claude"])["command"] = script
	if _, err := service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	return log
}

// An ask outlives its turn and a restart. Allowing it later continues the chat, once.
func TestAnAskSurvivesARestartAndItsAnswerContinuesTheChat(t *testing.T) {
	s, db, _ := fixture(t)
	fakeClaude(t, s)
	patience(t, 20*time.Millisecond, 20*time.Millisecond)
	chat, _ := runningTurn(t, s)
	dir := gitRepo(t)
	for _, command := range []string{"git push origin main", "gh pr comment 1 -b hi"} {
		answered(t, ask(s, context.Background(), chat, at(command, dir)))
	}
	restored, err := New(db, s.Worker, s.WorkerArgs, s.Environment, s.Actions)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	items, err := restored.Pending()
	if err != nil || len(items) != 2 {
		t.Fatalf("asks lost in a restart: %#v %v", items, err)
	}
	ids := []any{}
	for _, item := range items {
		ids = append(ids, item["approval"].(Approval).ID)
	}
	// Both are answered at once, and the chat continues with one message about both.
	decide(t, restored, chat.ID, map[string]any{"approvalIds": ids, "decision": "allow"})
	m := waitMessage(t, restored, chat.ID, 1)
	if !strings.Contains(m.Question, "git push origin main") || !strings.Contains(m.Question, "gh pr comment 1") {
		t.Fatalf("continued with: %s", m.Question)
	}
	time.Sleep(50 * time.Millisecond)
	if current, _ := restored.Get(chat.ID); len(current.Messages) != 2 {
		t.Fatalf("one answer continued the chat %d times", len(current.Messages)-1)
	}
	// The continued turn makes the same call, which runs without a new ask.
	restored.mu.Lock()
	restored.turns[chat.ID] = m.ID
	restored.mu.Unlock()
	if o := answered(t, ask(restored, context.Background(), chat, at("git push origin main", dir))); o.decision != "allow" {
		t.Fatalf("the answer did not survive: %#v", o)
	}
}

// Closing Relay keeps a waiting ask; stopping the turn withdraws it.
func TestClosingKeepsAWaitingAsk(t *testing.T) {
	s, _, _ := fixture(t)
	chat, _ := runningTurn(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	done := ask(s, ctx, chat, bash("git push origin main"))
	step := pending(t, s, chat.ID)
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	cancel()
	answered(t, done)
	if a := approval(t, s, chat.ID, step.ID); a.Status != "pending" {
		t.Fatalf("closing Relay lost the ask: %#v", a)
	}
	s.mu.Lock()
	s.closed = false
	s.mu.Unlock()
}

func TestSeveralAsksAreAnsweredTogether(t *testing.T) {
	s, db, _, _ := gateFixture(t)
	chat, _ := runningTurn(t, s)
	save(t, db, planTask("plan-1", "focused"))
	ctx := context.Background()
	one, two := ask(s, ctx, chat, bash("git push origin a")), ask(s, ctx, chat, bash("git push origin b"))
	plan := ask(s, ctx, chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": map[string]any{"action": "approve_plan", "taskId": planID}, "tool_use_id": "toolu_1"})
	deadline := time.Now().Add(5 * time.Second)
	pushes, gated := []any{}, ""
	for len(pushes) < 2 || gated == "" {
		pushes, gated = []any{}, ""
		current, _ := s.Get(chat.ID)
		for _, a := range current.Messages[0].Approvals {
			if a.Preview != nil {
				gated = a.ID
			} else {
				pushes = append(pushes, a.ID)
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the asks did not arrive")
		}
	}
	for _, ids := range [][]any{append([]any{gated}, pushes...), {pushes[0], pushes[0]}, {}, {pushes[0], "missing"}} {
		if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalIds": ids, "decision": "allow"}); err == nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	decide(t, s, chat.ID, map[string]any{"approvalIds": pushes, "decision": "allow"})
	if answered(t, one).decision != "allow" || answered(t, two).decision != "allow" {
		t.Fatal("an answered step did not run")
	}
	select {
	case <-plan:
		t.Fatal("a plan approval was answered with the group")
	case <-time.After(50 * time.Millisecond):
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": gated, "decision": "deny"})
	answered(t, plan)
}

// A late plan approval still acts only on the plan the person saw, and only once.
func TestALateRelayDecisionIsPinnedToWhatWasShown(t *testing.T) {
	s, db, _, _ := gateFixture(t)
	patience(t, 20*time.Millisecond, 20*time.Millisecond)
	chat, _ := runningTurn(t, s)
	save(t, db, planTask("plan-1", "focused"))
	input := map[string]any{"action": "approve_plan", "taskId": planID}
	call := map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_1"}
	answered(t, ask(s, context.Background(), chat, call))
	step := pending(t, s, chat.ID)
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err == nil {
		t.Fatal("an unanswered decision ran")
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"})
	save(t, db, planTask("plan-2", "focused"))
	if o := answered(t, ask(s, context.Background(), chat, call)); o.decision != "deny" {
		t.Fatal("an approval carried over to a new plan")
	}
	step = pending(t, s, chat.ID)
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "allow"})
	if o := answered(t, ask(s, context.Background(), chat, call)); o.decision != "allow" {
		t.Fatalf("%#v", o)
	}
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err == nil {
		t.Fatal("one answer approved twice")
	}
}

// Deleting a file asks unless git has all of it.
func TestDeletingWhatGitKeepsDoesNotAsk(t *testing.T) {
	s, _, _ := fixture(t)
	patience(t, 10*time.Millisecond, 10*time.Millisecond)
	chat, _ := runningTurn(t, s)
	dir := gitRepo(t)
	for _, name := range []string{"clean.txt", "edited.txt", "sub/a.txt"} {
		_ = os.MkdirAll(filepath.Join(dir, "sub"), 0700)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-qm", "files")
	_ = os.WriteFile(filepath.Join(dir, "edited.txt"), []byte("y"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "new.txt"), []byte("y"), 0600)
	for command, want := range map[string]string{
		"rm clean.txt": "allow", "rm -r sub": "allow", "cd sub && rm a.txt": "deny", "rm edited.txt": "deny", "rm new.txt": "deny", "rm clean.txt new.txt": "deny", "rm *.txt": "deny", "rm -r .": "deny",
	} {
		if o := answered(t, ask(s, context.Background(), chat, at(command, dir))); o.decision != want {
			t.Errorf("%s: %s, want %s", command, o.decision, want)
		}
	}
}

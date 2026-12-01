//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// refusingActions stands in for Relay while it runs a stage on the task: every reservation is
// refused, as the coordinator refuses one during a job.
type refusingActions struct {
	actions
	asked int
}

func (a *refusingActions) ReserveWorkspace(context.Context, string) (func(), error) {
	a.asked++
	return nil, errors.New("Relay is running a stage on this task; pause it first to change its checkout")
}

func taskTurn(t *testing.T, s *Service) Chat {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": "task-1", "title": "Task", "status": "running", "repository": map[string]any{"id": "repo"}})
	if err := s.Store.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
	chat, err := s.CreateMode("Operator", "task-1", operatorMode)
	if err != nil {
		t.Fatal(err)
	}
	chat, err = s.update(chat.ID, func(c *Chat) error {
		c.Messages = append(c.Messages, Message{ID: "m1", Question: "What is failing?", Status: "running", ToolCalls: []ToolCall{}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.turns[chat.ID] = "m1"
	s.mu.Unlock()
	return chat
}

func toolCall(name string, input map[string]any) map[string]any {
	return map[string]any{"tool_name": name, "tool_input": input, "tool_use_id": "toolu_" + name}
}

// A task operator answers a question while Relay runs a stage: reading runs without touching the
// stage's checkout; a step that could change the checkout is refused with the reason.
func TestTaskOperatorReadsDuringAStageAndIsRefusedWrites(t *testing.T) {
	s, _, _ := fixture(t)
	a := &refusingActions{}
	s.Actions = a
	chat := taskTurn(t, s)
	finish := s.startClaim(chat)
	defer finish()
	ctx := context.Background()
	for _, params := range []map[string]any{
		toolCall("Read", map[string]any{"file_path": "/x/main.go"}),
		toolCall("Grep", map[string]any{"pattern": "TODO"}),
		bash("git status && git log --oneline -5 | head"),
		bash("rg -n failing . 2>/dev/null | wc -l"),
		toolCall("mcp__relay__get_task", map[string]any{"taskId": "task-1"}),
	} {
		if o := answered(t, ask(s, ctx, chat, params)); o.decision != "allow" {
			t.Fatalf("a read was refused during a stage: %v %#v", params, o)
		}
	}
	if a.asked != 0 {
		t.Fatalf("reads reserved the checkout %d times", a.asked)
	}
	for _, params := range []map[string]any{
		toolCall("Edit", map[string]any{"file_path": "/x/main.go"}),
		bash("git commit -am fix"),
		bash("echo hi > notes.txt"),
		bash("npm test"),
	} {
		o := answered(t, ask(s, ctx, chat, params))
		if o.decision != "deny" || !strings.Contains(o.reason, "running a stage") || !strings.Contains(o.reason, "Read-only steps still work") {
			t.Fatalf("a write ran during a stage: %v %#v", params, o)
		}
	}
	if a.asked != 4 {
		t.Fatalf("writes asked for the checkout %d times", a.asked)
	}
}

// The first write reserves the checkout once for the rest of the turn; the turn's end releases it.
func TestTaskOperatorReservesOnFirstWriteUntilTheTurnEnds(t *testing.T) {
	s, _, _ := fixture(t)
	a := &reservingActions{}
	s.Actions = a
	chat := taskTurn(t, s)
	finish := s.startClaim(chat)
	ctx := context.Background()
	if o := answered(t, ask(s, ctx, chat, bash("cat go.mod"))); o.decision != "allow" || a.reserved != 0 {
		t.Fatalf("a read reserved: %#v %d", o, a.reserved)
	}
	for _, params := range []map[string]any{toolCall("Write", map[string]any{"file_path": "/x/a"}), bash("gofmt -w main.go")} {
		if o := answered(t, ask(s, ctx, chat, params)); o.decision != "allow" {
			t.Fatalf("a write was refused: %#v", o)
		}
	}
	if a.reserved != 1 || a.released != 0 {
		t.Fatalf("checkout not reserved once for the turn: %d/%d", a.reserved, a.released)
	}
	finish()
	finish()
	if a.released != 1 {
		t.Fatalf("turn end did not release the checkout: %d", a.released)
	}
}

func TestChangesCheckout(t *testing.T) {
	for command, writes := range map[string]bool{
		"git status":                         false,
		"git diff HEAD~1 -- main.go":         false,
		"git branch":                         false,
		"git branch -a --list 'relay/*'":     false,
		"git branch feature":                 true,
		"git stash":                          true,
		"git stash list":                     false,
		"git checkout main":                  true,
		"git fetch":                          true,
		"git config --get user.name":         false,
		"git -C /x log --stat":               false,
		"ls -la && cat a.txt | grep x":       false,
		"sed -n 1,20p a.go":                  false,
		"sed -i s/a/b/ a.go":                 true,
		"find . -name '*.go'":                false,
		"find . -name '*.tmp' -delete":       true,
		"go test ./...":                      true,
		"gh pr view 12 --json state":         false,
		"gh pr checkout 12":                  true,
		"curl -s https://example.com":        false,
		"curl -o out.html https://x":         true,
		"cat a > b":                          true,
		"grep -r x . 2>&1 | head":            false,
		"bash -c 'rm -f a'":                  true,
		"echo $(git rev-parse HEAD)":         false,
		"awk '{print > \"f\"}' a":            true,
		"rm a.txt":                           true,
		"sort -o sorted.txt a.txt":           true,
		"git worktree list && git remote -v": false,
	} {
		if got := shellChangesCheckout(command); got != writes {
			t.Errorf("%q: changes checkout %v, want %v", command, got, writes)
		}
	}
	if changesCheckout("Read", nil) || changesCheckout("mcp__relay__run_task_action", nil) || !changesCheckout("Edit", nil) || !changesCheckout("NotebookEdit", nil) || !changesCheckout("SomeNewTool", nil) {
		t.Fatal("tool classification is wrong")
	}
}

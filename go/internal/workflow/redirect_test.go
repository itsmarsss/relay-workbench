//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
)

// redirectFixture runs an agent that records its prompt, notes when another copy is still alive,
// and works until released.
func redirectFixture(t *testing.T) (*Coordinator, *store.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	c, db, id, _ := coordinatorFixture(t, `if [ -f "$RELAY_DIR/pid" ] && kill -0 "$(cat "$RELAY_DIR/pid")" 2>/dev/null; then touch "$RELAY_DIR/overlap"; fi
echo $$ > "$RELAY_DIR/pid"
cat > "$RELAY_DIR/prompt"
touch "$RELAY_DIR/started"
while [ ! -f "$RELAY_DIR/release" ]; do sleep 0.05; done
printf '%s\n' '`+stageFinal()+`'`)
	c.env["RELAY_DIR"] = dir
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(dir, "started"))
	return c, db, id, dir
}

func redirect(c *Coordinator, id string, body map[string]any) error {
	_, err := c.Control(context.Background(), id, "redirect", body)
	return err
}

func TestRedirectRestartsTheStageWithTheDirection(t *testing.T) {
	c, db, id, dir := redirectFixture(t)
	stage := coordinatorTask(t, db, id)["stage"]

	// A request that cannot be saved is refused while the agent keeps working.
	for _, body := range []map[string]any{{"message": "  "}, {"message": "x", "standing": "yes"}, {"message": "x", "stage": "implement"}, {"message": "x", "taskRevision": "old"}} {
		if err := redirect(c, id, body); err == nil {
			t.Fatalf("accepted %v", body)
		}
	}
	if value := coordinatorTask(t, db, id); value["status"] != "running" || len(array(value["attempts"])) != 1 {
		t.Fatalf("a refused redirect disturbed the run: %v", value["status"])
	}

	if err := os.Remove(filepath.Join(dir, "started")); err != nil {
		t.Fatal(err)
	}
	if err := redirect(c, id, map[string]any{"message": "Look at the parser first.", "standing": true}); err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(dir, "started"))
	value := coordinatorTask(t, db, id)
	attempts := array(value["attempts"])
	if value["stage"] != stage || len(attempts) != 2 || object(attempts[0])["status"] != "interrupted" || object(attempts[1])["stage"] != stage {
		t.Fatalf("attempts after redirect: %#v", attempts)
	}
	prompt, _ := os.ReadFile(filepath.Join(dir, "prompt"))
	if !strings.Contains(string(prompt), "Look at the parser first.") {
		t.Fatal("the new run was not given the direction")
	}
	if rows := direction.List(value); len(rows) != 1 || !rows[0].Standing {
		t.Fatalf("directions: %#v", rows)
	}
	_ = os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
	waitCoordinator(t, c, id)
	if _, err := os.Stat(filepath.Join(dir, "overlap")); err == nil {
		t.Fatal("the new agent started before the old one had stopped")
	}
	if value = coordinatorTask(t, db, id); value["status"] != "awaiting_plan" {
		t.Fatalf("status %v", value["status"])
	}

	// At the gate nothing is running: the plan keeps waiting and nothing is saved.
	err := redirect(c, id, map[string]any{"message": "Too late"})
	if value = coordinatorTask(t, db, id); err == nil || !strings.Contains(err.Error(), "no agent is running") || value["status"] != "awaiting_plan" || len(direction.List(value)) != 1 {
		t.Fatalf("redirect at the gate: %v, %v", err, value["status"])
	}
}

func TestConcurrentRedirectsNeverRunTwoAgents(t *testing.T) {
	c, db, id, dir := redirectFixture(t)
	var wait sync.WaitGroup
	results := make(chan error, 4)
	for _, message := range []string{"one", "two", "three", "four"} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			results <- redirect(c, id, map[string]any{"message": message})
		}()
	}
	wait.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	if saved := len(direction.List(value)); accepted == 0 || saved != accepted {
		t.Fatalf("%d redirects accepted, %d directions saved", accepted, saved)
	}
	if _, err := os.Stat(filepath.Join(dir, "overlap")); err == nil {
		t.Fatal("two agents ran at once")
	}
	if value["status"] != "awaiting_plan" {
		t.Fatalf("status %v", value["status"])
	}
}

// What the task looks like once the run has let go is not always what the person redirected.
func TestRedirectRespectsWhateverHappenedWhileStopping(t *testing.T) {
	for name, race := range map[string]struct {
		after map[string]any
		held  string
		want  string
		saved bool
	}{
		"plan ready":             {after: map[string]any{"status": "awaiting_plan", "stage": "plan"}, want: "waiting for your decision"},
		"result ready":           {after: map[string]any{"status": "awaiting_final", "stage": "review"}, want: "waiting for your decision"},
		"complete":               {after: map[string]any{"status": "completed"}, want: "complete"},
		"person took over":       {after: map[string]any{"status": "manual"}, held: "manual", want: "hand control back"},
		"terminal opened":        {after: map[string]any{"status": "paused"}, held: "agent-terminal", want: "agent terminal"},
		"unapproved code stage":  {after: map[string]any{"status": "paused", "stage": "implement"}, want: "approved approach"},
		"open decision":          {after: map[string]any{"status": "blocked", "blockerDecision": map[string]any{"id": "d"}}, want: "pending decision"},
		"stopped, nothing moved": {after: map[string]any{"status": "paused"}, saved: true},
	} {
		t.Run(name, func(t *testing.T) {
			c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
			if _, err := c.Start(id); err != nil {
				t.Fatal(err)
			}
			waitCoordinator(t, c, id)
			value := coordinatorTask(t, db, id)
			value["status"], value["stage"] = "running", "plan"
			saved(t, db, value)
			job := &coordinatorJob{done: make(chan struct{})}
			job.cancel = func() {
				for key, item := range race.after {
					value[key] = item
				}
				raw, _ := json.Marshal(value)
				_ = db.Save(raw, nil)
				delete(c.jobs, id)
				if race.held != "" {
					c.jobs[id] = &coordinatorJob{cancel: func() {}, done: make(chan struct{}), kind: race.held}
				}
				close(job.done)
			}
			c.mu.Lock()
			c.jobs[id] = job
			c.mu.Unlock()
			err := redirect(c, id, map[string]any{"message": "Change course"})
			if race.held != "" {
				c.mu.Lock()
				held := c.jobs[id]
				delete(c.jobs, id)
				close(held.done)
				c.mu.Unlock()
			}
			waitCoordinator(t, c, id)
			after := coordinatorTask(t, db, id)
			if race.saved {
				if err != nil || len(direction.List(after)) != 1 || after["status"] != "awaiting_plan" {
					t.Fatalf("%v, status %v", err, after["status"])
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), race.want) || !strings.Contains(err.Error(), "not saved") {
				t.Fatalf("error %v", err)
			}
			if len(direction.List(after)) != 0 || after["status"] != race.after["status"] {
				t.Fatalf("a refused redirect changed the task: %v", after["status"])
			}
		})
	}
}

func TestRedirectRefusesTasksSomethingElseHolds(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "exit 1")
	for kind, status := range map[string]string{"manual": "manual", "agent-terminal": "paused", "followup": "running", "": "queued"} {
		value := coordinatorTask(t, db, id)
		value["status"] = status
		saved(t, db, value)
		c.mu.Lock()
		c.jobs[id] = &coordinatorJob{cancel: func() { t.Errorf("stopped a %q job", kind) }, done: make(chan struct{}), kind: kind}
		c.mu.Unlock()
		if err := redirect(c, id, map[string]any{"message": "Change course"}); err == nil {
			t.Errorf("redirected a task held by %q", kind)
		}
		c.mu.Lock()
		delete(c.jobs, id)
		c.mu.Unlock()
		if len(direction.List(coordinatorTask(t, db, id))) != 0 {
			t.Errorf("%q: saved a refused direction", kind)
		}
	}
}

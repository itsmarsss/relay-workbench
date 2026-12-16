//go:build darwin || linux

package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/workspace"
)

func setConcurrency(t *testing.T, db *store.Store, limit int) {
	t.Helper()
	service := task.ConfigurationService{Store: db}
	config, err := service.Read()
	if err != nil {
		t.Fatal(err)
	}
	config.Value["concurrency"] = float64(limit)
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
}

func neighbour(t *testing.T, db *store.Store, title string) string {
	t.Helper()
	created, err := (task.ConfigurationService{Store: db}).CreateTask(map[string]any{"title": title, "repositoryId": "repo", "routing": map[string]any{"investigate": "codex", "plan": "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	return text(created["id"])
}

// overlapAgent is an agent that marks itself running, waits (up to a few seconds) for another
// agent to be running at the same time, records whether one was, and finishes.
func overlapAgent() string {
	return "cat >/dev/null\nmkdir -p \"$RELAY_RUNNING\"\ntouch \"$RELAY_RUNNING/$$\"\n" +
		"i=0; while [ $i -lt 100 ]; do n=$(ls \"$RELAY_RUNNING\" | wc -l); if [ $n -ge 2 ]; then touch \"$RELAY_OVERLAP\"; break; fi; sleep 0.05; i=$((i+1)); done\n" +
		"rm -f \"$RELAY_RUNNING/$$\"\nprintf '%s\\n' '" + stageFinal() + "'"
}

// Two tasks in separate worktrees of one repository run their stages at the same time: neither
// waits for the other's whole job, as they did when the repository was held for a job.
func TestStagesInTwoWorktreesOfOneRepositoryOverlap(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, overlapAgent())
	dir := t.TempDir()
	c.env["RELAY_RUNNING"], c.env["RELAY_OVERLAP"] = filepath.Join(dir, "running"), filepath.Join(dir, "overlap")
	setConcurrency(t, db, 2)
	other := neighbour(t, db, "Neighbour")
	for _, task := range []string{id, other} {
		if _, err := c.Start(task); err != nil {
			t.Fatal(err)
		}
	}
	waitCoordinator(t, c, id)
	waitCoordinator(t, c, other)
	for _, task := range []string{id, other} {
		if value := coordinatorTask(t, db, task); value["status"] != "awaiting_plan" {
			t.Fatalf("task did not reach its plan: %v %v", value["status"], value["error"])
		}
	}
	if _, err := os.Stat(c.env["RELAY_OVERLAP"]); err != nil {
		t.Fatal("stages in two worktrees of one repository never ran at the same time")
	}
	if root := text(coordinatorTask(t, db, id)["workspaceRoot"]); root == text(coordinatorTask(t, db, other)["workspaceRoot"]) {
		t.Fatal("the tasks shared a checkout")
	}
}

// The concurrency setting limits agents: with one slot the second task waits, says why, and
// health counts one running and one queued.
func TestConcurrencyLimitsAgentsAndSaysWhatIsQueued(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, overlapAgent())
	dir := t.TempDir()
	c.env["RELAY_RUNNING"], c.env["RELAY_OVERLAP"] = filepath.Join(dir, "running"), filepath.Join(dir, "overlap")
	setConcurrency(t, db, 1)
	other := neighbour(t, db, "Neighbour")
	for _, task := range []string{id, other} {
		if _, err := c.Start(task); err != nil {
			t.Fatal(err)
		}
	}
	sawQueued := false
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && !sawQueued {
		running, queued, _ := c.Load()
		for _, task := range []string{id, other} {
			if waiting := c.WaitingFor(task); waiting != nil && strings.Contains(text(waiting["reason"]), "agent slot: 1 of 1 in use") && running == 1 && queued == 1 {
				sawQueued = true
			}
		}
		if running > 1 {
			t.Fatalf("%d agents ran with one slot", running)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawQueued {
		t.Fatal("a task waiting for a slot did not say so")
	}
	waitCoordinator(t, c, id)
	waitCoordinator(t, c, other)
	waitCoordinator(t, c, id)
	if _, err := os.Stat(c.env["RELAY_OVERLAP"]); err == nil {
		t.Fatal("two agents ran at once with concurrency 1")
	}
	for _, task := range []string{id, other} {
		if value := coordinatorTask(t, db, task); value["status"] != "awaiting_plan" || c.WaitingFor(task) != nil {
			t.Fatalf("queued task did not run: %v %v", value["status"], value["error"])
		}
	}
	if running, queued, _ := c.Load(); running != 0 || queued != 0 {
		t.Fatalf("health still counts work: %d running, %d queued", running, queued)
	}
}

// A person's decision on one task never waits for another task's stage in the same repository.
func TestAcceptAndApproveDoNotWaitOnAnotherTasksStage(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	setConcurrency(t, db, 2)
	configService := task.ConfigurationService{Store: db}
	config, _ := configService.Read()
	object(config.Value["harnesses"])["claude"] = object(config.Value["harnesses"])["codex"]
	if _, err := configService.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	other := neighbour(t, db, "Neighbour")
	for _, task := range []string{id, other} {
		if _, err := c.Start(task); err != nil {
			t.Fatal(err)
		}
		waitCoordinator(t, c, task)
	}
	// The neighbour now runs a long stage.
	config, _ = configService.Read()
	program := text(object(object(config.Value["harnesses"])["codex"])["command"])
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch \""+marker+"\"\ncat >/dev/null\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, other)
	value["status"], value["stage"] = "paused", "investigate"
	saved(t, db, value)
	if _, err := c.Resume(other); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("neighbour stage did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Accept on this task: it must come back at once (here refused on its merits), not wait.
	value = coordinatorTask(t, db, id)
	value["status"] = "awaiting_final"
	saved(t, db, value)
	raw, _ := db.Get(id)
	quick, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	started := time.Now()
	_, err := c.Accept(quick, id, store.TaskRevision(raw))
	cancel()
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStageBusy) || time.Since(started) > 3*time.Second {
		t.Fatalf("accept waited on another task's stage: %v after %s", err, time.Since(started))
	}
	// Approve on this task: recorded at once, and its own stage starts while the neighbour's runs.
	value["status"] = "awaiting_plan"
	saved(t, db, value)
	gate := coordinatorTask(t, db, id)
	raw, _ = db.Get(id)
	if err = os.WriteFile(program, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	quick, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = c.Approve(quick, id, "a", "", text(completedPlanAttempt(gate)["id"]), store.TaskRevision(raw)); err != nil {
		t.Fatalf("approve waited or failed beside another task's stage: %v", err)
	}
	waitCoordinator(t, c, id)
	if value = coordinatorTask(t, db, id); value["stage"] == "investigate" || len(array(value["attempts"])) <= 2 {
		t.Fatalf("approved task did not run beside the neighbour: %v %v", value["status"], value["error"])
	}
	if status := coordinatorTask(t, db, other)["status"]; status != "running" {
		t.Fatalf("neighbour stopped: %v", status)
	}
	if err = c.Pause(other); err != nil {
		t.Fatal(err)
	}
}

// Approving while an agent terminal is open on the task says so at once instead of timing out.
func TestApproveWithAnAgentTerminalOpenSaysWhatHoldsIt(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	c.mu.Lock()
	c.jobs[id] = &coordinatorJob{kind: "agent-terminal", cancel: func() {}, done: make(chan struct{})}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.jobs, id); c.mu.Unlock() }()
	gate := coordinatorTask(t, db, id)
	raw, _ := db.Get(id)
	started := time.Now()
	_, err := c.Approve(context.Background(), id, "a", "", text(completedPlanAttempt(gate)["id"]), store.TaskRevision(raw))
	if err == nil || !strings.Contains(err.Error(), "close the agent terminal") || !errors.Is(err, ErrStageBusy) || time.Since(started) > time.Second {
		t.Fatalf("approve beside a terminal: %v after %s", err, time.Since(started))
	}
}

// The repository lock serialises the operations that change shared Git state, in order, says who
// holds it, gives up after its bound, and is free again after a cancelled wait.
func TestRepositoryLockSerialisesSharedGitOperations(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	other, third := neighbour(t, db, "Neighbour"), neighbour(t, db, "Third")
	var mu sync.Mutex
	inside, overlapped := 0, false
	order := []string{}
	hold := func(owner string, entered chan<- struct{}, release <-chan struct{}) func(context.Context, func() error) error {
		return func(context.Context, func() error) error {
			mu.Lock()
			inside++
			overlapped = overlapped || inside > 1
			order = append(order, owner)
			mu.Unlock()
			if entered != nil {
				close(entered)
			}
			if release != nil {
				<-release
			} else {
				time.Sleep(50 * time.Millisecond)
			}
			mu.Lock()
			inside--
			mu.Unlock()
			return nil
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- c.withGitLock(context.Background(), id, "adding a worktree", hold(id, entered, release))
	}()
	<-entered
	done := make(chan error, 2)
	go func() { done <- c.withGitLock(context.Background(), other, "pushing relay/x", hold(other, nil, nil)) }()
	waitFor(t, func() bool {
		w := c.waitingReason(other)
		return strings.Contains(w, `task "Investigate" is adding a worktree`)
	})
	go func() {
		done <- c.withGitLock(context.Background(), third, "removing a worktree", hold(third, nil, nil))
	}()
	waitFor(t, func() bool { return strings.Contains(c.waitingReason(third), "queued first") })
	close(release)
	for _, ch := range []chan error{first, done, done} {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}
	if overlapped || strings.Join(order, ",") != strings.Join([]string{id, other, third}, ",") {
		t.Fatalf("repository operations overlapped or ran out of order: %v %v", overlapped, order)
	}
	// Another process (here another registry, as another Relay would be) holding the repository
	// bounds the wait.
	commons, err := c.commonDirs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	outside, err := workspace.NewWriterRegistry().Acquire(third, commons)
	if err != nil {
		t.Fatal(err)
	}
	previous := gitLockWait
	gitLockWait = 300 * time.Millisecond
	defer func() { gitLockWait = previous }()
	if err = c.withGitLock(context.Background(), id, "fetching", hold(id, nil, nil)); err == nil || !strings.Contains(err.Error(), "stayed busy") {
		t.Fatalf("a held repository was waited on without bound: %v", err)
	}
	// A cancelled wait leaves nothing queued, and the lock is free once its holder lets go.
	cancelled, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Wait for the lock itself. Resolving the Git directory can take longer than
	// a fixed delay, especially when several agents are using the machine.
	gitLockWait = previous
	go func() { done <- c.withGitLock(cancelled, id, "fetching", hold(id, nil, nil)) }()
	waitFor(t, func() bool { return c.waitingReason(id) != "" })
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: %v", err)
	}
	outside.Release()
	c.mu.Lock()
	queued := len(c.gitQueue)
	c.mu.Unlock()
	if queued != 0 || c.waitingReason(id) != "" {
		t.Fatalf("a cancelled wait stayed queued: %d %q", queued, c.waitingReason(id))
	}
	if err = c.withGitLock(context.Background(), id, "fetching", hold(id, nil, nil)); err != nil {
		t.Fatal(err)
	}
}

// Pausing a task releases its checkout; a stale lock file left by a process that died blocks
// nothing after a restart.
func TestCancellationAndRestartReleaseCheckouts(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	c, db, id, _ := coordinatorFixture(t, "touch \"$RELAY_MARKER\"\ncat >/dev/null\nsleep 30")
	c.env["RELAY_MARKER"] = marker
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(marker); return err == nil })
	if _, _, err := c.reserveCheckouts(context.Background(), id, "acceptance", false); err == nil || !strings.Contains(err.Error(), "a stage on this task") {
		t.Fatalf("a running stage's checkout was not held: %v", err)
	}
	if err := c.Pause(id); err != nil {
		t.Fatal(err)
	}
	lease, _, err := c.reserveCheckouts(context.Background(), id, "acceptance", false)
	if err != nil {
		t.Fatalf("pause did not release the checkout: %v", err)
	}
	lease.Release()
	_, files, err := c.checkoutTargets(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(files[0], []byte(`{"pid":999999,"taskId":"gone"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c.Close()
	worker, _ := os.Executable()
	restarted, err := NewCoordinator(db, worker, []string{"-test.run=^TestStageWorker$", "--"}, map[string]string{"RELAY_STAGE_WORKER": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	lease, _, err = restarted.reserveCheckouts(context.Background(), id, "acceptance", false)
	if err != nil {
		t.Fatalf("a stale lock file blocked the checkout after a restart: %v", err)
	}
	lease.Release()
}

func (c *Coordinator) waitingReason(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waits[id].reason
}

func waitFor(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Raising the concurrency setting lets a job that is already waiting for a slot start, without a
// restart or requeue.
func TestWaitingJobFollowsARaisedConcurrencySetting(t *testing.T) {
	previous := slotRecheck
	slotRecheck = 20 * time.Millisecond
	t.Cleanup(func() { slotRecheck = previous })
	c, db, _, _ := coordinatorFixture(t, "exit 0")
	service := task.ConfigurationService{Store: db}
	config, err := service.Read()
	if err != nil {
		t.Fatal(err)
	}
	config.Value["concurrency"] = float64(1)
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	if err = c.acquire(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	acquired := make(chan error, 1)
	go func() { acquired <- c.acquire(context.Background(), 1) }()
	select {
	case err = <-acquired:
		t.Fatalf("second job started with one slot in use: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	config, err = service.Read()
	if err != nil {
		t.Fatal(err)
	}
	config.Value["concurrency"] = float64(2)
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-acquired:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting job ignored the raised concurrency setting")
	}
}

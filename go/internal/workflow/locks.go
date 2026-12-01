package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"relay.local/relay/internal/workspace"
)

// One writer per worktree. Each task's own checkout has exactly one writer at a time: the task's
// job (a stage, publication, a follow-up, a branch update, a pull request check, cleanup), the
// person's terminal on it, or an operator chat turn that has started editing it. They all hold the
// task's checkout lease (c.checkouts), which also takes an OS lock file in the repository's shared
// Git directory, so another Relay process cannot write the same checkout either. Tasks in separate
// worktrees of one repository run side by side, up to the concurrency setting.
//
// State every worktree of a repository shares (the worktree list, branches and other refs,
// remote-tracking refs) is changed only under the repository lock (c.repos, an OS lock on the
// shared Git directory), held for the seconds an operation that changes it takes: adding or
// removing a worktree, saving checkpoint refs, fetching and pushing. Waiters queue in order and give
// up after gitLockWait; a holder's operation is cut off after gitLockHold. Commits a stage makes on
// its own branch need no repository lock: Git updates each ref under its own lock file, and the
// index is per worktree.
//
// A person's decision (accept, approve, pause, resolve a blocker) never waits on another task: it
// takes no repository lock, and a checkout lease it needs is tried once and, if held, refused with
// what holds it.

var (
	gitLockWait = 10 * time.Minute
	gitLockHold = 10 * time.Minute
)

type waitNote struct {
	reason string
	since  time.Time
}

type gitTicket struct {
	owner string
	roots []string
}

// setWait records what a task is waiting for (empty clears it) and tells the board when it changes.
func (c *Coordinator) setWait(id, reason string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	if c.waits == nil {
		c.waits = map[string]waitNote{}
	}
	current, exists := c.waits[id]
	changed := false
	switch {
	case reason == "" && exists:
		delete(c.waits, id)
		changed = true
	case reason != "" && (!exists || current.reason != reason):
		since := time.Now()
		if exists {
			since = current.since
		}
		c.waits[id] = waitNote{reason, since}
		changed = true
	}
	c.mu.Unlock()
	if changed {
		c.store.NotifyChange()
	}
}

// WaitingFor says what a queued task is waiting for, or nil when it waits for nothing.
func (c *Coordinator) WaitingFor(id string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	note, ok := c.waits[id]
	if !ok || c.jobs[id] == nil {
		return nil
	}
	return map[string]any{"reason": note.reason, "since": timestamp(note.since)}
}

// Load counts agents holding a work slot, jobs waiting for a slot or a lock, and pull request
// checks.
func (c *Coordinator) Load() (running, queued, monitoring int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, job := range c.jobs {
		if job.kind == "monitor" {
			monitoring++
		} else if _, waiting := c.waits[id]; waiting {
			queued++
		}
	}
	return c.active, queued, monitoring
}

// describeLocked names who holds a reservation, for "waiting for …" and "in use by …". self is the
// task asking. Callers hold c.mu.
func (c *Coordinator) describeLocked(owner string, pid int, self string) string {
	if pid != 0 && pid != os.Getpid() {
		if owner != "" {
			return fmt.Sprintf("another Relay process (pid %d, task %s)", pid, owner)
		}
		return fmt.Sprintf("another Relay process (pid %d)", pid)
	}
	if owner == self && owner != "" {
		if use := c.checkoutUse[owner]; use != "" {
			return use + " on this task"
		}
		return "other work on this task"
	}
	if owner == "repository-setup" {
		return "repository setup"
	}
	name := "another task"
	if raw, err := c.store.Get(owner); err == nil {
		var value map[string]any
		if json.Unmarshal(raw, &value) == nil && text(value["title"]) != "" {
			name = fmt.Sprintf("task %q", truncateTitle(text(value["title"])))
		}
	}
	if use := c.checkoutUse[owner]; use != "" {
		return name + " (" + use + ")"
	}
	return name
}

// commonDirs resolves the shared Git directory of each of the task's repositories, in task order.
func (c *Coordinator) commonDirs(ctx context.Context, id string) ([]string, error) {
	select {
	case c.scans <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.scans }()
	return c.repositoryRoots(ctx, id)
}

// checkoutTargets lists the task's checkouts and the lock file for each.
func (c *Coordinator) checkoutTargets(ctx context.Context, id string) ([]string, []string, error) {
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, nil, errors.New("invalid task state")
	}
	entries, err := profiles(value)
	if err != nil {
		return nil, nil, err
	}
	commons, err := c.commonDirs(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if len(commons) != len(entries) {
		return nil, nil, errors.New("task repositories changed")
	}
	roots, files := make([]string, 0, len(entries)), make([]string, 0, len(entries))
	for i, entry := range entries {
		root := text(entry["workspaceRoot"])
		if root == "" && object(entry["workspaceCleanup"])["status"] == "removed" {
			continue // a checkout cleaned up already has nothing left to hold
		}
		if root == "" || text(entry["workspace"]) == "" {
			return nil, nil, errors.New("task workspaces are incomplete")
		}
		file, err := workspace.CheckoutLockFile(commons[i], root)
		if err != nil {
			return nil, nil, err
		}
		roots, files = append(roots, root), append(files, file)
	}
	if len(roots) == 0 {
		return nil, nil, errors.New("task workspaces are incomplete")
	}
	return roots, files, nil
}

// reserveCheckouts takes the task's checkout lease for use (what it is for, as in "a stage"). With
// wait, it waits for whoever holds it, saying so on the task; without, it refuses at once and says
// who holds it. Release the lease when done.
func (c *Coordinator) reserveCheckouts(ctx context.Context, id, use string, wait bool) (*workspace.Lease, []string, error) {
	roots, files, err := c.checkoutTargets(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if wait {
		defer c.setWait(id, "")
	}
	for {
		c.mu.Lock()
		lease, holder, err := c.acquireCheckoutsLocked(id, use, roots, files)
		changed := c.changed
		c.mu.Unlock()
		if err == nil || holder == "" {
			return lease, roots, err
		}
		if !wait {
			return nil, nil, err
		}
		c.setWait(id, "Waiting for "+holder+" to release this task's checkout")
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-changed:
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// tryCheckoutsLocked takes the task's checkout lease once, for a caller already holding c.mu.
func (c *Coordinator) tryCheckoutsLocked(ctx context.Context, id, use string) (*workspace.Lease, []string, error) {
	roots, files, err := c.checkoutTargets(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	lease, _, err := c.acquireCheckoutsLocked(id, use, roots, files)
	return lease, roots, err
}

// acquireCheckoutsLocked tries the checkout lease once. When someone holds it, it returns who
// (holder) with a busy error. Callers hold c.mu.
func (c *Coordinator) acquireCheckoutsLocked(id, use string, roots, files []string) (*workspace.Lease, string, error) {
	if c.closed {
		return nil, "", errors.New("Relay is shutting down")
	}
	lease, err := c.checkouts.AcquireLocked(id, roots, files)
	if err == nil {
		if c.checkoutUse == nil {
			c.checkoutUse = map[string]string{}
		}
		c.checkoutUse[id] = use
		return lease, "", nil
	}
	var held *workspace.HeldError
	if !errors.As(err, &held) {
		return nil, "", err
	}
	holder := c.describeLocked(held.Owner, held.PID, id)
	return nil, holder, busyError{"this task's checkout is in use by " + holder + "; try again when it finishes"}
}

// withGitLock runs fn under the task's repository lock (see the top of this file): operation says
// what it does ("adding a worktree"), for anyone waiting. fn's context ends after gitLockHold.
func (c *Coordinator) withGitLock(ctx context.Context, id, operation string, fn func(context.Context, func() error) error) error {
	roots, err := c.commonDirs(ctx, id)
	if err != nil {
		return err
	}
	return c.withGitLockOn(ctx, id, operation, roots, fn)
}

func (c *Coordinator) withGitLockOn(ctx context.Context, owner, operation string, roots []string, fn func(context.Context, func() error) error) error {
	ticket := &gitTicket{owner: owner, roots: roots}
	c.mu.Lock()
	c.gitQueue = append(c.gitQueue, ticket)
	c.mu.Unlock()
	dequeue := func() {
		for i, queued := range c.gitQueue {
			if queued == ticket {
				c.gitQueue = append(c.gitQueue[:i:i], c.gitQueue[i+1:]...)
				break
			}
		}
	}
	defer func() {
		c.mu.Lock()
		dequeue()
		c.notifyLocked()
		c.mu.Unlock()
	}()
	waitCtx, cancel := context.WithTimeout(ctx, gitLockWait)
	defer cancel()
	waited := false
	var lease *workspace.Lease
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return errors.New("Relay is shutting down")
		}
		reason := ""
		if ahead := c.gitAheadLocked(ticket); ahead != nil {
			reason = "Waiting for the repository: " + c.describeLocked(ahead.owner, 0, owner) + " is queued first"
		} else {
			var err error
			lease, err = c.repos.Acquire(owner, roots)
			if err == nil {
				if c.gitOps == nil {
					c.gitOps = map[string]string{}
				}
				c.gitOps[owner] = operation
				dequeue()
				c.mu.Unlock()
				break
			}
			var held *workspace.HeldError
			if !errors.As(err, &held) {
				c.mu.Unlock()
				return err
			}
			holder := c.describeLocked(held.Owner, held.PID, owner)
			if op := c.gitOps[held.Owner]; op != "" && (held.PID == 0 || held.PID == os.Getpid()) {
				holder += " is " + op
			} else {
				holder += " holds it"
			}
			reason = "Waiting for the repository: " + holder
		}
		changed := c.changed
		c.mu.Unlock()
		c.setWait(owner, reason)
		waited = true
		select {
		case <-waitCtx.Done():
			c.setWait(owner, "")
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return busyError{fmt.Sprintf("the repository stayed busy for %s (%s); try again", gitLockWait, reason)}
		case <-changed:
		case <-time.After(250 * time.Millisecond):
		}
	}
	if waited {
		c.setWait(owner, "")
	}
	defer func() {
		c.mu.Lock()
		lease.Release()
		delete(c.gitOps, owner)
		c.notifyLocked()
		c.mu.Unlock()
	}()
	holdCtx, cancelHold := context.WithTimeout(ctx, gitLockHold)
	defer cancelHold()
	return lease.Protect(owner, roots, func(revalidate func() error) error { return fn(holdCtx, revalidate) })
}

// withSourceLock runs fn under the repository lock of the repository at source, for work that
// belongs to no task (repository setup).
func (c *Coordinator) withSourceLock(ctx context.Context, source, operation string, fn func(context.Context) error) error {
	common, err := (workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}).CommonDirectory(ctx, workspace.Profile{Path: source})
	if err != nil {
		return err
	}
	return c.withGitLockOn(ctx, "repository-setup", operation, []string{common}, func(ctx context.Context, _ func() error) error { return fn(ctx) })
}

// fetchLocked fetches one branch under the repository lock: it updates a remote-tracking ref every
// worktree shares.
func (c *Coordinator) fetchLocked(ctx context.Context, git workspace.Runner, id, root, remote, branch string) (commit string, found bool, err error) {
	err = c.withGitLock(ctx, id, "fetching "+remote+"/"+branch, func(ctx context.Context, _ func() error) error {
		var fetchErr error
		commit, found, fetchErr = git.FetchBranch(ctx, root, remote, branch)
		return fetchErr
	})
	return commit, found, err
}

// gitAheadLocked returns an earlier waiter for any of the ticket's repositories, which goes first.
func (c *Coordinator) gitAheadLocked(ticket *gitTicket) *gitTicket {
	for _, queued := range c.gitQueue {
		if queued == ticket {
			return nil
		}
		for _, a := range queued.roots {
			for _, b := range ticket.roots {
				if a == b {
					return queued
				}
			}
		}
	}
	return nil
}

// stageGitLock gives a stage the short repository lock for the shared git state it changes.
func (c *Coordinator) stageGitLock(id string) func(context.Context, string, func(context.Context) error) error {
	return func(ctx context.Context, operation string, fn func(context.Context) error) error {
		return c.withGitLock(ctx, id, operation, func(ctx context.Context, _ func() error) error { return fn(ctx) })
	}
}

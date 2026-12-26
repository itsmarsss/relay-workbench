package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"relay.local/relay/internal/catalog"
	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/issue"
	"relay.local/relay/internal/process"
	"relay.local/relay/internal/recovery"
	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/verification"
	"relay.local/relay/internal/workspace"
)

type coordinatorJob struct {
	cancel context.CancelFunc
	done   chan struct{}
	kind   string
	// openingID identifies one interactive launch until its terminal is live.
	openingID string
	// preempted marks a pull request check stopped so a person's action could run (see yieldMonitor).
	preempted bool
	// writing marks the monitor job whose agent writes a repository's status script.
	writing bool
}

var errTaskNoLongerActive = errors.New("task no longer active")

// Coordinator supervises workflow and publication jobs in isolated workspaces.
type Coordinator struct {
	store  *store.Store
	worker string
	args   []string
	env    map[string]string
	area   *workspace.WorktreeArea
	// registry holds a task's checkouts for one operation (a stage, setup, a checkpoint) in
	// this process; checkouts holds them for a whole job, a terminal or an operator turn, across
	// processes too; repos is the short repository lock on shared Git state (see locks.go).
	registry  *workspace.Registry
	checkouts *workspace.Registry
	repos     *workspace.Registry
	checks    chan struct{}
	stages    *StageRunner
	mu        sync.Mutex
	jobs      map[string]*coordinatorJob
	// waits says what each queued job is waiting for; checkoutUse what each task holds its
	// checkout lease for; gitOps what each repository lock holder is doing; gitQueue and slotQueue
	// keep waiters for the repository lock and for work slots in order.
	waits        map[string]waitNote
	checkoutUse  map[string]string
	gitOps       map[string]string
	gitQueue     []*gitTicket
	slotQueue    []uint64
	slotSeq      uint64
	scans        chan struct{}
	active       int
	watching     int
	changed      chan struct{}
	closed       bool
	terminals    bool
	taskAgentURL string
	catalog      *catalog.Catalog
	monitorStop  chan struct{}
	monitorDone  chan struct{}
	monitorKick  chan struct{}
	histories    historyCache
}

func NewCoordinator(db *store.Store, worker string, args []string, env map[string]string) (*Coordinator, error) {
	if db == nil || worker == "" {
		return nil, errors.New("workflow coordinator needs an owned store and worker")
	}
	area, err := workspace.NewWorktreeArea(db)
	if err != nil {
		return nil, err
	}
	registry := workspace.NewRegistry()
	c := &Coordinator{store: db, worker: worker, args: append([]string(nil), args...), env: map[string]string{}, area: area, registry: registry, checkouts: workspace.NewRegistry(), repos: workspace.NewWriterRegistry(), checks: make(chan struct{}, 1), jobs: map[string]*coordinatorJob{}, scans: make(chan struct{}, 4), changed: make(chan struct{}), monitorKick: make(chan struct{}, 1)}
	for key, value := range env {
		c.env[key] = value
	}
	c.stages = &StageRunner{Store: db, Registry: registry}
	if err = c.recoverInterrupted(); err != nil {
		return nil, err
	}
	if err = c.recoverScriptRuns(); err != nil {
		return nil, err
	}
	c.catalog = &catalog.Catalog{Worker: c.worker, Args: c.args, Environment: c.env}
	c.monitorStop = make(chan struct{})
	c.monitorDone = make(chan struct{})
	go c.monitorLoop()
	return c, nil
}

func (c *Coordinator) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}
func (c *Coordinator) Running() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.jobs)
}

// Workload separates short PR observations from task agents in health reports.
func (c *Coordinator) Workload() (running, monitoring int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, job := range c.jobs {
		if job.kind == "monitor" {
			monitoring++
		} else {
			running++
		}
	}
	return
}

func (c *Coordinator) update(id string, change func(map[string]any) error, event map[string]any) (map[string]any, error) {
	for retry := 0; retry < 5; retry++ {
		raw, err := c.store.Get(id)
		if err != nil {
			return nil, err
		}
		var value map[string]any
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return nil, errors.New("invalid stored task")
		}
		if err = change(value); err != nil {
			return nil, err
		}
		next, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var entry json.RawMessage
		if event != nil {
			entry, err = json.Marshal(event)
			if err != nil {
				return nil, err
			}
		}
		saved, err := c.store.CompareAndSwap(id, raw, next, entry)
		if errors.Is(err, store.ErrTaskChanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(saved, &value) != nil {
			return nil, errors.New("invalid saved task")
		}
		return value, nil
	}
	return nil, errors.New("task changed repeatedly; retry the action")
}

func (c *Coordinator) recoverInterrupted() error {
	rows, err := c.store.All()
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var item map[string]any
		if json.Unmarshal(raw, &item) != nil || item == nil {
			return errors.New("invalid stored task")
		}
		id, status := text(item["id"]), text(item["status"])
		auxiliary := false
		for _, item := range array(item["deliveryRuns"]) {
			run := object(item)
			if run["status"] == "running" || run["status"] == "queued" {
				auxiliary = true
			}
		}
		entries := array(item["repositories"])
		if len(entries) <= 1 {
			entries = []any{item}
		}
		for _, value := range entries {
			entry := object(value)
			for _, key := range []string{"delivery", "publicationMonitor", "branchUpdate", "pushUpdate"} {
				state := object(entry[key])
				if state["status"] == "running" || state["status"] == "queued" {
					auxiliary = true
				}
			}
		}
		if status != "running" && status != "queued" && status != "manual" && object(item["checkpointRestore"])["status"] != "preparing" && !auxiliary {
			continue
		}
		_, err = c.update(id, func(current map[string]any) error {
			if current["status"] == "manual" {
				// Nothing of Relay's was running: the person's terminal closed with the restart.
				current["status"] = "interrupted"
				current["error"] = "Relay restarted while you had control, so your terminal closed. Your changes are kept; take control again or resume."
				current["interruption"] = map[string]any{"reason": "restart", "at": timestamp(time.Now()), "stage": current["stage"], "manual": true}
			} else if current["status"] == "running" || current["status"] == "queued" {
				// Relay stopped without shutting down cleanly (a crash, a killed process).
				markRestartInterrupted(current, time.Now())
			}
			if restore := object(current["checkpointRestore"]); restore["status"] == "preparing" {
				restore["status"] = "interrupted"
				current["status"] = "blocked"
				current["error"] = "Checkpoint restoration was interrupted. Retained worktrees need inspection before retrying."
			}
			if err := c.store.SetMeta("terminal:"+id, `{"active":false}`); err != nil {
				return err
			}
			entries := array(current["repositories"])
			if len(entries) <= 1 {
				entries = []any{current}
			}
			for _, value := range entries {
				entry := object(value)
				for _, key := range []string{"delivery", "publicationMonitor", "branchUpdate", "pushUpdate"} {
					state := object(entry[key])
					if (state["status"] == "running" || state["status"] == "queued") && key == "publicationMonitor" {
						// A pull request check is only an observation: keep the last result and check again soon.
						state["status"], state["finishedAt"], state["nextCheckAt"] = "complete", timestamp(time.Now()), timestamp(time.Now().Add(time.Minute))
					} else if state["status"] == "running" || state["status"] == "queued" {
						state["status"] = "interrupted"
						state["finishedAt"] = timestamp(time.Now())
						state["summary"] = "Relay stopped during this operation; workspace and evidence retained."
					}
				}
			}
			for _, value := range array(current["deliveryRuns"]) {
				run := object(value)
				if run["status"] == "running" || run["status"] == "queued" {
					if run["stage"] == "followup" && run["status"] == "running" {
						current["status"], current["stage"], current["error"] = "blocked", "verify", "A follow-up was interrupted; verify retained source before accepting again."
						current["verifiedFingerprint"], current["reviewedFingerprint"] = nil, nil
					}
					run["status"] = "interrupted"
					run["finishedAt"] = timestamp(time.Now())
				}
			}
			for _, value := range array(current["attempts"]) {
				attempt := object(value)
				if text(attempt["status"]) == "running" {
					attempt["status"], attempt["finishedAt"] = "interrupted", timestamp(time.Now())
				}
			}
			return nil
		}, map[string]any{"type": "interrupted", "summary": "Workflow interrupted by Relay shutdown; workspace retained."})
		if err != nil {
			return err
		}
	}
	return nil
}

func profiles(task map[string]any) ([]map[string]any, error) {
	values := array(task["repositories"])
	if len(values) <= 1 {
		values = []any{task}
	}
	if len(values) == 0 || len(values) > 12 {
		return nil, errors.New("selected repositories are required")
	}
	result := make([]map[string]any, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		entry := object(value)
		profile := object(entry["repository"])
		id := text(profile["id"])
		strategy := text(profile["strategy"])
		if id == "" || seen[id] || !filepath.IsAbs(text(profile["path"])) {
			return nil, errors.New("invalid task repository")
		}
		if strategy != "" && strategy != "worktree" && strategy != "managed" && strategy != "attach" {
			return nil, errors.New("unsupported repository workspace strategy")
		}
		seen[id] = true
		result = append(result, entry)
	}
	return result, nil
}

// Each stage's preferred agents, best first, for when the routed one is not installed.
var stagePreference = map[string][]string{
	"triage":      {"pi", "codex", "claude"},
	"investigate": {"codex", "claude", "pi"},
	"plan":        {"claude", "codex", "pi"},
	"implement":   {"codex", "claude", "pi"},
	"review":      {"claude", "codex", "pi"},
}

var agentNames = map[string]string{"claude": "Claude Code", "codex": "Codex", "pi": "Pi"}

// rerouteUnavailable moves a stage routed to an agent that is turned off or not installed to
// the best available one, so a machine with a single agent CLI can run every stage. It returns
// a line per change, for the task's activity.
func rerouteUnavailable(value map[string]any, enabled map[string]bool) []string {
	routing := object(value["routing"])
	if routing == nil {
		return nil
	}
	notes := []string{}
	for _, stage := range []string{"triage", "investigate", "plan", "implement", "review"} {
		current := text(routing[stage])
		if current == "" || enabled[current] {
			continue
		}
		for _, candidate := range stagePreference[stage] {
			if enabled[candidate] {
				routing[stage] = candidate
				notes = append(notes, fmt.Sprintf("%s isn't available, so %s uses %s.", agentNames[current], stageNameFor(stage), agentNames[candidate]))
				break
			}
		}
	}
	return notes
}

func stageNameFor(stage string) string {
	return map[string]string{"triage": "triage", "investigate": "investigation", "plan": "planning", "implement": "implementation", "review": "review"}[stage]
}

func enabledAgents(config map[string]any) (map[string]bool, map[string]harness.Config) {
	enabled, configs := map[string]bool{}, map[string]harness.Config{}
	for _, id := range []string{"codex", "claude", "pi"} {
		h := object(object(config["harnesses"])[id])
		command := text(h["command"])
		_, lookupErr := exec.LookPath(command)
		enabled[id] = h["enabled"] == true && command != "" && lookupErr == nil
		configs[id] = harness.Config{Command: command, Model: text(h["model"]), Effort: text(h["effort"])}
	}
	return enabled, configs
}

// Start is called only by an authenticated local user. It never skips the
// approach gate and refuses unsupported profiles before creating workspaces.
func (c *Coordinator) Start(id string) (map[string]any, error) {
	return c.enqueue(id, false)
}

// Resume only restarts a read-only stage after every retained workspace and
// setup result has been revalidated. It never recreates a partial workspace.
func (c *Coordinator) Resume(id string) (map[string]any, error) {
	return c.enqueue(id, true)
}

func (c *Coordinator) enqueue(id string, resume bool) (map[string]any, error) {
	c.yieldMonitor(id)
	return c.enqueueMode(id, resume, false)
}

func (c *Coordinator) enqueueMode(id string, resume, automatic bool) (map[string]any, error) {
	return c.enqueueWith(id, resume, automatic, nil)
}

// enqueueWith queues the task and, in the same write, applies change (when given): the task is
// changed only if it is really queued.
func (c *Coordinator) enqueueWith(id string, resume, automatic bool, change func(map[string]any) error) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("Relay is shutting down")
	}
	if job := c.jobs[id]; job != nil {
		if job.kind == "agent-terminal" {
			return nil, errors.New("close the agent terminal on this task before Relay runs a stage")
		}
		return nil, busyLocked(job)
	}
	if len(c.jobs) >= 256 {
		return nil, errors.New("workflow queue is full")
	}
	rawDemo, demoErr := c.store.Get(id)
	var demoValue map[string]any
	if demoErr != nil {
		return nil, demoErr
	}
	if json.Unmarshal(rawDemo, &demoValue) != nil {
		return nil, errors.New("invalid task")
	}
	if object(demoValue["migration"])["readOnly"] == true {
		return nil, errors.New("imported history is read-only; create a fresh draft")
	}
	if demoValue["demo"] == true {
		return c.enqueueDemoLocked(id, resume, automatic, change)
	}
	config, err := (task.ConfigurationService{Store: c.store}).Read()
	if err != nil {
		return nil, err
	}
	enabled, configs := enabledAgents(config.Value)
	var rerouted []string
	var limit int
	if value, ok := config.Value["concurrency"].(float64); ok {
		limit = int(value)
	}
	if limit < 1 || limit > 8 {
		return nil, errors.New("invalid concurrency setting")
	}
	var timeout time.Duration
	var repairLimit int
	var recoveryLimit int
	var publicationResume *publicationPrepared
	result, err := c.update(id, func(value map[string]any) error {
		if change != nil {
			if err := change(value); err != nil {
				return err
			}
		}
		status := text(value["status"])
		autoGate := automatic && (status == "awaiting_plan" || status == "awaiting_final")
		if autoGate {
			meta, exists, err := c.store.GetMeta("automation:" + id)
			var delegation map[string]any
			if err != nil || !exists || json.Unmarshal([]byte(meta), &delegation) != nil || delegation["enabled"] != true {
				return errors.New("Auto delegation is no longer enabled")
			}
		}
		if !resume && status != "draft" {
			return errors.New("start requires a draft task")
		}
		if resume && !autoGate && status != "paused" && status != "interrupted" && status != "blocked" {
			return errors.New("task cannot resume in its current state")
		}
		entries, err := profiles(value)
		if err != nil {
			return err
		}
		if resume {
			stage := text(value["stage"])
			if stage != "triage" && stage != "investigate" && stage != "plan" && stage != "implement" && stage != "verify" && stage != "review" {
				return errors.New("this stage cannot resume in the preview")
			}
			if (stage == "implement" || stage == "verify" || stage == "review") && !harness.HasApprovedApproach(value) {
				return errors.New("implementation requires an approved approach")
			}
			for _, entry := range entries {
				// A preflight refusal created no checkout and ran no stage.
				// An explicit resume may safely retry that preparation.
				if text(entry["workspaceRoot"]) == "" && entry["workspaceDraft"] == nil && len(array(value["attempts"])) == 0 && (stage == "investigate" || stage == "triage") {
					continue
				}
				// A setup command that failed, or a preparation that left nothing on disk, can
				// run again: nothing has been done in that workspace yet.
				if setupRetryable(entry) || abandonedDraft(entry) {
					continue
				}
				if err := partialWorkspace(entry); err != nil {
					return err
				}
				if text(entry["workspaceRoot"]) == "" || entry["workspaceDraft"] != nil || entry["setupCompleted"] != true && object(value["checkpointRestore"])["status"] != "complete" {
					return errors.New("workspace or setup is incomplete; inspect retained work before continuing")
				}
			}
			if recovery := object(value["publicationRecovery"]); recovery != nil && recovery["active"] == true {
				attemptID, repositoryID, base, content := text(recovery["attemptId"]), text(recovery["repositoryId"]), text(recovery["baseCommit"]), text(recovery["content"])
				same, valid := recovery["sameContent"].(bool)
				entry := publicationEntry(value, repositoryID)
				delivery := object(entry["delivery"])
				if !valid || attemptID == "" || repositoryID == "" || base == "" || content == "" || text(delivery["id"]) != attemptID {
					return errors.New("publication recovery is incomplete; inspect retained work before continuing")
				}
				publicationResume = &publicationPrepared{AttemptID: attemptID, RepositoryID: repositoryID, BaseCommit: base, Content: content, SameContent: same}
			}
			if decision := object(value["blockerDecision"]); decision != nil && decision["resolved"] != true {
				return errors.New("resolve the pending decision before resuming")
			}
			value["loopGuardAcknowledgedAt"], value["loopGuard"] = len(array(value["attempts"])), nil
			value["debugVerificationRequests"] = nil
		}
		rerouted = rerouteUnavailable(value, enabled)
		routing := object(value["routing"])
		needed := []string{"investigate", "plan"}
		if value["preset"] == "investigate" {
			needed = []string{"investigate"}
		}
		if resume && text(value["stage"]) == "plan" {
			needed = []string{"plan"}
		}
		if resume && (text(value["stage"]) == "implement" || text(value["stage"]) == "verify") {
			needed = []string{"implement", "review"}
		}
		if resume && text(value["stage"]) == "review" {
			needed = []string{"review"}
		}
		if value["smartRouting"] == true && (!resume || text(value["stage"]) == "triage") {
			needed = append(needed, "triage")
		}
		for _, stage := range needed {
			if !enabled[text(routing[stage])] {
				return fmt.Errorf("configured agent for %s is unavailable", stage)
			}
		}
		minutes, _ := config.Value["timeoutMinutes"].(float64)
		if override, ok := object(value["execution"])["timeoutMinutes"].(float64); ok {
			minutes = override
		}
		if minutes < 1 || minutes > 240 || minutes != float64(int(minutes)) {
			return errors.New("invalid workflow timeout")
		}
		timeout = time.Duration(minutes) * time.Minute
		repairLimit, err = repairRounds(config.Value, value)
		if err != nil {
			return err
		}
		recoveryLimit, err = recoveryAttempts(config.Value, value)
		if err != nil {
			return err
		}
		if !resume {
			value["stage"] = "investigate"
			if value["smartRouting"] == true {
				value["stage"] = "triage"
			}
		}
		if !autoGate {
			value["status"] = "queued"
			delete(value, "interruption")
		}
		value["error"] = nil
		return nil
	}, map[string]any{"type": "queued", "summary": "Workflow queued for investigation or planning."})
	if err != nil {
		return nil, err
	}
	if len(rerouted) > 0 {
		_, _ = c.store.Event(id, mustJSON(map[string]any{"type": "routing", "source": "relay", "summary": strings.Join(rerouted, " ")}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &coordinatorJob{cancel: cancel, done: make(chan struct{})}
	c.jobs[id] = job
	if publicationResume != nil {
		go c.runPublication(ctx, id, publicationResume.RepositoryID, publicationResume.AttemptID, limit, timeout, repairLimit, recoveryLimit, enabled, configs, job, publicationResume)
	} else {
		go c.run(ctx, id, limit, timeout, repairLimit, recoveryLimit, enabled, configs, job)
	}
	return result, nil
}

func repairRounds(config, value map[string]any) (int, error) {
	limit, _ := config["maxRepairRounds"].(float64)
	if override, ok := object(value["execution"])["maxRepairRounds"].(float64); ok {
		limit = override
	}
	if limit < 1 || limit > 10 || limit != float64(int(limit)) {
		return 0, errors.New("invalid repair limit")
	}
	return int(limit), nil
}

func recoveryAttempts(config, value map[string]any) (int, error) {
	limit, _ := config["maxRecoveryAttempts"].(float64)
	if override, ok := object(value["execution"])["maxRecoveryAttempts"].(float64); ok {
		limit = override
	}
	if limit < 0 || limit > 5 || limit != float64(int(limit)) {
		return 0, errors.New("invalid recovery limit")
	}
	return int(limit), nil
}

func (c *Coordinator) waitAtGate(ctx context.Context, id, expected string) error {
	if ctx == nil {
		return errors.New("decision context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	job := c.jobs[id]
	c.mu.Unlock()
	if job == nil {
		return nil
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || text(value["status"]) != expected {
		return busyError{"this task is " + text(value["status"]) + " now, not " + expected + "; refresh and try again"}
	}
	switch job.kind {
	case "agent-terminal":
		// The terminal is the job: waiting would only time out. Say what to do instead.
		return busyError{"close the agent terminal on this task (or switch it to take control) before deciding; Relay runs nothing on the task while it is open"}
	case "setup-terminal", "manual":
		return busyLocked(job)
	case "monitor":
		// A pull request check is only an observation; it yields to the person.
		c.yieldMonitor(id)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case <-job.done:
		return nil
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.mu.Lock()
		err := error(busyError{"the previous stage is still finishing; retry the decision"})
		if current := c.jobs[id]; current == job && job.kind != "" {
			err = busyLocked(job)
		}
		c.mu.Unlock()
		return err
	}
}

// Approve records an explicit human decision before scheduling any code edits.
func (c *Coordinator) Approve(ctx context.Context, id, optionID, note, attemptID, revision string) (map[string]any, error) {
	if err := c.waitAtGate(ctx, id, "awaiting_plan"); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.jobs[id] != nil || len(c.jobs) >= 256 {
		return nil, errors.New("workflow is busy or Relay is shutting down")
	}
	config, err := (task.ConfigurationService{Store: c.store}).Read()
	if err != nil {
		return nil, err
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	if revision == "" || store.TaskRevision(raw) != revision {
		return nil, errors.New("Proposal changed; refresh before approving")
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid task state")
	}
	if value["demo"] == true {
		approved, err := (Service{Store: c.store}).ApproveExpected(id, optionID, note, Authorization{Human: true}, attemptID, revision)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(approved, &value) != nil {
			return nil, errors.New("invalid approved demo")
		}
		c.startDemoLocked(id)
		return value, nil
	}
	entries, err := profiles(value)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if text(entry["workspaceRoot"]) == "" || entry["workspaceDraft"] != nil || entry["setupCompleted"] != true && object(value["checkpointRestore"])["status"] != "complete" {
			return nil, errors.New("workspace or setup is incomplete; inspect retained work before continuing")
		}
	}
	enabled, configs := enabledAgents(config.Value)
	routing := object(value["routing"])
	for _, stage := range []string{"implement", "review"} {
		if !enabled[text(routing[stage])] {
			return nil, fmt.Errorf("configured agent for %s is unavailable", stage)
		}
	}
	limit, _ := config.Value["concurrency"].(float64)
	minutes, _ := config.Value["timeoutMinutes"].(float64)
	if override, ok := object(value["execution"])["timeoutMinutes"].(float64); ok {
		minutes = override
	}
	if limit < 1 || limit > 8 || limit != float64(int(limit)) || minutes < 1 || minutes > 240 || minutes != float64(int(minutes)) {
		return nil, errors.New("invalid workflow settings")
	}
	repairs, err := repairRounds(config.Value, value)
	if err != nil {
		return nil, err
	}
	recoveryLimit, err := recoveryAttempts(config.Value, value)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	approved, err := (Service{Store: c.store}).ApproveExpected(id, optionID, note, Authorization{Human: true}, attemptID, revision)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(approved, &value) != nil {
		return nil, errors.New("invalid approved task")
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &coordinatorJob{cancel: cancel, done: make(chan struct{})}
	c.jobs[id] = job
	go c.run(ctx, id, int(limit), time.Duration(minutes)*time.Minute, repairs, recoveryLimit, enabled, configs, job)
	return value, nil
}

// Accept requires an explicit human action and rechecks every workspace and
// both kinds of reservation immediately before recording final acceptance.
func (c *Coordinator) Accept(ctx context.Context, id, revision string) (map[string]any, error) {
	if ctx == nil {
		return nil, errors.New("acceptance context is required")
	}
	if err := c.waitAtGate(ctx, id, "awaiting_final"); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed || c.jobs[id] != nil || len(c.jobs) >= 256 {
		c.mu.Unlock()
		return nil, errors.New("workflow is busy or Relay is shutting down")
	}
	jobCtx, cancel := context.WithCancel(ctx)
	job := &coordinatorJob{cancel: cancel, done: make(chan struct{}), kind: "accept"}
	c.jobs[id] = job
	c.mu.Unlock()
	var checkoutLease *workspace.Lease
	defer func() {
		cancel()
		c.mu.Lock()
		if checkoutLease != nil {
			checkoutLease.Release()
		}
		delete(c.jobs, id)
		c.notifyLocked()
		close(job.done)
		c.mu.Unlock()
	}()
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	if revision == "" || store.TaskRevision(raw) != revision {
		return nil, errors.New("Task changed; refresh before accepting")
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) == nil && value["demo"] == true {
		accepted, err := (Service{Store: c.store}).AcceptDemo(id, Authorization{Human: true})
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(accepted, &value) != nil {
			return nil, errors.New("invalid accepted demo")
		}
		value["taskRevision"] = store.TaskRevision(accepted)
		return value, nil
	}
	if json.Unmarshal(raw, &value) != nil || value == nil || text(value["status"]) != "awaiting_final" || value["demo"] == true {
		return nil, errors.New("task is not awaiting a live final review")
	}
	entries, err := stageWorkspaces(value)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(entries))
	for _, entry := range entries {
		roots = append(roots, entry.root)
	}
	// Acceptance only inspects this task's own checkout: it takes no work slot and no repository
	// lock, so it never waits on another task. A checkout someone else holds is refused at once.
	var checkoutRoots []string
	checkoutLease, checkoutRoots, err = c.reserveCheckouts(jobCtx, id, "acceptance", false)
	if err != nil {
		return nil, err
	}
	lease, err := c.registry.Acquire(id, roots)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	inspector := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	var accepted json.RawMessage
	err = checkoutLease.Protect(id, checkoutRoots, func(revalidate func() error) error {
		var acceptErr error
		accepted, acceptErr = (Service{Store: c.store}).AcceptVerifiedExpected(jobCtx, id, Authorization{Human: true}, lease, inspector, revalidate, revision)
		return acceptErr
	})
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(accepted, &value) != nil {
		return nil, errors.New("invalid accepted task")
	}
	acceptedRevision := store.TaskRevision(accepted)
	value["taskRevision"] = acceptedRevision
	if pending := object(value["publicationRecovery"]); pending != nil && pending["awaitingHuman"] == true && text(pending["repositoryId"]) != "" {
		repositoryID := text(pending["repositoryId"])
		go func() {
			<-job.done
			if _, resumeErr := c.Publish(context.Background(), id, acceptedRevision, repositoryID); resumeErr != nil {
				current, getErr := c.store.Get(id)
				var task map[string]any
				if getErr == nil && json.Unmarshal(current, &task) == nil {
					delivery := object(publicationEntry(task, repositoryID)["delivery"])
					if status := text(delivery["status"]); status == "queued" || status == "running" || status == "complete" {
						return
					}
				}
				event, _ := json.Marshal(map[string]any{"type": "publication", "source": "relay", "repositoryId": repositoryID, "summary": "Publication did not resume automatically: " + resumeErr.Error()})
				_, _ = c.store.Event(id, event)
			}
		}()
	}
	return value, nil
}

// Resolve records a human choice against the exact blocker that was displayed.
// Retrying starts a fresh debugger; replanning requires a new approach approval.
func (c *Coordinator) Resolve(ctx context.Context, id, revision, decisionID, resolution, optionID, note string) (map[string]any, error) {
	if err := c.waitAtGate(ctx, id, "blocked"); err != nil {
		return nil, err
	}
	// equivalent and update_check answer a configured check that verification did not run exactly:
	// accept the closest command it ran for this result, or make that command the configured one.
	if resolution != "retry" && resolution != "replan" && resolution != "pause" && resolution != "environmental" && resolution != "equivalent" && resolution != "update_check" {
		return nil, errors.New("choose a valid blocker resolution")
	}
	if resolution == "environmental" && len(strings.TrimSpace(note)) < 10 {
		return nil, errors.New("say why the failure is environmental (for example, it fails on main too)")
	}
	if len(utf16.Encode([]rune(note))) > 10000 || strings.ContainsRune(note, '\x00') {
		return nil, errors.New("blocker direction is too long or invalid")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.jobs[id] != nil || len(c.jobs) >= 256 {
		return nil, errors.New("workflow is busy or Relay is shutting down")
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid stored task")
	}
	// Say so when there is nothing to decide, rather than suggesting the decision moved.
	decision := object(value["blockerDecision"])
	if text(value["status"]) != "blocked" || decision == nil || decision["resolved"] == true {
		return nil, errors.New("this task has no open decision; refresh to see its current state, or retry the stage")
	}
	if revision == "" || store.TaskRevision(raw) != revision || decisionID == "" || text(decision["id"]) != decisionID {
		return nil, errors.New("Blocker changed; refresh before deciding")
	}
	if (resolution == "equivalent" || resolution == "update_check") && (text(decision["kind"]) != "configured_check" || object(decision["closest"]) == nil || object(decision["missing"]) == nil) {
		return nil, errors.New("only a configured check with a passing closest command can be accepted as equivalent")
	}
	if resolution == "environmental" && decision["waiver"] == false {
		return nil, errors.New("this decision is not about a failed check, so it cannot be waived as environmental")
	}
	var selected map[string]any
	if optionID != "" {
		for _, item := range array(decision["options"]) {
			candidate := object(item)
			if text(candidate["id"]) == optionID {
				if selected != nil {
					return nil, errors.New("ambiguous blocker option")
				}
				selected = candidate
			}
		}
		if selected == nil || text(selected["title"]) == "" || text(selected["description"]) == "" || text(selected["tradeoffs"]) == "" {
			return nil, errors.New("choose a current debugging option")
		}
	}
	var limit, repairs, recoveryLimit int
	var timeout time.Duration
	var enabled map[string]bool
	var configs map[string]harness.Config
	if resolution != "pause" {
		entries, err := profiles(value)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if text(entry["workspaceRoot"]) == "" || entry["workspaceDraft"] != nil || entry["setupCompleted"] != true && object(value["checkpointRestore"])["status"] != "complete" {
				return nil, errors.New("workspace or setup is incomplete; inspect retained work before continuing")
			}
		}
		config, err := (task.ConfigurationService{Store: c.store}).Read()
		if err != nil {
			return nil, err
		}
		enabled, configs = enabledAgents(config.Value)
		routing := object(value["routing"])
		if resolution == "replan" {
			if value["preset"] == "investigate" || !enabled[text(routing["plan"])] {
				return nil, errors.New("planning is unavailable for this task")
			}
		} else {
			stage := text(value["stage"])
			if stage != "triage" && stage != "investigate" && stage != "plan" && stage != "implement" && stage != "verify" && stage != "review" {
				return nil, errors.New("debugging this stage is not supported")
			}
			if (stage == "implement" || stage == "verify" || stage == "review") && !harness.HasApprovedApproach(value) {
				return nil, errors.New("implementation requires an approved approach")
			}
			if !enabled["codex"] && !enabled["claude"] && !enabled["pi"] {
				return nil, errors.New("no debugger agent is available")
			}
		}
		concurrency, _ := config.Value["concurrency"].(float64)
		minutes, _ := config.Value["timeoutMinutes"].(float64)
		if override, ok := object(value["execution"])["timeoutMinutes"].(float64); ok {
			minutes = override
		}
		if concurrency < 1 || concurrency > 8 || concurrency != float64(int(concurrency)) || minutes < 1 || minutes > 240 || minutes != float64(int(minutes)) {
			return nil, errors.New("invalid workflow settings")
		}
		limit, timeout = int(concurrency), time.Duration(minutes)*time.Minute
		repairs, err = repairRounds(config.Value, value)
		if err != nil {
			return nil, err
		}
		recoveryLimit, err = recoveryAttempts(config.Value, value)
		if err != nil {
			return nil, err
		}
	}
	// A person can attest that a failed check is the environment's, not the change's (it fails
	// on the mainline too, a local service is missing). The verified work goes on to independent
	// review with that note attached; the waiver is recorded and final acceptance stays human.
	var waiver map[string]any
	if resolution == "environmental" || resolution == "equivalent" || resolution == "update_check" {
		if text(value["stage"]) != "verify" {
			if resolution != "environmental" {
				return nil, errors.New("only a blocked verification can accept an equivalent check")
			}
			return nil, errors.New("only a blocked verification can be marked environmental")
		}
		attempts := array(value["attempts"])
		var last map[string]any
		for i := len(attempts) - 1; i >= 0; i-- {
			if candidate := object(attempts[i]); text(candidate["stage"]) == "verify" {
				last = candidate
				break
			}
		}
		fingerprint := text(last["afterFingerprint"])
		if fingerprint == "" || text(last["beforeFingerprint"]) != fingerprint {
			return nil, errors.New("the last verification did not leave a stable workspace to review; retry it instead")
		}
		waiver = map[string]any{"type": "verification_waiver", "source": "user", "at": timestamp(time.Now()), "fingerprint": fingerprint, "attemptId": last["id"], "note": strings.TrimSpace(note)}
		if resolution != "environmental" {
			// The person accepts a command the verifier did run, and which passed on these files, in
			// place of the configured one; updating the check also makes it the configured one.
			waiver["type"], waiver["repositoryId"], waiver["configured"], waiver["equivalent"] = "check_equivalence", decision["repositoryId"], decision["missing"], decision["closest"]
			if resolution == "update_check" {
				waiver["type"] = "check_update"
				if err = c.replaceConfiguredCheck(value, text(decision["repositoryId"]), object(decision["missing"]), object(decision["closest"])); err != nil {
					return nil, err
				}
			}
		}
	}
	decision["resolved"], decision["resolution"] = true, resolution
	value["loopGuardAcknowledgedAt"], value["loopGuard"] = len(array(value["attempts"])), nil
	value["debugVerificationRequests"] = nil
	direction := strings.TrimSpace(note)
	if selected != nil {
		direction = fmt.Sprintf("Debugger direction selected: %s. %s Tradeoffs: %s. %s", text(selected["title"]), text(selected["description"]), text(selected["tradeoffs"]), direction)
	}
	if waiver != nil && resolution == "environmental" {
		direction = "A person marked the failed verification check as environmental, not caused by this change: " + direction + " Review the change on its merits; do not rerun the waived check."
	} else if waiver != nil {
		direction = strings.TrimSpace("A person accepted `" + verification.CommandLine(object(decision["closest"])) + "`, which passed, in place of the configured check `" + verification.CommandLine(object(decision["missing"])) + "` for this result. " + direction)
	}
	if direction != "" {
		messageID, err := stageUUID()
		if err != nil {
			return nil, err
		}
		value["messages"] = append(array(value["messages"]), map[string]any{"id": messageID, "at": timestamp(time.Now()), "role": "user", "text": direction, "delivery": "pending"})
	}
	switch resolution {
	case "environmental", "equivalent", "update_check":
		value["approvals"] = append(array(value["approvals"]), waiver)
		value["verifiedFingerprint"], value["stage"], value["status"], value["repositoryCursor"] = waiver["fingerprint"], "review", "queued", 0
		value["recovery"], value["error"] = nil, nil
	case "pause":
		value["status"] = "paused"
	case "replan":
		value["stage"], value["status"], value["repositoryCursor"] = "plan", "queued", 0
		value["chosenApproach"], value["verifiedFingerprint"], value["reviewedFingerprint"] = nil, nil, nil
		value["round"], value["recovery"], value["error"] = 0, nil, nil
	case "retry":
		var handoff map[string]any
		attempts := array(value["attempts"])
		for i := len(attempts) - 1; i >= 0; i-- {
			if handoff = object(object(attempts[i])["handoff"]); handoff != nil {
				break
			}
		}
		if handoff == nil {
			handoff = map[string]any{"summary": text(value["error"]), "details": "", "evidence": []any{}, "risks": []any{}, "options": []any{}}
		}
		if text(handoff["summary"]) == "" {
			handoff["summary"] = "Diagnose the blocked workflow."
		}
		// A run Relay refused may have reported success. The debugger is told what blocked the task,
		// not that the work passed.
		if failure := text(value["error"]); text(handoff["verdict"]) == "complete" && failure != "" {
			handoff = maps.Clone(handoff)
			handoff["summary"] = failure
		}
		value["recovery"] = nil
		// Trying again after the repair limit grants one more repair round, not a fresh set.
		if text(decision["kind"]) == "repair_limit" && repairs > 0 {
			value["round"] = float64(repairs - 1)
		}
		if recoveryLimit < 1 {
			recoveryLimit = 1
		}
		if _, err = recovery.Blocked(value, handoff, recoveryLimit, true); err != nil {
			return nil, err
		}
	}
	next, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	event, _ := json.Marshal(map[string]any{"type": "decision", "source": "user", "summary": "Blocker decision recorded: " + resolution})
	saved, err := c.store.CompareAndSwap(id, raw, next, event)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(saved, &value) != nil {
		return nil, errors.New("invalid saved task")
	}
	if resolution == "pause" {
		return value, nil
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	job := &coordinatorJob{cancel: cancel, done: make(chan struct{})}
	c.jobs[id] = job
	go c.run(jobCtx, id, limit, timeout, repairs, recoveryLimit, enabled, configs, job)
	return value, nil
}

// replaceConfiguredCheck makes the command verification ran the repository's configured check in
// place of the one it did not run, in Relay's settings and in the task's copy of them. It is only
// called for a person's explicit decision.
func (c *Coordinator) replaceConfiguredCheck(value map[string]any, repositoryID string, missing, closest map[string]any) error {
	replace := func(profile map[string]any) bool {
		changed := false
		checks := array(profile["checks"])
		for index, item := range checks {
			check := object(item)
			if text(check["command"]) == text(missing["command"]) && reflect.DeepEqual(nonNilArray(check["args"]), nonNilArray(missing["args"])) {
				checks[index] = map[string]any{"command": closest["command"], "args": nonNilArray(closest["args"])}
				changed = true
			}
		}
		return changed
	}
	for _, entry := range append(array(value["repositories"]), value) {
		if profile := object(object(entry)["repository"]); text(profile["id"]) == repositoryID {
			replace(profile)
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		config, err := (task.ConfigurationService{Store: c.store}).Read()
		if err != nil {
			return err
		}
		found := false
		for _, item := range array(config.Value["repositories"]) {
			if profile := object(item); text(profile["id"]) == repositoryID {
				found = replace(profile) || found
			}
		}
		if !found {
			// Already replaced, or the repository's settings changed since; the task's copy is updated.
			return nil
		}
		if _, err = (task.ConfigurationService{Store: c.store}).Replace(config.Revision, config.Value); errors.Is(err, store.ErrConfigChanged) {
			continue
		} else if err != nil {
			return err
		}
		return nil
	}
	return errors.New("settings changed repeatedly; try again")
}

func nonNilArray(value any) []any {
	if items := array(value); items != nil {
		return items
	}
	return []any{}
}

// Diff is a bounded read-only preview; it never serves as approval evidence.
func (c *Coordinator) Diff(ctx context.Context, id string) (map[string]any, error) {
	return c.diff(ctx, id, nil)
}

// InboxDiff collects stats only for repositories with pending publication.
// A final approval uses an empty repository ID to include the whole task.
func (c *Coordinator) InboxDiff(ctx context.Context, id string, repositories []string) (map[string]any, error) {
	if len(repositories) == 0 {
		return nil, errors.New("inbox preview requires a selection")
	}
	return c.diff(ctx, id, repositories)
}

func (c *Coordinator) diff(ctx context.Context, id string, repositories []string) (map[string]any, error) {
	if ctx == nil {
		return nil, errors.New("diff context is required")
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid task state")
	}
	entries := array(value["repositories"])
	if len(entries) <= 1 {
		entries = []any{value}
	}
	if len(entries) > 12 {
		return nil, errors.New("too many task repositories")
	}
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	previewFor := runner.Diff
	if repositories != nil {
		previewFor = runner.DiffOverview
	}
	all := repositories == nil || slices.Contains(repositories, "")
	result := make([]map[string]any, 0, len(entries))
	remaining := 8 * 1024 * 1024
	for _, item := range entries {
		entry := object(item)
		repository := object(entry["repository"])
		id, name := text(repository["id"]), text(repository["name"])
		if id == "" || name == "" {
			return nil, errors.New("invalid task repository")
		}
		if !all && !slices.Contains(repositories, id) {
			continue
		}
		row := map[string]any{"repositoryId": id, "name": name}
		root, base := text(entry["workspaceRoot"]), text(entry["baseCommit"])
		if root == "" || base == "" {
			row["message"] = "No workspace yet."
			result = append(result, row)
			continue
		}
		if remaining <= 0 {
			row["omitted"], row["reason"] = true, "Combined diff exceeds the preview limit; inspect it locally."
			result = append(result, row)
			continue
		}
		preview, err := previewFor(ctx, root, base)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(preview)
		if err != nil {
			return nil, err
		}
		if len(encoded) > remaining {
			row["omitted"], row["reason"] = true, "Combined diff exceeds the preview limit; inspect it locally."
			remaining = 0
		} else {
			remaining -= len(encoded)
			row["diff"] = preview
		}
		result = append(result, row)
	}
	return map[string]any{"repositories": result, "taskRevision": store.TaskRevision(raw), "fingerprint": value["reviewedFingerprint"]}, nil
}

// ImportIssue uses only a configured provider command and treats the ticket as
// a literal argument. No task or source files are modified by Relay.
func (c *Coordinator) ImportIssue(ctx context.Context, repositoryID, revision, ticket string) (issue.Result, error) {
	if ctx == nil {
		return issue.Result{}, errors.New("issue import context is required")
	}
	configService := task.ConfigurationService{Store: c.store}
	config, err := configService.Read()
	if err != nil {
		return issue.Result{}, err
	}
	if revision == "" || revision != config.Revision {
		return issue.Result{}, store.ErrConfigChanged
	}
	var profile map[string]any
	for _, value := range array(config.Value["repositories"]) {
		candidate := object(value)
		if text(candidate["id"]) == repositoryID {
			profile = candidate
			break
		}
	}
	if profile == nil {
		return issue.Result{}, errors.New("repository profile not found")
	}
	command := object(profile["issueCommand"])
	args, valid := stringsFromArray(command["args"])
	if !valid || text(command["command"]) == "" {
		return issue.Result{}, errors.New("configure an issue import command for this repository")
	}
	invocation := issue.Command{Executable: text(command["command"]), Args: args}
	if _, _, err = issue.Invocation(invocation, ticket); err != nil {
		return issue.Result{}, err
	}
	environment := map[string]string{}
	for key, value := range c.env {
		environment[key] = value
	}
	environment["GIT_OPTIONAL_LOCKS"] = "0"
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: environment}
	info, err := runner.Inspect(ctx, workspace.Profile{Path: text(profile["path"]), Cwd: text(profile["cwd"])})
	if err != nil {
		return issue.Result{}, err
	}
	result, err := issue.Import(ctx, invocation, ticket, info.Cwd, issue.ProcessExecutor(c.worker, c.args, environment))
	if err != nil {
		return issue.Result{}, err
	}
	current, err := configService.Read()
	if err != nil {
		return issue.Result{}, err
	}
	if current.Revision != revision {
		return issue.Result{}, store.ErrConfigChanged
	}
	return result, nil
}

func (c *Coordinator) acquire(ctx context.Context, limit int) error {
	return c.acquireFor(ctx, "", limit)
}

// acquireFor waits for one of the limit work slots, in the order callers asked, and says on task id
// (when given) that it is waiting.
func (c *Coordinator) acquireFor(ctx context.Context, id string, limit int) error {
	c.mu.Lock()
	c.slotSeq++
	ticket := c.slotSeq
	c.slotQueue = append(c.slotQueue, ticket)
	c.mu.Unlock()
	waited := false
	defer func() {
		c.mu.Lock()
		for i, queued := range c.slotQueue {
			if queued == ticket {
				c.slotQueue = append(c.slotQueue[:i:i], c.slotQueue[i+1:]...)
				break
			}
		}
		c.notifyLocked()
		c.mu.Unlock()
		if waited {
			c.setWait(id, "")
		}
	}()
	// The setting can change while a job waits; a waiting job follows the current setting, and
	// checks it again every few seconds since saving settings does not wake it.
	recheck := time.NewTicker(slotRecheck)
	defer recheck.Stop()
	for {
		limit = c.currentConcurrency(limit)
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return errors.New("Relay is shutting down")
		}
		if c.active < limit && len(c.slotQueue) > 0 && c.slotQueue[0] == ticket {
			c.active++
			c.mu.Unlock()
			return nil
		}
		reason := fmt.Sprintf("Waiting for an agent slot: %d of %d in use", c.active, limit)
		if c.active < limit {
			reason = "Waiting for an agent slot: earlier tasks go first"
		}
		changed := c.changed
		c.mu.Unlock()
		if id != "" {
			c.setWait(id, reason)
			waited = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-recheck.C:
		}
	}
}

// slotRecheck is how often a job waiting for a work slot rereads the concurrency setting.
var slotRecheck = 3 * time.Second

// currentConcurrency is the saved concurrency setting, or fallback when it cannot be read or is
// out of range.
func (c *Coordinator) currentConcurrency(fallback int) int {
	config, err := (task.ConfigurationService{Store: c.store}).Read()
	if err != nil {
		return fallback
	}
	value, ok := config.Value["concurrency"].(float64)
	if !ok || value < 1 || value > 8 {
		return fallback
	}
	return int(value)
}

// Pull request checks only read: they get their own two slots instead of a work slot, so a poll
// never holds up implementation or verification, which used to wait behind every check when
// concurrency is 1.
const monitorSlots = 2

func (c *Coordinator) acquireWatch(ctx context.Context) error {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return errors.New("Relay is shutting down")
		}
		if c.watching < monitorSlots {
			c.watching++
			c.mu.Unlock()
			return nil
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (c *Coordinator) repositoryRoots(ctx context.Context, id string) ([]string, error) {
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid task state")
	}
	entries, err := profiles(value)
	if err != nil {
		return nil, err
	}
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	roots := make([]string, 0, len(entries))
	for _, entry := range entries {
		profile := object(entry["repository"])
		root, err := runner.CommonDirectory(ctx, workspace.Profile{Path: text(profile["path"]), Cwd: text(profile["cwd"])})
		if err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	return roots, nil
}

func (c *Coordinator) run(ctx context.Context, id string, limit int, timeout time.Duration, repairLimit, recoveryLimit int, enabled map[string]bool, configs map[string]harness.Config, job *coordinatorJob) {
	admitted := false
	defer func() {
		c.mu.Lock()
		if admitted {
			c.active--
		}
		delete(c.jobs, id)
		c.notifyLocked()
		close(job.done)
		c.mu.Unlock()
		go c.autoPublish(id)
	}()
	// A new task's checkout is made first (under the short repository lock); then the task holds
	// its own checkout for the whole job and waits for a work slot. Other tasks in the repository
	// are not held up by any of it.
	created := map[string]bool{}
	guard, err := c.storageGuard()
	if err == nil {
		err = c.prepareWorkspaces(ctx, id, guard, true, created)
	}
	if err != nil {
		c.finishError(id, err)
		return
	}
	checkoutLease, checkoutRoots, err := c.reserveCheckouts(ctx, id, "a stage", true)
	if err != nil {
		c.finishError(id, err)
		return
	}
	defer func() {
		c.mu.Lock()
		checkoutLease.Release()
		c.notifyLocked()
		c.mu.Unlock()
	}()
	if err = c.acquireFor(ctx, id, limit); err != nil {
		c.finishError(id, err)
		return
	}
	admitted = true
	err = checkoutLease.Protect(id, checkoutRoots, func(revalidate func() error) error {
		guard, err := c.storageGuard()
		if err == nil {
			err = c.prepareAfter(ctx, id, guard, timeout, created)
		}
		for err == nil {
			raw, readErr := c.store.Get(id)
			if readErr != nil {
				err = readErr
				break
			}
			var value map[string]any
			if json.Unmarshal(raw, &value) != nil || value == nil {
				err = errors.New("invalid task state")
				break
			}
			if value["status"] == "awaiting_plan" || value["status"] == "awaiting_final" {
				decided, autoErr := c.automate(ctx, id, value, revalidate)
				if autoErr != nil {
					err = autoErr
					break
				}
				if decided {
					continue
				}
			}
			if text(value["status"]) != "queued" {
				break
			}
			stage := text(value["stage"])
			if stage != "triage" && stage != "investigate" && stage != "plan" && stage != "implement" && stage != "verify" && stage != "review" {
				err = errors.New("this workflow stage is not supported")
				break
			}
			routeStage := stage
			if stage == "verify" {
				routeStage = "implement"
			}
			provider := text(object(value["routing"])[routeStage])
			guard, err = c.storageGuard()
			if err != nil {
				break
			}
			inspector := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
			err = c.stages.Run(ctx, id, StageOptions{AgentURL: c.taskAgentURL, Terminals: c.terminals, Config: configs[provider], Harnesses: configs, EnabledProviders: enabled, Admission: guard, Inspector: inspector, WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env, Timeout: timeout, CheckGate: c.checks, MaxRepairRounds: repairLimit, MaxRecoveryAttempts: recoveryLimit, GitLock: c.stageGitLock(id)})
			if err == nil {
				// Checkpoint refs live in the shared repository.
				err = c.withGitLock(ctx, id, "saving a checkpoint", func(lockCtx context.Context, _ func() error) error {
					return c.captureCheckpoint(lockCtx, id, revalidate)
				})
			}
		}
		if err != nil {
			return err
		}
		return revalidate()
	})
	if err != nil {
		c.finishError(id, err)
	}
}

func (c *Coordinator) storageGuard() (storage.Guard, error) {
	policy, err := (storage.PolicyService{Store: c.store}).Read()
	if err != nil {
		return storage.Guard{}, err
	}
	var root string
	if err = c.store.WithOwnership(func(path string, _ func() error) error { root = path; return nil }); err != nil {
		return storage.Guard{}, err
	}
	return storage.Guard{Policy: policy.Policy, DataRoot: root}, nil
}

func (c *Coordinator) finishError(id string, failure error) {
	if failure == nil {
		return
	}
	cancelled := errors.Is(failure, context.Canceled) || errors.Is(failure, process.ErrCancelled)
	c.mu.Lock()
	// Relay is closing: the work was stopped by the restart, not by a person.
	restarting := c.closed
	c.mu.Unlock()
	kind, summary := "blocked", failure.Error()
	if cancelled && restarting {
		kind, summary = "interrupted", "Interrupted by a Relay restart; workspace and activity retained."
	} else if cancelled {
		kind, summary = "paused", "Paused. The workspace and activity are retained."
	}
	_, err := c.update(id, func(value map[string]any) error {
		if text(value["status"]) != "queued" && text(value["status"]) != "running" && text(value["status"]) != "blocked" && text(value["status"]) != "awaiting_plan" {
			return errTaskNoLongerActive
		}
		if cancelled && restarting {
			if text(value["status"]) == "awaiting_plan" {
				// Only automation at the plan gate stopped; the gate itself still waits for a person.
				return errTaskNoLongerActive
			}
			// Nothing resumes on its own after the restart; the person sees what was interrupted.
			markRestartInterrupted(value, time.Now())
		} else if cancelled {
			value["status"], value["error"] = "paused", "Workflow stopped. The workspace and activity are retained."
		} else {
			value["status"], value["error"] = "blocked", failure.Error()
		}
		value["touchedAt"] = timestamp(time.Now())
		return nil
	}, map[string]any{"type": kind, "summary": summary})
	if err != nil && !errors.Is(err, errTaskNoLongerActive) {
		log.Printf("Could not record workflow failure for %s: %v", id, err)
	}
}

// markRestartInterrupted records work a Relay restart stopped. The task waits for a person to
// resume it; the interruption names the restart and when it happened.
func markRestartInterrupted(value map[string]any, now time.Time) {
	value["status"] = "interrupted"
	value["error"] = "Interrupted by a Relay restart. The workspace and activity are retained; resume when you are ready."
	value["interruption"] = map[string]any{"reason": "restart", "at": timestamp(now), "stage": value["stage"]}
}

func (c *Coordinator) Pause(id string) error {
	c.mu.Lock()
	job := c.jobs[id]
	if job == nil {
		c.mu.Unlock()
		return errors.New("task has no active workflow")
	}
	c.stopLocked(job)
	return nil
}

// stopLocked cancels a job and waits until it has let go of the task. Callers hold c.mu, which
// this releases.
func (c *Coordinator) stopLocked(job *coordinatorJob) {
	job.cancel()
	c.mu.Unlock()
	<-job.done
}

func (c *Coordinator) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.monitorStop)
	jobs := make([]*coordinatorJob, 0, len(c.jobs))
	for _, job := range c.jobs {
		job.cancel()
		jobs = append(jobs, job)
	}
	c.notifyLocked()
	c.mu.Unlock()
	for _, job := range jobs {
		<-job.done
	}
	<-c.monitorDone
}

// prepare and setup preserve partial workspaces. Attaching to a source checkout
// requires an explicitly configured profile and an initially clean branch.
func (c *Coordinator) prepare(ctx context.Context, id string, guard storage.Guard, timeout time.Duration) error {
	return c.prepareAfter(ctx, id, guard, timeout, nil)
}

// prepareAfter is prepare for a job that made the checkouts in created itself just before
// (prepareWorkspaces with createOnly): those are new, so they are not checked as retained work.
func (c *Coordinator) prepareAfter(ctx context.Context, id string, guard storage.Guard, timeout time.Duration, created map[string]bool) error {
	if err := c.prepareWorkspaces(ctx, id, guard, false, created); err != nil {
		return err
	}
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	return c.setup(ctx, id, guard, timeout, runner)
}

// A terminal can prepare a draft without queuing any stages. Keeping the draft
// status throughout also prevents restart recovery from starting a workflow.
func (c *Coordinator) canPrepareWorkspace(id string, current map[string]any) bool {
	if current["status"] == "queued" {
		return true
	}
	if current["status"] != "draft" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	job := c.jobs[id]
	return job != nil && job.kind == "agent-terminal"
}

// prepareWorkspaces makes each missing checkout, under the repository lock, recording the
// repositories it made in created (when given). Unless createOnly, it also checks the retained
// ones, except those just made.
func (c *Coordinator) prepareWorkspaces(ctx context.Context, id string, guard storage.Guard, createOnly bool, created map[string]bool) error {
	raw, err := c.store.Get(id)
	if err != nil {
		return err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return errors.New("invalid task state")
	}
	entries, err := profiles(value)
	if err != nil {
		return err
	}
	runner := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	for index, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		profile := object(entry["repository"])
		repositoryID := text(profile["id"])
		if object(entry["workspaceCleanup"])["status"] == "removed" {
			return errors.New("workspace was cleaned up; continue from a saved checkpoint in a new workspace")
		}
		if text(entry["workspaceRoot"]) != "" && (createOnly || created[repositoryID]) {
			continue
		}
		if text(entry["workspaceRoot"]) != "" {
			if entry["workspaceDraft"] != nil || entry["setupCompleted"] != true && !setupRetryable(entry) && object(value["checkpointRestore"])["status"] != "complete" {
				return errors.New("workspace or setup is incomplete; inspect retained work before continuing")
			}
			expectedHead := text(entry["workspaceHead"])
			if expectedHead == "" {
				expectedHead = text(entry["baseCommit"])
			}
			source := workspace.Profile{Path: text(profile["path"]), Cwd: text(profile["cwd"])}
			if profile["strategy"] == "attach" {
				if err = runner.VerifyAttached(ctx, source, text(entry["workspaceRoot"]), text(entry["workspace"]), text(entry["branch"]), expectedHead); err != nil {
					return err
				}
				continue
			}
			// A task's own branch may have moved ahead of where Relay left it: someone committed
			// the work by hand, or rebased it onto a newer base that is now recorded. Relay
			// continues from there and says so. A branch that no longer contains the recorded
			// commit is still refused.
			err = runner.VerifyCommitted(ctx, source, text(entry["workspaceRoot"]), text(entry["workspace"]), text(entry["branch"]), expectedHead)
			if base := text(entry["baseCommit"]); err != nil && base != "" && base != expectedHead {
				// Rewritten on top of the same starting point (amended or rebased in place): the
				// branch still grows from the recorded base, which is what has to hold.
				err = runner.VerifyCommitted(ctx, source, text(entry["workspaceRoot"]), text(entry["workspace"]), text(entry["branch"]), base)
			}
			if err != nil {
				return err
			}
			head, err := runner.Head(ctx, text(entry["workspaceRoot"]))
			if err != nil {
				return err
			}
			if head != expectedHead {
				// A branch rebased onto a newer mainline also has a newer starting point. Keeping
				// the old one would make every later comparison span the mainline's history.
				base, summary := text(entry["baseCommit"]), "Picked up commits made outside Relay on "+text(entry["branch"])+"; continuing from "+head[:12]+"."
				if fork, forkErr := runner.ForkPoint(ctx, text(entry["workspaceRoot"]), head); forkErr == nil && fork != "" && fork != base {
					if forward, ancestorErr := runner.IsAncestor(ctx, text(entry["workspaceRoot"]), base, fork); ancestorErr == nil && forward {
						base = fork
						summary = "Picked up a rebased " + text(entry["branch"]) + "; continuing from " + head[:12] + " on base " + fork[:12] + "."
					}
				}
				if _, err = c.update(id, func(current map[string]any) error {
					return updateWorkspace(current, repositoryID, func(target map[string]any) {
						target["workspaceHead"], target["baseCommit"] = head, base
					})
				}, map[string]any{"type": "workspace", "source": "relay", "repositoryId": repositoryID, "summary": summary}); err != nil {
					return err
				}
			}
			continue
		}
		// A preparation that failed before leaving anything on disk starts again from the same
		// base, so the branch it may have created still matches.
		baseCommit := ""
		if entry["workspaceDraft"] != nil {
			if !abandonedDraft(entry) {
				if err := partialWorkspace(entry); err != nil {
					return err
				}
				return errors.New("workspace preparation was previously started; inspect retained work before retrying")
			}
			baseCommit = text(object(entry["workspaceDraft"])["baseCommit"])
		}
		key := id
		if len(entries) > 1 {
			key = fmt.Sprintf("%s-%d", id, index)
		}
		checkpoint := func(draft workspace.WorktreeDraft) error {
			_, err := c.update(id, func(current map[string]any) error {
				if !c.canPrepareWorkspace(id, current) {
					return errors.New("task is no longer preparing a workspace")
				}
				return updateWorkspace(current, repositoryID, func(target map[string]any) {
					target["workspaceDraft"] = map[string]any{"root": draft.Root, "cwd": draft.Cwd, "branch": draft.Branch, "baseCommit": draft.BaseCommit, "sourceRoot": draft.SourceRoot}
				})
			}, map[string]any{"type": "workspace", "repositoryId": repositoryID, "summary": "Preparing isolated workspace."})
			return err
		}
		base := workspace.Profile{Path: text(profile["path"]), Cwd: text(profile["cwd"])}
		var draft workspace.WorktreeDraft
		operation := map[string]string{"managed": "creating a workspace", "attach": "attaching a checkout"}[text(profile["strategy"])]
		if operation == "" {
			operation = "adding a worktree"
		}
		// Adding a worktree changes the repository's worktree list and creates its branch.
		err = c.withGitLock(ctx, id, operation, func(ctx context.Context, _ func() error) error {
			var err error
			if text(profile["strategy"]) == "managed" {
				command := object(profile["workspaceCommand"])
				args, valid := stringsFromArray(command["args"])
				if !valid {
					return errors.New("invalid workspace manager arguments")
				}
				draft, err = runner.CreateManaged(ctx, c.area, workspace.ManagedProfile{Profile: base, PathTemplate: text(profile["workspacePath"]), Command: text(command["command"]), Args: args}, id, repositoryID, key, baseCommit, guard, checkpoint)
			} else if text(profile["strategy"]) == "attach" {
				draft, err = runner.Attach(ctx, base, id, repositoryID, guard, checkpoint)
			} else {
				draft, err = runner.CreateWorktree(ctx, c.area, base, id, repositoryID, baseCommit, guard, checkpoint)
			}
			return err
		})
		if err != nil {
			return err
		}
		_, err = c.update(id, func(current map[string]any) error {
			if !c.canPrepareWorkspace(id, current) {
				return errors.New("task is no longer preparing a workspace")
			}
			return updateWorkspace(current, repositoryID, func(target map[string]any) {
				target["workspaceRoot"], target["workspace"], target["branch"], target["baseCommit"] = draft.Root, draft.Cwd, draft.Branch, draft.BaseCommit
				delete(target, "workspaceDraft")
				// A cancelled launch or busy checkout before the first setup command
				// leaves a complete checkout on which setup can still start safely.
				if current["status"] == "draft" {
					target["setupPending"] = true
				}
			})
		}, map[string]any{"type": "workspace", "repositoryId": repositoryID, "summary": "Isolated workspace ready."})
		if err != nil {
			return err
		}
		if created != nil {
			created[repositoryID] = true
		}
	}
	return nil
}

func updateWorkspace(task map[string]any, repositoryID string, apply func(map[string]any)) error {
	entries := array(task["repositories"])
	if len(entries) <= 1 {
		if text(object(task["repository"])["id"]) != repositoryID {
			return errors.New("task repository changed")
		}
		if len(entries) == 1 && (object(entries[0]) == nil || text(object(object(entries[0])["repository"])["id"]) != repositoryID) {
			return errors.New("task repository changed")
		}
		apply(task)
		if len(entries) == 1 {
			apply(object(entries[0]))
		}
		return nil
	}
	for _, value := range entries {
		entry := object(value)
		if text(object(entry["repository"])["id"]) != repositoryID {
			continue
		}
		apply(entry)
		if text(object(task["repository"])["id"]) == repositoryID {
			for _, key := range []string{"workspaceRoot", "workspace", "branch", "baseCommit", "workspaceHead", "workspaceDraft", "workspaceCleanup"} {
				if val, ok := entry[key]; ok {
					task[key] = val
				} else {
					delete(task, key)
				}
			}
		}
		return nil
	}
	return errors.New("task repository changed")
}

func stringsFromArray(value any) ([]string, bool) {
	items, ok := value.([]any)
	if !ok || len(items) > 100 {
		return nil, false
	}
	result := make([]string, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok || strings.ContainsRune(text, '\x00') || len(text) > 20000 {
			return nil, false
		}
		result[i] = text
	}
	return result, true
}

func (c *Coordinator) setup(ctx context.Context, id string, guard storage.Guard, timeout time.Duration, inspector workspace.Runner) error {
	raw, err := c.store.Get(id)
	if err != nil {
		return err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return errors.New("invalid task state")
	}
	entries, err := profiles(value)
	if err != nil {
		return err
	}
	workspaces := make([]workspace.Workspace, 0, len(entries))
	roots, dirs := []string{}, map[string]string{}
	for _, entry := range entries {
		repoID, root, cwd := text(object(entry["repository"])["id"]), text(entry["workspaceRoot"]), text(entry["workspace"])
		if repoID == "" || root == "" || cwd == "" {
			return errors.New("workspace preparation is incomplete")
		}
		workspaces = append(workspaces, workspace.Workspace{RepositoryID: repoID, Root: root})
		roots = append(roots, root)
		dirs[repoID] = cwd
	}
	lease, err := c.registry.Acquire(id, roots)
	if err != nil {
		return err
	}
	defer lease.Release()
	encodedDirs, _ := json.Marshal(dirs)
	for _, entry := range entries {
		profile := object(entry["repository"])
		repoID, cwd := text(profile["id"]), text(entry["workspace"])
		name := text(profile["name"])
		if name == "" {
			name = repoID
		}
		// Build and cache files this repository's tools leave behind are not part of the work.
		var patterns []string
		if configured, ok := profile["artifactPatterns"].([]any); ok {
			patterns = []string{}
			for _, item := range configured {
				if pattern := text(item); pattern != "" {
					patterns = append(patterns, pattern)
				}
			}
		}
		if err := workspace.SetArtifactPatterns(text(entry["workspaceRoot"]), patterns); err != nil {
			return fmt.Errorf("record build and cache patterns for %s: %w", name, err)
		}
		if entry["setupCompleted"] == true {
			continue
		}
		if entry["setupRunning"] == true {
			return errors.New("setup was interrupted; inspect retained work before continuing")
		}
		setup := array(profile["setup"])
		if profile["setup"] != nil && setup == nil {
			return errors.New("invalid repository setup commands")
		}
		for _, item := range setup {
			command := object(item)
			args, valid := stringsFromArray(command["args"])
			if !valid || text(command["command"]) == "" {
				return errors.New("invalid repository setup command")
			}
			env := map[string]string{}
			for key, val := range c.env {
				env[key] = val
			}
			env["RELAY_WORKSPACES_JSON"] = string(encodedDirs)
			_, err = c.update(id, func(current map[string]any) error {
				return updateWorkspace(current, repoID, func(target map[string]any) {
					delete(target, "setupPending")
					target["setupRunning"] = true
				})
			}, map[string]any{"type": "setup", "repositoryId": repoID, "summary": "Running repository setup."})
			if err != nil {
				return err
			}
			executable, found := movedCommand(text(command["command"]))
			if !found {
				return c.setupFailed(id, repoID, setupFailure(name, executable, args, 127, ""))
			}
			_, err = workspace.GuardedRun(ctx, lease, id, workspaces, workspace.WriteOne, repoID, guard, inspector, func(runCtx context.Context) error {
				result, runErr := process.Run(runCtx, process.Options{WorkerExecutable: c.worker, WorkerArgs: c.args, Command: executable, Args: args, Directory: cwd, Environment: env, Timeout: timeout, MaxOutputBytes: 8 * 1024 * 1024, OnLine: func(eventCtx context.Context, line, stream string) error {
					if err := eventCtx.Err(); err != nil {
						return err
					}
					event, _ := json.Marshal(map[string]any{"type": "transcript", "stage": "setup", "repositoryId": repoID, "stream": stream, "text": line})
					_, eventErr := c.store.Event(id, event)
					return eventErr
				}})
				if errors.Is(runErr, process.ErrOutputLimit) || errors.Is(runErr, process.ErrOutputBackpressure) {
					// Stopped for printing too much, not for anything it did: it can run again.
					return setupTooNoisy(name, text(command["command"]), args)
				}
				if runErr != nil {
					return runErr
				}
				if result.ExitCode != 0 {
					// The cause (an install's npm ERR!, say) is at the end of the output, usually stderr.
					output := lastLines(result.Stderr, 20, 4000)
					if output == "" {
						output = lastLines(result.Stdout, 20, 4000)
					}
					return setupFailure(name, text(command["command"]), args, result.ExitCode, output)
				}
				return nil
			})
			if err != nil {
				return c.setupFailed(id, repoID, err)
			}
			_, err = c.update(id, func(current map[string]any) error {
				return updateWorkspace(current, repoID, func(target map[string]any) { delete(target, "setupRunning") })
			}, nil)
			if err != nil {
				return err
			}
		}
		_, err = c.update(id, func(current map[string]any) error {
			if text(object(current["setupFailure"])["repository"]) == name {
				delete(current, "setupFailure")
			}
			return updateWorkspace(current, repoID, func(target map[string]any) {
				target["setupCompleted"] = true
				delete(target, "setupPending")
				delete(target, "setupFailed")
			})
		}, map[string]any{"type": "setup", "repositoryId": repoID, "summary": "Repository setup complete."})
		if err != nil {
			return err
		}
	}
	return nil
}

// movedCommand returns the program to run for a recorded command. Tasks keep the command their
// repository had when they were created, and a versioned install path (a toolchain store, say)
// can disappear in an update; the program of the same name on PATH then stands in for it. It
// reports false when neither exists. Bare names are left for the process to resolve.
func movedCommand(command string) (string, bool) {
	if !filepath.IsAbs(command) {
		return command, true
	}
	if _, err := os.Stat(command); err == nil {
		return command, true
	}
	if replacement, err := exec.LookPath(filepath.Base(command)); err == nil {
		return replacement, true
	}
	return command, false
}

// setupError is a setup command that ran to completion, or never started, and failed. Nothing
// else went wrong around it, so setup can simply run again.
type setupError struct {
	message string
	// details are shown on the task's setup failure: the command and the end of its output.
	details map[string]any
}

func (e *setupError) Error() string { return e.message }

// setupFailure explains a failed setup command by repository name and command. A command that
// could not be found (exit 127) is named, since the usual cause is a program that moved, such as
// a toolchain update replacing a versioned install path.
func setupFailure(repository, command string, args []string, code int, output string) error {
	values := make([]any, len(args))
	for i, arg := range args {
		values[i] = arg
	}
	line := verification.CommandLine(map[string]any{"command": command, "args": values})
	details := map[string]any{"repository": repository, "command": line, "code": code, "output": output}
	if code == 127 {
		return &setupError{fmt.Sprintf("Setup for %s could not run %s: command not found. If it moved (a toolchain update can replace a versioned path), point the repository's setup at the command by name or its new path", repository, command), details}
	}
	return &setupError{fmt.Sprintf("Setup for %s failed: `%s` exited %d", repository, line, code), details}
}

// setupTooNoisy explains a setup command stopped for printing more than Relay can record.
func setupTooNoisy(repository, command string, args []string) error {
	failure := setupFailure(repository, command, args, 1, "").(*setupError)
	line := text(failure.details["command"])
	failure.message = fmt.Sprintf("Setup for %s stopped: `%s` printed more output than Relay can record. Make it quieter (a -q or --quiet option, say), or resume to run it again", repository, line)
	failure.details["output"] = "Stopped: too much output."
	return failure
}

// setupFailed records a setup command that failed on its own, so an explicit resume can run setup
// again. Anything else (a cancelled run, a workspace that changed under the guard) leaves setup
// marked as running, and the retained work has to be inspected first.
func (c *Coordinator) setupFailed(id, repoID string, failure error) error {
	var failed *setupError
	if !errors.As(failure, &failed) || error(failed) != failure {
		return failure
	}
	if _, err := c.update(id, func(current map[string]any) error {
		if err := updateWorkspace(current, repoID, func(target map[string]any) {
			delete(target, "setupRunning")
			target["setupFailed"] = failure.Error()
		}); err != nil {
			return err
		}
		// The card shows the command and the end of its output, not only an exit code.
		current["setupFailure"] = failed.details
		return nil
	}, nil); err != nil {
		return errors.Join(failure, err)
	}
	return failure
}

// setupRetryable reports a workspace whose setup has yet to start or failed cleanly: it exists, no stage has run in it
// and setup is not running, so resuming runs setup again.
func setupRetryable(entry map[string]any) bool {
	return text(entry["workspaceRoot"]) != "" && entry["workspaceDraft"] == nil && entry["setupCompleted"] != true && entry["setupRunning"] != true && (entry["setupPending"] == true || text(entry["setupFailed"]) != "")
}

// partialWorkspace says what to do about a checkout Relay started to create and never finished.
// Relay does not remove it: the person checks it first. It is nil when there is no such checkout.
func partialWorkspace(entry map[string]any) error {
	root := text(object(entry["workspaceDraft"])["root"])
	if text(entry["workspaceRoot"]) != "" || root == "" || abandonedDraft(entry) {
		return nil
	}
	return fmt.Errorf("Relay did not finish creating this task's workspace and left a partial checkout at %s. Check that nothing there is yours, remove that folder, then resume", root)
}

// abandonedDraft reports a workspace whose preparation started and failed before anything was
// left on disk, so preparing it again cannot discard work.
func abandonedDraft(entry map[string]any) bool {
	draft := object(entry["workspaceDraft"])
	root := text(draft["root"])
	if text(entry["workspaceRoot"]) != "" || root == "" || !filepath.IsAbs(root) {
		return false
	}
	_, err := os.Lstat(root)
	return errors.Is(err, os.ErrNotExist)
}

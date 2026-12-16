package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"relay.local/relay/internal/assistant"
	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workflow"
	"relay.local/relay/internal/workspace"
)

// The approval inbox is one queue of every decision waiting on the person: plan approvals, final
// approvals with what was verified and reviewed, blocker decisions, accepted work not yet
// published, accepted updates and branch updates waiting to be pushed, stopped tasks, chat proposals and operator
// steps waiting for confirmation. A chat item about a task's current gate is folded into that
// task's card rather than listed twice. Items come oldest first, so the longest wait leads.

type pendingChats interface {
	Pending() ([]map[string]any, error)
}

// A diff is a preview, never evidence for approval. Keep only summaries for
// current inbox revisions on this server. One checkout scan serves every
// publish card for the same task, including repositories with no changes.
type inboxDiffKey struct{ id, revision string }
type inboxSummaries map[string]map[string]any
type inboxDiffState struct {
	summaries   inboxSummaries
	unavailable bool
}

type inboxDiffJob struct {
	key          inboxDiffKey
	repositories []string
	summaries    inboxSummaries
	cancel       context.CancelFunc
	retryAt      time.Time
	backoff      time.Duration
}

type inboxDiffCache struct {
	mu              sync.Mutex
	issued, applied uint64
	jobs            map[inboxDiffKey]*inboxDiffJob
	queue           []*inboxDiffJob
	running         int
	closed          bool
}

func (c *inboxDiffCache) snapshot() (uint64, map[inboxDiffKey]inboxDiffState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.issued++
	ready := make(map[inboxDiffKey]inboxDiffState, len(c.jobs))
	for key, job := range c.jobs {
		ready[key] = inboxDiffState{job.summaries, job.backoff != 0}
	}
	return c.issued, ready
}

func (c *inboxDiffCache) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for _, job := range c.jobs {
		if job.cancel != nil {
			job.cancel()
		}
	}
	c.jobs, c.queue = nil, nil
}

// Each refresh replaces pending work. Abandoned revisions cannot populate
// a newer card, and failed scans retry only when a reader still wants them.
func (s *Server) queueInboxDiffs(ctx context.Context, generation uint64, wanted map[inboxDiffKey][]string) {
	c := &s.inboxDiffs
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.workflow == nil || generation < c.applied || c.closed || ctx.Err() != nil {
		return
	}
	c.applied = generation
	if c.jobs == nil {
		if server, ok := ctx.Value(http.ServerContextKey).(*http.Server); ok {
			server.RegisterOnShutdown(c.stop)
		}
		c.jobs = make(map[inboxDiffKey]*inboxDiffJob)
	}
	for key, job := range c.jobs {
		if _, ok := wanted[key]; !ok {
			if job.cancel != nil {
				job.cancel()
			}
			delete(c.jobs, key)
		}
	}
	c.queue = nil
	for key, repos := range wanted {
		job := c.jobs[key]
		if job == nil {
			job = &inboxDiffJob{key: key, repositories: repos}
			c.jobs[key] = job
		}
		if job.cancel == nil && job.summaries == nil && !time.Now().Before(job.retryAt) {
			c.queue = append(c.queue, job)
		}
	}
	s.startInboxDiffsLocked()
}

func (s *Server) startInboxDiffsLocked() {
	c := &s.inboxDiffs
	for c.running < 2 && len(c.queue) != 0 {
		job := c.queue[0]
		c.queue = c.queue[1:]
		// The request ends before the scan. Server shutdown and revision
		// replacement cancel it independently of the requesting tab.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		job.cancel = cancel
		c.running++
		go s.loadInboxDiff(ctx, job)
	}
}

func (s *Server) loadInboxDiff(ctx context.Context, job *inboxDiffJob) {
	var diff map[string]any
	var err error
	if preview, ok := s.workflow.(interface {
		InboxDiff(context.Context, string, []string) (map[string]any, error)
	}); ok {
		diff, err = preview.InboxDiff(ctx, job.key.id, job.repositories)
	} else {
		diff, err = s.workflow.Diff(ctx, job.key.id)
	}
	var summaries inboxSummaries
	if err == nil && ctx.Err() == nil {
		summaries = job.summarize(diff)
	}
	c := &s.inboxDiffs
	c.mu.Lock()
	job.cancel()
	job.cancel = nil
	c.running--
	notify := false
	if c.jobs[job.key] == job {
		if summaries != nil {
			job.summaries = summaries
			job.backoff = 0
			notify = true
		} else {
			notify = job.backoff == 0
			job.backoff = min(max(2*job.backoff, 15*time.Second), 5*time.Minute)
			job.retryAt = time.Now().Add(job.backoff)
		}
	}
	s.startInboxDiffsLocked()
	c.mu.Unlock()
	if notify {
		s.store.NotifyChange()
	}
}

func (job *inboxDiffJob) summarize(diff map[string]any) inboxSummaries {
	if revision := text(diff["taskRevision"]); revision != "" && revision != job.key.revision {
		return nil
	}
	// Pass only the stats to DiffSummary. The coordinator includes a patch
	// and untracked contents, potentially megabytes per repository.
	var rows []map[string]any
	switch repositories := diff["repositories"].(type) {
	case []map[string]any:
		rows = repositories
	case []any:
		for _, row := range repositories {
			rows = append(rows, object(row))
		}
	}
	if len(rows) == 0 {
		return nil
	}
	all := make([]map[string]any, 0, len(rows))
	byRepo := make(map[string]map[string]any)
	for _, row := range rows {
		repo := text(row["repositoryId"])
		item := map[string]any{"repositoryId": repo, "name": row["name"], "omitted": row["omitted"]}
		switch preview := row["diff"].(type) {
		case workspace.DiffPreview:
			item["diff"] = map[string]any{"stat": preview.Stat, "untracked": make([]struct{}, len(preview.Untracked))}
			item["omitted"] = preview.Omitted || row["omitted"] == true
		case map[string]any:
			item["diff"] = map[string]any{"stat": preview["stat"], "untracked": make([]struct{}, len(list(preview["untracked"])))}
			item["omitted"] = preview["omitted"] == true || row["omitted"] == true
		default:
			if row["omitted"] != true {
				return nil
			}
		}
		all = append(all, item)
		byRepo[repo] = item
	}
	result := make(inboxSummaries)
	for _, repo := range job.repositories {
		selected := all
		if repo != "" {
			// Missing evidence is not proof that a checkout was untouched.
			if byRepo[repo] == nil {
				return nil
			}
			selected = []map[string]any{byRepo[repo]}
		}
		result[repo] = assistant.DiffSummary(map[string]any{"repositories": selected}, repo)
	}
	return result
}

// unchanged reports a diff summary that lists no changed or untracked files.
func unchanged(diff map[string]any) bool {
	if diff == nil {
		return false
	}
	files, _ := diff["files"].([]any)
	return len(files) == 0 && text(diff["summary"]) == ""
}

func stamp(values ...any) string {
	for _, value := range values {
		if at := text(value); at != "" {
			return at
		}
	}
	return ""
}

func text(value any) string { s, _ := value.(string); return s }
func object(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}
func list(value any) []any { a, _ := value.([]any); return a }

func entries(task map[string]any) []map[string]any {
	rows := list(task["repositories"])
	if len(rows) <= 1 {
		return []map[string]any{task}
	}
	out := []map[string]any{}
	for _, row := range rows {
		out = append(out, object(row))
	}
	return out
}

// hiddenFromInbox is a task the person moved off the decision lanes on the board.
func hiddenFromInbox(task map[string]any) bool {
	override := object(task["statusOverride"])
	if override == nil {
		return false
	}
	lane, value := text(override["lane"]), text(override["value"])
	if lane != "" {
		return lane != "attention" && lane != "approach" && lane != "final"
	}
	return value != "blocked" && value != "awaiting_plan" && value != "awaiting_final"
}

// lastFinished is when the task's latest run ended: when it started waiting at its gate.
func lastFinished(task map[string]any) string {
	attempts := list(task["attempts"])
	for i := len(attempts) - 1; i >= 0; i-- {
		if at := text(object(attempts[i])["finishedAt"]); at != "" {
			return at
		}
	}
	return ""
}

// latestFinal is when the task was last accepted.
func latestFinal(task map[string]any) string {
	at := ""
	for _, approval := range list(task["approvals"]) {
		if a := object(approval); text(a["type"]) == "final" && text(a["at"]) > at {
			at = text(a["at"])
		}
	}
	return at
}

func (s *Server) inboxItems(ctx context.Context) ([]map[string]any, error) {
	generation, ready := s.inboxDiffs.snapshot()
	wanted := make(map[inboxDiffKey][]string)
	rows, err := s.store.All()
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	gates := map[string]map[string]any{}
	for _, raw := range rows {
		var task map[string]any
		if json.Unmarshal(raw, &task) != nil {
			continue
		}
		id, state := text(task["id"]), text(task["status"])
		var revision string
		base := func(kind string) map[string]any {
			if revision == "" {
				revision = store.TaskRevision(raw)
			}
			item := map[string]any{"kind": kind, "id": kind + ":" + id, "taskId": id, "title": task["title"], "status": state, "stage": task["stage"], "updatedAt": task["updatedAt"], "at": task["updatedAt"], "summary": task["error"], "taskRevision": revision}
			names := []string{}
			for _, entry := range entries(task) {
				if name := text(object(entry["repository"])["name"]); name != "" {
					names = append(names, name)
				}
			}
			item["repositories"] = names
			return item
		}
		summary := func(row map[string]any, repositoryID, fingerprint string) map[string]any {
			if s.workflow == nil || fingerprint == "" {
				row["diffUnavailable"] = true
				return nil
			}
			key := inboxDiffKey{id, text(row["taskRevision"])}
			wanted[key] = append(wanted[key], repositoryID)
			state := ready[key]
			if diff := state.summaries[repositoryID]; diff != nil {
				row["diff"] = diff
				return diff
			}
			if state.unavailable {
				row["diffUnavailable"] = true
			} else {
				row["diffPending"] = true
			}
			return nil
		}
		if hiddenFromInbox(task) {
			continue
		}
		var item map[string]any
		switch state {
		case "awaiting_plan":
			item = base("plan")
			if plan := assistant.PlanDecision(task); plan != nil {
				item["plan"] = plan
				item["at"] = stamp(plan["at"], task["updatedAt"])
				item["summary"] = plan["summary"]
			}
		case "awaiting_final":
			item = base("final")
			verification, review := assistant.GateEvidence(task)
			item["verification"], item["review"] = verification, review
			item["fingerprint"] = task["reviewedFingerprint"]
			summary(item, "", text(task["reviewedFingerprint"]))
			item["summary"] = stamp(task["latestSummary"], review["summary"])
			item["at"] = stamp(lastFinished(task), task["updatedAt"])
		case "blocked":
			decision := object(task["blockerDecision"])
			if decision != nil && decision["resolved"] != true {
				item = base("blocker")
				item["decision"] = map[string]any{"id": decision["id"], "summary": decision["summary"], "options": decision["options"], "recommendedOptionId": decision["recommendedOptionId"]}
				item["at"] = stamp(decision["createdAt"], decision["at"], lastFinished(task), task["updatedAt"])
				item["summary"] = stamp(decision["summary"], task["error"])
			} else {
				item = base("stopped")
			}
		case "paused", "interrupted", "manual":
			item = base("stopped")
		case "completed":
			if !harness.HasFinalApproval(task) || task["preset"] == "investigate" {
				break
			}
			for _, entry := range entries(task) {
				repositoryID := text(object(entry["repository"])["id"])
				if update := object(entry["branchUpdate"]); text(update["status"]) == "review" {
					row := base("branch-update")
					row["id"] = "branch-update:" + id + ":" + repositoryID
					row["repositoryId"], row["summary"], row["at"], row["stage"] = repositoryID, update["summary"], stamp(update["finishedAt"], task["updatedAt"]), nil
					items = append(items, row)
				}
				if workflow.PushUpdatePending(task, entry) {
					// Accepted again after its pull request opened: the update waits to be pushed.
					row := base("push-update")
					row["id"] = "push-update:" + id + ":" + repositoryID
					row["repositoryId"], row["repository"], row["stage"] = repositoryID, object(entry["repository"])["name"], nil
					row["branch"] = workflow.PushUpdateBranch(entry)
					url := text(object(entry["publication"])["url"])
					if url == "" {
						url = text(object(entry["pullRequestLink"])["url"])
					}
					row["pullRequest"] = url
					row["summary"] = stamp(object(entry["pushUpdate"])["summary"], task["latestSummary"])
					if failed := text(object(entry["pushUpdate"])["status"]); failed != "failed" && failed != "interrupted" {
						row["summary"] = stamp(task["latestSummary"])
					}
					row["at"] = stamp(latestFinal(task), task["updatedAt"])
					items = append(items, row)
					gates[id+"|push-update"] = row
				}
				publication := object(entry["publication"])
				delivery := text(object(entry["delivery"])["status"])
				if text(publication["url"]) != "" || text(object(entry["pullRequestLink"])["url"]) != "" || delivery == "running" || delivery == "queued" || text(entry["acceptedFingerprint"]) == "" {
					continue
				}
				row := base("publish")
				diff := summary(row, repositoryID, text(entry["acceptedFingerprint"]))
				// A repository the task never changed has nothing to publish. When the diff cannot
				// be read, the card stays so nothing waiting is hidden.
				if len(entries(task)) > 1 && unchanged(diff) {
					continue
				}
				row["id"] = "publish:" + id + ":" + repositoryID
				row["repositoryId"], row["repository"], row["branch"] = repositoryID, object(entry["repository"])["name"], entry["branch"]
				row["summary"] = stamp(object(entry["delivery"])["error"], task["latestSummary"])
				row["stage"] = nil
				for _, approval := range list(task["approvals"]) {
					if a := object(approval); text(a["type"]) == "final" {
						row["at"] = stamp(a["at"], task["updatedAt"])
					}
				}
				items = append(items, row)
				gates[id+"|publish"] = row
			}
		}
		if item != nil {
			items = append(items, item)
			gates[id+"|"+text(item["kind"])] = item
		}
	}
	if chats, ok := s.assistant.(pendingChats); ok && s.assistant != nil {
		pending, err := chats.Pending()
		if err != nil {
			return nil, err
		}
		gateFor := map[string]string{"approve": "plan", "accept": "final", "publish": "publish", "push-update": "push-update", "resolve": "blocker"}
		for _, item := range pending {
			taskID, kind := text(item["taskId"]), gateFor[text(item["operation"])]
			// One card per decision: a chat item about a task's current gate joins that card.
			if target := gates[taskID+"|"+kind]; kind != "" && taskID != "" && target != nil && item["stale"] == nil {
				if item["kind"] == "confirmation" {
					if target["confirmation"] == nil {
						target["confirmation"] = item
						continue
					}
				} else if p, ok := item["proposal"].(assistant.Proposal); ok && p.Status == "pending" {
					related, _ := target["proposals"].([]any)
					target["proposals"] = append(related, item)
					continue
				}
			}
			// A grouped confirmation is the card for every task it decides.
			if ids, _ := item["taskIds"].([]string); item["kind"] == "confirmation" && kind != "" && len(ids) > 1 {
				for _, id := range ids {
					if target := gates[id+"|"+kind]; target != nil {
						target["covered"] = true
					}
				}
			}
			items = append(items, item)
		}
	}
	shown := items[:0]
	for _, item := range items {
		if item["covered"] != true {
			shown = append(shown, item)
		}
	}
	items = shown
	sort.SliceStable(items, func(i, j int) bool {
		a, b := text(items[i]["at"]), text(items[j]["at"])
		if a == b {
			return text(items[i]["id"]) < text(items[j]["id"])
		}
		return a < b
	})
	s.queueInboxDiffs(ctx, generation, wanted)
	return items, nil
}

func (s *Server) inboxRoute(w http.ResponseWriter, r *http.Request) {
	items, err := s.inboxItems(r.Context())
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	// Memory suggestions are optional. Keep them separate from workflow decisions.
	pending, _ := s.store.MemoryReviewCount(time.Now())
	respond(w, 200, map[string]any{"items": items, "count": len(items), "memoryReview": pending})
}

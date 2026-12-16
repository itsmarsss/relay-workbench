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
	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workflow"
)

// The approval inbox is one queue of every decision waiting on the person: plan approvals, final
// approvals with what was verified and reviewed, blocker decisions, accepted work not yet
// published, accepted updates and branch updates waiting to be pushed, stopped tasks, chat proposals and operator
// steps waiting for confirmation. A chat item about a task's current gate is folded into that
// task's card rather than listed twice. Items come oldest first, so the longest wait leads.

type pendingChats interface {
	Pending() ([]map[string]any, error)
}

// diffSummaries caches a final approval's change summary by its reviewed fingerprint: the same
// reviewed files have the same diff.
var diffSummaries sync.Map

func (s *Server) finalDiff(ctx context.Context, id, fingerprint string, repositoryID ...string) map[string]any {
	if s.workflow == nil || fingerprint == "" {
		return nil
	}
	repository := ""
	if len(repositoryID) > 0 {
		repository = repositoryID[0]
	}
	key := id + "|" + fingerprint + "|" + repository
	if cached, ok := diffSummaries.Load(key); ok {
		return cached.(map[string]any)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	diff, err := s.workflow.Diff(ctx, id)
	if err != nil {
		return nil
	}
	summary := assistant.DiffSummary(diff, repository)
	diffSummaries.Store(key, summary)
	return summary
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
		base := func(kind string) map[string]any {
			item := map[string]any{"kind": kind, "id": kind + ":" + id, "taskId": id, "title": task["title"], "status": state, "stage": task["stage"], "updatedAt": task["updatedAt"], "at": task["updatedAt"], "summary": task["error"], "taskRevision": store.TaskRevision(raw)}
			names := []string{}
			for _, entry := range entries(task) {
				if name := text(object(entry["repository"])["name"]); name != "" {
					names = append(names, name)
				}
			}
			item["repositories"] = names
			return item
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
			item["diff"] = s.finalDiff(ctx, id, text(task["reviewedFingerprint"]))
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
				diff := s.finalDiff(ctx, id, text(entry["acceptedFingerprint"]), repositoryID)
				// A repository the task never changed has nothing to publish. When the diff cannot
				// be read, the card stays so nothing waiting is hidden.
				if len(entries(task)) > 1 && unchanged(diff) {
					continue
				}
				row := base("publish")
				row["id"] = "publish:" + id + ":" + repositoryID
				row["repositoryId"], row["repository"], row["branch"] = repositoryID, object(entry["repository"])["name"], entry["branch"]
				row["summary"] = stamp(object(entry["delivery"])["error"], task["latestSummary"])
				row["stage"] = nil
				row["diff"] = diff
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
	return items, nil
}

func (s *Server) inboxRoute(w http.ResponseWriter, r *http.Request) {
	items, err := s.inboxItems(r.Context())
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	// Memory suggestions are optional. Keep them separate from workflow decisions.
	pending := 0
	if rows, err := memory.List(s.store); err == nil {
		now := time.Now()
		for _, row := range rows {
			if row.Status != "proposed" || row.Source["deleted"] == true {
				continue
			}
			if row.ExpiresAt != nil {
				at, e := time.Parse(time.RFC3339Nano, *row.ExpiresAt)
				if e != nil || !at.After(now) {
					continue
				}
			}
			pending++
		}
	}
	respond(w, 200, map[string]any{"items": items, "count": len(items), "memoryReview": pending})
}

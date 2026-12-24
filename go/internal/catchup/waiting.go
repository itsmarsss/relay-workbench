// Package catchup answers "what happened while I was away?" for every task at once: what waits on
// the person, what changed since they last looked, what is being worked on and what is stuck. It is
// computed from task records and stored briefs. Nothing here calls a model or reads event history.
package catchup

import (
	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/tasksummary"
	"relay.local/relay/internal/workflow"
)

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func array(v any) []any           { a, _ := v.([]any); return a }
func text(v any) string           { s, _ := v.(string); return s }

func first(values ...any) string {
	for _, value := range values {
		if s := text(value); s != "" {
			return s
		}
	}
	return ""
}

// Decision is one thing only the person can move on. The approval inbox and catch-up both start
// from Waiting, so they always agree on what needs the person.
type Decision struct {
	// Kind is plan, final, blocker, stopped, branch-update, push-update or publish.
	Kind         string
	RepositoryID string
	At           string // since when it waits
	Entry        map[string]any
}

// Entries are the task's repositories, or the task itself when it has only one.
func Entries(task map[string]any) []map[string]any {
	rows := array(task["repositories"])
	if len(rows) <= 1 {
		return []map[string]any{task}
	}
	out := []map[string]any{}
	for _, row := range rows {
		out = append(out, object(row))
	}
	return out
}

// setAside is a task the person moved off the decision lanes on the board.
func setAside(task map[string]any) bool {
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

// landed is work whose pull requests have all merged. The board shows it as shipped even when its
// own record was left paused or blocked, so it no longer waits on anyone.
func landed(task map[string]any) bool {
	if task["statusOverride"] != nil || text(task["status"]) == "manual" {
		return false
	}
	found := false
	for _, entry := range Entries(task) {
		pull := pullRecord(entry)
		if pull == nil {
			continue
		}
		if text(pull["state"]) != "merged" {
			return false
		}
		found = true
	}
	return found
}

func pullRecord(entry map[string]any) map[string]any {
	for _, key := range []string{"publication", "pullRequestLink"} {
		if record := object(entry[key]); text(record["url"]) != "" {
			return record
		}
	}
	return nil
}

func lastFinished(task map[string]any) string {
	attempts := array(task["attempts"])
	for i := len(attempts) - 1; i >= 0; i-- {
		if at := text(object(attempts[i])["finishedAt"]); at != "" {
			return at
		}
	}
	return ""
}

func latestFinal(task map[string]any) string {
	at := ""
	for _, approval := range array(task["approvals"]) {
		if a := object(approval); text(a["type"]) == "final" && text(a["at"]) > at {
			at = text(a["at"])
		}
	}
	return at
}

// Waiting lists what the task needs from the person, in workflow order.
func Waiting(task map[string]any) []Decision {
	if setAside(task) {
		return nil
	}
	status, updated := text(task["status"]), tasksummary.ActivityAt(task)
	if status != "completed" && landed(task) {
		return nil
	}
	switch status {
	case "awaiting_plan":
		plan := workflow.CompletedPlanAttempt(task)
		return []Decision{{Kind: "plan", At: first(plan["finishedAt"], updated)}}
	case "awaiting_final":
		return []Decision{{Kind: "final", At: first(lastFinished(task), updated)}}
	case "blocked":
		if decision := object(task["blockerDecision"]); decision != nil && decision["resolved"] != true {
			return []Decision{{Kind: "blocker", At: first(decision["createdAt"], decision["at"], lastFinished(task), updated)}}
		}
		return []Decision{{Kind: "stopped", At: first(lastFinished(task), updated)}}
	case "paused", "interrupted", "manual":
		return []Decision{{Kind: "stopped", At: updated}}
	case "completed":
	default:
		return nil
	}
	if !harness.HasFinalApproval(task) || task["preset"] == "investigate" {
		return nil
	}
	out := []Decision{}
	for _, entry := range Entries(task) {
		id := text(object(entry["repository"])["id"])
		if update := object(entry["branchUpdate"]); text(update["status"]) == "review" {
			out = append(out, Decision{"branch-update", id, first(update["finishedAt"], updated), entry})
		}
		// Accepted again after its pull request opened: the update waits to be pushed.
		if workflow.PushUpdatePending(task, entry) {
			out = append(out, Decision{"push-update", id, first(latestFinal(task), updated), entry})
		}
		delivery := text(object(entry["delivery"])["status"])
		if pullRecord(entry) == nil && delivery != "running" && delivery != "queued" && text(entry["acceptedFingerprint"]) != "" {
			out = append(out, Decision{"publish", id, first(latestFinal(task), updated), entry})
		}
	}
	return out
}

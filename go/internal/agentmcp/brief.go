package agentmcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"relay.local/relay/internal/memory"
)

func runProposeMemory(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	body := map[string]any{}
	copyKeys(body, args, "scope", "targetId", "kind", "title", "content", "evidence", "expiresAt")
	target := text(args["targetId"])
	switch text(args["scope"]) {
	case "task":
		if target == "" {
			return nil, "", errors.New("task scope requires a task id in targetId")
		}
		id, err := s.resolve(ctx, target)
		if err != nil {
			return nil, "", err
		}
		body["targetId"] = id
	case "project":
		if target == "" {
			return nil, "", errors.New("project scope requires a repository id in targetId")
		}
	case "global":
		if target != "" {
			return nil, "", errors.New("global scope takes no targetId")
		}
	}
	value, err := s.Client.Call(ctx, "POST", "/api/memory-proposals", body, nil)
	if err != nil {
		return nil, "", err
	}
	row := object(value)
	if text(row["id"]) == "" || row["status"] != "proposed" {
		return nil, "", errors.New("Relay did not confirm an inactive proposal. Check Memory before retrying.")
	}
	out := map[string]any{}
	copyKeys(out, row, "id", "revision", "status", "scope", "targetId", "title")
	return out, "Saved an inactive suggestion. A person can review it in Memory.", nil
}

func runTaskBrief(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	task, err := s.task(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if task["id"] != id || text(task["taskRevision"]) == "" {
		return nil, "", errors.New("Relay returned an incomplete task. Refresh before resuming.")
	}
	if pinned := text(args["taskRevision"]); pinned != "" && pinned != task["taskRevision"] {
		return nil, "", errors.New("task changed since the handoff. Read the current task_brief before resuming")
	}
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+"/memories?details=1", nil, nil)
	if err != nil {
		return nil, "", err
	}
	snapshot := object(value)
	rows, ok := snapshot["entries"].([]any)
	if !ok {
		return nil, "", errors.New("Relay returned an invalid memory snapshot")
	}
	if snapshot["taskRevision"] != task["taskRevision"] {
		return nil, "", errors.New("task changed while assembling the brief. Read task_brief again")
	}
	// Edits to the library can reorder the pages without changing the task.
	// Pin both snapshots while the person or another agent reads a long brief.
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, "", err
	}
	revision := fmt.Sprintf("%x", sha256.Sum256(raw))
	offset, _ := args["memoryOffset"].(float64)
	if offset > 0 && text(args["memoryRevision"]) == "" {
		return nil, "", errors.New("pass memoryRevision from the first page with memoryOffset")
	}
	if pinned := text(args["memoryRevision"]); pinned != "" && pinned != revision {
		return nil, "", errors.New("the task or its memory changed. Restart task_brief from the first page")
	}
	linked, err := briefProjects(snapshot, text(args["projectId"]))
	if err != nil {
		return nil, "", err
	}
	out := resumeBrief(task)
	// Where the task stands, what was decided and why, and each direction with its receipt.
	page, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+"/brief", nil, nil)
	if err != nil {
		return nil, "", err
	}
	if object(page)["taskRevision"] != task["taskRevision"] {
		return nil, "", errors.New("task changed while assembling the brief. Read task_brief again")
	}
	delete(object(page), "taskRevision")
	out["brief"] = page
	delete(out, "recentDirection")
	out["projects"] = linked
	out["memoryRevision"] = revision
	out["omittedMemories"] = snapshot["omitted"]
	if err := addMemoryPage(out, rows, int(offset), id, taskRepositoryIDs(task)); err != nil {
		return nil, "", err
	}
	return out, fmt.Sprintf("Task %s is %s. %d applicable memories. Read the current decision in get_task before acting.", short(id), text(task["status"]), len(rows)), nil
}

// Only carry forward text from the selected fields. A run can contain a full
// transcript and a repository entry can include its entire local profile.
func briefFields(row map[string]any, limit int, fields ...string) map[string]any {
	out := map[string]any{}
	for _, field := range fields {
		if value := clip(row[field], limit); value != "" {
			out[field] = value
		}
	}
	return out
}

func resumeBrief(task map[string]any) map[string]any {
	out := briefFields(task, 400, "id", "title", "status", "stage", "ticket", "preset", "directTerminal", "activityAt", "taskRevision")
	out["description"] = clip(task["description"], 3000)
	out["repositoryIds"] = taskRepositoryIDs(task)
	out["nextActions"] = nextActions(task)
	if err := clip(task["error"], 600); err != "" {
		out["error"] = err
	}
	if approach := object(task["chosenApproach"]); approach != nil {
		out["chosenApproach"] = briefFields(approach, 1000, "id", "title", "description")
	}
	if decision := pendingDecision(task); decision != nil {
		out["decision"] = briefFields(decision, 600, "kind", "planAttemptId", "decisionId", "summary", "explanation", "error", "note")
	}
	if waiting := object(task["waitingFor"]); waiting != nil {
		out["waitingFor"] = briefFields(waiting, 300, "reason", "since")
	}
	if run := object(task["currentRun"]); run != nil {
		out["currentRun"] = briefFields(run, 200, "id", "status", "stage", "startedAt", "harness", "actualModel", "model")
		// Follow-ups run after acceptance and keep the workflow status completed.
		// Their request and outcome live in deliveryRuns, outside ordinary attempts.
		if run["stage"] == "followup" && text(run["id"]) != "" {
			for _, item := range array(task["deliveryRuns"]) {
				delivery := object(item)
				if delivery["id"] == run["id"] && delivery["stage"] == "followup" {
					followup := briefFields(delivery, 800, "request", "status", "error")
					if delivery["status"] == "complete" {
						followup["summary"] = clip(object(delivery["handoff"])["summary"], 800)
					}
					out["followup"] = followup
					break
				}
			}
		}
		if (task["status"] == "completed" || task["status"] == "finished") && (run["status"] == "running" || run["status"] == "queued") {
			out["nextActions"] = []string{"get_task", "task_activity"}
		}
	}
	handoffs := []any{}
	attempts := array(task["attempts"])
	for i := len(attempts) - 1; i >= 0 && len(handoffs) < 4; i-- {
		run := object(attempts[i])
		if handoff := object(run["handoff"]); handoff != nil {
			entry := briefFields(run, 200, "id", "stage", "status", "finishedAt", "repositoryId", "harness")
			entry["summary"], entry["verdict"] = clip(handoff["summary"], 800), clip(handoff["verdict"], 80)
			handoffs = append(handoffs, entry)
		}
	}
	out["latestHandoffs"] = handoffs
	directions := array(task["messages"])
	recent := []any{}
	pending := 0
	for i, item := range directions {
		message := object(item)
		if message["delivery"] == "pending" {
			pending++
		}
		if i >= len(directions)-4 {
			recent = append(recent, briefFields(message, 600, "at", "role", "delivery", "text"))
		}
	}
	open := 0
	for _, item := range array(task["reviewComments"]) {
		comment := object(item)
		if comment["status"] == "open" || comment["resolved"] == false {
			open++
		}
	}
	out["recentDirection"], out["pendingDirectionCount"], out["openReviewComments"] = recent, pending, open
	if (task["status"] == "awaiting_final" && (pending > 0 || open > 0)) || (task["status"] == "awaiting_plan" && pending > 0) {
		out["nextActions"] = []string{"get_task", "task_activity"}
	}
	if updates := pendingUpdates(task, ""); len(updates) > 0 {
		out["updates"] = updates
		out["nextActions"] = []string{"get_task", "task_activity"}
		for _, update := range updates {
			if update["status"] == "review" && out["decision"] == nil {
				out["decision"] = map[string]any{"kind": "branchUpdate", "repositoryId": update["repositoryId"], "note": branchReviewNote}
			}
		}
	}
	return out
}

// Keep each memory intact, including qualifications at the end. The endpoint
// orders a snapshot by scope. Refuse a mismatched project after a draft edit.
func addMemoryPage(out map[string]any, rows []any, offset int, id string, repositories []string) error {
	if offset > len(rows) {
		return errors.New("memory page changed. Read task_brief from the beginning")
	}
	items := []any{}
	size := 0
	for _, item := range rows[offset:] {
		row := object(item)
		scope, target := text(row["scope"]), text(row["targetId"])
		applies := scope == "global" && target == "" || scope == "task" && target == id || scope == "project" && contains(repositories, target)
		revision, _ := row["revision"].(float64)
		if !applies || row["status"] != "active" || revision < 1 || row["approvedRevision"] != revision || text(row["content"]) == "" {
			return errors.New("memory snapshot does not match this task. Refresh before resuming")
		}
		if row["expiresAt"] != nil {
			at, err := time.Parse(time.RFC3339Nano, text(row["expiresAt"]))
			if err != nil || !at.After(time.Now()) {
				return errors.New("memory expired. Read task_brief again")
			}
		}
		size += len(text(row["title"])) + len(text(row["content"])) + len(text(row["evidence"]))
		if len(items) == 8 || (len(items) > 0 && size > 12000) {
			out["nextMemoryOffset"] = offset + len(items)
			break
		}
		entry := map[string]any{}
		copyKeys(entry, row, "id", "scope", "targetId", "revision", "kind", "title", "content", "evidence", "expiresAt", "updatedAt")
		items = append(items, entry)
	}
	out["memory"], out["memoryCount"], out["memoryRules"] = items, len(rows), memory.Rules
	return nil
}

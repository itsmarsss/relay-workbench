package agentmcp

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const branchReviewNote = "Review the local branch update with the person before pushing or discarding."

type sharedResource struct {
	kind, project, value string
}

// Branch updates and pushes live on the repository, separately from the
// task's workflow status. The list API includes the aligned repositories,
// while a full single-project task also has authoritative top-level fields.
func pendingUpdates(task map[string]any, repository string) []map[string]any {
	entries := array(task["repositories"])
	if len(entries) == 0 || len(entries) == 1 && (task["branchUpdate"] != nil || task["pushUpdate"] != nil) {
		entries = []any{task}
	}
	var updates []map[string]any
	for _, item := range entries {
		entry := object(item)
		id := text(object(entry["repository"])["id"])
		if id == "" || repository != "" && id != repository {
			continue
		}
		for _, key := range []string{"branchUpdate", "pushUpdate"} {
			record := object(entry[key])
			switch text(record["status"]) {
			case "queued", "running", "review":
				update := briefFields(record, 128, "id", "status", "phase", "startedAt", "commit")
				update["kind"], update["repositoryId"] = key, id
				// A configured conflict resolver runs only during resolution.
				if key == "pushUpdate" || record["phase"] == "resolving" {
					copyKeys(update, briefFields(record, 128, "harness", "model"), "harness", "model")
				}
				updates = append(updates, update)
			}
		}
	}
	return updates
}

// Use the workflow state even when a board override has moved a card. An
// accepted task can still have an active publication or follow-up run.
func queueState(task map[string]any, updates []map[string]any) string {
	if text(task["directTerminal"]) != "" {
		return "manual"
	}
	run := object(task["currentRun"])
	if task["waitingFor"] != nil || task["status"] == "queued" || run["status"] == "queued" {
		return "queued"
	}
	if task["status"] == "running" || run["status"] == "running" {
		return "running"
	}
	for _, update := range updates {
		if update["status"] != "review" {
			return text(update["status"])
		}
	}
	if len(updates) > 0 {
		return "decision"
	}
	switch text(task["status"]) {
	case "manual":
		return "manual"
	case "awaiting_plan", "awaiting_final", "blocked":
		return "decision"
	case "paused", "interrupted":
		return "stopped"
	}
	return ""
}

// Group by exact identifiers only. Two tasks sharing a repository can run in
// different checkouts. The grouping conveys no checkout or write authority.
func resources(task map[string]any, repository string) []sharedResource {
	keys := []sharedResource{}
	if ticket := strings.TrimSpace(text(task["ticket"])); ticket != "" {
		keys = append(keys, sharedResource{"ticket", "", ticket})
	}
	entries := array(task["repositories"])
	if len(entries) == 0 {
		entries = []any{task}
	}
	for _, item := range entries {
		entry := object(item)
		project := text(object(entry["repository"])["id"])
		if project == "" || repository != "" && project != repository {
			continue
		}
		keys = append(keys, sharedResource{"repository", project, ""})
		if branch := text(entry["branch"]); branch != "" {
			keys = append(keys, sharedResource{"branch", project, branch})
		}
		if path := text(entry["workspaceRoot"]); path != "" {
			// A checkout path matches even across different profiles, but a
			// local path is not useful in a queue report. Keep it internal.
			keys = append(keys, sharedResource{"checkout", "", path})
		}
	}
	return keys
}

func runWorkQueue(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	tasks, err := s.tasks(ctx)
	if err != nil {
		return nil, "", err
	}
	var project map[string]any
	var assigned map[string]string
	if _, filtered := args["projectId"]; filtered {
		project, assigned, err = queueProject(ctx, s, text(args["projectId"]))
		if err != nil {
			return nil, "", err
		}
	}
	repository := text(args["repositoryId"])
	limit := 20
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	index, _ := args["offset"].(float64)
	offset := int(index)

	priority := map[string]int{"queued": 0, "running": 1, "manual": 2, "decision": 3, "stopped": 4}
	counts := map[string]int{}
	type queueEntry struct {
		task    map[string]any
		state   string
		updates []map[string]any
	}
	queue := []queueEntry{}
	for _, task := range tasks {
		if _, linked := assigned[text(task["id"])]; assigned != nil && !linked {
			continue
		}
		if repository != "" && !contains(taskRepositoryIDs(task), repository) {
			continue
		}
		operations := pendingUpdates(task, repository)
		state := queueState(task, operations)
		if state == "" {
			continue
		}
		counts[state]++
		queue = append(queue, queueEntry{task, state, operations})
	}
	sort.Slice(queue, func(i, j int) bool {
		if p, q := priority[queue[i].state], priority[queue[j].state]; p != q {
			return p < q
		}
		a, b := queue[i].task, queue[j].task
		if x, y := text(a["activityAt"]), text(b["activityAt"]); x != y {
			return x > y
		}
		return text(a["id"]) < text(b["id"])
	})

	// Index the whole queue, prioritizing this page in each bounded sample.
	// Otherwise the seventh ticket can be missing from its own overlap.
	owners := map[sharedResource][]string{}
	start, end := min(len(queue), offset), min(len(queue), offset+limit)
	for i := range queue {
		item := queue[(start+i)%len(queue)]
		id := text(item.task["id"])
		for _, key := range resources(item.task, repository) {
			ids := owners[key]
			if len(ids) == 0 || ids[len(ids)-1] != id {
				owners[key] = append(ids, id)
			}
		}
	}
	cards, groups := []any{}, []any{}
	for _, item := range queue[start:end] {
		task := item.task
		card := briefFields(task, 200, "id", "title", "status", "stage", "directTerminal", "activityAt", "taskRevision")
		card["state"] = item.state
		if assigned != nil {
			card["assignee"] = assigned[text(task["id"])]
		}
		card["repositoryIds"] = taskRepositoryIDs(task)
		if repository != "" {
			card["repositoryIds"] = []string{repository}
		}
		if run := object(task["currentRun"]); run["status"] == "running" {
			card["agent"] = briefFields(run, 128, "harness", "model", "actualModel", "stage", "startedAt")
		}
		if wait := object(task["waitingFor"]); wait != nil {
			card["waitingFor"] = briefFields(wait, 260, "reason", "since")
		}
		need := ""
		if !archived(task) {
			need = waitingOn(task)
		}
		if len(item.updates) > 0 {
			card["updates"] = item.updates
			for _, update := range item.updates {
				if update["status"] == "review" {
					need = strings.TrimSpace(need + " " + branchReviewNote)
					break
				}
			}
		}
		if need != "" {
			card["needs"] = need
		}
		cards = append(cards, card)
		for _, key := range resources(task, repository) {
			ids := owners[key]
			if len(ids) < 2 {
				continue
			}
			delete(owners, key)
			group := map[string]any{"shared": key.kind, "count": len(ids), "taskIds": ids[:min(6, len(ids))]}
			if key.project != "" {
				group["repositoryId"] = key.project
			}
			groups = append(groups, group)
		}
	}
	out := map[string]any{"tasks": cards, "counts": counts, "total": len(queue), "overlaps": groups,
		"note": "Snapshot of unfinished work. Matches include up to six task ids, including work outside this page. A shared repository can have separate worktrees. Check task_brief before acting."}
	if project != nil {
		out["project"] = project
	}
	if end < len(queue) {
		out["nextOffset"] = end
	}
	return out, fmt.Sprintf("%d tasks in scope. %d running, %d queued, %d awaiting decisions.", len(queue), counts["running"], counts["queued"], counts["decision"]), nil
}

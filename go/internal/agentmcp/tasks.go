package agentmcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"relay.local/relay/internal/assistant"
	"relay.local/relay/internal/workflow"
)

var fullTaskID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var partialTaskID = regexp.MustCompile(`^[a-f0-9-]{4,36}$`)

// tasks reads every task summary, as the board does.
func (s *Server) tasks(ctx context.Context) ([]map[string]any, error) {
	value, err := s.Client.Call(ctx, "GET", "/api/tasks", nil, nil)
	if err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	for _, item := range array(value) {
		if row := object(item); row != nil {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// resolve turns a task id or a unique prefix of one into the full id.
func (s *Server) resolve(ctx context.Context, reference string) (string, error) {
	ref := strings.ToLower(strings.TrimSpace(reference))
	// Accept the web app's task links too: #task/ID/overview.
	if i := strings.Index(ref, "task/"); i >= 0 {
		ref = strings.SplitN(ref[i+len("task/"):], "/", 2)[0]
	}
	if fullTaskID.MatchString(ref) {
		return ref, nil
	}
	if ref == "" {
		return "", errors.New("missing argument: taskId")
	}
	if !partialTaskID.MatchString(ref) {
		return "", fmt.Errorf("%q is not a task id; use the id (or its first 8 characters) shown by board", reference)
	}
	tasks, err := s.tasks(ctx)
	if err != nil {
		return "", err
	}
	matches := []map[string]any{}
	for _, t := range tasks {
		if strings.HasPrefix(text(t["id"]), ref) {
			matches = append(matches, t)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no task id starts with %q; call board to list tasks", ref)
	case 1:
		return text(matches[0]["id"]), nil
	}
	names := []string{}
	for i, t := range matches {
		if i == 5 {
			names = append(names, fmt.Sprintf("and %d more", len(matches)-5))
			break
		}
		names = append(names, fmt.Sprintf("%s %q", text(t["id"]), text(t["title"])))
	}
	return "", fmt.Errorf("%q matches %d tasks (%s); use more characters", ref, len(matches), strings.Join(names, "; "))
}

// task reads one full task with its taskRevision, health and current run.
func (s *Server) task(ctx context.Context, id string) (map[string]any, error) {
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+url.PathEscape(id), nil, nil)
	if err != nil {
		return nil, err
	}
	task := object(value)
	if task == nil {
		return nil, errors.New("Relay returned an invalid task")
	}
	return task, nil
}

func isTaskChanged(err error) bool {
	var refused *APIError
	return errors.As(err, &refused) && strings.Contains(refused.Message, "task changed since it was inspected")
}

// act pins the revision read for an action unless the caller already provided
// one. Only appending direction can retry on a newer task. Never reinterpret
// a decision, edit or destructive request against a replacement revision.
func (s *Server) act(ctx context.Context, args map[string]any, method, suffix string, build func(task map[string]any) (map[string]any, error)) (map[string]any, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, err
	}
	pinned := text(args["taskRevision"])
	for attempt := 0; ; attempt++ {
		current, err := s.task(ctx, id)
		if err != nil {
			return nil, err
		}
		if suffix == "/update-branch" && pinned != "" && current["taskRevision"] != pinned {
			return nil, errors.New("the branch update changed. Read get_task and confirm the current result")
		}
		body := map[string]any{}
		if build != nil {
			if body, err = build(current); err != nil {
				return nil, err
			}
		}
		body["taskRevision"] = text(current["taskRevision"])
		if pinned != "" {
			body["taskRevision"] = pinned
		}
		result, err := s.Client.Call(ctx, method, "/api/tasks/"+id+suffix, body, nil)
		if method == "POST" && suffix == "/message" && pinned == "" && attempt == 0 && isTaskChanged(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out := object(result)
		if out == nil {
			out = map[string]any{"result": result}
		}
		if out["title"] == nil {
			out["title"] = current["title"]
		}
		if out["id"] == nil {
			out["id"] = id
		}
		return out, nil
	}
}

// workflowAction posts one of the bodiless workflow actions (start, resume, pause).
func (s *Server) workflowAction(ctx context.Context, args map[string]any, action string) (map[string]any, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, err
	}
	result, err := s.Client.Call(ctx, "POST", "/api/tasks/"+id+"/"+action, map[string]any{}, nil)
	if err != nil {
		return nil, err
	}
	return object(result), nil
}

// brief is what a write returns: enough to say where the task stands now.
func brief(task map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"id", "title", "status", "stage", "error", "taskRevision", "statusOverride"} {
		if value, ok := task[key]; ok && value != nil && value != "" {
			out[key] = value
		}
	}
	if failure := clip(task["error"], 600); failure != "" {
		out["error"] = failure
	}
	return out
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// said is a write's one-line summary.
func said(verb string, task map[string]any) string {
	state := text(task["status"])
	if stage := text(task["stage"]); stage != "" && state != "draft" {
		state += " at " + stage
	}
	line := fmt.Sprintf("%s %q (%s)", verb, text(task["title"]), short(text(task["id"])))
	if state != "" {
		line += "; now " + state
	}
	return line + "."
}

func clip(value any, limit int) string {
	s := strings.TrimSpace(text(value))
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

// taskRepositoryIDs lists a task's repositories, primary first.
func taskRepositoryIDs(task map[string]any) []string {
	ids := []string{}
	for _, item := range array(task["repositories"]) {
		if id := text(object(object(item)["repository"])["id"]); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		if id := text(object(task["repository"])["id"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// repositoryFor picks the repository an action targets: the one named, or the task's only one.
func repositoryFor(task map[string]any, given string) (string, error) {
	ids := taskRepositoryIDs(task)
	if given != "" {
		for _, id := range ids {
			if id == given {
				return id, nil
			}
		}
		return "", fmt.Errorf("task has no repository %q; its repositories are: %s", given, strings.Join(ids, ", "))
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return "", fmt.Errorf("this task has %d repositories (%s); pass repositoryId", len(ids), strings.Join(ids, ", "))
}

// detail is get_task's view: the assistant's compact task plus what a decision needs.
func detail(task map[string]any) map[string]any {
	out := assistant.CompactTask(task)
	if omitted := object(out["omitted"]); omitted != nil {
		omitted["note"] = "Transcripts, full handoffs and evidence are left out. Use task_history, task_changes or task_activity for them."
	}
	for _, key := range []string{"currentRun", "latestSummary", "automation", "statusOverride", "waitingFor"} {
		if value, ok := task[key]; ok && value != nil && value != "" {
			out[key] = value
		}
	}
	if latest := clip(task["latestSummary"], 1200); latest != "" {
		out["latestSummary"] = latest
	}
	open := 0
	for _, item := range array(task["reviewComments"]) {
		if object(item)["resolved"] != true {
			open++
		}
	}
	if open > 0 {
		out["openReviewComments"] = open
	}
	if decision := pendingDecision(task); decision != nil {
		out["decision"] = decision
	}
	out["nextActions"] = nextActions(task)
	return out
}

func options(items []any) []any {
	out := []any{}
	for _, item := range items {
		option := object(item)
		if option == nil {
			continue
		}
		out = append(out, map[string]any{"id": option["id"], "title": clip(option["title"], 300), "description": clip(option["description"], 2000), "tradeoffs": clip(option["tradeoffs"], 1000)})
	}
	return out
}

// pendingDecision is the decision a gated task waits on, with the ids its tool needs.
func pendingDecision(task map[string]any) map[string]any {
	switch text(task["status"]) {
	case "awaiting_plan":
		attempt := workflow.CompletedPlanAttempt(task)
		handoff := object(attempt["handoff"])
		if handoff == nil {
			return map[string]any{"kind": "plan", "note": "No completed plan is available; read task_activity."}
		}
		return map[string]any{"kind": "plan", "planAttemptId": attempt["id"], "summary": clip(handoff["summary"], 2000), "recommendedOptionId": handoff["recommendedOptionId"], "recommendationReason": clip(handoff["recommendationReason"], 1000), "options": options(array(handoff["options"])), "tool": "approve_plan (or replan_task for different options)"}
	case "blocked":
		blocker := object(task["blockerDecision"])
		if blocker == nil || blocker["resolved"] == true {
			return map[string]any{"kind": "blocked", "error": clip(task["error"], 1200), "tool": "resume_task to retry"}
		}
		out := map[string]any{"kind": "blocker", "decisionId": blocker["id"], "summary": clip(blocker["summary"], 2000), "explanation": clip(blocker["explanation"], 3000), "evidence": blocker["evidence"], "required": blocker["required"], "options": options(array(blocker["options"])), "resolutions": []string{"retry", "replan", "pause"}, "tool": "resolve_blocker"}
		if text(task["stage"]) == "verify" {
			if blocker["waiver"] != false {
				out["resolutions"] = []string{"retry", "replan", "pause", "environmental"}
			}
			if text(blocker["kind"]) == "configured_check" && blocker["closest"] != nil {
				out["resolutions"] = []string{"retry", "replan", "pause", "equivalent", "update_check"}
			}
		}
		if note := text(blocker["suggestedNote"]); note != "" {
			out["suggestedNote"] = note
		}
		return out
	case "awaiting_final":
		return map[string]any{"kind": "final", "reviewedFingerprint": task["reviewedFingerprint"], "tool": "accept_task after reading task_changes, or request_changes"}
	}
	return nil
}

// nextActions are the tools that apply to the task in its current state.
func nextActions(task map[string]any) []string {
	if text(task["directTerminal"]) != "" {
		return []string{"task_activity"}
	}
	switch text(task["status"]) {
	case "draft":
		return []string{"start_task", "edit_task", "delete_task", "set_board_lane"}
	case "queued", "running":
		return []string{"wait_for_task", "send_direction", "pause_task", "task_activity"}
	case "awaiting_plan":
		return []string{"approve_plan", "replan_task", "send_direction", "pause_task"}
	case "blocked":
		return []string{"resolve_blocker", "resume_task", "send_direction"}
	case "paused", "interrupted":
		return []string{"resume_task", "send_direction", "edit_task", "delete_task"}
	case "awaiting_final":
		return []string{"task_changes", "accept_task", "request_changes", "review_comment", "replan_task"}
	case "completed", "finished":
		return []string{"publish_preview", "publish_pull_request", "push_update_preview", "push_accepted_update", "mark_pull_request_ready", "update_branch", "check_pull_request", "link_pull_request", "set_pull_request_automation", "followup_task", "cleanup_workspace"}
	case "manual":
		return []string{"task_activity"}
	}
	return []string{"task_activity"}
}

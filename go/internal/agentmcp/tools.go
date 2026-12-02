package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"relay.local/relay/internal/assistant"
	"relay.local/relay/internal/workflow"
)

// Tool is one MCP tool. Run returns the result and a one-line summary of it.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	ReadOnly    bool
	Destructive bool
	Run         func(context.Context, *Server, map[string]any) (any, string, error)
}

func schema(properties map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}
func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}
func boolean(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}
func integer(description string, low, high int) map[string]any {
	return map[string]any{"type": "integer", "description": description, "minimum": low, "maximum": high}
}
func choice(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": description, "enum": values}
}
func obj(description string) map[string]any {
	return map[string]any{"type": "object", "description": description, "additionalProperties": true}
}
func list(description string) map[string]any {
	return map[string]any{"type": "array", "description": description, "items": map[string]any{"type": "string"}}
}

// with adds the task id (and optionally the inspected revision) to a tool's properties.
func with(properties map[string]any, revision bool) map[string]any {
	properties["taskId"] = str("Task id, or a unique prefix of it (8 characters, as board shows).")
	if revision {
		properties["taskRevision"] = str("Optional taskRevision from get_task. When given, Relay refuses if the task changed since you read it. When omitted, the current revision is read for you.")
	}
	return properties
}

var continuation = map[string]any{
	"provider": str("Optional agent provider for the next stage (codex, claude or pi), when it should differ from the task's routing."),
	"model":    str("Optional model for that provider."),
	"effort":   str("Optional reasoning effort for that provider."),
}

func withContinuation(properties map[string]any) map[string]any {
	for key, value := range continuation {
		properties[key] = value
	}
	return properties
}

func copyKeys(target, source map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := source[key]; ok && value != nil && value != "" {
			target[key] = value
		}
	}
}

func definitions() []Tool {
	lanes := laneIDs()
	return []Tool{
		{Name: "board", ReadOnly: true, Run: runBoard,
			Description: "Read Relay's task board as the web app shows it: every column with its cards (short id, title, status, stage, repositories, pull requests, latest summary) and the cards that need a person's decision. Start here. Empty columns are left out unless includeEmpty is set.",
			Schema: schema(map[string]any{
				"query":        str("Only cards whose title, ticket, id, repository or summary contains this text."),
				"repositoryId": str("Only cards for this configured repository."),
				"lane":         choice("Only this column.", lanes...),
				"includeEmpty": boolean("Include columns with no cards."),
				"limit":        integer("Cards per column, 25 by default.", 1, 500),
			})},
		{Name: "get_task", ReadOnly: true, Run: runGetTask,
			Description: "Read one task's current state: status and stage, description, repositories with workspaces and pull requests, approvals, recent runs and their summaries, recent direction, health, the pending decision (plan options with planAttemptId, or the blocker with its decisionId) and the tools that apply next. Includes taskRevision.",
			Schema:      schema(with(map[string]any{}, false), "taskId")},
		{Name: "task_activity", ReadOnly: true, Run: runActivity,
			Description: "Read a task's recent activity, newest first: state changes, handoffs, decisions and failures, without streamed agent output.",
			Schema:      schema(with(map[string]any{"limit": integer("Events to return, 40 by default.", 1, 200)}, false), "taskId")},
		{Name: "task_history", ReadOnly: true, Run: runHistory,
			Description: "Read a task's saved checkpoints (with their ids and approaches) and the continuations forked from them. Use a checkpoint id with continue_from_checkpoint.",
			Schema:      schema(with(map[string]any{}, false), "taskId")},
		{Name: "task_changes", ReadOnly: true, Run: runChanges,
			Description: "Read the task's current code changes: the Git diff of each repository's workspace against its base commit, with the reviewed fingerprint. Read this before accept_task. Long text is clipped to maxChars per field.",
			Schema:      schema(with(map[string]any{"repositoryId": str("Only this repository."), "maxChars": integer("Longest text kept per field, 60000 by default.", 1000, 1000000)}, false), "taskId")},
		{Name: "wait_for_task", ReadOnly: true, Run: runWait,
			Description: "Wait until a queued or running task stops (reaches a gate, is blocked, paused or done) or the timeout passes, then return its state. Returns at once if it is not running.",
			Schema:      schema(with(map[string]any{"timeoutSeconds": integer("How long to wait, 120 by default.", 1, 600)}, false), "taskId")},
		{Name: "read_config", ReadOnly: true, Run: runReadConfig,
			Description: "Read Relay's configuration (repositories, agent providers, routing, models, concurrency, workspace agent settings) and its configRevision.",
			Schema:      schema(map[string]any{"section": str("Only this top-level key, such as repositories, harnesses or routing.")})},
		{Name: "update_config", Run: runUpdateConfig,
			Description: "Change Relay's configuration with the same validation as Settings. Give changes as a JSON merge patch (objects merge, null deletes a key, arrays such as repositories are replaced whole), or config as a complete replacement. dryRun returns the result without saving. Read read_config first.",
			Schema: schema(map[string]any{
				"changes":        obj("JSON merge patch applied to the current configuration."),
				"config":         obj("Complete replacement configuration."),
				"configRevision": str("Optional configRevision from read_config; when given, Relay refuses if the configuration changed since."),
				"dryRun":         boolean("Return the configuration that would be saved, without saving it."),
			})},
		{Name: "read_storage", ReadOnly: true, Run: runReadStorage,
			Description: "Read the disk policy and its revision, the Relay data volume's free space and pressure, and each task workspace's measured size.",
			Schema:      schema(map[string]any{})},
		{Name: "update_storage_policy", Run: runUpdateStorage,
			Description: "Change the storage policy (enabled, warningPercent, criticalPercent, warningBytes, criticalBytes, monitoredPaths) as a JSON merge patch over the current policy.",
			Schema:      schema(map[string]any{"changes": obj("Fields to change."), "revision": str("Optional policy revision from read_storage.")}, "changes")},
		{Name: "routing_evidence", ReadOnly: true, Run: runOutcomes,
			Description: "Read observed provider results by stage and Relay's cautious routing recommendations. Never changes routing.",
			Schema:      schema(map[string]any{"repositoryId": str("Only this repository.")})},
		{Name: "create_task", Run: runCreate,
			Description: "Create a draft task (it does not start). Give a title and description; the repository defaults to the only configured one. If a task with the same ticket exists it is returned instead, unless allowDuplicate is set. Start it with start_task.",
			Schema: schema(map[string]any{
				"title":          str("Short task title."),
				"description":    str("What should be done and why, with acceptance criteria. Markdown."),
				"ticket":         str("Optional issue reference, such as a URL."),
				"preset":         choice("Optional workflow preset: bugfix, small (lighter process), investigate (findings only, no code change) or cross-repo.", "bugfix", "small", "investigate", "cross-repo"),
				"repositoryId":   str("Configured repository id (see read_config repositories)."),
				"repositoryIds":  list("Several configured repository ids, for a multi-repository task."),
				"demo":           boolean("Create a simulated demo task that runs no commands."),
				"settings":       obj("Optional advanced fields: routing, models, efforts, execution, dependencies, smartRouting, repositorySettings."),
				"allowDuplicate": boolean("Create it even when a task with this ticket exists."),
			}, "title")},
		{Name: "import_issue", Run: runImport,
			Description: "Import an issue from a repository's configured issue command and create a draft task from it (title, description and ticket from the issue). Returns an existing task with the same ticket instead, unless allowDuplicate is set.",
			Schema: schema(map[string]any{
				"ticket":         str("Issue URL or reference, as the repository's issue command accepts it."),
				"repositoryId":   str("Configured repository id; defaults to the only configured one."),
				"preset":         choice("Optional workflow preset.", "bugfix", "small", "investigate", "cross-repo"),
				"createDraft":    boolean("Create the draft (default true). False only returns the imported title and description."),
				"allowDuplicate": boolean("Create it even when a task with this ticket exists."),
			}, "ticket")},
		{Name: "edit_task", Run: runEdit,
			Description: "Edit a task's settings: title, description, ticket, preset, routing, models, efforts, execution, smartRouting; and, before a workspace exists, repositoryId, repositoryIds, repositorySettings and dependencies. Pause running work first. Changing the description of a started task sends it back to planning.",
			Schema:      schema(with(map[string]any{"changes": obj("Fields to set.")}, true), "taskId", "changes")},
		{Name: "delete_task", Destructive: true, Run: runDelete,
			Description: "Delete a task and its record permanently. Pause active work first. Its worktree is not cleaned up; use cleanup_workspace first if it should be.",
			Schema:      schema(with(map[string]any{}, true), "taskId")},
		{Name: "start_task", Run: func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
			return s.simple(ctx, args, "start", "Started")
		},
			Description: "Start a draft task's workflow. It runs until the next gate (approach approval, a blocker or final approval).",
			Schema:      schema(with(map[string]any{}, false), "taskId")},
		{Name: "pause_task", Run: func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
			return s.simple(ctx, args, "pause", "Paused")
		},
			Description: "Pause a task: stop the running stage. Its work is kept and resume_task continues it.",
			Schema:      schema(with(map[string]any{}, false), "taskId")},
		{Name: "resume_task", Run: func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
			return s.simple(ctx, args, "resume", "Resumed")
		},
			Description: "Resume or retry a paused, interrupted or blocked task from its current stage. A task waiting on a plan or final approval needs approve_plan or accept_task instead.",
			Schema:      schema(with(map[string]any{}, false), "taskId")},
		{Name: "send_direction", Run: runMessage("message", "Sent direction to"),
			Description: "Send direction to the task's agents. A running stage receives it on its next turn; otherwise the next stage does. Does not change the workflow state, but at a plan or final gate the direction must be handled (replan_task or request_changes) before approving or accepting.",
			Schema:      schema(with(map[string]any{"message": str("The direction, in Markdown.")}, true), "taskId", "message")},
		{Name: "request_changes", Run: runMessage("request-changes", "Requested changes on"),
			Description: "Send the task back to implementation with this direction and resume it. Requires an approved approach and no running stage; typical at final approval.",
			Schema:      schema(withContinuation(with(map[string]any{"message": str("What to change.")}, true)), "taskId", "message")},
		{Name: "replan_task", Run: runMessage("replan", "Asked for another approach on"),
			Description: "Ask for another approach: discard the chosen approach, send the task back to planning with this direction and resume it. Requires no running stage.",
			Schema:      schema(withContinuation(with(map[string]any{"message": str("What the new approaches should consider.")}, true)), "taskId", "message")},
		{Name: "followup_task", Run: runMessage("followup", "Started a follow-up on"),
			Description: "Ask for follow-up work on an accepted task, in the same workspace and branch.",
			Schema:      schema(withContinuation(with(map[string]any{"message": str("The follow-up request.")}, true)), "taskId", "message")},
		{Name: "approve_plan", Run: runApprove,
			Description: "Approve an approach for a task awaiting plan approval (status awaiting_plan), so implementation starts. optionId defaults to the recommended option. This is the owner's decision: only approve when the person asked for it. get_task shows the options.",
			Schema: schema(with(map[string]any{
				"optionId":      str("The option to approve; defaults to the recommended one."),
				"note":          str("Optional direction for implementation."),
				"planAttemptId": str("Optional plan attempt id from get_task; when given, Relay refuses if a newer plan replaced it."),
			}, true), "taskId")},
		{Name: "resolve_blocker", Run: runResolve,
			Description: "Decide on a blocked task's blocker (get_task shows it): retry (a fresh debugging attempt, optionally with one of the debugger's options), replan (back to planning), pause, environmental (only for a failed verification check that is not caused by the change; say why in note, for example it fails on main too), or, for a configured check the verifier did not run exactly, equivalent (accept the closest command it ran for this result) or update_check (make that command the configured check). Each is the owner's decision.",
			Schema: schema(with(map[string]any{
				"resolution": choice("How to resolve it.", "retry", "replan", "pause", "environmental", "equivalent", "update_check"),
				"optionId":   str("Optional debugger option id from the blocker."),
				"note":       str("Direction for the next attempt. Required for environmental (at least 10 characters)."),
				"decisionId": str("Optional blocker decisionId from get_task; defaults to the current blocker."),
			}, true), "taskId", "resolution")},
		{Name: "accept_task", Run: runAccept,
			Description: "Accept a task's result at final approval (status awaiting_final). Read task_changes first. This is the owner's decision: only accept when the person asked for it. Accepting does not publish.",
			Schema:      schema(with(map[string]any{}, true), "taskId")},
		{Name: "publish_preview", Run: runPublishPreview,
			Description: "Show exactly what publishing would push and open: branch, commit message, pull request title, description, base, draft state and changed files. Changes nothing. Show it to the person before publish_pull_request.",
			Schema:      schema(with(map[string]any{"repositoryId": str("Repository; defaults to the task's only repository.")}, false), "taskId")},
		{Name: "publish_pull_request", Run: runPublish,
			Description: "Publish an accepted task's changes exactly as previewed (publish_preview), with any fields given here replacing the drafted ones: push the branch and open the pull request. Never merges or force-pushes. Only when the person confirmed what will be published.",
			Schema: schema(with(map[string]any{
				"repositoryId":  str("Repository to publish; defaults to the task's only repository."),
				"branch":        str("Remote branch to push to; defaults to the drafted name."),
				"title":         str("Pull request title; defaults to the task title."),
				"body":          str("Pull request description; defaults to the drafted one."),
				"commitMessage": str("Commit message for uncommitted accepted changes."),
				"base":          str("Base branch; defaults to the repository's main branch."),
				"draft":         boolean("Open as a draft (default true)."),
			}, true), "taskId")},
		{Name: "push_update_preview", Run: runPushUpdatePreview,
			Description: "Show exactly what pushing an update accepted after its pull request opened would send: the pull request's branch and the commit it is at, the commits it gains, the changed files, the drafted commit message and whether the description changes. Changes nothing. Show it to the person before push_accepted_update.",
			Schema: schema(with(map[string]any{
				"repositoryId": str("Repository; defaults to the task's only repository."),
				"remoteBranch": str("Only for a pull request linked from outside Relay whose branch Relay cannot read: the branch the person named."),
			}, false), "taskId")},
		{Name: "push_accepted_update", Run: runPushUpdate,
			Description: "Push an update accepted after its pull request opened exactly as previewed (push_update_preview): commit the accepted changes with the commit message and push them to the pull request's branch, never forced. Refused if someone else pushed to the branch since the preview (update the branch first). Posts no comments. Only when the person confirmed what will be pushed.",
			Schema: schema(with(map[string]any{
				"repositoryId":      str("Repository; defaults to the task's only repository."),
				"remoteBranch":      str("Only for a linked pull request whose branch the person confirmed."),
				"commitMessage":     str("Commit message for uncommitted accepted changes; defaults to the drafted one."),
				"updateDescription": boolean("Also replace the pull request's description (default false)."),
				"body":              str("The new description when updateDescription is true; defaults to the drafted one."),
			}, true), "taskId")},
		{Name: "mark_pull_request_ready", Run: runReady,
			Description: "Take a task's draft pull request out of draft with the repository's pull request tool, then read it again. Only when the person asked for it.",
			Schema:      schema(with(map[string]any{"repositoryId": str("Repository; defaults to the task's only repository.")}, true), "taskId")},
		{Name: "update_branch", Run: runUpdateBranch,
			Description: "Bring a published task's branch up to date with its base. start merges the base locally and shows what would be pushed (a conflict is resolved by an agent first); push then pushes it (never forced) or discard drops it. Push only when the person confirmed.",
			Schema:      schema(with(map[string]any{"action": choice("start (default), push or discard.", "start", "push", "discard"), "repositoryId": str("Repository; defaults to the task's only repository.")}, true), "taskId")},
		{Name: "check_pull_request", Run: runMonitor,
			Description: "Check a task's pull request now: state, checks and review feedback.",
			Schema:      schema(with(map[string]any{"repositoryId": str("Repository; defaults to the task's only repository.")}, true), "taskId")},
		{Name: "link_pull_request", Run: runLink,
			Description: "Point a task's card at a pull request opened outside Relay, or remove that link (unlink). A board note only: it does not change workflow gates.",
			Schema: schema(with(map[string]any{
				"url":          str("The pull request's address."),
				"state":        choice("Its state, open by default.", "open", "merged", "closed"),
				"draft":        boolean("Whether it is a draft (open only)."),
				"unlink":       boolean("Remove the link instead."),
				"repositoryId": str("Repository; defaults to the task's only repository."),
			}, true), "taskId")},
		{Name: "set_pull_request_automation", Run: runPRAutomation,
			Description: "Turn pull request monitoring on or off, and whether agents address review feedback and failed checks on their own (needs a task Relay saw through to acceptance; turning it on also turns monitoring on).",
			Schema: schema(with(map[string]any{
				"monitoring":      boolean("Watch the pull request's state and checks."),
				"addressFeedback": boolean("Let agents address feedback."),
				"repositoryId":    str("Repository; defaults to the task's only repository."),
			}, true), "taskId")},
		{Name: "set_auto", Run: runAuto,
			Description: "Turn Auto delegation on or off for a task. With Auto on, Relay takes the recommended approach and accepts a reviewed result without waiting for a person (scope reviewed), and with scope draft_pr it also publishes a draft pull request.",
			Schema:      schema(with(map[string]any{"enabled": boolean("On or off."), "scope": choice("reviewed (default) or draft_pr.", "reviewed", "draft_pr")}, true), "taskId", "enabled")},
		{Name: "review_comment", Run: runReviewComment,
			Description: "At final approval, add a review comment on a line of the diff (file, line, side, text), or resolve or reopen one (commentId, resolved). Agents address open comments on request_changes.",
			Schema: schema(with(map[string]any{
				"file":         str("Path of the file in the diff."),
				"line":         integer("Line number.", 1, 10000000),
				"side":         choice("new (default) or old side of the diff.", "new", "old"),
				"text":         str("The comment."),
				"commentId":    str("An existing comment, to resolve or reopen."),
				"resolved":     boolean("With commentId: resolved or open."),
				"repositoryId": str("Repository; defaults to the task's only repository."),
			}, true), "taskId")},
		{Name: "continue_from_checkpoint", Run: runCheckpoint,
			Description: "Create a new task that continues from one of this task's saved checkpoints (task_history lists them), from the chosen stage.",
			Schema: schema(with(map[string]any{
				"checkpointId": str("Checkpoint id from task_history."),
				"stage":        choice("Where the continuation starts; saved by default.", "saved", "approach", "decision", "plan", "implement", "verify"),
				"note":         str("Optional direction."),
			}, true), "taskId", "checkpointId")},
		{Name: "recreate_task", Run: runRecreate,
			Description: "Create a fresh draft from a read-only task imported from another Relay.",
			Schema:      schema(with(map[string]any{}, true), "taskId")},
		{Name: "cleanup_workspace", Destructive: true, Run: runCleanup,
			Description: "Remove an accepted (or fully merged) task's worktrees and local branches. Local changes block it. includeIgnored also removes ignored files such as build output.",
			Schema:      schema(with(map[string]any{"includeIgnored": boolean("Also remove ignored files.")}, true), "taskId")},
		{Name: "set_board_lane", Run: runLane,
			Description: "Move a card to a board column without changing its workflow (a board note, as dragging a card does), or back to its automatic column with lane automatic.",
			Schema:      schema(with(map[string]any{"lane": choice("The column.", append(append([]string{}, lanes...), "automatic")...)}, true), "taskId", "lane")},
		{Name: "order_board_lane", Run: runOrder,
			Description: "Order the cards in one board column: the tasks given come first, in that order; the column's other cards follow in their current order.",
			Schema:      schema(map[string]any{"lane": choice("The column.", lanes...), "taskIds": list("Task ids or prefixes, all in that column.")}, "lane", "taskIds")},
	}
}

func (s *Server) simple(ctx context.Context, args map[string]any, action, verb string) (any, string, error) {
	result, err := s.workflowAction(ctx, args, action)
	if err != nil {
		return nil, "", err
	}
	return brief(result), said(verb, result), nil
}

func runBoard(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	tasks, err := s.tasks(ctx)
	if err != nil {
		return nil, "", err
	}
	health := object(nil)
	if value, err := s.Client.Call(ctx, "GET", "/api/health", nil, nil); err == nil {
		health = object(value)
	}
	ids := shortIDs(tasks)
	query := strings.ToLower(strings.TrimSpace(text(args["query"])))
	repository := text(args["repositoryId"])
	limit := 25
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	sortBoard(tasks)
	byLane := map[string][]map[string]any{}
	attention := []any{}
	total := 0
	for _, t := range tasks {
		repositories := []string{}
		repositoryIDs := []string{}
		for _, item := range array(t["repositories"]) {
			profile := object(object(item)["repository"])
			repositories = append(repositories, text(profile["name"]))
			repositoryIDs = append(repositoryIDs, text(profile["id"]))
		}
		if len(repositories) == 0 {
			if profile := object(t["repository"]); profile != nil {
				repositories = append(repositories, text(profile["name"]))
				repositoryIDs = append(repositoryIDs, text(profile["id"]))
			}
		}
		if repository != "" && !contains(repositoryIDs, repository) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(strings.Join(append([]string{text(t["title"]), text(t["id"]), text(t["ticket"]), text(t["latestSummary"])}, repositories...), " ")), query) {
			continue
		}
		lane := taskLane(t)
		if text(args["lane"]) != "" && lane != text(args["lane"]) {
			continue
		}
		total++
		card := map[string]any{"id": ids[text(t["id"])], "title": t["title"], "status": t["status"]}
		if text(t["status"]) != "draft" {
			copyKeys(card, t, "stage")
		}
		copyKeys(card, t, "ticket", "preset", "updatedAt")
		if len(repositories) > 0 {
			card["repositories"] = repositories
		}
		if summary := clip(t["latestSummary"], 240); summary != "" {
			card["summary"] = summary
		}
		if failure := clip(t["error"], 240); failure != "" {
			card["error"] = failure
		}
		if run := object(t["currentRun"]); run != nil {
			current := map[string]any{}
			copyKeys(current, run, "stage", "status", "harness", "model", "startedAt")
			card["currentRun"] = current
		}
		pulls := []any{}
		for _, item := range array(t["pullRequests"]) {
			pr := map[string]any{}
			copyKeys(pr, object(item), "number", "url", "state", "draft", "checks", "review", "repositoryId")
			pulls = append(pulls, pr)
		}
		if len(pulls) > 0 {
			card["pullRequests"] = pulls
		}
		if t["statusOverride"] != nil {
			card["placedByHand"] = true
		}
		byLane[lane] = append(byLane[lane], card)
		if lane == "approach" || lane == "final" || lane == "attention" {
			attention = append(attention, map[string]any{"id": card["id"], "title": t["title"], "status": t["status"], "column": lane, "needs": waitingOn(t)})
		}
	}
	result := []any{}
	for _, c := range columns {
		cards := byLane[c.ID]
		if len(cards) == 0 && args["includeEmpty"] != true {
			continue
		}
		entry := map[string]any{"lane": c.ID, "name": c.Name, "hint": c.Hint, "count": len(cards)}
		if len(cards) > limit {
			entry["more"] = len(cards) - limit
			cards = cards[:limit]
		}
		entry["cards"] = cards
		result = append(result, entry)
	}
	out := map[string]any{"tasks": total, "needsAttention": attention, "columns": result}
	if health != nil {
		out["running"], out["monitoring"] = health["running"], health["monitoring"]
	}
	summary := fmt.Sprintf("%d tasks; %d need attention", total, len(attention))
	if health != nil {
		summary += fmt.Sprintf("; %v running", health["running"])
	}
	return out, summary + ".", nil
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func runGetTask(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	task, err := s.task(ctx, id)
	if err != nil {
		return nil, "", err
	}
	line := said("Task", task)
	if waiting := waitingOn(task); waiting != "" {
		line += " " + waiting
	}
	return detail(task), line, nil
}

func runActivity(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	limit := 40
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	rows := []json.RawMessage{}
	before := int64(0)
	// Streamed output is dropped, so read older pages until enough events remain.
	for page := 0; page < 5; page++ {
		value, err := s.Client.Call(ctx, "GET", fmt.Sprintf("/api/tasks/%s/events?before=%d", id, before), nil, nil)
		if err != nil {
			return nil, "", err
		}
		events := array(value)
		older := []json.RawMessage{}
		for _, event := range events {
			raw, _ := json.Marshal(event)
			older = append(older, raw)
		}
		rows = append(older, rows...)
		if len(events) < 200 || len(assistant.CompactActivity(rows, limit)) >= limit {
			break
		}
		seq, ok := object(events[0])["seq"].(float64)
		if !ok || seq <= 1 {
			break
		}
		before = int64(seq)
	}
	activity := assistant.CompactActivity(rows, limit)
	return map[string]any{"taskId": id, "events": activity}, fmt.Sprintf("%d recent events for %s, newest first.", len(activity), short(id)), nil
}

func runHistory(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+"/history", nil, nil)
	if err != nil {
		return nil, "", err
	}
	history := object(value)
	return value, fmt.Sprintf("%d checkpoints and %d continuations for %s.", len(array(history["checkpoints"])), len(array(history["forks"])), short(id)), nil
}

// clipStrings shortens every long string in a decoded JSON value.
func clipStrings(value any, limit int, clipped *int) any {
	switch v := value.(type) {
	case string:
		if len(v) > limit {
			*clipped++
			cut := limit
			for cut > 0 && cut < len(v) && (v[cut]&0xC0) == 0x80 {
				cut--
			}
			return v[:cut] + fmt.Sprintf("\n… clipped %d of %d characters", len(v)-cut, len(v))
		}
		return v
	case map[string]any:
		for key, item := range v {
			v[key] = clipStrings(item, limit, clipped)
		}
	case []any:
		for i, item := range v {
			v[i] = clipStrings(item, limit, clipped)
		}
	}
	return value
}

func runChanges(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+"/diff", nil, nil)
	if err != nil {
		return nil, "", err
	}
	result := object(value)
	if only := text(args["repositoryId"]); only != "" {
		kept := []any{}
		for _, item := range array(result["repositories"]) {
			if text(object(item)["repositoryId"]) == only {
				kept = append(kept, item)
			}
		}
		result["repositories"] = kept
	}
	limit := 60000
	if n, ok := args["maxChars"].(float64); ok {
		limit = int(n)
	}
	clipped := 0
	clipStrings(result, limit, &clipped)
	if clipped > 0 {
		result["clippedFields"] = clipped
	}
	return result, fmt.Sprintf("Changes for %s across %d repositories.", short(id), len(array(result["repositories"]))), nil
}

func runWait(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	timeout := 120 * time.Second
	if n, ok := args["timeoutSeconds"].(float64); ok {
		timeout = time.Duration(n) * time.Second
	}
	deadline := time.Now().Add(timeout)
	interval := 250 * time.Millisecond
	for {
		task, err := s.task(ctx, id)
		if err != nil {
			return nil, "", err
		}
		status := text(task["status"])
		if status != "queued" && status != "running" {
			line := said("Task", task)
			if waiting := waitingOn(task); waiting != "" {
				line += " " + waiting
			}
			return detail(task), line, nil
		}
		if time.Now().Add(interval).After(deadline) {
			return detail(task), said("Still working:", task), nil
		}
		select {
		case <-ctx.Done():
			return nil, "", errors.New("request was cancelled")
		case <-time.After(interval):
		}
		interval = min(interval*2, 2*time.Second)
	}
}

func runReadConfig(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	boot, err := s.Client.Bootstrap(ctx)
	if err != nil {
		return nil, "", err
	}
	config := object(boot["config"])
	out := map[string]any{"configRevision": boot["configRevision"]}
	if section := text(args["section"]); section != "" {
		value, ok := config[section]
		if !ok {
			keys := []string{}
			for key := range config {
				keys = append(keys, key)
			}
			return nil, "", fmt.Errorf("no configuration section %q; sections: %s", section, strings.Join(sortedStrings(keys), ", "))
		}
		out[section] = value
	} else {
		out["config"] = config
	}
	return out, fmt.Sprintf("Configuration at revision %s with %d repositories.", short(text(boot["configRevision"])), len(array(config["repositories"]))), nil
}

func sortedStrings(values []string) []string {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
	return values
}

// mergePatch applies an RFC 7386 JSON merge patch without changing target.
func mergePatch(target, patch any) any {
	changes, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	result := map[string]any{}
	for key, value := range object(target) {
		result[key] = value
	}
	for key, value := range changes {
		if value == nil {
			delete(result, key)
		} else {
			result[key] = mergePatch(result[key], value)
		}
	}
	return result
}

func runUpdateConfig(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	changes, replacement := object(args["changes"]), object(args["config"])
	if (changes == nil) == (replacement == nil) {
		return nil, "", errors.New("give either changes (a merge patch) or config (a complete replacement)")
	}
	pinned := text(args["configRevision"])
	for attempt := 0; ; attempt++ {
		boot, err := s.Client.Bootstrap(ctx)
		if err != nil {
			return nil, "", err
		}
		next := replacement
		if changes != nil {
			next = object(mergePatch(boot["config"], changes))
		}
		revision := text(boot["configRevision"])
		if pinned != "" {
			revision = pinned
		}
		if args["dryRun"] == true {
			return map[string]any{"config": next, "configRevision": revision, "saved": false}, "Dry run: configuration not saved.", nil
		}
		value, err := s.Client.Call(ctx, "PUT", "/api/config", next, map[string]string{"If-Match": revision})
		var refused *APIError
		if errors.As(err, &refused) && refused.Status == 409 && changes != nil && pinned == "" && attempt == 0 {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		saved := object(value)
		return map[string]any{"saved": true, "configRevision": saved["revision"]}, fmt.Sprintf("Configuration saved at revision %s.", short(text(saved["revision"]))), nil
	}
}

func runReadStorage(ctx context.Context, s *Server, _ map[string]any) (any, string, error) {
	pressure, err := s.Client.Call(ctx, "GET", "/api/storage/pressure", nil, nil)
	if err != nil {
		return nil, "", err
	}
	out := object(pressure)
	if sizes, err := s.Client.Call(ctx, "GET", "/api/workspaces/sizes", nil, nil); err == nil {
		out["workspaces"] = sizes
	} else {
		out["workspacesError"] = err.Error()
	}
	state := text(object(out["pressure"])["state"])
	if state == "" {
		state = "unknown"
	}
	return out, "Storage pressure: " + state + ".", nil
}

func runUpdateStorage(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	current, err := s.Client.Call(ctx, "GET", "/api/storage/pressure", nil, nil)
	if err != nil {
		return nil, "", err
	}
	revision := text(object(current)["revision"])
	if pinned := text(args["revision"]); pinned != "" {
		revision = pinned
	}
	next := object(mergePatch(object(current)["policy"], object(args["changes"])))
	value, err := s.Client.Call(ctx, "PUT", "/api/storage/policy", next, map[string]string{"If-Match": revision})
	if err != nil {
		return nil, "", err
	}
	return value, "Storage policy saved.", nil
}

func runOutcomes(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	path := "/api/outcomes"
	if id := text(args["repositoryId"]); id != "" {
		path += "?repositoryId=" + url.QueryEscape(id)
	}
	value, err := s.Client.Call(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, "", err
	}
	return value, "Routing evidence read.", nil
}

// defaultRepository is the only configured repository, when there is exactly one.
func (s *Server) defaultRepository(ctx context.Context) (string, map[string]any, error) {
	boot, err := s.Client.Bootstrap(ctx)
	if err != nil {
		return "", nil, err
	}
	ids := []string{}
	for _, item := range array(object(boot["config"])["repositories"]) {
		ids = append(ids, text(object(item)["id"]))
	}
	switch len(ids) {
	case 0:
		return "", boot, errors.New("no repositories are configured; add one in Relay's Repositories page or with update_config")
	case 1:
		return ids[0], boot, nil
	}
	return "", boot, fmt.Errorf("pass repositoryId; configured repositories: %s", strings.Join(ids, ", "))
}

// existingTicket finds a task already tracking a ticket.
func (s *Server) existingTicket(ctx context.Context, tickets ...string) (map[string]any, error) {
	tasks, err := s.tasks(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		for _, ticket := range tickets {
			if ticket != "" && strings.TrimSpace(text(t["ticket"])) == strings.TrimSpace(ticket) {
				return t, nil
			}
		}
	}
	return nil, nil
}

func (s *Server) createDraft(ctx context.Context, body map[string]any) (any, string, error) {
	value, err := s.Client.Call(ctx, "POST", "/api/tasks", body, nil)
	if err != nil {
		return nil, "", err
	}
	created := object(value)
	return brief(created), said("Created draft", created) + " Start it with start_task.", nil
}

func runCreate(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	body := map[string]any{}
	copyKeys(body, args, "title", "description", "ticket", "preset", "repositoryId", "repositoryIds")
	if args["demo"] == true {
		body["demo"] = true
	}
	settings := object(args["settings"])
	for key, value := range settings {
		if !contains([]string{"routing", "models", "efforts", "execution", "dependencies", "smartRouting", "repositorySettings"}, key) {
			return nil, "", fmt.Errorf("unsupported setting: %s", key)
		}
		body[key] = value
	}
	if body["repositoryId"] == nil && body["repositoryIds"] == nil && body["demo"] != true {
		id, _, err := s.defaultRepository(ctx)
		if err != nil {
			return nil, "", err
		}
		body["repositoryId"] = id
	}
	if ticket := text(body["ticket"]); ticket != "" && args["allowDuplicate"] != true {
		existing, err := s.existingTicket(ctx, ticket)
		if err != nil {
			return nil, "", err
		}
		if existing != nil {
			return map[string]any{"existingTask": brief(existing)}, said("A task already tracks this ticket:", existing), nil
		}
	}
	return s.createDraft(ctx, body)
}

func runImport(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	ticket := strings.TrimSpace(text(args["ticket"]))
	duplicate := args["allowDuplicate"] == true
	if !duplicate {
		if existing, err := s.existingTicket(ctx, ticket); err != nil || existing != nil {
			if err != nil {
				return nil, "", err
			}
			return map[string]any{"existingTask": brief(existing)}, said("A task already tracks this ticket:", existing), nil
		}
	}
	repository := text(args["repositoryId"])
	var boot map[string]any
	var err error
	if repository == "" {
		if repository, boot, err = s.defaultRepository(ctx); err != nil {
			return nil, "", err
		}
	} else if boot, err = s.Client.Bootstrap(ctx); err != nil {
		return nil, "", err
	}
	value, err := s.Client.Call(ctx, "POST", "/api/issues/import", map[string]any{"repositoryId": repository, "configRevision": boot["configRevision"], "ticket": ticket}, nil)
	if err != nil {
		return nil, "", err
	}
	imported := object(value)
	if args["createDraft"] == false {
		return imported, fmt.Sprintf("Imported %q; no draft created.", text(imported["title"])), nil
	}
	if !duplicate && text(imported["ticket"]) != ticket {
		if existing, err := s.existingTicket(ctx, text(imported["ticket"])); err != nil || existing != nil {
			if err != nil {
				return nil, "", err
			}
			return map[string]any{"existingTask": brief(existing)}, said("A task already tracks this ticket:", existing), nil
		}
	}
	body := map[string]any{"title": imported["title"], "description": imported["description"], "ticket": imported["ticket"], "repositoryId": repository}
	copyKeys(body, args, "preset")
	result, line, err := s.createDraft(ctx, body)
	if err != nil {
		return nil, "", err
	}
	if warnings := array(imported["warnings"]); len(warnings) > 0 {
		object(result)["warnings"] = warnings
	}
	return result, line, nil
}

func runEdit(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	changes := object(args["changes"])
	if len(changes) == 0 {
		return nil, "", errors.New("changes must name at least one field")
	}
	if _, ok := changes["taskRevision"]; ok {
		return nil, "", errors.New("pass taskRevision as its own argument, not in changes")
	}
	result, err := s.act(ctx, args, "PATCH", "", func(map[string]any) (map[string]any, error) {
		body := map[string]any{}
		for key, value := range changes {
			body[key] = value
		}
		return body, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Edited", result), nil
}

func runDelete(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	var title string
	result, err := s.act(ctx, args, "DELETE", "", func(task map[string]any) (map[string]any, error) {
		title = text(task["title"])
		return map[string]any{}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return result, fmt.Sprintf("Deleted %q (%s).", title, short(text(result["id"]))), nil
}

func runMessage(operation, verb string) func(context.Context, *Server, map[string]any) (any, string, error) {
	return func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
		result, err := s.act(ctx, args, "POST", "/"+operation, func(map[string]any) (map[string]any, error) {
			body := map[string]any{"message": args["message"]}
			copyKeys(body, args, "provider", "model", "effort")
			return body, nil
		})
		if err != nil {
			return nil, "", err
		}
		return brief(result), said(verb, result), nil
	}
}

func runApprove(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	var chosen string
	result, err := s.act(ctx, args, "POST", "/approve-plan", func(task map[string]any) (map[string]any, error) {
		if status := text(task["status"]); status != "awaiting_plan" {
			return nil, fmt.Errorf("task is %s, not awaiting plan approval", status)
		}
		attempt := workflow.CompletedPlanAttempt(task)
		handoff := object(attempt["handoff"])
		if handoff == nil {
			return nil, errors.New("task has no completed plan to approve; read task_activity")
		}
		attemptID := text(attempt["id"])
		if given := text(args["planAttemptId"]); given != "" && given != attemptID {
			return nil, fmt.Errorf("plan %s was replaced by %s; read the current options with get_task", given, attemptID)
		}
		option := text(args["optionId"])
		if option == "" {
			option = text(handoff["recommendedOptionId"])
			if option == "" {
				return nil, errors.New("the plan recommends no option; pass optionId (get_task lists them)")
			}
		}
		ids := []string{}
		for _, item := range array(handoff["options"]) {
			candidate := object(item)
			ids = append(ids, text(candidate["id"]))
			if text(candidate["id"]) == option {
				chosen = text(candidate["title"])
			}
		}
		if !contains(ids, option) {
			return nil, fmt.Errorf("no option %q; options are: %s", option, strings.Join(ids, ", "))
		}
		body := map[string]any{"optionId": option, "planAttemptId": attemptID}
		copyKeys(body, args, "note")
		return body, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said(fmt.Sprintf("Approved %q for", chosen), result), nil
}

func runResolve(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/resolve-blocker", func(task map[string]any) (map[string]any, error) {
		blocker := object(task["blockerDecision"])
		if text(task["status"]) != "blocked" || blocker == nil || blocker["resolved"] == true {
			return nil, fmt.Errorf("task is %s with no open blocker decision; resume_task retries a stopped task", text(task["status"]))
		}
		decision := text(blocker["id"])
		if given := text(args["decisionId"]); given != "" && given != decision {
			return nil, fmt.Errorf("blocker %s was replaced by %s; read it with get_task", given, decision)
		}
		body := map[string]any{"decisionId": decision, "resolution": args["resolution"]}
		copyKeys(body, args, "optionId", "note")
		return body, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Resolved the blocker ("+text(args["resolution"])+") on", result), nil
}

func runAccept(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/accept", func(task map[string]any) (map[string]any, error) {
		if status := text(task["status"]); status != "awaiting_final" {
			return nil, fmt.Errorf("task is %s, not awaiting final approval", status)
		}
		return map[string]any{}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Accepted", result) + " Show the person publish_preview, then publish it with publish_pull_request.", nil
}

// repositoryAction runs a per-repository action, filling repositoryId from the task.
func (s *Server) repositoryAction(ctx context.Context, args map[string]any, suffix string, extra map[string]any) (map[string]any, error) {
	return s.act(ctx, args, "POST", suffix, func(task map[string]any) (map[string]any, error) {
		repository, err := repositoryFor(task, text(args["repositoryId"]))
		if err != nil {
			return nil, err
		}
		body := map[string]any{"repositoryId": repository}
		for key, value := range extra {
			body[key] = value
		}
		return body, nil
	})
}

func (s *Server) publishPreview(ctx context.Context, id, repository string) (map[string]any, error) {
	value, err := s.Client.Call(ctx, "GET", "/api/tasks/"+id+"/publish-preview?repositoryId="+url.QueryEscape(repository), nil, nil)
	if err != nil {
		return nil, err
	}
	preview := object(value)
	if object(preview["plan"]) == nil {
		return nil, errors.New("Relay returned no publish preview")
	}
	return preview, nil
}

func runPublishPreview(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	current, err := s.task(ctx, id)
	if err != nil {
		return nil, "", err
	}
	repository, err := repositoryFor(current, text(args["repositoryId"]))
	if err != nil {
		return nil, "", err
	}
	preview, err := s.publishPreview(ctx, id, repository)
	if err != nil {
		return nil, "", err
	}
	plan := object(preview["plan"])
	return preview, fmt.Sprintf("Publishing would push to %s/%s and open “%s” into %s.", text(preview["remote"]), text(plan["branch"]), text(plan["title"]), text(plan["base"])), nil
}

func runPublish(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/publish", func(task map[string]any) (map[string]any, error) {
		repository, err := repositoryFor(task, text(args["repositoryId"]))
		if err != nil {
			return nil, err
		}
		preview, err := s.publishPreview(ctx, text(task["id"]), repository)
		if err != nil {
			return nil, err
		}
		plan := map[string]any{}
		for key, value := range object(preview["plan"]) {
			plan[key] = value
		}
		for _, key := range []string{"branch", "title", "body", "commitMessage", "base"} {
			if value, ok := args[key].(string); ok && value != "" {
				plan[key] = value
			}
		}
		if draft, ok := args["draft"].(bool); ok {
			plan["draft"] = draft
		}
		return map[string]any{"repositoryId": repository, "confirmed": plan}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Publishing a pull request for", result), nil
}

func (s *Server) pushUpdatePreview(ctx context.Context, id, repository, branch string) (map[string]any, error) {
	path := "/api/tasks/" + id + "/push-update-preview?repositoryId=" + url.QueryEscape(repository)
	if branch != "" {
		path += "&remoteBranch=" + url.QueryEscape(branch)
	}
	value, err := s.Client.Call(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	preview := object(value)
	if object(preview["plan"]) == nil {
		return nil, errors.New("Relay returned no push preview")
	}
	return preview, nil
}

func runPushUpdatePreview(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	id, err := s.resolve(ctx, text(args["taskId"]))
	if err != nil {
		return nil, "", err
	}
	current, err := s.task(ctx, id)
	if err != nil {
		return nil, "", err
	}
	repository, err := repositoryFor(current, text(args["repositoryId"]))
	if err != nil {
		return nil, "", err
	}
	preview, err := s.pushUpdatePreview(ctx, id, repository, text(args["remoteBranch"]))
	if err != nil {
		return nil, "", err
	}
	said := fmt.Sprintf("Pushing would send %v %s to %s/%s.", preview["ahead"], map[bool]string{true: "commit", false: "commits"}[fmt.Sprint(preview["ahead"]) == "1"], text(preview["remote"]), text(preview["remoteBranch"]))
	if preview["uncommitted"] == true {
		said = fmt.Sprintf("Pushing would commit the accepted changes and send them to %s/%s.", text(preview["remote"]), text(preview["remoteBranch"]))
	}
	if blockers := array(preview["blockers"]); len(blockers) > 0 {
		said += " Not ready: " + text(blockers[0])
	}
	return preview, said, nil
}

func runPushUpdate(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/push-update", func(task map[string]any) (map[string]any, error) {
		repository, err := repositoryFor(task, text(args["repositoryId"]))
		if err != nil {
			return nil, err
		}
		preview, err := s.pushUpdatePreview(ctx, text(task["id"]), repository, text(args["remoteBranch"]))
		if err != nil {
			return nil, err
		}
		if blockers := array(preview["blockers"]); len(blockers) > 0 {
			return nil, errors.New(text(blockers[0]))
		}
		plan := map[string]any{}
		for key, value := range object(preview["plan"]) {
			plan[key] = value
		}
		for _, key := range []string{"commitMessage", "body"} {
			if value, ok := args[key].(string); ok && value != "" {
				plan[key] = value
			}
		}
		if update, ok := args["updateDescription"].(bool); ok {
			plan["updateDescription"] = update
		}
		return map[string]any{"repositoryId": repository, "confirmed": plan}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Pushing the accepted update of", result), nil
}

func runReady(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.repositoryAction(ctx, args, "/ready", nil)
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Marked the pull request ready for review for", result), nil
}

func runUpdateBranch(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	action := text(args["action"])
	if action == "" {
		action = "start"
	}
	result, err := s.repositoryAction(ctx, args, "/update-branch", map[string]any{"action": action})
	if err != nil {
		return nil, "", err
	}
	verb := map[string]string{"start": "Updating the branch of", "push": "Pushing the branch update of", "discard": "Discarded the branch update of"}[action]
	return brief(result), said(verb, result), nil
}

func runMonitor(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.repositoryAction(ctx, args, "/monitor", nil)
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Checking the pull request of", result), nil
}

func runLink(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	extra := map[string]any{"url": nil}
	verb := "Removed the pull request link from"
	if args["unlink"] != true {
		address := strings.TrimSpace(text(args["url"]))
		if address == "" {
			return nil, "", errors.New("give the pull request url, or unlink")
		}
		state := text(args["state"])
		if state == "" {
			state = "open"
		}
		extra = map[string]any{"url": address, "state": state, "draft": args["draft"] == true}
		verb = "Linked " + address + " to"
	}
	result, err := s.repositoryAction(ctx, args, "/pull-request", extra)
	if err != nil {
		return nil, "", err
	}
	return brief(result), said(verb, result), nil
}

func runPRAutomation(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	monitoring, hasMonitoring := args["monitoring"].(bool)
	feedback, hasFeedback := args["addressFeedback"].(bool)
	if !hasMonitoring && !hasFeedback {
		return nil, "", errors.New("give monitoring, addressFeedback or both")
	}
	if hasMonitoring && hasFeedback && !monitoring && feedback {
		return nil, "", errors.New("addressing feedback needs monitoring on")
	}
	var result map[string]any
	var err error
	// Feedback first when turning off, so monitoring is never off while feedback is on.
	steps := [][2]any{}
	if hasFeedback && !feedback {
		steps = append(steps, [2]any{"/feedback", false})
	}
	if hasMonitoring {
		steps = append(steps, [2]any{"/publication", monitoring})
	}
	if hasFeedback && feedback {
		steps = append(steps, [2]any{"/feedback", true})
	}
	for _, step := range steps {
		if result, err = s.repositoryAction(ctx, args, step[0].(string), map[string]any{"enabled": step[1]}); err != nil {
			return nil, "", err
		}
	}
	return brief(result), said("Updated pull request automation for", result), nil
}

func runAuto(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	scope := text(args["scope"])
	if scope == "" {
		scope = "reviewed"
	}
	result, err := s.act(ctx, args, "POST", "/automation", func(map[string]any) (map[string]any, error) {
		return map[string]any{"enabled": args["enabled"], "scope": scope}, nil
	})
	if err != nil {
		return nil, "", err
	}
	verb := "Turned Auto off for"
	if args["enabled"] == true {
		verb = "Turned Auto on (" + scope + ") for"
	}
	return brief(result), said(verb, result), nil
}

func runReviewComment(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/review-comment", func(task map[string]any) (map[string]any, error) {
		if id := text(args["commentId"]); id != "" {
			resolved, ok := args["resolved"].(bool)
			if !ok {
				return nil, errors.New("with commentId, give resolved true or false")
			}
			return map[string]any{"commentId": id, "resolved": resolved}, nil
		}
		if text(args["file"]) == "" || args["line"] == nil || strings.TrimSpace(text(args["text"])) == "" {
			return nil, errors.New("a new comment needs file, line and text")
		}
		repository, err := repositoryFor(task, text(args["repositoryId"]))
		if err != nil {
			return nil, err
		}
		side := text(args["side"])
		if side == "" {
			side = "new"
		}
		return map[string]any{"file": args["file"], "line": args["line"], "side": side, "text": args["text"], "repositoryId": repository, "fingerprint": text(task["reviewedFingerprint"])}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Updated review comments on", result), nil
}

func runCheckpoint(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/checkpoint", func(map[string]any) (map[string]any, error) {
		body := map[string]any{"checkpointId": args["checkpointId"]}
		copyKeys(body, args, "stage", "note")
		return body, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Created continuation", result), nil
}

func runRecreate(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/recreate", nil)
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Created fresh draft", result), nil
}

func runCleanup(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	result, err := s.act(ctx, args, "POST", "/cleanup", func(map[string]any) (map[string]any, error) {
		return map[string]any{"includeIgnored": args["includeIgnored"] == true}, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Cleaned up the workspace of", result), nil
}

func runLane(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	lane := text(args["lane"])
	body := map[string]any{"value": nil}
	if lane != "automatic" {
		c, _ := laneColumn(lane)
		body = map[string]any{"value": c.Status, "lane": lane}
	}
	result, err := s.act(ctx, args, "POST", "/status-override", func(map[string]any) (map[string]any, error) {
		return body, nil
	})
	if err != nil {
		return nil, "", err
	}
	return brief(result), said("Moved to "+lane+":", result), nil
}

func runOrder(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	lane := text(args["lane"])
	tasks, err := s.tasks(ctx)
	if err != nil {
		return nil, "", err
	}
	ids := []string{}
	for _, item := range array(args["taskIds"]) {
		id, err := s.resolve(ctx, text(item))
		if err != nil {
			return nil, "", err
		}
		if contains(ids, id) {
			return nil, "", fmt.Errorf("task %s is listed twice", short(id))
		}
		found := false
		for _, t := range tasks {
			if text(t["id"]) == id {
				found = true
				if current := taskLane(t); current != lane {
					return nil, "", fmt.Errorf("task %s is in %s, not %s; move it with set_board_lane first", short(id), current, lane)
				}
			}
		}
		if !found {
			return nil, "", fmt.Errorf("task %s not found", short(id))
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, "", errors.New("taskIds must name at least one task")
	}
	order := placeInLane(tasks, lane, ids)
	if _, err = s.Client.Call(ctx, "PUT", "/api/board/order", map[string]any{"order": order}, nil); err != nil {
		return nil, "", err
	}
	shortened := []string{}
	for _, id := range ids {
		shortened = append(shortened, short(id))
	}
	return map[string]any{"lane": lane, "first": shortened}, fmt.Sprintf("Ordered %d cards first in %s.", len(ids), lane), nil
}

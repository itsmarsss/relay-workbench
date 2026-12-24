package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The operator takes Relay's gated decisions (approve a plan, accept a result, publish a draft
// pull request, decide a blocker, delete a task) only through the person: Relay's confirmation
// hook resolves the call against the task as it is now and shows the exact artefact (the option
// and its tradeoffs; the diff, verification and review; the branch and changes a pull request
// carries) on the confirmation card. The action runs only for a call the person allowed, only
// for the tasks they left selected, and only while each task's gate is still what they saw.

// gatedOperations maps run_task_action actions to the task operation they decide.
var gatedOperations = map[string]string{"approve_plan": "approve", "accept": "accept", "publish": "publish", "push_update": "push-update", "resolve_blocker": "resolve", "delete": "delete"}

var gatedReasons = map[string]string{
	"approve":     "Approves the option shown; implementation starts.",
	"accept":      "Records final acceptance of the result shown. Nothing is published.",
	"publish":     "Pushes the branch and opens a draft pull request.",
	"push-update": "Commits the accepted changes and pushes them to the open pull request's branch.",
	"resolve":     "Records the blocker decision shown.",
	"delete":      "Deletes the task and its record.",
}

type gatedItem struct {
	TaskID    string         `json:"taskId"`
	Title     string         `json:"title"`
	Operation string         `json:"operation"`
	Body      map[string]any `json:"-"`
	Gate      Gate           `json:"-"`
	Effect    map[string]any `json:"effect"`
	Selected  bool           `json:"selected"`
}

// gatedStep is one confirmation for a gated run_task_action call.
type gatedStep struct {
	input      string
	approvalID string
	items      []*gatedItem
	allowed    bool
	used       bool
}

func canonical(input map[string]any) string {
	raw, _ := json.Marshal(input)
	return string(raw)
}

func taskIDs(chat Chat, input map[string]any) []string {
	ids := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	for _, item := range array(input["taskIds"]) {
		add(text(item))
	}
	add(text(input["taskId"]))
	if len(ids) == 0 {
		add(chat.TaskID)
	}
	return ids
}

// gatedBody is the operation body a run_task_action call asks for.
func gatedBody(operation string, input map[string]any, batch bool) map[string]any {
	body := map[string]any{}
	switch operation {
	case "approve":
		if id := text(input["optionId"]); id != "" && !batch {
			body["optionId"] = id
		}
		if note := text(input["note"]); note != "" {
			body["note"] = note
		}
	case "publish", "push-update":
		if id := text(input["repositoryId"]); id != "" && !batch {
			body["repositoryId"] = id
		}
	case "resolve":
		body["resolution"] = text(input["resolution"])
		if id := text(input["optionId"]); id != "" && !batch {
			body["optionId"] = id
		}
		if note := text(input["message"]); note != "" {
			body["note"] = note
		}
		if note := text(input["note"]); note != "" {
			body["note"] = note
		}
	}
	return body
}

// previewGated resolves a gated call against current task state. Any task that cannot take the
// decision now fails the whole call with a reason the agent can act on.
func (s *Service) previewGated(ctx context.Context, chat Chat, input map[string]any) ([]*gatedItem, error) {
	action := text(input["action"])
	operation := gatedOperations[action]
	ids := taskIDs(chat, input)
	if len(ids) == 0 {
		return nil, errors.New("name the task (taskId, or taskIds for several)")
	}
	if len(ids) > 20 {
		return nil, errors.New("decide at most 20 tasks in one confirmation")
	}
	if chat.TaskID != "" && (len(ids) != 1 || ids[0] != chat.TaskID) {
		return nil, errors.New("a task operator acts on its own task only")
	}
	if operation == "resolve" && len(ids) > 1 {
		return nil, errors.New("decide blockers one task at a time")
	}
	items := []*gatedItem{}
	problems := []string{}
	for _, id := range ids {
		raw, err := s.Store.Get(id)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: task not found", id))
			continue
		}
		var value map[string]any
		if json.Unmarshal(raw, &value) != nil {
			problems = append(problems, id+": invalid task")
			continue
		}
		body, gate, err := resolveGate(value, raw, operation, gatedBody(operation, input, len(ids) > 1))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q (%s): %v", text(value["title"]), id, err))
			continue
		}
		items = append(items, &gatedItem{TaskID: id, Title: text(value["title"]), Operation: operation, Body: body, Gate: gate, Effect: s.effect(ctx, value, operation, body), Selected: true})
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return items, nil
}

// gatedState pins exactly what the card showed: each task's operation, body and gate.
func gatedState(items []*gatedItem) string {
	rows := []any{}
	for _, item := range items {
		rows = append(rows, []any{item.TaskID, item.Operation, item.Body, item.Gate})
	}
	raw, _ := json.Marshal(rows)
	return digest(string(raw))
}

func (s *Service) recordGated(chatID string, step *gatedStep) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	// Asking again about the same call replaces the earlier record, so one answer runs it once.
	for i, have := range s.gated[chatID] {
		if have.approvalID == step.approvalID {
			s.gated[chatID][i] = step
			return
		}
	}
	s.gated[chatID] = append(s.gated[chatID], step)
}

// allowGated marks a recorded confirmation allowed, for the selected tasks only.
func (s *Service) allowGated(chatID, approvalID string, selected []string) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	for _, step := range s.gated[chatID] {
		if step.approvalID != approvalID {
			continue
		}
		step.allowed = true
		if selected != nil {
			for _, item := range step.items {
				item.Selected = contains(selected, item.TaskID)
			}
		}
	}
}

// takeGated returns the allowed, unused confirmation for exactly this call.
func (s *Service) takeGated(chatID string, input map[string]any) *gatedStep {
	key := canonical(input)
	s.pmu.Lock()
	defer s.pmu.Unlock()
	for _, step := range s.gated[chatID] {
		if step.input == key && step.allowed && !step.used {
			step.used = true
			return step
		}
	}
	return nil
}

func (s *Service) forgetGated(chatID string) {
	s.pmu.Lock()
	delete(s.gated, chatID)
	s.pmu.Unlock()
}

// publicationWait bounds how long a publish call waits for the pull request; the tool bridge
// gives a call 40 seconds.
var publicationWait = 25 * time.Second

// awaitPublication reports what publishing produced: the pull request, a failure, or that it is
// still running.
func (s *Service) awaitPublication(ctx context.Context, taskID, repositoryID string, limit time.Duration) map[string]any {
	deadline := time.Now().Add(limit)
	for {
		if raw, err := s.Store.Get(taskID); err == nil {
			var value map[string]any
			if json.Unmarshal(raw, &value) == nil {
				entry := entryFor(value, repositoryID)
				delivery := obj(entry["delivery"])
				publication := obj(entry["publication"])
				switch status := text(delivery["status"]); {
				case text(publication["url"]) != "":
					return map[string]any{"pullRequest": pick(publication, "url", "number", "state", "draft")}
				case status != "" && status != "queued" && status != "running":
					return map[string]any{"publication": status, "summary": clip(stringOr(delivery["error"], delivery["summary"]), 600)}
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return map[string]any{"publication": "running", "note": "Publishing continues in the background; read the task later for the pull request."}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// awaitPushUpdate reports how pushing an accepted update ended, or that it is still running.
func (s *Service) awaitPushUpdate(ctx context.Context, taskID, repositoryID string, limit time.Duration) map[string]any {
	deadline := time.Now().Add(limit)
	for {
		if raw, err := s.Store.Get(taskID); err == nil {
			var value map[string]any
			if json.Unmarshal(raw, &value) == nil {
				record := obj(entryFor(value, repositoryID)["pushUpdate"])
				if status := text(record["status"]); status != "" && status != "queued" && status != "running" {
					return map[string]any{"push": status, "summary": clip(record["summary"], 600), "commit": record["commit"]}
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return map[string]any{"push": "running", "note": "The push continues in the background; read the task later."}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func stringOr(values ...any) string {
	for _, value := range values {
		if s := text(value); s != "" {
			return s
		}
	}
	return ""
}

// runGated carries out an allowed gated call, task by task.
func (s *Service) runGated(ctx context.Context, chat Chat, input map[string]any) (any, error) {
	step := s.takeGated(chat.ID, input)
	if step == nil {
		return nil, errors.New("this decision needs the person's confirmation in Relay's chat, and none was given for this exact call; ask them, then call again")
	}
	// The decision is the person's; the turn stopping mid-way does not leave it half done.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
	defer cancel()
	results := []any{}
	for _, item := range step.items {
		row := map[string]any{"taskId": item.TaskID, "title": item.Title}
		if !item.Selected {
			row["skipped"] = "The person left this task out of the confirmation; do not retry it."
			results = append(results, row)
			continue
		}
		if chat.ProjectID != "" {
			if _, err := s.toolScope(chat, "run_task_action", map[string]any{"taskId": item.TaskID}); err != nil {
				row["error"] = err.Error()
				results = append(results, row)
				continue
			}
		}
		result, err := s.applyGated(ctx, item.TaskID, item.Operation, item.Body, item.Gate)
		if err != nil {
			row["error"] = err.Error()
		} else {
			row["done"] = true
			if task := obj(result); task != nil {
				row["status"], row["stage"] = task["status"], task["stage"]
			}
			if item.Operation == "push-update" {
				for key, value := range s.awaitPushUpdate(ctx, item.TaskID, text(item.Body["repositoryId"]), publicationWait) {
					row[key] = value
				}
			}
			if item.Operation == "publish" {
				for key, value := range s.awaitPublication(ctx, item.TaskID, text(item.Body["repositoryId"]), publicationWait) {
					row[key] = value
				}
			}
		}
		results = append(results, row)
	}
	if len(results) == 1 {
		if failure := text(obj(results[0])["error"]); failure != "" {
			return nil, errors.New(failure)
		}
		return results[0], nil
	}
	return map[string]any{"action": input["action"], "results": results}, nil
}

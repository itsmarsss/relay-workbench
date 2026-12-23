package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workflow"
)

// Gated task actions, shared by Ask proposals and the operator's confirmations.
//
// A person decides on an exact artefact: the plan option they read, the reviewed result, the
// accepted change a pull request will carry, the blocker the debugger described. Relay records
// that artefact as a gate pin (the plan attempt, the reviewed fingerprint, the blocker decision,
// the accepted fingerprint) rather than the whole task's revision, so a decision survives the
// unrelated events a task records all the time, and fails with a precise reason when what the
// person saw is no longer what would be decided. Ids the caller would otherwise have to copy
// (the plan attempt, the recommended option, the only repository, the blocker decision) are
// filled in here from the task itself.

// Gate is what a decision is pinned to.
type Gate struct {
	// Kind: plan, final, blocker, publish, push-update, task (the whole task, for edits) or none.
	Kind          string `json:"kind"`
	PlanAttemptID string `json:"planAttemptId,omitempty"`
	OptionID      string `json:"optionId,omitempty"`
	DecisionID    string `json:"decisionId,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	RepositoryID  string `json:"repositoryId,omitempty"`
	TaskRevision  string `json:"taskRevision,omitempty"`
}

// field is one body field of a task operation, as the tool schema and validation describe it.
type field struct {
	name, kind, description string
	required                bool
	enum                    []string
}

type opSpec struct {
	summary string
	fields  []field
	gate    string
}

var (
	noteField    = field{name: "note", kind: "string", description: "Optional note recorded with the decision."}
	messageField = field{name: "message", kind: "string", description: "The direction, in the person's words.", required: true}
	repoField    = field{name: "repositoryId", kind: "string", description: "Repository id; omit when the task has one repository."}
)

// taskOperations lists every proposable task operation with its typed body.
var taskOperations = map[string]opSpec{
	"start":           {summary: "Start a draft task.", gate: "none"},
	"resume":          {summary: "Resume or retry a paused, interrupted or blocked task.", gate: "none"},
	"pause":           {summary: "Pause the running stage.", gate: "none"},
	"approve":         {summary: "Approve a plan option so implementation starts. Omit optionId to take the planner's recommendation.", gate: "plan", fields: []field{{name: "optionId", kind: "string", description: "Plan option id from get_task; omit for the recommended option."}, noteField}},
	"accept":          {summary: "Accept the verified, reviewed result (final approval). Takes no fields.", gate: "final"},
	"publish":         {summary: "Publish the accepted result as a draft pull request.", gate: "publish", fields: []field{repoField}},
	"push-update":     {summary: "Push the result accepted again after its pull request opened to that pull request's branch (never forced), with the drafted commit message; the description is left as it is.", gate: "push-update", fields: []field{repoField}},
	"resolve":         {summary: "Decide a blocker the debugger described.", gate: "blocker", fields: []field{{name: "resolution", kind: "string", required: true, enum: []string{"retry", "replan", "pause", "environmental"}, description: "retry with a debugging option, replan, pause, or environmental (verification failure not caused by the change; needs a note)."}, {name: "optionId", kind: "string", description: "Debugging option id for retry; omit to retry without one."}, noteField}},
	"message":         {summary: "Send direction to the task's agents.", gate: "none", fields: []field{messageField, {name: "when", kind: "string", enum: []string{"now", "next"}, description: "now reaches a running agent after its current step; next (default) waits for the next run."}, {name: "standing", kind: "boolean", description: "Keep it binding for every later run until the person ends it."}}},
	"end-direction":   {summary: "Stop a direction from binding later runs.", gate: "none", fields: []field{{name: "directionId", kind: "string", required: true, description: "Direction id from the task."}}},
	"request-changes": {summary: "Send a result back to implementation with direction.", gate: "none", fields: []field{messageField}},
	"replan":          {summary: "Ask for different plan options.", gate: "none", fields: []field{messageField}},
	"followup":        {summary: "Ask for follow-up work on an accepted task.", gate: "none", fields: []field{messageField}},
	"edit":            {summary: "Change task settings. Give only the fields that change.", gate: "task", fields: []field{{name: "title", kind: "string"}, {name: "description", kind: "string"}, {name: "ticket", kind: "string"}, {name: "preset", kind: "string"}, {name: "repositoryId", kind: "string"}, {name: "repositoryIds", kind: "array"}, {name: "repositorySettings", kind: "object"}, {name: "dependencies", kind: "array"}, {name: "smartRouting", kind: "boolean"}, {name: "routing", kind: "object"}, {name: "models", kind: "object"}, {name: "efforts", kind: "object"}, {name: "execution", kind: "object"}}},
	"automation":      {summary: "Turn Auto on or off.", gate: "task", fields: []field{{name: "enabled", kind: "boolean", required: true}, {name: "scope", kind: "string", required: true, enum: []string{"reviewed", "draft_pr"}}}},
	"checkpoint":      {summary: "Continue from a saved checkpoint in a new task.", gate: "none", fields: []field{{name: "checkpointId", kind: "string", required: true}, {name: "stage", kind: "string", enum: []string{"saved", "approach", "decision", "plan", "implement", "verify"}}, noteField}},
	"publication":     {summary: "Turn pull request monitoring on or off.", gate: "none", fields: []field{repoField, {name: "enabled", kind: "boolean", required: true}}},
	"feedback":        {summary: "Turn automatic handling of pull request feedback on or off.", gate: "none", fields: []field{repoField, {name: "enabled", kind: "boolean", required: true}}},
	"monitor":         {summary: "Check the pull request now.", gate: "none", fields: []field{repoField}},
	"review-comment":  {summary: "Add or resolve an inline review comment.", gate: "none", fields: []field{{name: "commentId", kind: "string"}, {name: "text", kind: "string"}, {name: "file", kind: "string"}, {name: "line", kind: "integer"}, repoField, {name: "resolved", kind: "boolean"}, {name: "side", kind: "string"}}},
	"recreate":        {summary: "Recreate the task's workspace.", gate: "task"},
	"cleanup":         {summary: "Remove the finished task's clean worktrees.", gate: "task", fields: []field{{name: "includeIgnored", kind: "boolean"}}},
	"delete":          {summary: "Delete the task.", gate: "task"},
}

func operationNames() []string {
	names := []string{}
	for name := range taskOperations {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// bodySchemas is the per-operation body schema, one anyOf branch per operation.
func bodySchemas() map[string]any {
	branches := []any{}
	for _, name := range operationNames() {
		spec := taskOperations[name]
		props, required := map[string]any{}, []string{}
		for _, f := range spec.fields {
			p := map[string]any{"type": f.kind}
			if f.description != "" {
				p["description"] = f.description
			}
			if f.enum != nil {
				p["enum"] = f.enum
			}
			props[f.name] = p
			if f.required {
				required = append(required, f.name)
			}
		}
		branches = append(branches, map[string]any{"title": name, "description": "Body for operation " + name + ": " + spec.summary, "type": "object", "properties": props, "required": required, "additionalProperties": false})
	}
	return map[string]any{"type": "object", "description": "The operation's fields. Gate ids (planAttemptId, decisionId, taskRevision) are filled in by Relay; never supply them.", "anyOf": branches}
}

func operationGuide() string {
	lines := []string{}
	for _, name := range operationNames() {
		spec := taskOperations[name]
		fields := []string{}
		for _, f := range spec.fields {
			label := f.name
			if f.required {
				label += " (required)"
			}
			fields = append(fields, label)
		}
		body := "{}"
		if len(fields) > 0 {
			body = "{" + strings.Join(fields, ", ") + "}"
		}
		lines = append(lines, name+" "+body+": "+spec.summary)
	}
	return strings.Join(lines, " | ")
}

// validateBody checks a body against its operation's fields and says exactly what to fix.
func validateBody(operation string, body map[string]any) error {
	spec, ok := taskOperations[operation]
	if !ok {
		return fmt.Errorf("unsupported operation %q; use one of: %s", operation, strings.Join(operationNames(), ", "))
	}
	names := []string{}
	byName := map[string]field{}
	for _, f := range spec.fields {
		names = append(names, f.name)
		byName[f.name] = f
	}
	allowed := "it takes no fields; send {}"
	if len(names) > 0 {
		allowed = "allowed fields: " + strings.Join(names, ", ")
	}
	for key, value := range body {
		if key == "confirmed" && operation == "push-update" {
			// Relay pins what the person is shown; whatever was sent is replaced.
			continue
		}
		if key == "planAttemptId" || key == "decisionId" || key == "taskRevision" {
			return fmt.Errorf("%s: do not send %s; Relay fills it in from the task's current state", operation, key)
		}
		f, ok := byName[key]
		if !ok {
			return fmt.Errorf("%s: unexpected field %q; %s", operation, key, allowed)
		}
		valid := true
		switch f.kind {
		case "string":
			_, valid = value.(string)
		case "boolean":
			_, valid = value.(bool)
		case "integer":
			n, isNumber := value.(float64)
			valid = isNumber && n == float64(int64(n))
		case "object":
			valid = obj(value) != nil
		case "array":
			_, valid = value.([]any)
		}
		if !valid {
			return fmt.Errorf("%s: %s must be a %s", operation, key, f.kind)
		}
		if f.enum != nil && !contains(f.enum, text(value)) {
			return fmt.Errorf("%s: %s must be one of %s", operation, key, strings.Join(f.enum, ", "))
		}
	}
	for _, f := range spec.fields {
		if f.required && (body[f.name] == nil || f.kind == "string" && strings.TrimSpace(text(body[f.name])) == "") {
			return fmt.Errorf("%s: %s is required; %s", operation, f.name, allowed)
		}
	}
	return nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

var statusWords = map[string]string{"draft": "a draft", "queued": "queued", "running": "running", "awaiting_plan": "waiting for plan approval", "awaiting_final": "waiting for final approval", "completed": "accepted", "finished": "finished", "paused": "paused", "manual": "under manual control", "blocked": "blocked", "interrupted": "interrupted", "cancelled": "cancelled"}

func statusWord(status string) string {
	if word := statusWords[status]; word != "" {
		return word
	}
	return status
}

func taskEntries(value map[string]any) []map[string]any { return taskRepositories(value) }

func entryFor(value map[string]any, repositoryID string) map[string]any {
	for _, entry := range taskEntries(value) {
		if text(obj(entry["repository"])["id"]) == repositoryID {
			return entry
		}
	}
	return nil
}

func repositoryIDs(value map[string]any) []string {
	ids := []string{}
	for _, entry := range taskEntries(value) {
		if id := text(obj(entry["repository"])["id"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func optionList(items []any) string {
	parts := []string{}
	for _, item := range items {
		o := obj(item)
		parts = append(parts, fmt.Sprintf("%q (%s)", text(o["id"]), clip(o["title"], 80)))
	}
	return strings.Join(parts, ", ")
}

// resolveGate fills a body from the task's current state, pins the gate it acts on, and refuses
// a proposal that would do nothing or cannot apply now. The returned body is what is executed.
func resolveGate(value map[string]any, raw []byte, operation string, request map[string]any) (map[string]any, Gate, error) {
	if err := validateBody(operation, request); err != nil {
		return nil, Gate{}, err
	}
	body := map[string]any{}
	for key, item := range request {
		body[key] = item
	}
	spec := taskOperations[operation]
	status := text(value["status"])
	gate := Gate{Kind: spec.gate}
	notAt := func(want string) error {
		return fmt.Errorf("%s: the task is %s, not %s", operation, statusWord(status), want)
	}
	switch operation {
	case "start":
		if status != "draft" {
			return nil, gate, fmt.Errorf("start: the task is %s, so it has already started; use resume to continue a paused, interrupted or blocked task", statusWord(status))
		}
	case "resume":
		if status != "paused" && status != "interrupted" && status != "blocked" {
			return nil, gate, fmt.Errorf("resume: the task is %s; only a paused, interrupted or blocked task resumes", statusWord(status))
		}
	case "pause":
		if status != "running" && status != "queued" {
			return nil, gate, fmt.Errorf("pause: the task is %s; there is nothing running to pause", statusWord(status))
		}
	case "approve":
		if status != "awaiting_plan" {
			return nil, gate, notAt("waiting for plan approval")
		}
		attempt := workflow.CompletedPlanAttempt(value)
		plan := obj(attempt["handoff"])
		if attempt == nil || plan == nil {
			return nil, gate, errors.New("approve: the task has no completed plan to approve; read its activity")
		}
		options := array(plan["options"])
		optionID := text(body["optionId"])
		if optionID == "" {
			optionID = text(plan["recommendedOptionId"])
			if optionID == "" {
				return nil, gate, fmt.Errorf("approve: the plan has no recommendation; choose an optionId from: %s", optionList(options))
			}
		}
		if planOption(plan, optionID) == nil {
			return nil, gate, fmt.Errorf("approve: %q is not an option of the current plan; options: %s. Omit optionId to approve the recommended %q", optionID, optionList(options), text(plan["recommendedOptionId"]))
		}
		body["optionId"] = optionID
		gate.PlanAttemptID, gate.OptionID = text(attempt["id"]), optionID
	case "accept":
		if status != "awaiting_final" {
			return nil, gate, notAt("waiting for final approval")
		}
		gate.Fingerprint = text(value["reviewedFingerprint"])
	case "publish":
		if !harness.HasFinalApproval(value) {
			if value["preset"] == "investigate" {
				return nil, gate, errors.New("publish: an investigation has no code changes to publish")
			}
			return nil, gate, fmt.Errorf("publish: the task is %s; accept its result before publishing", statusWord(status))
		}
		ids := repositoryIDs(value)
		repositoryID := text(body["repositoryId"])
		if repositoryID == "" {
			if len(ids) != 1 {
				return nil, gate, fmt.Errorf("publish: the task has %d repositories (%s); pass repositoryId", len(ids), strings.Join(ids, ", "))
			}
			repositoryID = ids[0]
		}
		entry := entryFor(value, repositoryID)
		if entry == nil {
			return nil, gate, fmt.Errorf("publish: the task has no repository %q; its repositories are: %s", repositoryID, strings.Join(ids, ", "))
		}
		if err := publishable(entry); err != nil {
			return nil, gate, fmt.Errorf("publish: %v", err)
		}
		body["repositoryId"] = repositoryID
		gate.RepositoryID, gate.Fingerprint = repositoryID, text(entry["acceptedFingerprint"])
	case "push-update":
		if !harness.HasFinalApproval(value) {
			return nil, gate, fmt.Errorf("push-update: the task is %s; accept its result before pushing it", statusWord(status))
		}
		ids := repositoryIDs(value)
		repositoryID := text(body["repositoryId"])
		if repositoryID == "" {
			if len(ids) != 1 {
				return nil, gate, fmt.Errorf("push-update: the task has %d repositories (%s); pass repositoryId", len(ids), strings.Join(ids, ", "))
			}
			repositoryID = ids[0]
		}
		entry := entryFor(value, repositoryID)
		if entry == nil {
			return nil, gate, fmt.Errorf("push-update: the task has no repository %q; its repositories are: %s", repositoryID, strings.Join(ids, ", "))
		}
		if err := pushable(value, entry); err != nil {
			return nil, gate, fmt.Errorf("push-update: %v", err)
		}
		delete(body, "confirmed")
		body["repositoryId"] = repositoryID
		gate.RepositoryID, gate.Fingerprint = repositoryID, text(entry["acceptedFingerprint"])
	case "resolve":
		decision := obj(value["blockerDecision"])
		if status != "blocked" || decision == nil || decision["resolved"] == true {
			return nil, gate, fmt.Errorf("resolve: the task is %s and has no open blocker decision", statusWord(status))
		}
		resolution := text(body["resolution"])
		if resolution == "environmental" && text(value["stage"]) != "verify" {
			return nil, gate, errors.New("resolve: environmental only applies to a verification failure")
		}
		if resolution == "environmental" && len(strings.TrimSpace(text(body["note"]))) < 10 {
			return nil, gate, errors.New("resolve: environmental needs a note saying why the failure is not caused by the change (for example, it fails on main too)")
		}
		if optionID := text(body["optionId"]); optionID != "" && planOption(decision, optionID) == nil {
			return nil, gate, fmt.Errorf("resolve: %q is not an option of this blocker; options: %s", optionID, optionList(array(decision["options"])))
		}
		gate.DecisionID = text(decision["id"])
	case "edit":
		changed := false
		for key, item := range body {
			before, _ := json.Marshal(value[key])
			after, _ := json.Marshal(item)
			if string(before) != string(after) {
				changed = true
			}
		}
		if !changed {
			return nil, gate, errors.New("edit: no field would change; give only fields with new values")
		}
	case "cleanup":
		if _, set := body["includeIgnored"].(bool); !set {
			// Removing a finished task's workspace takes its build output with it; that is most of
			// its size. Local changes still block the cleanup either way.
			body["includeIgnored"] = true
		}
	case "publication", "feedback", "monitor":
		if text(body["repositoryId"]) == "" {
			if ids := repositoryIDs(value); len(ids) == 1 {
				body["repositoryId"] = ids[0]
			}
		}
	}
	if gate.Kind == "task" {
		gate.TaskRevision = store.TaskRevision(raw)
	}
	return body, gate, nil
}

func planOption(source map[string]any, id string) map[string]any {
	for _, item := range array(source["options"]) {
		if o := obj(item); text(o["id"]) == id {
			return o
		}
	}
	return nil
}

func publishable(entry map[string]any) error {
	if text(entry["acceptedFingerprint"]) == "" {
		return errors.New("the accepted workspace is unavailable")
	}
	if snapshot := obj(entry["publication"]); (text(snapshot["state"]) == "open" || text(snapshot["state"]) == "merged") && text(snapshot["url"]) != "" {
		return fmt.Errorf("this repository already has a pull request: %s", text(snapshot["url"]))
	}
	if delivery := text(obj(entry["delivery"])["status"]); delivery == "running" || delivery == "queued" {
		return errors.New("publication is already running")
	}
	return nil
}

// pushable says whether an accepted repository's update can be pushed to its pull request now.
func pushable(value, entry map[string]any) error {
	url := text(obj(entry["publication"])["url"])
	if url == "" {
		url = text(obj(entry["pullRequestLink"])["url"])
	}
	if url == "" {
		return errors.New("this repository has no pull request yet; publish it instead")
	}
	if !workflow.PushUpdatePending(value, entry) {
		return errors.New("there is no accepted update waiting: the pull request already has the accepted result, or a push or branch update is running")
	}
	return nil
}

// checkGate says whether a pinned decision still applies to the task, and if not, exactly why.
func checkGate(value map[string]any, raw []byte, gate Gate) error {
	status := text(value["status"])
	switch gate.Kind {
	case "plan":
		if status != "awaiting_plan" {
			return fmt.Errorf("the task is no longer waiting for plan approval (it is %s)", statusWord(status))
		}
		attempt := workflow.CompletedPlanAttempt(value)
		if text(attempt["id"]) != gate.PlanAttemptID {
			return errors.New("the plan was replaced by a newer one; refresh to review the new options")
		}
		if planOption(obj(attempt["handoff"]), gate.OptionID) == nil {
			return errors.New("the chosen option is no longer in the plan; refresh to review the options")
		}
	case "final":
		if status != "awaiting_final" {
			return fmt.Errorf("the task is no longer waiting for final approval (it is %s)", statusWord(status))
		}
		if text(value["reviewedFingerprint"]) != gate.Fingerprint {
			return errors.New("the result changed since it was reviewed; refresh to see the new changes")
		}
	case "blocker":
		decision := obj(value["blockerDecision"])
		if status != "blocked" || decision == nil || decision["resolved"] == true {
			return fmt.Errorf("the blocker was already resolved (the task is %s)", statusWord(status))
		}
		if text(decision["id"]) != gate.DecisionID {
			return errors.New("a newer blocker replaced this one; refresh to review it")
		}
	case "publish":
		if !harness.HasFinalApproval(value) {
			return fmt.Errorf("the task is no longer accepted (it is %s)", statusWord(status))
		}
		entry := entryFor(value, gate.RepositoryID)
		if entry == nil {
			return errors.New("the repository is no longer part of this task")
		}
		if text(entry["acceptedFingerprint"]) != gate.Fingerprint {
			return errors.New("the accepted result changed since this was proposed; refresh to review it")
		}
		return publishable(entry)
	case "push-update":
		if !harness.HasFinalApproval(value) {
			return fmt.Errorf("the task is no longer accepted (it is %s)", statusWord(status))
		}
		entry := entryFor(value, gate.RepositoryID)
		if entry == nil {
			return errors.New("the repository is no longer part of this task")
		}
		if text(entry["acceptedFingerprint"]) != gate.Fingerprint {
			return errors.New("the accepted result changed since this was shown; refresh to review it")
		}
		return pushable(value, entry)
	case "task":
		if store.TaskRevision(raw) != gate.TaskRevision {
			return errors.New("the task changed since this was proposed; refresh to review its current state")
		}
	}
	return nil
}

// applyGated reads the task, checks the gate and runs the operation with the task's current
// revision. Ungated operations retry when a running task recorded an event in between.
func (s *Service) applyGated(ctx context.Context, taskID, operation string, body map[string]any, gate Gate) (any, error) {
	for attempt := 0; ; attempt++ {
		raw, err := s.Store.Get(taskID)
		if err != nil {
			return nil, err
		}
		var value map[string]any
		if json.Unmarshal(raw, &value) != nil {
			return nil, errors.New("invalid task")
		}
		if err = checkGate(value, raw, gate); err != nil {
			return nil, err
		}
		revision := store.TaskRevision(raw)
		if gate.Kind == "task" {
			revision = gate.TaskRevision
		}
		result, err := s.runOperation(ctx, taskID, operation, body, revision)
		if err != nil && attempt < 3 && gate.Kind != "task" && isRevisionConflict(err) && ctx.Err() == nil {
			time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
			continue
		}
		return result, err
	}
}

func isRevisionConflict(err error) bool {
	message := strings.ToLower(err.Error())
	return errors.Is(err, store.ErrTaskChanged) || strings.Contains(message, "changed; refresh") || strings.Contains(message, "changed since it was inspected")
}

type gatedActions interface {
	Approve(context.Context, string, string, string, string, string) (map[string]any, error)
	Accept(context.Context, string, string) (map[string]any, error)
	Publish(context.Context, string, string, string) (map[string]any, error)
	Resolve(context.Context, string, string, string, string, string, string) (map[string]any, error)
}

func (s *Service) runOperation(ctx context.Context, taskID, operation string, body map[string]any, revision string) (any, error) {
	if s.Actions == nil {
		return nil, errors.New("workflow actions are unavailable")
	}
	switch operation {
	case "approve", "accept", "publish", "resolve":
		gated, ok := s.Actions.(gatedActions)
		if !ok {
			return nil, errors.New("workflow approval actions unavailable")
		}
		switch operation {
		case "approve":
			attempt := ""
			if raw, err := s.Store.Get(taskID); err == nil {
				var value map[string]any
				if json.Unmarshal(raw, &value) == nil {
					attempt = text(workflow.CompletedPlanAttempt(value)["id"])
				}
			}
			return gated.Approve(ctx, taskID, text(body["optionId"]), text(body["note"]), attempt, revision)
		case "accept":
			return gated.Accept(ctx, taskID, revision)
		case "publish":
			return gated.Publish(ctx, taskID, revision, text(body["repositoryId"]))
		default:
			return gated.Resolve(ctx, taskID, revision, s.decisionID(taskID), text(body["resolution"]), text(body["optionId"]), text(body["note"]))
		}
	case "start":
		return s.Actions.Start(taskID)
	case "resume":
		return s.Actions.Resume(taskID)
	case "pause":
		return map[string]any{"paused": true}, s.Actions.Pause(taskID)
	}
	payload := map[string]any{"taskRevision": revision}
	for key, item := range body {
		payload[key] = item
	}
	result, err := s.Actions.Control(ctx, taskID, operation, payload)
	if err == nil && (operation == "request-changes" || operation == "replan") {
		result, err = s.Actions.Resume(taskID)
	}
	return result, err
}

func (s *Service) decisionID(taskID string) string {
	raw, err := s.Store.Get(taskID)
	if err != nil {
		return ""
	}
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	return text(obj(value["blockerDecision"])["id"])
}

// effect is the artefact a person decides on, shown on the proposal or confirmation card.
func (s *Service) effect(ctx context.Context, value map[string]any, operation string, body map[string]any) map[string]any {
	out := map[string]any{"type": operation, "taskTitle": value["title"], "status": value["status"], "stage": value["stage"]}
	switch operation {
	case "approve":
		attempt := workflow.CompletedPlanAttempt(value)
		plan := obj(attempt["handoff"])
		option := planOption(plan, text(body["optionId"]))
		out["option"] = pick(option, "id", "title", "description", "tradeoffs", "steps")
		out["recommended"] = text(plan["recommendedOptionId"]) == text(body["optionId"])
		out["recommendationReason"] = clip(plan["recommendationReason"], 1000)
		out["optionCount"] = len(array(plan["options"]))
		if note := text(body["note"]); note != "" {
			out["note"] = note
		}
	case "accept":
		out["summary"] = clip(latestHandoffSummary(value), 1500)
		out["verification"], out["review"] = gateEvidence(value)
		out["diff"] = s.diffSummary(ctx, value, "")
	case "publish":
		repositoryID := text(body["repositoryId"])
		entry := entryFor(value, repositoryID)
		out["repository"] = text(obj(entry["repository"])["name"])
		out["branch"] = entry["branch"]
		out["title"] = value["title"]
		out["draft"] = true
		if ticket := text(value["ticket"]); ticket != "" {
			out["ticket"] = ticket
		}
		out["diff"] = s.diffSummary(ctx, value, repositoryID)
	case "push-update":
		s.pushUpdateEffect(ctx, value, body, out)
	case "resolve":
		decision := obj(value["blockerDecision"])
		out["blocker"] = clip(decision["summary"], 1500)
		out["resolution"] = body["resolution"]
		if option := planOption(decision, text(body["optionId"])); option != nil {
			out["option"] = pick(option, "id", "title", "description", "tradeoffs")
		}
		if note := text(body["note"]); note != "" {
			out["note"] = note
		}
	case "pause", "start", "resume":
		if run := obj(value["currentRun"]); run != nil {
			out["run"] = pick(run, "stage", "harness", "model", "startedAt")
		}
	case "message", "request-changes", "replan", "followup":
		out["message"] = body["message"]
	case "delete":
		out["repositories"] = repositoryNames(value)
	}
	return out
}

func repositoryNames(value map[string]any) []string {
	names := []string{}
	for _, entry := range taskEntries(value) {
		if name := text(obj(entry["repository"])["name"]); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func latestHandoffSummary(value map[string]any) string {
	attempts := array(value["attempts"])
	for i := len(attempts) - 1; i >= 0; i-- {
		if summary := text(obj(obj(attempts[i])["handoff"])["summary"]); summary != "" {
			return summary
		}
	}
	return text(value["latestSummary"])
}

// gateEvidence is the verification and review state of the current files.
func gateEvidence(value map[string]any) (map[string]any, map[string]any) {
	attempts := array(value["attempts"])
	find := func(stage string) map[string]any {
		for i := len(attempts) - 1; i >= 0; i-- {
			a := obj(attempts[i])
			if text(a["stage"]) == stage && text(a["role"]) != "debug" {
				return a
			}
		}
		return nil
	}
	verify, review := find("verify"), find("review")
	report := obj(verify["handoff"])
	checks := array(report["checks"])
	if checks == nil {
		checks = array(obj(report["verification"])["checks"])
	}
	failing := 0
	for _, item := range checks {
		if code, ok := obj(item)["code"].(float64); !ok || code != 0 {
			failing++
		}
	}
	reviewed := text(value["reviewedFingerprint"])
	verification := map[string]any{"current": reviewed != "" && text(value["verifiedFingerprint"]) == reviewed, "status": verify["status"], "checks": len(checks), "failing": failing, "summary": clip(report["summary"], 600)}
	if value["verificationWaiver"] != nil {
		verification["waived"] = true
	}
	handoff := obj(review["handoff"])
	return verification, map[string]any{"current": reviewed != "", "status": review["status"], "verdict": handoff["verdict"], "summary": clip(handoff["summary"], 600)}
}

// diffSummary is the change a decision carries: files and line counts from git's stat.
func (s *Service) diffSummary(ctx context.Context, value map[string]any, repositoryID string) map[string]any {
	reader, ok := s.Actions.(interface {
		Diff(context.Context, string) (map[string]any, error)
	})
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	diff, err := reader.Diff(ctx, text(value["id"]))
	if err != nil {
		return map[string]any{"error": clip(err.Error(), 300)}
	}
	return DiffSummary(diff, repositoryID)
}

// DiffSummary reduces a task diff preview to its files and line counts.
func DiffSummary(diff map[string]any, repositoryID string) map[string]any {
	var parsed struct {
		Repositories []struct {
			RepositoryID string `json:"repositoryId"`
			Name         string `json:"name"`
			Omitted      bool   `json:"omitted"`
			Diff         struct {
				Stat      string `json:"stat"`
				Untracked []any  `json:"untracked"`
			} `json:"diff"`
		} `json:"repositories"`
	}
	encoded, _ := json.Marshal(diff)
	_ = json.Unmarshal(encoded, &parsed)
	files := []any{}
	totals := []string{}
	for _, row := range parsed.Repositories {
		if repositoryID != "" && row.RepositoryID != repositoryID {
			continue
		}
		if row.Omitted {
			totals = append(totals, row.Name+": diff too large to preview")
		}
		for _, line := range strings.Split(strings.TrimRight(row.Diff.Stat, "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.Contains(line, "changed") && !strings.Contains(line, "|") {
				totals = append(totals, line)
				continue
			}
			if len(files) < 40 {
				files = append(files, line)
			}
		}
		if n := len(row.Diff.Untracked); n > 0 {
			totals = append(totals, fmt.Sprintf("%d new untracked %s", n, map[bool]string{true: "file", false: "files"}[n == 1]))
		}
	}
	return map[string]any{"files": files, "summary": strings.Join(totals, "; ")}
}

// pushUpdateEffect shows what pushing the accepted update sends, and pins exactly that plan in
// the body that runs: the remote branch at the commit shown, and the drafted commit message.
func (s *Service) pushUpdateEffect(ctx context.Context, value, body, out map[string]any) {
	repositoryID := text(body["repositoryId"])
	entry := entryFor(value, repositoryID)
	out["repository"] = text(obj(entry["repository"])["name"])
	out["branch"] = workflow.PushUpdateBranch(entry)
	previewer, ok := s.Actions.(interface {
		PushUpdatePreview(context.Context, string, string, string) (map[string]any, error)
	})
	if !ok {
		out["blockers"] = []string{"The push preview is unavailable."}
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	preview, err := previewer.PushUpdatePreview(ctx, text(value["id"]), repositoryID, "")
	if err != nil {
		out["blockers"] = []string{clip(err.Error(), 300)}
		return
	}
	plan := obj(preview["plan"])
	out["branch"], out["remote"], out["remoteHead"] = preview["remoteBranch"], preview["remote"], preview["remoteHead"]
	out["ahead"], out["uncommitted"], out["pullRequest"] = preview["ahead"], preview["uncommitted"], obj(preview["pullRequest"])["url"]
	out["commitMessage"] = plan["commitMessage"]
	blockers, _ := preview["blockers"].([]string)
	if diff, err := json.Marshal(preview["diff"]); err == nil {
		var stats struct{ Files, Additions, Deletions int }
		if json.Unmarshal(diff, &stats) == nil && stats.Files > 0 {
			out["diff"] = map[string]any{"summary": fmt.Sprintf("%d %s · +%d −%d", stats.Files, map[bool]string{true: "file", false: "files"}[stats.Files == 1], stats.Additions, stats.Deletions)}
		}
	}
	if preview["remoteBranchEditable"] == true {
		blockers = append(blockers, "Confirm the pull request's branch in the push sheet on the task page.")
	}
	if len(blockers) > 0 {
		out["blockers"] = blockers
		return
	}
	confirmed := map[string]any{}
	for _, key := range []string{"remoteBranch", "remoteHead", "commitMessage", "body"} {
		confirmed[key] = text(plan[key])
	}
	confirmed["updateDescription"] = false
	body["confirmed"] = confirmed
}

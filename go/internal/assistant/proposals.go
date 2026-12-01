package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/task"
)

type Proposal struct {
	ID         string `json:"id"`
	ChatID     string `json:"chatId"`
	MessageID  string `json:"messageId,omitempty"`
	Kind       string `json:"kind"`
	Reason     string `json:"reason"`
	Status     string `json:"status"`
	CreatedAt  string `json:"createdAt"`
	FinishedAt string `json:"finishedAt,omitempty"`
	TaskID     string `json:"taskId,omitempty"`
	TaskTitle  string `json:"taskTitle,omitempty"`
	Operation  string `json:"operation,omitempty"`
	// Request is what the agent asked for; Body is what runs, with gate ids filled in.
	Request map[string]any `json:"request"`
	Body    map[string]any `json:"body"`
	Before  map[string]any `json:"before,omitempty"`
	// Gate is the decision's pin; Effect is the artefact the person decides on.
	Gate   *Gate          `json:"gate,omitempty"`
	Effect map[string]any `json:"effect,omitempty"`
	// Changes says what a refresh found different from what was first proposed.
	Changes []string `json:"changes,omitempty"`
	Error   string   `json:"error,omitempty"`
	Result  any      `json:"result,omitempty"`
}

func (s *Service) propose(chat Chat, name string, input map[string]any) (Proposal, error) {
	reason := text(input["reason"])
	if reason == "" || len(reason) > 4000 {
		return Proposal{}, errors.New("explain the proposed change in reason")
	}
	p := Proposal{ID: uuid(), ChatID: chat.ID, MessageID: s.runningMessage(chat.ID), Reason: reason, Status: "pending", CreatedAt: now(), Kind: "task", TaskID: text(input["taskId"]), Operation: text(input["operation"]), Body: obj(input["body"])}
	if name == "propose_storage_change" {
		p.Kind = "storage"
		snapshot, err := (storage.PolicyService{Store: s.Store}).Read()
		if err != nil {
			return p, err
		}
		raw, err := json.Marshal(input["policy"])
		if err != nil {
			return p, err
		}
		var policy storage.Policy
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&policy); err != nil {
			return p, err
		}
		if err = policy.Validate(); err != nil {
			return p, err
		}
		p.Before = map[string]any{"policy": snapshot.Policy}
		p.Body = map[string]any{"policy": policy, "policyRevision": snapshot.Revision}
	} else if name == "propose_config_change" {
		p.Kind = "configuration"
		config, err := (task.ConfigurationService{Store: s.Store}).Read()
		if err != nil {
			return p, err
		}
		validated, err := task.ValidateConfig(obj(input["config"]))
		if err != nil {
			return p, err
		}
		p.Body = map[string]any{"config": validated, "configRevision": config.Revision}
		p.Before = map[string]any{"config": config.Value}
	} else {
		if p.Body == nil {
			p.Body = map[string]any{}
		}
		if err := s.resolveProposal(context.Background(), &p, p.Body); err != nil {
			return p, err
		}
	}
	entries, err := s.Store.ListMeta("assistant:proposal:")
	if err != nil {
		return p, err
	}
	if len(entries) >= 500 {
		return p, errors.New("proposal limit reached")
	}
	encoded, _ := json.Marshal(p)
	if err = s.Store.SetMeta("assistant:proposal:"+p.ID, string(encoded)); err == nil {
		s.Store.NotifyChange()
	}
	return p, err
}

// resolveProposal fills a task proposal from the task as it is now: the executed body, its gate,
// the artefact shown to the person and, for an edit, the values it replaces.
func (s *Service) resolveProposal(ctx context.Context, p *Proposal, request map[string]any) error {
	if _, ok := taskOperations[p.Operation]; !ok {
		return fmt.Errorf("unsupported operation %q; use one of: %s", p.Operation, strings.Join(operationNames(), ", "))
	}
	raw, err := s.Store.Get(p.TaskID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("task %q not found; use list_tasks for task ids", p.TaskID)
		}
		return err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return errors.New("invalid task")
	}
	body, gate, err := resolveGate(value, raw, p.Operation, request)
	if err != nil {
		return err
	}
	p.TaskTitle = text(value["title"])
	p.Request, p.Body, p.Gate = request, body, &gate
	p.Effect = s.effect(ctx, value, p.Operation, body)
	p.Before = nil
	if p.Operation == "edit" {
		p.Before = map[string]any{}
		for key := range body {
			p.Before[key] = value[key]
		}
	}
	return nil
}

// Proposals lists a conversation's proposals ("*" for every conversation) in the order made.
func (s *Service) Proposals(chatID string) ([]Proposal, error) {
	entries, err := s.Store.ListMeta("assistant:proposal:")
	if err != nil {
		return nil, err
	}
	result := []Proposal{}
	for _, entry := range entries {
		var p Proposal
		if json.Unmarshal([]byte(entry.Value), &p) != nil {
			return nil, errors.New("invalid proposal")
		}
		if chatID == "*" || p.ChatID == chatID {
			result = append(result, p)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].CreatedAt < result[j].CreatedAt })
	return result, nil
}

func (s *Service) saveProposal(p Proposal) error {
	encoded, _ := json.Marshal(p)
	err := s.Store.SetMeta("assistant:proposal:"+p.ID, string(encoded))
	s.Store.NotifyChange()
	return err
}

// Decide is the person's answer to proposals: approve (applied in the background, so closing
// the page cannot cancel it), reject, or retry a failed one against the task as it is now.
// proposalIds decides several at once.
func (s *Service) Decide(ctx context.Context, chatID string, body map[string]any) (Proposal, error) {
	if err := checkFields(body, "proposalId", "proposalIds", "decision"); err != nil {
		return Proposal{}, err
	}
	ids := []string{}
	if id := text(body["proposalId"]); id != "" {
		ids = append(ids, id)
	}
	for _, item := range array(body["proposalIds"]) {
		ids = append(ids, text(item))
	}
	if len(ids) == 0 || len(ids) > 50 {
		return Proposal{}, errors.New("select an exact proposal and decision")
	}
	var first Proposal
	var firstErr error
	for i, id := range ids {
		p, err := s.decideOne(chatID, id, text(body["decision"]))
		if i == 0 {
			first, firstErr = p, err
		} else if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return first, firstErr
}

func (s *Service) decideOne(chatID, id, decision string) (Proposal, error) {
	if _, err := s.Get(chatID); err != nil {
		return Proposal{}, err
	}
	if !identifier.MatchString(id) || (decision != "approve" && decision != "reject" && decision != "retry") {
		return Proposal{}, errors.New("select an exact proposal and decision")
	}
	var p Proposal
	apply := false
	// A retry re-reads the task (and its diff) before taking the proposal's record.
	var refreshed *Proposal
	if decision == "retry" {
		raw, exists, err := s.Store.GetMeta("assistant:proposal:" + id)
		if err != nil || !exists {
			return p, os.ErrNotExist
		}
		var previous Proposal
		if json.Unmarshal([]byte(raw), &previous) != nil {
			return p, errors.New("invalid proposal")
		}
		if previous.Kind == "task" && (previous.Status == "failed" || previous.Status == "interrupted") {
			next := previous
			request := next.Request
			if request == nil {
				request = map[string]any{}
				for key, item := range next.Body {
					if key != "taskRevision" && key != "planAttemptId" && key != "decisionId" {
						request[key] = item
					}
				}
			}
			next.Changes, next.Result = nil, nil
			if err := s.resolveProposal(s.base, &next, request); err != nil {
				next.Status, next.Error, next.FinishedAt = "failed", err.Error(), now()
			} else {
				next.Changes = proposalChanges(previous, next)
				next.Error, next.FinishedAt = "", ""
				next.Status = "pending"
				if len(next.Changes) == 0 {
					// Nothing the person decided on changed (the failure was the moment, not the
					// decision), so it applies now.
					next.Status = "applying"
				}
			}
			refreshed = &next
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Proposal{}, errors.New("Relay is shutting down")
	}
	err := s.Store.UpdateMeta("assistant:proposal:"+id, func(raw string, exists bool) (string, error) {
		if !exists {
			return "", os.ErrNotExist
		}
		if json.Unmarshal([]byte(raw), &p) != nil {
			return "", errors.New("invalid proposal")
		}
		if p.ChatID != chatID {
			return "", errors.New("proposal is not awaiting approval in this conversation")
		}
		switch decision {
		case "reject":
			if p.Status != "pending" && p.Status != "failed" && p.Status != "interrupted" {
				return "", errors.New("proposal is not awaiting a decision")
			}
			if p.Status == "pending" {
				p.Status = "rejected"
			} else {
				p.Status = "dismissed"
			}
			p.FinishedAt = now()
		case "approve":
			if p.Status != "pending" {
				return "", errors.New("proposal is not awaiting approval in this conversation")
			}
			p.Status, p.Error, apply = "applying", "", true
		case "retry":
			if p.Status != "failed" && p.Status != "interrupted" {
				return "", errors.New("only a failed proposal can be retried")
			}
			if p.Kind != "task" {
				return "", errors.New("settings changed since this was proposed; ask for a new proposal")
			}
			if refreshed == nil {
				return "", errors.New("this proposal changed meanwhile; refresh the conversation")
			}
			p = *refreshed
			apply = p.Status == "applying"
		}
		encoded, _ := json.Marshal(p)
		return string(encoded), nil
	})
	if err != nil {
		return p, err
	}
	s.Store.NotifyChange()
	if apply {
		s.applying.Add(1)
		go func(p Proposal) {
			defer s.applying.Done()
			s.apply(p)
		}(p)
	}
	return p, nil
}

// apply runs an approved proposal on Relay's own context: the person's page closing does not
// cancel it; Relay shutting down does.
func (s *Service) apply(p Proposal) {
	ctx, cancel := context.WithTimeout(s.base, 30*time.Minute)
	defer cancel()
	// Recheck permission at execution. The model never receives this endpoint.
	config, err := s.configuration()
	permission := "proposeTasks"
	if p.Kind == "configuration" || p.Kind == "storage" {
		permission = "proposeSettings"
	}
	if err == nil && obj(obj(config["workspaceAgent"])["permissions"])[permission] != true {
		err = errors.New("proposal permission was revoked")
	}
	if err == nil {
		switch p.Kind {
		case "storage":
			raw, _ := json.Marshal(p.Body["policy"])
			var policy storage.Policy
			if err = json.Unmarshal(raw, &policy); err == nil {
				p.Result, err = (storage.PolicyService{Store: s.Store}).Replace(text(p.Body["policyRevision"]), policy)
			}
		case "configuration":
			p.Result, err = (task.ConfigurationService{Store: s.Store}).Replace(text(p.Body["configRevision"]), obj(p.Body["config"]))
		default:
			gate := Gate{Kind: "task", TaskRevision: text(p.Body["taskRevision"])}
			if p.Gate != nil {
				gate = *p.Gate
			}
			body := map[string]any{}
			for key, item := range p.Body {
				if key != "taskRevision" {
					body[key] = item
				}
			}
			p.Result, err = s.applyGated(ctx, p.TaskID, p.Operation, body, gate)
			if result := obj(p.Result); result != nil {
				p.Result = pick(result, "id", "status", "stage", "error")
			}
		}
	}
	p.Status = "applied"
	if err != nil {
		p.Status, p.Error = "failed", err.Error()
		if s.base.Err() != nil {
			p.Status, p.Error = "interrupted", "Relay stopped while applying this proposal. Retry checks the task again and applies it."
		}
	}
	p.FinishedAt = now()
	_ = s.saveProposal(p)
}

// proposalChanges lists what a person would now decide on differently.
func proposalChanges(before, after Proposal) []string {
	if before.Gate == nil || after.Gate == nil {
		return []string{"Relay now checks this against the task's current state."}
	}
	b, a := *before.Gate, *after.Gate
	title := func(p Proposal) string { return text(obj(p.Effect["option"])["title"]) }
	changes := []string{}
	switch {
	case b.PlanAttemptID != a.PlanAttemptID:
		changes = append(changes, "The plan was replaced by a newer one.")
		if title(before) != title(after) {
			changes = append(changes, fmt.Sprintf("Option now: %q (was %q).", title(after), title(before)))
		}
	case b.OptionID != a.OptionID:
		changes = append(changes, fmt.Sprintf("Option now: %q (was %q).", title(after), title(before)))
	case b.DecisionID != a.DecisionID:
		changes = append(changes, "A newer blocker replaced the one this decided: "+clip(after.Effect["blocker"], 300))
	case b.Fingerprint != a.Fingerprint || b.RepositoryID != a.RepositoryID:
		if b.Kind == "publish" {
			changes = append(changes, "The accepted result changed.")
		} else {
			changes = append(changes, "The result changed since it was reviewed.")
		}
		if summary := text(obj(after.Effect["diff"])["summary"]); summary != "" {
			changes = append(changes, "Changes now: "+summary+".")
		}
	case b.TaskRevision != a.TaskRevision:
		// An edit replaces only the fields it names; say which of those changed meanwhile.
		for key, item := range after.Before {
			was, _ := json.Marshal(before.Before[key])
			current, _ := json.Marshal(item)
			if string(was) != string(current) {
				changes = append(changes, fmt.Sprintf("%s is now %s.", key, clip(string(current), 200)))
			}
		}
		if len(changes) == 0 && before.Operation != "edit" {
			changes = append(changes, "The task changed since this was proposed; review its current state.")
		}
	}
	return changes
}

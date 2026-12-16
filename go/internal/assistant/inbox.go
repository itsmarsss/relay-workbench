package assistant

import (
	"encoding/json"

	"relay.local/relay/internal/workflow"
)

// What the approval inbox needs from conversations: proposals awaiting a decision (or failed and
// retryable) and operator steps waiting for the person, so neither hides inside a closed chat.

// Pending lists the chat items waiting on the person, oldest first.
func (s *Service) Pending() ([]map[string]any, error) {
	chats, err := s.List("*")
	if err != nil {
		return nil, err
	}
	names := map[string]Chat{}
	items := []map[string]any{}
	for _, chat := range chats {
		names[chat.ID] = chat
		for _, m := range chat.Messages {
			for _, a := range m.Approvals {
				if a.Status != "pending" {
					continue
				}
				item := map[string]any{"kind": "confirmation", "id": "confirmation:" + a.ID, "chatId": chat.ID, "chatName": chat.Name, "messageId": m.ID, "at": a.CreatedAt, "approval": a, "taskId": chat.TaskID}
				if chat.ProjectID != "" {
					item["projectId"] = chat.ProjectID
				}
				if chat.Orchestrator {
					item["orchestrator"] = true
				}
				if a.Preview != nil {
					raw, _ := json.Marshal(a.Preview)
					var preview struct {
						Operation string `json:"operation"`
						Items     []struct {
							TaskID string `json:"taskId"`
							Title  string `json:"title"`
						} `json:"items"`
					}
					_ = json.Unmarshal(raw, &preview)
					item["operation"] = preview.Operation
					ids := []string{}
					for _, row := range preview.Items {
						ids = append(ids, row.TaskID)
					}
					item["taskIds"] = ids
					if len(preview.Items) == 1 {
						item["taskId"], item["title"] = preview.Items[0].TaskID, preview.Items[0].Title
					}
				}
				items = append(items, item)
			}
		}
	}
	proposals, err := s.Proposals("*")
	if err != nil {
		return nil, err
	}
	for _, p := range proposals {
		if p.Status != "pending" && p.Status != "failed" && p.Status != "interrupted" && p.Status != "applying" {
			continue
		}
		chat := names[p.ChatID]
		item := map[string]any{"kind": "proposal", "id": "proposal:" + p.ID, "chatId": p.ChatID, "chatName": chat.Name, "messageId": p.MessageID, "at": p.CreatedAt, "proposal": p, "taskId": p.TaskID, "title": p.TaskTitle, "operation": p.Operation}
		// A pending proposal whose gate moved on says so before anyone approves it.
		if p.Status == "pending" && p.Kind == "task" && p.Gate != nil {
			if raw, err := s.Store.Get(p.TaskID); err == nil {
				var value map[string]any
				if json.Unmarshal(raw, &value) == nil {
					if err := checkGate(value, raw, *p.Gate); err != nil {
						item["stale"] = err.Error()
					}
				}
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// GateEvidence is the verification and review state of a task's current files.
func GateEvidence(value map[string]any) (map[string]any, map[string]any) { return gateEvidence(value) }

// PlanDecision is what a plan approval shows: the plan attempt and the recommended option.
func PlanDecision(value map[string]any) map[string]any {
	attempt := workflow.CompletedPlanAttempt(value)
	plan := obj(attempt["handoff"])
	if plan == nil {
		return nil
	}
	recommended := text(plan["recommendedOptionId"])
	out := map[string]any{"planAttemptId": attempt["id"], "summary": clip(plan["summary"], 600), "optionCount": len(array(plan["options"])), "recommendationReason": clip(plan["recommendationReason"], 600), "at": attempt["finishedAt"]}
	if option := planOption(plan, recommended); option != nil {
		out["recommended"] = pick(option, "id", "title", "description", "tradeoffs")
	}
	return out
}

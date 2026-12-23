package brief

import (
	"sort"

	"relay.local/relay/internal/direction"
)

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func text(v any) string           { s, _ := v.(string); return s }

// Decision is a choice made on the task and the reason given for it. By is "person", "relay" (an
// automation a person turned on) or "agent".
type Decision struct {
	ID       string `json:"id,omitempty"`
	By       string `json:"by"`
	Text     string `json:"text"`
	Why      string `json:"why,omitempty"`
	Rejected string `json:"rejected,omitempty"`
	At       string `json:"at"`
	Stage    string `json:"stage,omitempty"`
}

// View is the brief as people and agents read it.
type View struct {
	Revision   int               `json:"revision"`
	Goal       string            `json:"goal"`
	Ticket     string            `json:"ticket,omitempty"`
	Approach   string            `json:"approach,omitempty"`
	State      string            `json:"state"`
	Next       string            `json:"next"`
	UpdatedAt  string            `json:"updatedAt,omitempty"`
	Stage      string            `json:"stage,omitempty"`
	Derived    bool              `json:"derived,omitempty"` // State comes from the last result, not from a brief.
	Facts      []Note            `json:"facts"`
	RuledOut   []Note            `json:"ruledOut"`
	Decisions  []Decision        `json:"decisions"`
	Questions  []Note            `json:"questions"`
	Directions []direction.Entry `json:"directions"`
	Dropped    int               `json:"dropped,omitempty"`
}

// Build combines what agents recorded with what the task's own record proves. Tasks from before
// briefs existed still get a useful view from their approvals and last result.
func Build(task map[string]any, row Record) View {
	out := View{Revision: row.Revision, Goal: clip(task["title"], 300), Ticket: clip(task["ticket"], 300), State: row.State, Next: row.Next, UpdatedAt: row.UpdatedAt, Stage: row.Stage, Facts: row.Facts, RuledOut: row.RuledOut, Questions: row.Questions, Dropped: row.Dropped, Directions: direction.List(task)}
	if chosen := object(task["chosenApproach"]); chosen != nil {
		out.Approach = clip(chosen["title"], 300)
	}
	if out.State == "" {
		attempts := list(task["attempts"])
		for i := len(attempts) - 1; i >= 0; i-- {
			run := object(attempts[i])
			if summary := clip(object(run["handoff"])["summary"], maxState); summary != "" {
				out.State, out.UpdatedAt, out.Stage, out.Derived = summary, text(run["finishedAt"]), text(run["stage"]), true
				break
			}
		}
	}
	out.Decisions = append(personDecisions(task), agentDecisions(row)...)
	sort.SliceStable(out.Decisions, func(i, j int) bool { return out.Decisions[i].At < out.Decisions[j].At })
	return out
}

func agentDecisions(row Record) []Decision {
	out := []Decision{}
	for _, note := range row.Decisions {
		out = append(out, Decision{ID: note.ID, By: "agent", Text: note.Text, Why: note.Why, Rejected: note.Rejected, At: note.At, Stage: note.Stage})
	}
	return out
}

func personDecisions(task map[string]any) []Decision {
	out := []Decision{}
	for _, value := range list(task["approvals"]) {
		approval := object(value)
		if approval == nil {
			continue
		}
		decision := Decision{By: "person", At: text(approval["at"]), Why: clip(approval["note"], maxText)}
		if text(approval["source"]) == "relay" || approval["automation"] != nil && approval["automation"] != false {
			decision.By = "relay"
		}
		switch text(approval["type"]) {
		case "approach":
			option := object(approval["option"])
			decision.Text = "Approach: " + clip(option["title"], 200)
			decision.Rejected = rejectedOptions(task, text(option["id"]), decision.At)
		case "final":
			decision.Text = "Accepted the result"
		case "verification_waiver":
			decision.Text = "Waived a failed check as not caused by this change"
		case "check_update":
			decision.Text = "Changed the configured check"
		case "check_equivalence":
			decision.Text = "Accepted an equivalent check"
		default:
			// Revalidation and other bookkeeping are not decisions anyone needs to recall.
			continue
		}
		out = append(out, decision)
	}
	return out
}

// rejectedOptions names the other approaches offered by the plan that was approved.
func rejectedOptions(task map[string]any, chosen, at string) string {
	attempts := list(task["attempts"])
	for i := len(attempts) - 1; i >= 0; i-- {
		run := object(attempts[i])
		if text(run["stage"]) != "plan" || at != "" && text(run["finishedAt"]) > at {
			continue
		}
		names, found := "", false
		for _, value := range list(object(run["handoff"])["options"]) {
			option := object(value)
			if text(option["id"]) == chosen {
				found = true
			} else if title := clip(option["title"], 120); title != "" {
				if names != "" {
					names += "; "
				}
				names += title
			}
		}
		if found {
			return clip(names, maxText)
		}
	}
	return ""
}

// Package direction keeps what a person told a task's agents as a numbered ledger, with a receipt
// for each entry: whether an agent was shown it and what the agent says it did about it.
package direction

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// When a direction should reach an agent. Now reaches a running agent after its current tool call;
// Next waits for the next agent run.
const (
	Now  = "now"
	Next = "next"
)

// States a person sees. Shown means an agent was handed the text, never that it complied. Only the
// agent's own answer moves a direction to Addressed or Declined.
const (
	Queued    = "queued"
	Shown     = "shown"
	Addressed = "addressed"
	Partly    = "partly"
	Declined  = "declined"
	Ended     = "ended"
)

const (
	MaxText  = 20000
	MaxCount = 500
	maxNote  = 600
)

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func array(v any) []any           { a, _ := v.([]any); return a }
func text(v any) string           { s, _ := v.(string); return s }
func stamp(at time.Time) string   { return at.UTC().Format("2006-01-02T15:04:05.000Z") }

// Entry is one direction as agents and people read it. Number is its position in the append-only
// message list, so it never changes and needs no migration.
type Entry struct {
	Number    int    `json:"number"`
	ID        string `json:"id"`
	Text      string `json:"text"`
	At        string `json:"at"`
	When      string `json:"when"`
	Standing  bool   `json:"standing,omitempty"`
	State     string `json:"state"`
	ShownAt   string `json:"shownAt,omitempty"`
	AttemptID string `json:"attemptId,omitempty"`
	Live      bool   `json:"live,omitempty"`
	Note      string `json:"note,omitempty"`
	EndedAt   string `json:"endedAt,omitempty"`
	// Earlier is what a previous run answered, once a newer run has been shown the direction.
	Earlier *Answered `json:"earlier,omitempty"`
}

type Answered struct {
	Outcome string `json:"outcome"`
	Note    string `json:"note,omitempty"`
}

func entry(index int, message map[string]any) Entry {
	out := Entry{Number: index + 1, ID: text(message["id"]), Text: text(message["text"]), At: text(message["at"]), When: Next, State: Queued}
	if text(message["when"]) == Now {
		out.When = Now
	}
	out.Standing, _ = message["standing"].(bool)
	out.ShownAt, out.AttemptID = text(message["shownAt"]), text(message["attemptId"])
	out.Live, _ = message["live"].(bool)
	out.Note, out.EndedAt = text(message["note"]), text(message["endedAt"])
	if earlier := object(message["earlier"]); earlier != nil {
		out.Earlier = &Answered{text(earlier["outcome"]), text(earlier["note"])}
	}
	outcome := text(message["outcome"])
	switch {
	case out.EndedAt != "":
		out.State = Ended
	case outcome == Addressed || outcome == Partly || outcome == Declined:
		out.State = outcome
	case out.ShownAt != "" || text(message["delivery"]) == "delivered" || text(message["delivery"]) == "included":
		// Tasks from before receipts recorded only that a run included the text.
		out.State = Shown
	}
	return out
}

// Background marks a note Relay writes when work continues from a checkpoint. Agents read it, but
// no person sent it as a direction, so it binds nothing and has no receipt.
const Background = "context"

// List returns every direction from a person, oldest first.
func List(task map[string]any) []Entry {
	out := []Entry{}
	for index, value := range array(task["messages"]) {
		if message := object(value); message != nil && text(message["role"]) == "user" && text(message["delivery"]) != Background {
			out = append(out, entry(index, message))
		}
	}
	return out
}

// Binding returns what the next agent must follow: standing directions until a person ends them, and
// one-off directions until an agent says it addressed or declined them.
func Binding(task map[string]any) []Entry {
	out := []Entry{}
	for _, row := range List(task) {
		if row.State == Ended || !row.Standing && (row.State == Addressed || row.State == Declined) {
			continue
		}
		// Runs from before receipts never answered; their text already shaped the work.
		if !row.Standing && row.State == Shown && row.ShownAt == "" {
			continue
		}
		out = append(out, row)
	}
	return out
}

// Waiting returns directions for a running agent that it has not been shown yet.
func Waiting(task map[string]any, attemptID string) []Entry {
	out := []Entry{}
	for _, row := range Binding(task) {
		if row.When == Now && row.AttemptID != attemptID && row.State == Queued {
			out = append(out, row)
		}
	}
	return out
}

// Append records a direction. Existing readers of the message list keep working: delivery stays
// "pending" until an agent run includes it.
func Append(task map[string]any, id, body, when string, standing bool, now time.Time) error {
	if id == "" || strings.TrimSpace(body) == "" || len(body) > MaxText || !utf8.ValidString(body) {
		return fmt.Errorf("enter direction of at most %d characters", MaxText)
	}
	if when != Now && when != Next && when != "" {
		return errors.New("choose whether the direction applies now or to the next run")
	}
	messages := array(task["messages"])
	if len(messages) >= MaxCount {
		return errors.New("task message limit reached")
	}
	message := map[string]any{"id": id, "at": stamp(now), "role": "user", "text": body, "delivery": "pending"}
	if when == Now {
		message["when"] = Now
	}
	if standing {
		message["standing"] = true
	}
	task["messages"] = append(messages, message)
	return nil
}

func find(task map[string]any, id string) map[string]any {
	for _, value := range array(task["messages"]) {
		if message := object(value); message != nil && text(message["role"]) == "user" && text(message["id"]) == id {
			return message
		}
	}
	return nil
}

// MarkShown records that a run was handed these directions. live means it was already running.
// It leaves delivery alone: approvals stay blocked until the run that saw a direction finishes.
func MarkShown(task map[string]any, ids []string, attemptID string, live bool, now time.Time) {
	for _, id := range ids {
		message := find(task, id)
		if message == nil || text(message["endedAt"]) != "" {
			continue
		}
		if outcome := text(message["outcome"]); outcome != "" && text(message["attemptId"]) != attemptID {
			// A newer run has it now. What an older one did must not read as this one's answer.
			message["earlier"] = map[string]any{"outcome": outcome, "note": text(message["note"])}
			delete(message, "outcome")
			delete(message, "note")
		}
		message["shownAt"], message["attemptId"] = stamp(now), attemptID
		runs := array(message["shownTo"])
		if len(runs) == 0 || text(runs[len(runs)-1]) != attemptID {
			message["shownTo"] = append(runs[max(0, len(runs)-19):], attemptID)
		}
		if live {
			message["live"] = true
		} else {
			delete(message, "live")
		}
	}
}

// Unshow takes back a live hand-over that never reached the agent.
func Unshow(task map[string]any, ids []string, attemptID string) {
	for _, id := range ids {
		message := find(task, id)
		if message == nil || text(message["attemptId"]) != attemptID || message["live"] != true || text(message["outcome"]) != "" {
			continue
		}
		for _, key := range []string{"shownAt", "attemptId", "live"} {
			delete(message, key)
		}
		if runs := array(message["shownTo"]); len(runs) > 0 {
			message["shownTo"] = runs[:len(runs)-1]
		}
	}
}

// ShownTo reports whether a run was handed the direction with this number.
func ShownTo(task map[string]any, number int, attemptID string) bool {
	messages := array(task["messages"])
	if number < 1 || number > len(messages) {
		return false
	}
	for _, run := range array(object(messages[number-1])["shownTo"]) {
		if text(run) == attemptID {
			return true
		}
	}
	return false
}

// Delivered settles the directions a finished run was shown, so they no longer hold up an approval.
func Delivered(task map[string]any, attemptID string) {
	for _, value := range array(task["messages"]) {
		if message := object(value); text(message["attemptId"]) == attemptID && text(message["shownAt"]) != "" {
			message["delivery"] = "delivered"
		}
	}
}

// Answer records what a run says it did about the directions it was shown. Answers about anything
// else are ignored, so an agent cannot close a direction it never saw.
func Answer(task map[string]any, attemptID string, answers any) int {
	applied := 0
	messages := array(task["messages"])
	for _, value := range array(answers) {
		answer := object(value)
		number, _ := answer["number"].(float64)
		index := int(number) - 1
		if number != float64(int(number)) || index < 0 || index >= len(messages) {
			continue
		}
		message := object(messages[index])
		outcome := text(answer["outcome"])
		if text(message["role"]) != "user" || text(message["attemptId"]) != attemptID || text(message["shownAt"]) == "" || text(message["endedAt"]) != "" || (outcome != Addressed && outcome != Partly && outcome != Declined) {
			continue
		}
		message["outcome"], message["note"] = outcome, clip(text(answer["note"]), maxNote)
		applied++
	}
	return applied
}

// End stops a direction from binding later agents. Only a person's request may call it.
func End(task map[string]any, id string, now time.Time) error {
	message := find(task, id)
	if message == nil {
		return errors.New("direction not found")
	}
	if text(message["endedAt"]) != "" {
		return errors.New("this direction has already ended")
	}
	message["endedAt"], message["delivery"] = stamp(now), "delivered"
	return nil
}

func clip(value string, limit int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit-1]) + "…"
}

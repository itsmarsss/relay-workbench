package workflow

import (
	"encoding/json"
	"errors"
	"strings"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/store"
)

// Keep historical results available for inspection without replaying prior
// memory, including old handoffs written before proposals had a separate store.
func withoutRetainedMemory(value any) any {
	switch current := value.(type) {
	case map[string]any:
		next := make(map[string]any, len(current))
		for key, item := range current {
			switch key {
			case "memorySuggestions", "memorySnapshot", "memoryRules", "omittedMemories", "givenSkills":
				continue
			case "finalMessage":
				// Unparseable responses can still contain raw suggestions.
				if strings.Contains(text(item), "memorySuggestions") || strings.Contains(text(item), "memorySnapshot") {
					continue
				}
			}
			next[key] = withoutRetainedMemory(item)
		}
		return next
	case []any:
		next := make([]any, len(current))
		for index, item := range current {
			next[index] = withoutRetainedMemory(item)
		}
		return next
	}
	return value
}

const suggestionInstructions = " Use memorySuggestions only for durable knowledge worth human review. Prefer the narrowest scope. Set repositoryId to a task repository ID for project suggestions and to the empty string otherwise. Use an empty expiresAt for no expiry. Never include credentials."

// Store a receipt, never a second copy of approved memory content or evidence.
func memoryReceipt(memories []memory.Record) []map[string]any {
	receipt := make([]map[string]any, 0, len(memories))
	for _, row := range memories {
		receipt = append(receipt, map[string]any{"id": row.ID, "revision": row.Revision, "title": row.Title, "scope": row.Scope})
	}
	return receipt
}

// Finish the task transition, its event and any review-only proposals in one
// transaction. Optional suggestions cannot invalidate otherwise complete work.
func commitHandoff(db *store.Store, expected json.RawMessage, task, attempt, event map[string]any, extras handoffExtras) error {
	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	id := text(task["id"])
	suggestions := extras.suggestions
	verdict := text(object(attempt["handoff"])["verdict"])
	if attempt["status"] != "complete" || !(verdict == "complete" || (attempt["stage"] == "implement" && verdict == "verification_requested")) {
		suggestions = nil
	}
	summary := text(event["summary"])
	for retry := 0; retry < 5; retry++ {
		batch, err := memory.Proposals(db, suggestions, id, text(attempt["id"]), text(event["stage"]), text(event["harness"]), memory.RepositoryIDs(task))
		if err != nil {
			return err
		}
		if report := batch.Summary(); report != "" {
			event["summary"] = summary + " " + report
		}
		encoded, err := json.Marshal(event)
		if err != nil {
			return err
		}
		batch.Guards, batch.Writes = extras.withBrief(db, id, batch.Guards, batch.Writes)
		_, err = db.CompareAndSwapMetadata(id, expected, data, encoded, batch.Guards, batch.Writes)
		if errors.Is(err, store.ErrMetadataChanged) {
			continue
		}
		if errors.Is(err, store.ErrMemoryFull) {
			// Go round again without them, so a brief that changes meanwhile is still merged.
			suggestions, summary = nil, summary+" Memory suggestions were not saved because the library is full."
			event["summary"] = summary
			continue
		}
		return err
	}
	event["summary"] = summary + " Memory suggestions and the brief were not saved because they changed repeatedly."
	_, err = db.CompareAndSwap(id, expected, data, mustJSON(event))
	return err
}

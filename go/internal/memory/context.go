package memory

import (
	"encoding/json"
	"time"

	"relay.local/relay/internal/store"
)

// About 6,000 tokens. That holds some 30 typical entries, or any single entry of
// plain text at its size limit, without crowding out the issue and handoffs.
// Never truncate an individual instruction or its source.
const contextLimit = 24 * 1024

func ForPrompt(db *store.Store, taskID string, repositories []string) ([]Record, int, error) {
	rows, omitted, err := forPrompt(db, taskID, repositories, nil)
	return agentRows(rows), omitted, err
}

// Preview selects the same entries as ForPrompt, with the original text and the
// result of each check kept apart for a person to read and edit.
func Preview(db *store.Store, taskID string, repositories []string) ([]Record, int, error) {
	return forPrompt(db, taskID, repositories, nil)
}

func agentRows(rows []Record) []Record {
	for index, row := range rows {
		rows[index] = forAgent(row)
	}
	return rows
}

// GuardedForPrompt lets the start transaction reject a prompt if a selected
// record was edited, disabled or removed while the prompt was being built.
func GuardedForPrompt(db *store.Store, taskID string, repositories []string) ([]Record, int, map[string]store.MetaSnapshot, error) {
	originals := map[string]string{}
	rows, omitted, err := forPrompt(db, taskID, repositories, originals)
	if err != nil {
		return nil, 0, nil, err
	}
	guards := map[string]store.MetaSnapshot{}
	for _, row := range rows {
		key := "memory:" + row.ID
		original, ok := originals[key]
		if !ok {
			return nil, 0, nil, store.ErrMetadataChanged
		}
		guards[key] = store.MetaSnapshot{Value: original, Exists: true}
	}
	return agentRows(rows), omitted, guards, nil
}

// Check expiry immediately before starting. Expiry alone changes no revision.
func CheckExpiry(rows []Record) error {
	now := time.Now()
	for _, row := range rows {
		if row.ExpiresAt != nil {
			at, err := time.Parse(time.RFC3339Nano, *row.ExpiresAt)
			if err != nil || !at.After(now) {
				return store.ErrMetadataChanged
			}
		}
	}
	return nil
}

func forPrompt(db *store.Store, taskID string, repositories []string, originals map[string]string) ([]Record, int, error) {
	rows, err := selectRows(db, taskID, repositories, originals)
	if err != nil {
		return nil, 0, err
	}
	remaining := contextLimit - 2
	selected := []Record{}
	for _, row := range rows {
		data, err := json.Marshal(forAgent(row))
		if err != nil {
			return nil, 0, err
		}
		// One oversized entry must not keep every smaller one out.
		if len(data)+1 > remaining {
			continue
		}
		remaining -= len(data) + 1
		selected = append(selected, row)
	}
	return selected, len(rows) - len(selected), nil
}

// RepositoryIDs works with both stored tasks and compact chat references.
// A compact single-repository task can have just a repositories array.
func RepositoryIDs(task map[string]any) []string {
	result := []string{}
	seen := map[string]bool{}
	entries, _ := task["repositories"].([]any)
	if repo, ok := task["repository"].(map[string]any); len(entries) <= 1 && ok {
		if id, _ := repo["id"].(string); id != "" {
			return []string{id}
		}
	}
	for _, entry := range entries {
		row, _ := entry.(map[string]any)
		repo, _ := row["repository"].(map[string]any)
		id, _ := repo["id"].(string)
		if id != "" && !seen[id] {
			result = append(result, id)
			seen[id] = true
		}
	}
	return result
}

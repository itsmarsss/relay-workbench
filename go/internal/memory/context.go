package memory

import (
	"encoding/json"
	"time"

	"relay.local/relay/internal/store"
)

// Keep headroom for issue details, handoffs and verification evidence even
// with a full library. Never truncate an individual instruction or its source.
const contextLimit = 128 * 1024

func ForPrompt(db *store.Store, taskID string, repositories []string) ([]Record, int, error) {
	return forPrompt(db, taskID, repositories, nil)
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
	return rows, omitted, guards, nil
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
	for index, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			return nil, 0, err
		}
		remaining -= len(data) + 1
		if remaining < 0 {
			return rows[:index], len(rows) - index, nil
		}
	}
	return rows, 0, nil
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

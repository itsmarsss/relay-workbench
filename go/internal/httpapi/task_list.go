package httpapi

import (
	"encoding/json"
	"errors"
	"maps"
	"sync"

	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/tasksummary"
)

// Store only projections of the latest snapshot. The revision covers the
// entire persisted task, including edits that don't change updatedAt.
type taskListCache struct {
	mu         sync.Mutex
	byRevision map[string]taskProjection
}

type taskProjection struct {
	summary map[string]any
	usage   storage.UsageTarget
}

func projectTask(raw store.Task, revision string) (taskProjection, error) {
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return taskProjection{}, err
	}
	summary, err := tasksummary.FromTask(value)
	if err != nil {
		return taskProjection{}, err
	}
	id := text(summary["id"])
	if !taskID.MatchString(id) {
		return taskProjection{}, errors.New("invalid task ID")
	}
	summary["taskRevision"] = revision
	summary["terminalWorkspace"] = value["demo"] != true &&
		object(value["migration"])["readOnly"] != true &&
		object(value["workspaceCleanup"])["status"] != "removed" &&
		(value["status"] == "draft" || text(value["workspaceRoot"]) != "" && value["setupCompleted"] == true)
	for _, key := range []string{"statusOverride", "ticket", "repositories", "migration"} {
		if item, ok := value[key]; ok {
			summary[key] = item
		}
	}
	return taskProjection{summary, storage.UsageTarget{ID: id, Paths: workspaceDirectories(value), Stamp: text(value["updatedAt"])}}, nil
}

func (s *Server) taskProjections() ([]taskProjection, error) {
	cache := &s.taskList
	cache.mu.Lock()
	defer cache.mu.Unlock()
	// Release the database lock before decoding histories. Other tabs and
	// workspace size requests share the same projections.
	rows, err := s.store.All()
	if err != nil {
		return nil, err
	}
	next := make(map[string]taskProjection, len(rows))
	result := make([]taskProjection, 0, len(rows))
	for _, row := range rows {
		revision := store.TaskRevision(row)
		entry, ok := cache.byRevision[revision]
		if !ok {
			entry, err = projectTask(row, revision)
			if err != nil {
				return nil, err
			}
		}
		next[revision] = entry
		result = append(result, entry)
	}
	cache.byRevision = next
	return result, nil
}

func (s *Server) taskSummaries() ([]map[string]any, error) {
	entries, err := s.taskProjections()
	if err != nil {
		return nil, err
	}
	ranks := map[string]int{}
	for index, id := range s.boardOrder() {
		ranks[id] = index
	}
	result := make([]map[string]any, 0, len(entries))
	// Live coordinator state and manual ordering can change independently
	// of task revisions. Read both after releasing the store and cache locks.
	for _, entry := range entries {
		summary := maps.Clone(entry.summary)
		id := text(summary["id"])
		if rank, ok := ranks[id]; ok {
			summary["boardRank"] = rank
		}
		if state := s.directTerminal(id); state != "" {
			summary["directTerminal"] = state
		}
		if waiting := s.waitingFor(id); waiting != nil {
			summary["waitingFor"] = waiting
		}
		result = append(result, summary)
	}
	return result, nil
}

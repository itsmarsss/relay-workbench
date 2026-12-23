package httpapi

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"sync"

	"relay.local/relay/internal/catchup"
	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/tasksummary"
)

// Store only projections of the latest snapshot, each with the version of the
// stored task it was read from. Any write to a task gives it a new version,
// including edits that don't change updatedAt.
type taskListCache struct {
	mu   sync.Mutex
	byID map[string]cachedProjection
}

type cachedProjection struct {
	version int
	taskProjection
}

type taskProjection struct {
	summary map[string]any
	usage   storage.UsageTarget
	catchup catchup.Record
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
	return taskProjection{summary, storage.UsageTarget{ID: id, Paths: workspaceDirectories(value), Stamp: text(value["updatedAt"])}, catchup.New(value, summary, revision)}, nil
}

func (s *Server) taskProjections() ([]taskProjection, error) {
	cache := &s.taskList
	cache.mu.Lock()
	defer cache.mu.Unlock()
	// Histories run to hundreds of kilobytes each, so only tasks written since
	// the last read are loaded. Other tabs, workspace sizes and catch-up share
	// the same projections. A write between listing and reading a task only
	// means it is read once more next time.
	rows, err := s.store.TaskVersions()
	if err != nil {
		return nil, err
	}
	next := make(map[string]cachedProjection, len(rows))
	result := make([]taskProjection, 0, len(rows))
	for _, row := range rows {
		entry, ok := cache.byID[row.ID]
		if !ok || entry.version != row.Version {
			raw, err := s.store.Get(row.ID)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			projection, err := projectTask(raw, store.TaskRevision(raw))
			if err != nil {
				return nil, err
			}
			entry = cachedProjection{row.Version, projection}
		}
		next[row.ID] = entry
		result = append(result, entry.taskProjection)
	}
	cache.byID = next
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

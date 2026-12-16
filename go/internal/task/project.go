package task

import (
	"encoding/json"
	"errors"
	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

type projectDrafts struct {
	db       *store.Store
	id       string
	revision int
}

func (p projectDrafts) InsertTask(body, event json.RawMessage) (json.RawMessage, error) {
	return p.db.InsertLinkedTask(body, event, projects.Key(p.id), func(raw, taskID string) (string, error) {
		return projects.LinkDraft(raw, taskID, p.revision)
	})
}

// Only caller-selected projects are linked. Project fields stay out of the task
// snapshot so reassignment and archive take effect before the next agent turn.
func (s ConfigurationService) CreateProjectTask(raw map[string]any, id string, revision int) (map[string]any, error) {
	if !projects.ValidID(id) || revision < 1 {
		return nil, errors.New("choose an active project and its revision")
	}
	return s.createTask(raw, projectDrafts{s.Store, id, revision})
}

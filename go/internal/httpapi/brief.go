package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/store"
)

type briefPage struct {
	brief.View
	TaskRevision string `json:"taskRevision"`
}

// taskBrief shows a task's brief, and lets an agent working on the task add to it while it runs.
func (s *Server) taskBrief(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/brief")
	if !taskID.MatchString(id) {
		respond(w, 400, map[string]string{"error": "Invalid task ID"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case "GET":
	case "POST":
		if !s.authorized(r) {
			respond(w, 403, map[string]string{"error": "Session token required"})
			return
		}
		body, err := requestObject(w, r)
		if err != nil {
			respond(w, 400, map[string]string{"error": "Provide the brief fields to update"})
			return
		}
		raw, err := s.store.Get(id)
		if err != nil {
			result(w, nil, err, 200)
			return
		}
		if _, err = brief.Update(s.store, id, body, runningAuthor(raw), time.Now()); err != nil {
			respond(w, 409, map[string]string{"error": err.Error()})
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		respond(w, 405, map[string]string{"error": "Unsupported method"})
		return
	}
	raw, err := s.store.Get(id)
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	var task map[string]any
	if json.Unmarshal(raw, &task) != nil || task == nil {
		respond(w, 500, map[string]string{"error": "Invalid task"})
		return
	}
	row, _, err := brief.Read(s.store, id)
	result(w, briefPage{brief.Build(task, row), store.TaskRevision(raw)}, err, 200)
}

// runningAuthor names the run an update belongs to, so a person can open it.
func runningAuthor(raw json.RawMessage) brief.Author {
	var task struct {
		Attempts []struct{ ID, Stage, Status string }
	}
	if json.Unmarshal(raw, &task) != nil {
		return brief.Author{}
	}
	for i := len(task.Attempts) - 1; i >= 0; i-- {
		if run := task.Attempts[i]; run.Status == "running" {
			return brief.Author{Stage: run.Stage, AttemptID: run.ID}
		}
	}
	return brief.Author{}
}

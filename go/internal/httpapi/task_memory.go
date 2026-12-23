package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

func (s *Server) taskMemories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		respond(w, 405, map[string]string{"error": "Use GET to preview memory"})
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/memories")
	if !taskID.MatchString(id) {
		respond(w, 400, map[string]string{"error": "Invalid task ID"})
		return
	}
	raw, err := s.store.Get(id)
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	var task map[string]any
	if json.Unmarshal(raw, &task) != nil || task["id"] != id {
		respond(w, 500, map[string]string{"error": "Invalid task"})
		return
	}
	// Agents get the text exactly as a stage would. The Memory page asks for the
	// original text, which can be edited, with each check beside it.
	read := memory.ForPrompt
	if r.URL.Query().Get("review") == "1" {
		read = memory.Preview
	}
	rows, omitted, err := read(s.store, id, memory.RepositoryIDs(task))
	if r.URL.Query().Get("details") == "1" {
		if err != nil {
			result(w, nil, err, 200)
			return
		}
		linked, err := projects.ForTask(s.store, id)
		result(w, map[string]any{"entries": rows, "projects": linked, "omitted": omitted, "taskRevision": store.TaskRevision(raw)}, err, 200)
		return
	}
	result(w, rows, err, 200)
}

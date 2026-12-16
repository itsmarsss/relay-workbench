package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
)

// A proposal always creates a new inactive record. Only the person reviewing
// the proposal in Memory can activate it through the normal edit flow.
func (s *Server) memoryProposal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		respond(w, 405, map[string]string{"error": "Use POST to propose a memory"})
		return
	}
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	body, err := requestObject(w, r)
	if err != nil {
		respond(w, 400, map[string]string{"error": "Invalid memory proposal"})
		return
	}
	for key, value := range body {
		switch key {
		case "scope", "targetId", "kind", "title", "content", "evidence", "expiresAt":
			if _, ok := value.(string); !ok {
				respond(w, 400, map[string]string{"error": "Memory proposal fields must be strings"})
				return
			}
		default:
			respond(w, 400, map[string]string{"error": "Unexpected memory proposal field"})
			return
		}
	}
	scope, _ := body["scope"].(string)
	target, _ := body["targetId"].(string)
	if err := s.checkMemoryTarget(scope, target); err != nil {
		respond(w, 400, map[string]string{"error": err.Error()})
		return
	}
	row, err := memory.Save(s.store, "", body, true)
	result(w, row, err, http.StatusCreated)
}

func (s *Server) checkMemoryTarget(scope, target string) error {
	switch scope {
	case "global":
		if target == "" {
			return nil
		}
	case "task":
		if taskID.MatchString(target) {
			if _, err := s.store.Get(target); err == nil {
				return nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return errors.New("Could not read task")
			}
		}
	case "project":
		config, err := (task.ConfigurationService{Store: s.store}).Read()
		if err != nil {
			return errors.New("Could not read configured projects")
		}
		repositories, _ := config.Value["repositories"].([]any)
		for _, item := range repositories {
			profile, _ := item.(map[string]any)
			if profile["id"] == target && target != "" {
				return nil
			}
		}
	}
	return errors.New("Choose a configured project, an existing task, or global scope with no target")
}

// Resolve partial PATCH requests against the revision the person inspected.
// An unavailable target can still be disabled, removed or moved.
func (s *Server) checkMemoryEdit(id string, body map[string]any) error {
	row := memory.Record{Scope: "global", Status: "active"}
	if id != "" {
		raw, exists, err := s.store.GetMeta("memory:" + id)
		if err != nil {
			return err
		}
		if !exists || json.Unmarshal([]byte(raw), &row) != nil || body["revision"] != float64(row.Revision) {
			return store.ErrMetadataChanged
		}
	}
	patch, err := json.Marshal(body)
	if err != nil || json.Unmarshal(patch, &row) != nil {
		return errors.New("Invalid memory fields")
	}
	if row.Status == "disabled" {
		return nil
	}
	return s.checkMemoryTarget(row.Scope, row.TargetID)
}

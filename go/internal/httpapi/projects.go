package httpapi

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

func (s *Server) projectRoute(w http.ResponseWriter, r *http.Request) {
	collection := r.URL.Path == "/api/projects"
	if collection && r.Method == http.MethodGet {
		previous := strings.Trim(r.Header.Get("If-None-Match"), `"`)
		rows, version, err := projects.ListIfChanged(s.store, previous)
		if err == nil {
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Set("ETag", `"`+version+`"`)
			if rows == nil {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		result(w, rows, err, http.StatusOK)
		return
	}
	id := ""
	if !collection {
		id = strings.TrimPrefix(r.URL.Path, "/api/projects/")
		if !projects.ValidID(id) {
			respond(w, 400, map[string]string{"error": "Invalid project ID"})
			return
		}
	}
	if collection && r.Method != http.MethodPost || !collection && r.Method != http.MethodPatch {
		allow := "PATCH"
		if collection {
			allow = "GET, POST"
		}
		w.Header().Set("Allow", allow)
		respond(w, 405, map[string]string{"error": "Unsupported project method"})
		return
	}
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	body, err := requestObject(w, r)
	if err != nil {
		respond(w, 400, map[string]string{"error": "Invalid project request"})
		return
	}
	row, err := projects.Save(s.store, id, body)
	if errors.Is(err, projects.ErrStale) || errors.Is(err, store.ErrMissingProjectTask) || errors.Is(err, os.ErrNotExist) {
		result(w, nil, err, http.StatusOK)
		return
	}
	if err != nil {
		respond(w, 400, map[string]string{"error": err.Error()})
		return
	}
	status := http.StatusOK
	if collection {
		status = http.StatusCreated
	}
	respond(w, status, row)
}

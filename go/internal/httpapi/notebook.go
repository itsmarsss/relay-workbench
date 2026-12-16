package httpapi

import (
	"errors"
	"net/http"

	"relay.local/relay/internal/agentmail"
	"relay.local/relay/internal/notebook"
)

func (s *Server) notebookRoute(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	q := r.URL.Query()
	address := q.Get("address")
	if len(q["address"]) != 1 || !agentmail.Valid(address) {
		respond(w, 400, map[string]string{"error": "Choose one notebook address"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	read, save := notebook.Read, notebook.Save
	if q.Get("agent") == "1" {
		read, save = notebook.ReadForAgent, notebook.SaveForAgent
	}
	switch r.Method {
	case "GET":
		page, err := read(s.store, address)
		result(w, page, err, 200)
	case "PUT":
		body, err := requestObject(w, r)
		revision, hasRevision := body["revision"].(float64)
		markdown, hasMarkdown := body["markdown"].(string)
		raw, hasLinks := body["links"].([]any)
		if err != nil || len(body) != 3 || !hasRevision || revision != float64(int(revision)) || revision < 0 || !hasMarkdown || !hasLinks {
			respond(w, 400, map[string]string{"error": "Provide the current revision, Markdown and pinned links"})
			return
		}
		links := make([]string, len(raw))
		for i, item := range raw {
			links[i], _ = item.(string)
		}
		page, err := save(s.store, address, int(revision), markdown, links)
		if errors.Is(err, notebook.ErrInvalid) {
			respond(w, 400, map[string]string{"error": err.Error()})
			return
		}
		result(w, page, err, 200)
	default:
		w.Header().Set("Allow", "GET, PUT")
		respond(w, 405, map[string]string{"error": "Unsupported method"})
	}
}

package httpapi

import (
	"net/http"
	"strconv"

	"relay.local/relay/internal/agentmail"
)

func (s *Server) agentMailRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	address := r.URL.Query().Get("address")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/agent-directory":
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 1000000 {
				respond(w, 400, map[string]string{"error": "Invalid directory offset"})
				return
			}
			offset = n
		}
		agents, err := agentmail.Search(s.store, address, r.URL.Query().Get("query"), offset)
		result(w, agents, err, 200)
	case r.Method == "GET":
		inbox, err := agentmail.Inbox(s.store, address)
		result(w, inbox, err, 200)
	case r.Method == "POST" && r.URL.Path == "/api/agent-mail":
		body, err := requestObject(w, r)
		if err != nil || len(body) != 2 {
			respond(w, 400, map[string]string{"error": "Provide a target and message"})
			return
		}
		row, err := agentmail.Send(s.store, address, text(body["target"]), text(body["message"]))
		result(w, row, err, 201)
	default:
		respond(w, 405, map[string]string{"error": "Unsupported method"})
	}
}

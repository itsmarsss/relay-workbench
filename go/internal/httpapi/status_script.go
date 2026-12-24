package httpapi

import (
	"context"
	"net/http"
	"net/url"
)

// scriptKeeper holds the pull request status scripts a person decides on.
type scriptKeeper interface {
	StatusScript(ctx context.Context, repositoryID, taskID string) (map[string]any, error)
	DecideStatusScript(ctx context.Context, body map[string]any) (map[string]any, error)
	PendingStatusScripts() ([]map[string]any, error)
}

// statusScript shows a repository's pull request status script and takes the person's decision
// about it. An approved script runs unattended with their access, so a decision has to come from
// Relay's own page: browsers name the page a request comes from, and Relay's MCP server, assistant
// and agents have no operation that does.
func (s *Server) statusScript(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	keeper, ok := s.workflow.(scriptKeeper)
	if !ok {
		respond(w, 503, map[string]string{"error": "Status scripts unavailable"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		query := r.URL.Query()
		if !validScriptTarget(query) {
			respond(w, 400, map[string]string{"error": "Choose a task and its repository"})
			return
		}
		value, err := keeper.StatusScript(r.Context(), query.Get("repositoryId"), query.Get("taskId"))
		result(w, value, err, 200)
	case http.MethodPost:
		if r.Header.Get("Origin") != "http://"+s.host {
			respond(w, 403, map[string]string{"error": "A person decides on status scripts, on the task's page in Relay"})
			return
		}
		body, err := requestObject(w, r)
		if err != nil || !validScriptTarget(url.Values{"repositoryId": {text(body["repositoryId"])}, "taskId": {text(body["taskId"])}}) {
			respond(w, 400, map[string]string{"error": "Choose a task and its repository"})
			return
		}
		value, err := keeper.DecideStatusScript(context.WithoutCancel(r.Context()), body)
		result(w, value, err, 200)
	default:
		w.Header().Set("Allow", "GET, POST")
		respond(w, 405, map[string]string{"error": "Method not allowed"})
	}
}

func validScriptTarget(values url.Values) bool {
	repositoryID := values.Get("repositoryId")
	return repositoryID != "" && len(repositoryID) <= 400 && taskID.MatchString(values.Get("taskId"))
}

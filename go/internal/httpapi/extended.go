package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"relay.local/relay/internal/insights"
	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/task"
)

type controller interface {
	Control(context.Context, string, string, map[string]any) (any, error)
}

func result(w http.ResponseWriter, value any, err error, status int) {
	if errors.Is(err, os.ErrNotExist) {
		respond(w, 404, map[string]string{"error": "Not found"})
	} else if err != nil {
		respond(w, 409, map[string]string{"error": err.Error()})
	} else {
		respond(w, status, value)
	}
}
func (s *Server) extended(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/form-fill" {
		s.fillForm(w, r)
		return true
	}
	if r.URL.Path == "/api/notebook" {
		s.notebookRoute(w, r)
		return true
	}
	if r.URL.Path == "/api/agent-mail" || r.URL.Path == "/api/agent-directory" {
		s.agentMailRoute(w, r)
		return true
	}
	if s.transferRoute(w, r) {
		return true
	}
	if s.attachmentRoute(w, r) {
		return true
	}
	if s.terminalRoute(w, r) {
		return true
	}
	if s.assistantRoute(w, r) {
		return true
	}
	if s.setupRoute(w, r) {
		return true
	}
	if s.updatesRoute(w, r) {
		return true
	}
	if s.boardRoute(w, r) {
		return true
	}
	if s.agentRoute(w, r) {
		return true
	}
	if s.skillRoute(w, r) {
		return true
	}
	if s.catchUpRoute(w, r) {
		return true
	}
	path := r.URL.Path
	if path == "/api/projects" || strings.HasPrefix(path, "/api/projects/") {
		s.projectRoute(w, r)
		return true
	}
	if path == "/api/memory-proposals" {
		s.memoryProposal(w, r)
		return true
	}
	if path == "/api/outcomes" && r.Method == "GET" {
		rows, err := s.store.All()
		if err != nil {
			result(w, nil, err, 200)
			return true
		}
		values := []map[string]any{}
		for _, row := range rows {
			var value map[string]any
			if json.Unmarshal(row, &value) != nil {
				respond(w, 500, map[string]string{"error": "Invalid task evidence"})
				return true
			}
			values = append(values, value)
		}
		config, err := (task.ConfigurationService{Store: s.store}).Read()
		if err != nil {
			result(w, nil, err, 200)
			return true
		}
		result(w, insights.Outcomes(values, config.Value, r.URL.Query().Get("repositoryId")), nil, 200)
		return true
	}

	if path == "/api/models" || path == "/api/models/discover" || path == "/api/repositories/discover" || path == "/api/repositories/suggestions" || path == "/api/repositories/add" || path == "/api/repositories/clone" {
		if !s.authorized(r) {
			respond(w, 403, map[string]string{"error": "Session token required"})
			return true
		}
		discover, ok := s.workflow.(interface {
			Discover(context.Context, string, map[string]any) (any, error)
		})
		if !ok {
			respond(w, 503, map[string]string{"error": "Discovery unavailable"})
			return true
		}
		body := map[string]any{}
		if r.Method == "POST" {
			var err error
			body, err = requestObject(w, r)
			if err != nil {
				respond(w, 400, map[string]string{"error": "Invalid discovery request"})
				return true
			}
		} else if r.Method != "GET" {
			respond(w, 405, map[string]string{"error": "Invalid discovery method"})
			return true
		}
		operation := "models"
		if strings.Contains(path, "repositories") {
			operation = "repositories"
			if strings.HasSuffix(path, "suggestions") {
				operation = "suggestions"
			} else if strings.HasSuffix(path, "/add") {
				operation = "add"
			} else if strings.HasSuffix(path, "/clone") {
				operation = "clone"
			}
		}
		value, err := discover.Discover(r.Context(), operation, body)
		result(w, value, err, 200)
		return true
	}

	if strings.HasPrefix(path, "/api/tasks/") && strings.HasSuffix(path, "/brief") {
		s.taskBrief(w, r)
		return true
	}
	if strings.HasPrefix(path, "/api/tasks/") && strings.HasSuffix(path, "/memories") {
		s.taskMemories(w, r)
		return true
	}
	if path == "/api/memories" || strings.HasPrefix(path, "/api/memories/") {
		id := strings.TrimPrefix(path, "/api/memories")
		id = strings.TrimPrefix(id, "/")
		if len(id) > 200 || strings.Contains(id, "/") {
			respond(w, 400, map[string]string{"error": "Invalid memory ID"})
			return true
		}
		if r.Method == "GET" {
			rows, err := memory.List(s.store)
			visible := []memory.Record{}
			for _, row := range rows {
				if row.Source["deleted"] != true {
					visible = append(visible, row)
				}
			}
			result(w, memory.WithChecks(s.store, visible), err, 200)
			return true
		}
		if !s.authorized(r) {
			respond(w, 403, map[string]string{"error": "Session token required"})
			return true
		}
		body, err := requestObject(w, r)
		if err != nil {
			respond(w, 400, map[string]string{"error": "Invalid memory request"})
			return true
		}
		switch r.Method {
		case "POST", "PATCH":
			if (r.Method == "POST" && id != "") || (r.Method == "PATCH" && id == "") {
				respond(w, 405, map[string]string{"error": "Invalid memory method"})
				return true
			}
			if err := s.checkMemoryEdit(id, body); err != nil {
				result(w, nil, err, 200)
				return true
			}
			row, err := memory.Save(s.store, id, body, false)
			result(w, row, err, 200)
		case "DELETE":
			revision, ok := body["revision"].(float64)
			if id == "" || !ok || revision != float64(int(revision)) || len(body) != 1 {
				respond(w, 400, map[string]string{"error": "Memory revision required"})
				return true
			}
			err := memory.Delete(s.store, id, int(revision))
			result(w, map[string]bool{"deleted": true}, err, 200)
		default:
			respond(w, 405, map[string]string{"error": "Unsupported memory method"})
		}
		return true
	}
	if path == "/api/status-script" {
		s.statusScript(w, r)
		return true
	}
	if path == "/api/inbox" && r.Method == "GET" {
		s.inboxRoute(w, r)
		return true
	}
	if strings.HasPrefix(path, "/api/tasks/") && strings.HasSuffix(path, "/history") && r.Method == "GET" {
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/tasks/"), "/history")
		if !taskID.MatchString(id) {
			respond(w, 400, map[string]string{"error": "Invalid task ID"})
			return true
		}
		if history, ok := s.workflow.(interface {
			History(string) (map[string]any, error)
		}); ok {
			value, err := history.History(id)
			result(w, value, err, 200)
		} else {
			respond(w, 503, map[string]string{"error": "History unavailable"})
		}
		return true
	}
	if strings.HasPrefix(path, "/api/tasks/") && r.Method == "GET" && (strings.HasSuffix(path, "/publish-preview") || strings.HasSuffix(path, "/push-update-preview") || strings.HasSuffix(path, "/branch-update-diff")) {
		parts := strings.Split(strings.TrimPrefix(path, "/api/tasks/"), "/")
		if len(parts) != 2 || !taskID.MatchString(parts[0]) {
			respond(w, 400, map[string]string{"error": "Invalid task ID"})
			return true
		}
		// Both run git in the task's checkout, so they need the session like a write does.
		if !s.authorized(r) {
			respond(w, 403, map[string]string{"error": "Session token required"})
			return true
		}
		repositoryID := r.URL.Query().Get("repositoryId")
		if len(repositoryID) > 200 {
			respond(w, 400, map[string]string{"error": "Invalid repository"})
			return true
		}
		var value map[string]any
		var err error
		if parts[1] == "publish-preview" {
			previewer, ok := s.workflow.(interface {
				PublishPreview(context.Context, string, string) (map[string]any, error)
			})
			if !ok {
				respond(w, 503, map[string]string{"error": "Publish preview unavailable"})
				return true
			}
			value, err = previewer.PublishPreview(r.Context(), parts[0], repositoryID)
		} else if parts[1] == "push-update-preview" {
			previewer, ok := s.workflow.(interface {
				PushUpdatePreview(context.Context, string, string, string) (map[string]any, error)
			})
			if !ok {
				respond(w, 503, map[string]string{"error": "Push preview unavailable"})
				return true
			}
			branch := r.URL.Query().Get("remoteBranch")
			if len(branch) > 200 {
				respond(w, 400, map[string]string{"error": "Invalid branch"})
				return true
			}
			value, err = previewer.PushUpdatePreview(r.Context(), parts[0], repositoryID, branch)
		} else {
			differ, ok := s.workflow.(interface {
				BranchUpdateDiff(context.Context, string, string) (map[string]any, error)
			})
			if !ok {
				respond(w, 503, map[string]string{"error": "Branch update diff unavailable"})
				return true
			}
			value, err = differ.BranchUpdateDiff(r.Context(), parts[0], repositoryID)
		}
		if errors.Is(err, os.ErrNotExist) {
			respond(w, 404, map[string]string{"error": "Task not found"})
		} else if err != nil {
			respond(w, 409, map[string]string{"error": err.Error()})
		} else {
			respond(w, 200, value)
		}
		return true
	}
	if strings.HasPrefix(path, "/api/tasks/") {
		parts := strings.Split(strings.TrimPrefix(path, "/api/tasks/"), "/")
		if !taskID.MatchString(parts[0]) {
			return false
		}
		operation := ""
		if len(parts) == 1 {
			if r.Method == "PATCH" {
				operation = "edit"
			} else if r.Method == "DELETE" {
				operation = "delete"
			}
		} else if len(parts) == 2 && r.Method == "POST" {
			switch parts[1] {
			case "automation", "checkpoint", "status-override", "message", "redirect", "end-direction", "request-changes", "replan", "review-comment", "monitor", "publication", "feedback", "followup", "recreate", "cleanup", "pull-request", "update-branch", "ready", "push-update":
				operation = parts[1]
			}
		}
		if operation != "" {
			if !s.authorized(r) {
				respond(w, 403, map[string]string{"error": "Session token required"})
				return true
			}
			control, ok := s.workflow.(controller)
			if !ok {
				respond(w, 503, map[string]string{"error": "Workflow controls unavailable"})
				return true
			}
			body, err := requestObject(w, r)
			if err != nil {
				respond(w, 400, map[string]string{"error": "Invalid task action"})
				return true
			}
			if operation == "push-update" && body["confirmed"] == nil {
				// What is pushed is what the person saw in the push preview and confirmed.
				respond(w, 400, map[string]string{"error": "Review the push preview and confirm what will be pushed"})
				return true
			}
			ctx := r.Context()
			if operation == "push-update" {
				// The person's decision: their page closing mid-way does not abandon it.
				ctx = context.WithoutCancel(ctx)
			}
			value, err := control.Control(ctx, parts[0], operation, body)
			if err == nil && operation == "redirect" {
				// The stage is queued again, not finished.
				respond(w, 202, value)
				return true
			}
			if err == nil && (operation == "request-changes" || operation == "replan") {
				value, err = s.workflow.Resume(parts[0])
			}
			result(w, value, err, 200)
			return true
		}
	}
	return false
}

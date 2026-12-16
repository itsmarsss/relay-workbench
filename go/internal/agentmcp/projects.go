package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"relay.local/relay/internal/projects"
)

func readProjects(ctx context.Context, s *Server) ([]projects.Project, error) {
	value, err := s.Client.Call(ctx, "GET", "/api/projects", nil, nil)
	if err != nil {
		return nil, err
	}
	rows, ok := value.([]any)
	if !ok {
		return nil, errors.New("Relay returned an invalid project list")
	}
	result := make([]projects.Project, 0, len(rows))
	for _, item := range rows {
		raw, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		row, err := projects.Decode(string(raw))
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, nil
}

func runListProjects(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	rows, err := readProjects(ctx, s)
	if err != nil {
		return nil, "", err
	}
	query := strings.ToLower(strings.TrimSpace(text(args["query"])))
	offset, _ := args["offset"].(float64)
	limit := 20
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	result := []any{}
	total := 0
	for _, row := range rows {
		if row.Archived && args["includeArchived"] != true {
			continue
		}
		if query != "" {
			names := []string{row.ID, row.Name, row.Goal, row.Owner, strings.Join(row.Teams, " "), strings.Join(row.People, " ")}
			if !strings.Contains(strings.ToLower(strings.Join(names, " ")), query) {
				continue
			}
		}
		total++
		if total <= int(offset) || len(result) >= limit {
			continue
		}
		result = append(result, map[string]any{"id": row.ID, "name": row.Name, "revision": row.Revision, "owner": row.Owner, "goal": clip(row.Goal, 320), "archived": row.Archived, "taskCount": len(row.Tasks)})
	}
	out := map[string]any{"projects": result, "total": total}
	if end := int(offset) + len(result); end < total {
		out["nextOffset"] = end
	}
	return out, fmt.Sprintf("%d matching projects. Use a project id to filter work_queue.", total), nil
}

func queueProject(ctx context.Context, s *Server, id string) (map[string]any, map[string]string, error) {
	rows, err := readProjects(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.ID != id || row.Archived {
			continue
		}
		assigned := map[string]string{}
		for _, link := range row.Tasks {
			assigned[link.TaskID] = link.Assignee
		}
		return map[string]any{"id": row.ID, "name": row.Name, "revision": row.Revision}, assigned, nil
	}
	return nil, nil, errors.New("choose an active project from list_projects")
}

// The details endpoint supplies task-specific context. Never include task
// lists or raw project records in a handoff, even on a mixed-version server.
func briefProjects(snapshot map[string]any, id string) ([]projects.Context, error) {
	out := []projects.Context{}
	if _, ok := snapshot["projects"].([]any); !ok && snapshot["projects"] != nil {
		return nil, errors.New("Relay returned an invalid project list")
	}
	for _, item := range array(snapshot["projects"]) {
		row := object(item)
		if id != "" && row["id"] != id {
			continue
		}
		if row["archived"] == true || !projects.ValidID(text(row["id"])) || text(row["name"]) == "" {
			return nil, errors.New("Relay returned an invalid project snapshot")
		}
		var linked projects.Context
		raw, err := json.Marshal(row)
		if err != nil || json.Unmarshal(raw, &linked) != nil || linked.Revision < 1 {
			return nil, errors.New("Relay returned invalid project context")
		}
		out = append(out, linked)
	}
	if data, err := json.Marshal(out); err != nil || len(data) > projects.ContextBudget {
		return nil, errors.New("Relay returned oversized project context")
	}
	if id != "" && len(out) == 0 {
		if rows := array(snapshot["projects"]); len(rows) > 0 && object(rows[0])["omittedProjects"] != nil {
			return nil, errors.New("this project is outside the brief. Check the task’s linked projects in Relay")
		}
		return nil, errors.New("this task has no active context for that project")
	}
	return out, nil
}

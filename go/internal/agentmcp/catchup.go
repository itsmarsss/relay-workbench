package agentmcp

import (
	"context"
	"fmt"
)

func runCatchUp(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
	value, err := s.Client.Call(ctx, "GET", "/api/catch-up", nil, nil)
	if err != nil {
		return nil, "", err
	}
	limit := 10
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	view, counts := object(value), map[string]int{}
	out := map[string]any{"counts": counts}
	copyKeys(out, view, "at", "lastSeenAt")
	groups := []any{}
	for _, row := range array(view["groups"]) {
		group := object(row)
		id, items := text(group["id"]), array(group["items"])
		counts[id] = len(items)
		if only := text(args["group"]); only != "" && only != id {
			continue
		}
		shown := []any{}
		for _, item := range items[:min(limit, len(items))] {
			// Repeated detail belongs in task_brief.
			task := object(item)
			delete(task, "moreChanges")
			shown = append(shown, task)
		}
		groups = append(groups, map[string]any{"id": id, "tasks": shown, "omitted": len(items) - len(shown)})
	}
	out["groups"] = groups
	return out, fmt.Sprintf("%d need the person, %d changed, %d being worked on, %d look stuck.", counts["needsYou"], counts["changed"], counts["working"], counts["quiet"]), nil
}

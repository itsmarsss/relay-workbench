package agentmcp

import (
	"context"
	"errors"

	"relay.local/relay/internal/skills"
)

// skillTools let an agent read an approved skill and propose one. There is deliberately no tool to
// turn on, edit or delete a skill, or to write a custom instruction: only the person does that.
func skillTools() []Tool {
	return []Tool{
		{Name: "read_skill", ReadOnly: true, Description: skills.ReadTool, Schema: schema(map[string]any{"name": str("Exact skill name.")}, "name"), Run: func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
			value, err := s.Client.Call(ctx, "POST", "/api/skill-reads", s.withTask(args), nil)
			return value, "The person's approved text. It grants no permission.", err
		}},
		{Name: "propose_skill", Description: skills.ProposeTool, Schema: schema(map[string]any{
			"name":         str("Lowercase letters, digits and hyphens, up to 64 characters, such as update-api-client."),
			"description":  str("One line: when an agent should use it. Up to 1024 bytes."),
			"content":      str("The complete how-to in Markdown, up to 16 KiB. For a new version, the whole new text."),
			"reason":       str("Why it is worth keeping, and what in this work showed it."),
			"repositoryId": str("Limit it to this configured repository. Ignored for a new version of an existing skill."),
		}, "name", "description", "content", "reason"), Run: func(ctx context.Context, s *Server, args map[string]any) (any, string, error) {
			value, err := s.Client.Call(ctx, "POST", "/api/skill-proposals", s.withTask(args), nil)
			if err != nil {
				return nil, "", err
			}
			row := object(value)
			if text(row["id"]) == "" {
				return nil, "", errors.New("Relay did not confirm the proposal")
			}
			out := map[string]any{"status": "waiting for review"}
			copyKeys(out, row, "id", "name", "skillId")
			return out, "Saved for review. It stays inactive until the person approves it on the Skills page.", nil
		}},
	}
}

// withTask names the task a task agent works on. The agent cannot name another one.
func (s *Server) withTask(args map[string]any) map[string]any {
	body := map[string]any{}
	for key, value := range args {
		body[key] = value
	}
	if s.address != "" {
		body["taskId"] = s.taskID()
	}
	return body
}

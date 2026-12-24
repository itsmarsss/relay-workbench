package agentmcp

import (
	"net/http"
	"strings"
	"testing"
)

func TestAgentsCanOnlyReadAndProposeSkills(t *testing.T) {
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		if r.URL.Path == "/api/skill-reads" && body["taskId"] == idC {
			return 200, map[string]any{"name": body["name"], "version": 2, "content": "Steps"}
		}
		if r.URL.Path == "/api/skill-proposals" && body["taskId"] == idC {
			return 201, map[string]any{"id": "p", "name": body["name"]}
		}
		return 404, map[string]any{"error": "unexpected"}
	})
	_ = fake
	names := func() string {
		out := []string{}
		for _, tool := range s.tools {
			if strings.Contains(tool.Name, "skill") || strings.Contains(tool.Name, "instruction") {
				out = append(out, tool.Name)
			}
		}
		return strings.Join(out, " ")
	}
	if names() != "read_skill propose_skill" {
		t.Fatal(names())
	}
	if err := s.scopeToTask("task:" + idC); err != nil {
		t.Fatal(err)
	}
	if names() != "read_skill propose_skill" {
		t.Fatal(names())
	}
	if _, message, failed := callTool(t, s, "read_skill", map[string]any{"name": "trace"}); failed {
		t.Fatal(message)
	}
	proposal := map[string]any{"name": "trace", "description": "d", "content": "c", "reason": "r"}
	if _, message, failed := callTool(t, s, "propose_skill", proposal); failed || !strings.Contains(message, "inactive until the person approves") {
		t.Fatal(message)
	}
	proposal["enabled"] = true
	if _, _, failed := callTool(t, s, "propose_skill", proposal); !failed {
		t.Fatal("accepted enabled")
	}
	if _, _, failed := callTool(t, s, "read_skill", map[string]any{"name": "trace", "taskId": idC}); !failed {
		t.Fatal("an agent chose another task")
	}
}

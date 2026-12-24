//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"relay.local/relay/internal/skills"
)

func TestChatSkillsAreScopedReadableAndRevocable(t *testing.T) {
	s, db, _ := fixture(t)
	const id = "550e8400-e29b-41d4-a716-446655440000"
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Task","status":"draft","repository":{"id":"api"}}`), nil); err != nil {
		t.Fatal(err)
	}
	add := func(fields map[string]any) skills.Record {
		t.Helper()
		fields["enabled"] = true
		row, err := skills.Save(db, "", fields)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	rule := add(map[string]any{"kind": "instruction", "name": "Chat rule", "content": "Answer first.", "stages": []any{"chat"}})
	add(map[string]any{"kind": "instruction", "name": "Plan rule", "content": "Only for plans.", "stages": []any{"plan"}})
	add(map[string]any{"kind": "skill", "name": "api-client", "description": "Client work", "content": "Regenerate it.", "scope": "repository", "targetId": "api"})
	add(map[string]any{"kind": "skill", "name": "web-only", "description": "Web work", "content": "Web text.", "scope": "repository", "targetId": "web"})
	side, err := s.Create("Side", id)
	if err != nil {
		t.Fatal(err)
	}
	message := Message{ID: "m", Question: "/api-client and go"}
	if _, err = s.update(side.ID, func(c *Chat) error { c.Messages = append(c.Messages, message); return nil }); err != nil {
		t.Fatal(err)
	}
	text, err := s.giveSkills(side, message, askPrompt)
	if err != nil || !strings.Contains(text, "Answer first.") || !strings.Contains(text, "Regenerate it.") || strings.Contains(text, "Only for plans.") || strings.Contains(text, "web-only") {
		t.Fatalf("%q %v", text, err)
	}
	if saved, _ := s.Get(side.ID); saved.Messages[0].GivenSkills == nil || len(saved.Messages[0].GivenSkills.Given) != 2 {
		t.Fatal("the message has no receipt")
	}
	ctx := context.Background()
	if value, err := s.call(ctx, side, "read_skill", map[string]any{"name": "api-client"}); err != nil || obj(value)["content"] != "Regenerate it." {
		t.Fatalf("%v %v", value, err)
	}
	if _, err = s.call(ctx, side, "read_skill", map[string]any{"name": "web-only"}); err == nil {
		t.Fatal("a task chat read another repository's skill")
	}
	proposal := map[string]any{"name": "new-one", "description": "When new", "content": "Steps", "reason": "Reusable"}
	if _, err = s.call(ctx, side, "propose_skill", proposal); err == nil {
		t.Fatal("a read-only side chat proposed a skill")
	}
	operator := side
	operator.Mode = operatorMode
	if _, err = s.call(ctx, operator, "propose_skill", proposal); err != nil {
		t.Fatal(err)
	}
	if _, err = s.call(ctx, operator, "read_skill", map[string]any{"name": "new-one"}); err == nil {
		t.Fatal("a proposal was readable before approval")
	}
	for _, chat := range []Chat{side, operator} {
		has := false
		for _, tool := range s.chatTools(chat) {
			has = has || tool.Name == "propose_skill"
		}
		if has != (chat.Mode == operatorMode) {
			t.Fatal("wrong tools for", chat.Mode)
		}
	}
	if _, err = skills.Save(db, rule.ID, map[string]any{"revision": 1.0, "enabled": false}); err != nil {
		t.Fatal(err)
	}
	if text, err = s.giveSkills(side, message, askPrompt); err != nil || strings.Contains(text, "Answer first.") {
		t.Fatal("a later turn kept a revoked instruction", err)
	}
}

func TestChatsUseOneWritingStyle(t *testing.T) {
	for name, rules := range map[string]string{"ask": askPrompt, "operator": operatorPrompt(Chat{}, "/work"), "project": operatorPrompt(Chat{ProjectID: "p"}, "/work"), "orchestrator": operatorPrompt(Chat{Orchestrator: true}, "/work")} {
		if strings.Count(rules, skills.DefaultWritingStyle) != 1 {
			t.Fatalf("%s has %d built-in styles to replace", name, strings.Count(rules, skills.DefaultWritingStyle))
		}
	}
}

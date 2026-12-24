package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDirectSettingsOnlyAddRelaysCheck(t *testing.T) {
	c := &Coordinator{worker: "/opt/it's here/relay-go"}
	raw := c.directSettings(map[string]any{"workspaceAgent": map[string]any{"confirmCommands": []any{"git log"}}})
	var value map[string]any
	if err := json.Unmarshal([]byte(raw), &value); err != nil || len(value) != 1 {
		t.Fatalf("settings: %s %v", raw, err)
	}
	entry := object(array(object(value["hooks"])["PreToolUse"])[0])
	command := text(object(array(entry["hooks"])[0])["command"])
	if command != `'/opt/it'\''s here/relay-go' --internal-direct-hook '["git log"]'` || !strings.Contains(text(entry["matcher"]), "Bash") {
		t.Fatalf("hook: %v", entry)
	}
	if strings.Contains(raw, "permission") || strings.Contains(raw, "bypass") {
		t.Fatal("the launch changes Claude's own permissions")
	}
	if none := c.directSettings(map[string]any{}); !strings.Contains(none, "null") && !strings.Contains(none, "[]") {
		t.Fatalf("no rules: %s", none)
	}
}

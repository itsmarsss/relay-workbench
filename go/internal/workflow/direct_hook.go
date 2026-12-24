package workflow

import (
	"encoding/json"
	"strings"
)

// DirectHookFlag runs Relay's check for a Claude terminal the person opened (assistant.DirectHook).
const DirectHookFlag = "--internal-direct-hook"

// directSettings makes a Claude terminal skip its own question for steps Relay knows to be plain
// reads, Git steps that can be undone, or edits inside the checkout. Everything else, the person's
// own deny and ask rules included, stays with Claude. It applies to this launch only; no Claude
// settings file is read or written.
func (c *Coordinator) directSettings(config map[string]any) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	rules, _ := json.Marshal(array(object(config["workspaceAgent"])["confirmCommands"]))
	command := quote(c.worker) + " " + DirectHookFlag + " " + quote(string(rules))
	raw, _ := json.Marshal(map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "Bash|Edit|MultiEdit|Write|NotebookEdit",
		"hooks":   []any{map[string]any{"type": "command", "command": command, "timeout": 20}},
	}}}})
	return string(raw)
}

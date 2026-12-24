package workflow

import (
	"encoding/json"
	"relay.local/relay/internal/agentmail"
	"relay.local/relay/internal/notebook"
	"relay.local/relay/internal/store"
)

func coordinationPrompt(db *store.Store, id, provider string) (string, error) {
	address := "task:" + id
	inbox, err := agentmail.Context(db, address)
	if err != nil {
		return "", err
	}
	notes, err := notebook.Context(db, address)
	if err != nil {
		return "", err
	}
	tools := ""
	if provider == "claude" || provider == "codex" {
		tools = " Reach them with the Relay MCP tools agent_directory, agent_inbox and message_agent."
	}
	rules := "OTHER AGENTS\nYour address is " + address + ". " + agentmail.Rules + tools
	content := map[string]any{}
	if data, _ := json.Marshal(inbox); len(data) > len("null") {
		content["inbox"] = inbox
	}
	if notes.Markdown != "" || len(notes.Links) > 0 {
		content["notebook"] = notes
		rules += " " + notebook.Rules
	}
	if len(content) == 0 {
		return rules, nil
	}
	packet, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	return rules + "\n" + string(packet), nil
}

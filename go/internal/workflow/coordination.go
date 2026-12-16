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
	packet, err := json.Marshal(map[string]any{"address": address, "inbox": inbox, "notebook": notes})
	if err != nil {
		return "", err
	}
	tools := ""
	if provider == "claude" || provider == "codex" {
		tools = " Use Relay MCP agent_directory, agent_inbox and message_agent for relevant handoffs. Read the latest notes with read_notebook before using update_notebook. Never change a person's notes without their request."
	}
	return agentmail.Rules + " " + notebook.Rules + tools + "\n" + string(packet) + "\n", nil
}

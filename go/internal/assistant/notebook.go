package assistant

import (
	"errors"
	"strings"

	"relay.local/relay/internal/agentmail"
	"relay.local/relay/internal/notebook"
	"relay.local/relay/internal/projects"
)

func ownNotebook(c Chat) string {
	if c.TaskID != "" {
		return "task:" + c.TaskID
	}
	return agentAddress(c)
}

func notebookAddress(chat Chat, project *projects.Project, input map[string]any) (string, error) {
	address := ownNotebook(chat)
	if raw, ok := input["address"]; ok {
		address = text(raw)
	}
	if !agentmail.Valid(address) {
		return "", agentmail.ErrAddress
	}
	if address == ownNotebook(chat) {
		return address, nil
	}
	if chat.TaskID != "" {
		return "", errors.New("a task conversation uses its own notebook")
	}
	if project != nil {
		id, task := strings.CutPrefix(address, "task:")
		if !task || checkMembership(project, id) != nil {
			return "", errors.New("choose this project's notebook or one of its linked tasks")
		}
	}
	return address, nil
}

func (s *Service) addNotebook(chat Chat, state map[string]any) error {
	address := ownNotebook(chat)
	if !agentmail.Valid(address) {
		return nil
	}
	page, err := notebook.Context(s.Store, address)
	if err != nil {
		return err
	}
	if page.Markdown != "" || len(page.Links) > 0 {
		state["notebookAddress"], state["notebook"], state["notebookRules"] = address, page, notebook.Rules
	}
	return nil
}

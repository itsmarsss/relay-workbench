package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"relay.local/relay/internal/projects"
)

func (s *Service) chatProject(id string, active bool) (projects.Project, error) {
	var project projects.Project
	if !projects.ValidID(id) {
		return project, errors.New("choose a valid project")
	}
	raw, exists, err := s.Store.GetMeta(projects.Key(id))
	if err != nil {
		return project, err
	}
	if !exists {
		return project, os.ErrNotExist
	}
	project, err = projects.Decode(raw)
	if err != nil || project.ID != id {
		return project, errors.New("invalid stored project")
	}
	if active && project.Archived {
		return project, errors.New("restore this project to continue its conversation")
	}
	return project, nil
}

// One chat per scope. Opening it never starts a provider or resets the history.
// Use random IDs so a stale tab cannot send to a replacement after deletion.
func (s *Service) openOrchestrator(body map[string]any) (Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Chat{}, errors.New("Relay is closing")
	}
	if v, set := body["taskId"]; set && v != "" {
		return Chat{}, errors.New("choose the Relay workspace or one project")
	}
	if v, set := body["mode"]; set && v != operatorMode {
		return Chat{}, errors.New("orchestrators use operator mode")
	}
	projectID := text(body["projectId"])
	name := strings.TrimSpace(text(body["name"]))
	if len(name) > 100 || strings.ContainsRune(name, 0) {
		return Chat{}, errors.New("invalid conversation name")
	}
	if _, set := body["projectId"]; set {
		if _, err := s.chatProject(projectID, true); err != nil {
			return Chat{}, err
		}
		if name == "" {
			name = "Project orchestrator"
		}
	} else if name == "" {
		name = "Relay orchestrator"
	}
	rows, err := s.list("", projectID)
	if err != nil {
		return Chat{}, err
	}
	for _, c := range rows {
		if c.Orchestrator {
			if c.Mode != operatorMode {
				return Chat{}, errors.New("invalid stored orchestrator")
			}
			return c, nil
		}
	}
	at := now()
	c := Chat{ID: uuid(), Name: name, ProjectID: projectID, Orchestrator: true, Mode: operatorMode, Revision: 1, CreatedAt: at, UpdatedAt: at, Messages: []Message{}}
	encoded, err := json.Marshal(c)
	if err == nil {
		err = s.Store.SetMeta("assistant:chat:"+c.ID, string(encoded))
	}
	if err == nil {
		s.Store.NotifyChange()
	}
	return c, err
}

func (s *Service) activeScope(c Chat) (*projects.Project, error) {
	if c.ProjectID == "" {
		return nil, nil
	}
	if !c.Orchestrator || c.Mode != operatorMode || c.TaskID != "" {
		return nil, errors.New("invalid project conversation")
	}
	p, err := s.chatProject(c.ProjectID, true)
	return &p, err
}

func checkMembership(p *projects.Project, ids ...string) error {
	if p == nil {
		return nil
	}
	for _, id := range ids {
		matched := false
		for _, link := range p.Tasks {
			if link.TaskID == id {
				matched = true
				break
			}
		}
		if !matched {
			return errors.New("project conversations can only use linked tasks")
		}
	}
	return nil
}

func (s *Service) watchProject(ctx context.Context, cancel context.CancelFunc, changes <-chan struct{}, projectID string) {
	var previous string
	for {
		raw, ok, err := s.Store.GetMeta(projects.Key(projectID))
		if err != nil || !ok {
			cancel()
			return
		}
		if previous != raw {
			project, err := projects.Decode(raw)
			if err != nil || project.ID != projectID || project.Archived {
				cancel()
				return
			}
			previous = raw
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				return
			}
		}
	}
}

func agentAddress(chat Chat) string {
	if chat.ProjectID != "" {
		return "project:" + chat.ProjectID
	}
	return "relay"
}

// The scope on the saved chat determines the sender. The model never selects a
// sender or a different inbox. Apply this to tool discovery and direct calls.
func allowedTool(c Chat, name string) bool {
	if name == "update_notebook" {
		return c.Mode == operatorMode
	}
	if name == "read_notebook" {
		return true
	}
	if name == "message_agent" || name == "agent_inbox" || name == "agent_directory" {
		return c.Orchestrator && c.Mode == operatorMode && c.TaskID == ""
	}
	if c.ProjectID == "" {
		return true
	}
	switch name {
	case "list_tasks", "get_task", "read_task_activity", "read_task_changes", "read_task_history",
		"read_attachment", "read_memory", "search_conversation", "list_files", "read_file", "search", "git_inspect",
		"create_draft", "run_task_action", "read_skill":
		return true
	}
	return false
}

func (s *Service) toolScope(chat Chat, name string, input map[string]any) (*projects.Project, error) {
	if !allowedTool(chat, name) {
		return nil, errors.New("tool unavailable in this conversation")
	}
	p, err := s.activeScope(chat)
	if err != nil || p == nil {
		return p, err
	}
	if err = checkMembership(p, taskIDs(chat, input)...); err != nil {
		return nil, err
	}
	if name == "read_notebook" || name == "update_notebook" {
		if _, err := notebookAddress(chat, p, input); err != nil {
			return nil, err
		}
	}
	if name == "message_agent" && input["target"] != "relay" {
		id, task := strings.CutPrefix(text(input["target"]), "task:")
		if !task || checkMembership(p, id) != nil {
			return nil, errors.New("address relay or a task linked to this project")
		}
	}
	return p, nil
}

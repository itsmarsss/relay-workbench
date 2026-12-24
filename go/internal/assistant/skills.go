package assistant

import (
	"encoding/json"
	"errors"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/skills"
)

// skillRepositories are those of the chat's task, or of the tasks mentioned in the message.
func (s *Service) skillRepositories(chat Chat, mentions []string) []string {
	ids := append([]string{}, mentions...)
	if chat.TaskID != "" {
		ids = append(ids, chat.TaskID)
	}
	repositories := []string{}
	for _, id := range ids {
		var value map[string]any
		if raw, err := s.Store.Get(id); err == nil && json.Unmarshal(raw, &value) == nil {
			repositories = append(repositories, memory.RepositoryIDs(value)...)
		}
	}
	return repositories
}

// giveSkills returns the writing style, custom instructions and skills for one turn, and records
// what the turn received on its message. Every turn sends them afresh, so an entry that was turned
// off stops applying to a conversation already under way.
func (s *Service) giveSkills(chat Chat, message Message) (string, error) {
	packet, err := skills.Select(s.Store, skills.Request{Place: skills.Chat, TaskID: chat.TaskID, Repositories: s.skillRepositories(chat, message.Mentions), Message: message.Question, CanRead: true})
	if err != nil {
		return "", err
	}
	if !packet.Empty() {
		if err := s.updateMessage(chat.ID, message.ID, func(_ *Chat, m *Message) { m.GivenSkills = &packet }); err != nil {
			return "", err
		}
		packet.Started(s.Store, skills.Use{RunID: message.ID, TaskID: chat.TaskID, ChatID: chat.ID, Stage: skills.Chat})
	}
	return packet.WritingStyle(skills.DefaultWritingStyle) + packet.Prompt, nil
}

// readSkill serves a task chat what applies to its repositories. A workspace chat can work on any.
func (s *Service) readSkill(chat Chat, name string) (any, error) {
	var repositories []string
	if chat.TaskID != "" {
		repositories = s.skillRepositories(chat, nil)
	}
	row, err := skills.Read(s.Store, name, repositories, skills.Use{RunID: s.runningMessage(chat.ID), TaskID: chat.TaskID, ChatID: chat.ID, Stage: skills.Chat})
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": row.Name, "version": row.Version, "content": row.Content}, nil
}

func (s *Service) proposeSkill(chat Chat, input, config map[string]any) (any, error) {
	if chat.TaskID != "" && chat.Mode != operatorMode {
		return nil, errors.New("side chats cannot propose skills")
	}
	scope, target, err := skills.RepositoryScope(config, text(input["repositoryId"]))
	if err != nil {
		return nil, err
	}
	row, err := skills.Propose(s.Store, skills.Proposal{Scope: scope, TargetID: target, Name: text(input["name"]), Description: text(input["description"]), Content: text(input["content"]), Reason: text(input["reason"]), Source: skills.Source{TaskID: chat.TaskID, Stage: skills.Chat}})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": row.ID, "name": row.Name, "status": "waiting for the person's review on the Skills page"}, nil
}

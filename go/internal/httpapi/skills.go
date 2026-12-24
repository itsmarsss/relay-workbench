package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/skills"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
)

type skillEntry struct {
	skills.Record
	Uses []skills.Use `json:"uses"`
}

// skillRoute serves the Skills page and the two things agents may do: read an approved skill and
// propose one. Only the page's own requests create, edit, turn on or delete an entry.
func (s *Server) skillRoute(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/tasks/") && strings.HasSuffix(path, "/skills") {
		s.taskSkills(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/api/tasks/"), "/skills"))
		return true
	}
	library := path == "/api/skills" || strings.HasPrefix(path, "/api/skills/")
	proposals := path == "/api/skill-proposals" || strings.HasPrefix(path, "/api/skill-proposals/")
	if !library && !proposals && path != "/api/skill-reads" {
		return false
	}
	if r.Method == "GET" && path == "/api/skills" {
		value, err := s.skillLibrary()
		result(w, value, err, 200)
		return true
	}
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return true
	}
	body, err := requestObject(w, r)
	if err != nil {
		respond(w, 400, map[string]string{"error": "Invalid skill request"})
		return true
	}
	id := ""
	if parts := strings.Split(strings.TrimPrefix(path, "/api/"), "/"); len(parts) == 2 && len(parts[1]) <= 64 {
		id = parts[1]
	} else if len(parts) != 1 {
		respond(w, 400, map[string]string{"error": "Invalid skill ID"})
		return true
	}
	switch {
	case path == "/api/skill-reads" && r.Method == "POST":
		value, err := s.readSkill(body)
		result(w, value, err, 200)
	case proposals && r.Method == "POST" && id == "":
		value, err := s.proposeSkill(body)
		result(w, value, err, 201)
	case proposals && r.Method == "DELETE" && id != "":
		result(w, map[string]bool{"dismissed": true}, skills.Dismiss(s.store, id), 200)
	case library && (r.Method == "POST" && id == "" || r.Method == "PATCH" && id != ""):
		if err := s.checkSkillTarget(id, body); err != nil {
			result(w, nil, err, 200)
			return true
		}
		row, err := skills.Save(s.store, id, body)
		result(w, row, err, 200)
	case library && r.Method == "DELETE" && id != "":
		revision, ok := body["revision"].(float64)
		if !ok || revision != float64(int(revision)) || len(body) != 1 {
			respond(w, 400, map[string]string{"error": "Skill revision required"})
			return true
		}
		result(w, map[string]bool{"deleted": true}, skills.Delete(s.store, id, int(revision)), 200)
	default:
		respond(w, 405, map[string]string{"error": "Unsupported skill method"})
	}
	return true
}

func (s *Server) skillLibrary() (map[string]any, error) {
	rows, err := skills.List(s.store)
	if err != nil {
		return nil, err
	}
	uses, err := skills.Uses(s.store)
	if err != nil {
		return nil, err
	}
	proposals, err := skills.Proposals(s.store)
	if err != nil {
		return nil, err
	}
	entries := make([]skillEntry, 0, len(rows))
	for _, row := range rows {
		recent := uses[row.ID]
		if recent == nil {
			recent = []skills.Use{}
		}
		entries = append(entries, skillEntry{row, recent})
	}
	return map[string]any{"entries": entries, "proposals": proposals, "defaultStyle": skills.DefaultWritingStyle}, nil
}

// A repository that is gone can keep a disabled entry, which can then be moved or deleted.
func (s *Server) checkSkillTarget(id string, body map[string]any) error {
	row := skills.Record{Scope: "global"}
	if id != "" {
		raw, exists, err := s.store.GetMeta(skills.Prefix + id)
		if err != nil {
			return err
		}
		if !exists || json.Unmarshal([]byte(raw), &row) != nil {
			return store.ErrMetadataChanged
		}
	}
	patch, err := json.Marshal(body)
	if err != nil || json.Unmarshal(patch, &row) != nil {
		return errors.New("invalid skill fields")
	}
	if row.Scope != "repository" || !row.Enabled {
		return nil
	}
	config, err := (task.ConfigurationService{Store: s.store}).Read()
	if err == nil && !skills.KnownRepository(config.Value, row.TargetID) {
		err = errors.New("choose a configured repository")
	}
	return err
}

// skillFields reads string fields and refuses any other.
func skillFields(body map[string]any, allowed ...string) (map[string]string, error) {
	out := map[string]string{}
	for key, value := range body {
		known := false
		for _, name := range allowed {
			known = known || name == key
		}
		text, ok := value.(string)
		if !known || !ok {
			return nil, errors.New("unexpected skill field: " + key)
		}
		out[key] = text
	}
	return out, nil
}

func (s *Server) skillTask(id string) (json.RawMessage, map[string]any, error) {
	if !taskID.MatchString(id) {
		return nil, nil, errors.New("invalid task ID")
	}
	raw, err := s.store.Get(id)
	if err != nil {
		return nil, nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, nil, errors.New("invalid task")
	}
	return raw, value, nil
}

// readSkill gives an agent the approved text as it is now. A skill turned off during a run is
// refused from then on. The task's activity shows what was read.
func (s *Server) readSkill(body map[string]any) (any, error) {
	fields, err := skillFields(body, "name", "taskId")
	if err != nil {
		return nil, err
	}
	var repositories []string
	use := skills.Use{Stage: "external"}
	if id := fields["taskId"]; id != "" {
		raw, value, err := s.skillTask(id)
		if err != nil {
			return nil, err
		}
		repositories = append([]string{}, memory.RepositoryIDs(value)...)
		run := runningAuthor(raw)
		use = skills.Use{TaskID: id, RunID: run.AttemptID, Stage: run.Stage}
		if run.AttemptID == "" {
			use.Stage = skills.Chat
		}
	}
	row, err := skills.Read(s.store, fields["name"], repositories, use)
	if err != nil {
		return nil, err
	}
	if use.RunID != "" {
		event, _ := json.Marshal(map[string]any{"type": "activity", "source": "relay", "stage": use.Stage, "attemptId": use.RunID, "summary": "Read the skill " + row.Name + "."})
		_, _ = s.store.Event(use.TaskID, event)
	}
	return map[string]any{"name": row.Name, "version": row.Version, "content": row.Content}, nil
}

func (s *Server) proposeSkill(body map[string]any) (any, error) {
	fields, err := skillFields(body, "name", "description", "content", "reason", "repositoryId", "taskId")
	if err != nil {
		return nil, err
	}
	config, err := (task.ConfigurationService{Store: s.store}).Read()
	if err != nil {
		return nil, err
	}
	scope, target, err := skills.RepositoryScope(config.Value, fields["repositoryId"])
	if err != nil {
		return nil, err
	}
	source := skills.Source{}
	if id := fields["taskId"]; id != "" {
		raw, _, err := s.skillTask(id)
		if err != nil {
			return nil, err
		}
		source = skills.Source{TaskID: id, Stage: runningAuthor(raw).Stage}
	}
	return skills.Propose(s.store, skills.Proposal{Scope: scope, TargetID: target, Name: fields["name"], Description: fields["description"], Content: fields["content"], Reason: fields["reason"], Source: source})
}

// taskSkills previews what the next stage of a task receives, and changes what it requires.
func (s *Server) taskSkills(w http.ResponseWriter, r *http.Request, id string) {
	_, value, err := s.skillTask(id)
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	switch r.Method {
	case "GET":
	case "PUT":
		if !s.authorized(r) {
			respond(w, 403, map[string]string{"error": "Session token required"})
			return
		}
		body, err := requestObject(w, r)
		if err != nil || len(body) != 1 {
			respond(w, 400, map[string]string{"error": "Provide the required skills"})
			return
		}
		kept, err := skills.Required(s.store, id)
		if err != nil {
			result(w, nil, err, 200)
			return
		}
		ids, err := skills.CheckRequired(s.store, body["required"], kept)
		if err == nil {
			err = skills.Require(s.store, id, ids)
		}
		if err != nil {
			result(w, nil, err, 200)
			return
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		respond(w, 405, map[string]string{"error": "Unsupported method"})
		return
	}
	stage, _ := value["stage"].(string)
	if place := r.URL.Query().Get("place"); place != "" {
		stage = place
	}
	route := stage
	if stage == "verify" {
		route = "implement"
	}
	routing, _ := value["routing"].(map[string]any)
	required, err := skills.Required(s.store, id)
	if err != nil {
		result(w, nil, err, 200)
		return
	}
	packet, err := skills.Select(s.store, skills.Request{Place: stage, TaskID: id, Repositories: memory.RepositoryIDs(value), CanRead: stage == skills.Chat || routing[route] != "pi"})
	prompt := strings.TrimSpace(packet.WritingStyle(skills.DefaultWritingStyle)) + "\n\n" + packet.Prompt
	result(w, map[string]any{"required": required, "place": stage, "given": packet.Given, "omitted": packet.Omitted, "prompt": prompt, "bytes": len(prompt)}, err, 200)
}

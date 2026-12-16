package projects

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"relay.local/relay/internal/store"
)

// A patch replaces the complete editable state. A missing field must never
// reset assignments, notes or people from a previous edit.
func Save(db *store.Store, id string, body map[string]any) (Project, error) {
	create := id == ""
	if !create && !ValidID(id) {
		return Project{}, errors.New("invalid project ID")
	}
	fields := []string{"name", "goal", "owner", "teams", "people", "notes", "archived", "tasks"}
	if !create {
		fields = append(fields, "revision")
		for _, key := range fields {
			if _, ok := body[key]; !ok {
				return Project{}, errors.New("send the complete project with its current revision")
			}
		}
	}
	for key, value := range body {
		if value == nil {
			return Project{}, errors.New("project fields cannot be null")
		}
		switch key {
		case "name", "goal", "owner", "teams", "people", "notes", "archived":
		case "revision":
			if create {
				return Project{}, errors.New("new projects cannot have a revision")
			}
		case "tasks":
			links, ok := value.([]any)
			if !ok {
				return Project{}, errors.New("provide a list of task links")
			}
			for _, item := range links {
				link, _ := item.(map[string]any)
				_, ok := link["assignee"].(string)
				if len(link) != 2 || link["taskId"] == nil || !ok {
					return Project{}, errors.New("each task needs its ID and assignee")
				}
			}
		default:
			return Project{}, errors.New("unexpected project field")
		}
	}
	row := Project{Tasks: []Link{}, Teams: []string{}, People: []string{}}
	raw, err := json.Marshal(body)
	if err != nil || json.Unmarshal(raw, &row) != nil {
		return Project{}, errors.New("invalid project fields")
	}
	row.Name = strings.TrimSpace(row.Name)
	prior := store.MetaSnapshot{}
	previous := map[string]string{}
	if create {
		var bytes [16]byte
		if _, err = rand.Read(bytes[:]); err != nil {
			return Project{}, err
		}
		id = hex.EncodeToString(bytes[:])
	} else {
		prior.Value, prior.Exists, err = db.GetMeta(Key(id))
		if err != nil {
			return Project{}, err
		}
		if !prior.Exists {
			return Project{}, os.ErrNotExist
		}
		saved, err := Decode(prior.Value)
		if err != nil || saved.ID != id {
			return Project{}, errors.New("invalid stored project")
		}
		if row.Revision != saved.Revision {
			return Project{}, ErrStale
		}
		for _, link := range saved.Tasks {
			previous[link.TaskID] = link.Assignee
		}
	}
	row.ID = id
	row.Revision++
	if err = validate(row); err != nil {
		return Project{}, err
	}
	check := []string{}
	for _, link := range row.Tasks {
		if assignee, exists := previous[link.TaskID]; !exists || link.Assignee != assignee {
			check = append(check, link.TaskID)
		}
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		return Project{}, err
	}
	if err = db.SaveProject(Key(id), prior, string(encoded), check); errors.Is(err, store.ErrMetadataChanged) {
		return Project{}, ErrStale
	} else if err != nil {
		return Project{}, err
	}
	return row, nil
}

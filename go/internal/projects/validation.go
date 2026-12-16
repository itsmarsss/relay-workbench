package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var projectID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var taskIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func Key(id string) string   { return Prefix + id }
func ValidID(id string) bool { return projectID.MatchString(id) }

var ErrStale = errors.New("project changed since it was opened. Refresh and review the latest version before saving")

func validate(row Project) error {
	if !ValidID(row.ID) || row.Revision < 1 || row.Revision >= 1<<31-1 {
		return errors.New("invalid project identity or revision")
	}
	if strings.TrimSpace(row.Name) == "" {
		return errors.New("enter a project name")
	}
	if row.Tasks == nil || row.Teams == nil || row.People == nil {
		return errors.New("provide lists of tasks, teams and people")
	}
	if len(row.Tasks) > 1000 || len(row.Teams) > 100 || len(row.People) > 500 {
		return errors.New("a project can have up to 1000 tasks, 100 teams and 500 people")
	}
	label := func(s string) bool { return !strings.ContainsAny(s, "\x00\r\n") && utf8.RuneCountInString(s) <= 160 }
	if !label(row.Name) || !label(row.Owner) {
		return errors.New("use at most 160 characters on one line for the project name and owner")
	}
	if strings.ContainsRune(row.Goal, 0) || strings.ContainsRune(row.Notes, 0) || utf8.RuneCountInString(row.Goal) > 4000 || utf8.RuneCountInString(row.Notes) > 16000 {
		return errors.New("use at most 4000 characters for the goal and 16000 for notes")
	}
	for _, group := range [][]string{row.Teams, row.People} {
		for _, item := range group {
			if !label(item) || strings.TrimSpace(item) == "" {
				return errors.New("team and person names must be 1 to 160 characters on one line")
			}
		}
	}
	seen := map[string]bool{}
	for _, link := range row.Tasks {
		if !taskIDPattern.MatchString(link.TaskID) || seen[link.TaskID] {
			return errors.New("link each task once using its full ID")
		}
		if !label(link.Assignee) {
			return errors.New("use at most 160 characters on one line for the assignee")
		}
		seen[link.TaskID] = true
	}
	return nil
}

// Decode strictly so updating a project cannot discard fields from an
// incompatible archive or carry unknown metadata into a prompt.
func Decode(raw string) (Project, error) {
	var row Project
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) || decoder.Decode(&row) != nil {
		return Project{}, errors.New("invalid project record")
	}
	if err := validate(row); err != nil {
		return Project{}, fmt.Errorf("invalid project record: %w", err)
	}
	return row, nil
}

// LinkDraft is called inside the task insertion transaction. Failure leaves
// both the project and the task table unchanged.
func LinkDraft(raw string, taskID string, revision int) (string, error) {
	row, err := Decode(raw)
	if err != nil {
		return "", err
	}
	if row.Revision != revision {
		return "", ErrStale
	}
	if row.Archived {
		return "", errors.New("restore this project before linking a new task")
	}
	row.Tasks = append(row.Tasks, Link{TaskID: taskID})
	row.Revision++
	if err = validate(row); err != nil {
		return "", err
	}
	data, err := json.Marshal(row)
	return string(data), err
}

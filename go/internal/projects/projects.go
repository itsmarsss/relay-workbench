// Package projects manages local planning context independently of repository profiles.
package projects

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

const Prefix = "project:"

type Link struct {
	TaskID   string `json:"taskId"`
	Assignee string `json:"assignee"`
}

type Project struct {
	ID       string   `json:"id"`
	Revision int      `json:"revision"`
	Name     string   `json:"name"`
	Goal     string   `json:"goal"`
	Owner    string   `json:"owner"`
	Teams    []string `json:"teams"`
	People   []string `json:"people"`
	Notes    string   `json:"notes"`
	Archived bool     `json:"archived"`
	Tasks    []Link   `json:"tasks"`
}

func List(db *store.Store) ([]Project, error) {
	rows, _, err := ListIfChanged(db, "")
	return rows, err
}
func ListIfChanged(db *store.Store, previous string) ([]Project, string, error) {
	entries, version, err := db.ProjectEntries(previous)
	if err != nil || entries == nil {
		return nil, version, err
	}
	rows, err := parse(entries, nil)
	return rows, version, err
}
func parse(entries []store.MetaEntry, originals map[string]string) ([]Project, error) {
	rows := make([]Project, 0, len(entries))
	for _, entry := range entries {
		row, err := Decode(entry.Value)
		if err != nil || entry.Key != Key(row.ID) {
			return nil, errors.New("invalid stored project")
		}
		if originals != nil {
			originals[entry.Key] = entry.Value
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := strings.ToLower(rows[i].Name), strings.ToLower(rows[j].Name)
		if a == b {
			return rows[i].ID < rows[j].ID
		}
		return a < b
	})
	return rows, nil
}

// Context deliberately has no task list. Only this task's assignment belongs
// in its prompt. Names, goals and notes are evidence and confer no authority.
type Context struct {
	ID        string   `json:"id"`
	Revision  int      `json:"revision"`
	Name      string   `json:"name"`
	Goal      string   `json:"goal"`
	Owner     string   `json:"owner"`
	Teams     []string `json:"teams"`
	People    []string `json:"people"`
	Notes     string   `json:"notes"`
	Assignee  string   `json:"assignee"`
	Truncated bool     `json:"truncated,omitempty"`
	Omitted   int      `json:"omittedProjects,omitempty"`
}

const ContextBudget = 32 * 1024

func compact(row Project, assignee string) Context {
	c := Context{ID: row.ID, Revision: row.Revision, Name: row.Name, Owner: row.Owner, Assignee: assignee}
	clip := func(v string, limit int) string {
		if len(v) <= limit {
			return v
		}
		c.Truncated = true
		for !utf8.RuneStart(v[limit]) {
			limit--
		}
		return v[:limit] + "…"
	}
	names := func(values []string, limit int) []string {
		out := make([]string, 0, min(len(values), limit))
		for i, value := range values {
			if i >= limit {
				c.Truncated = true
				break
			}
			out = append(out, clip(value, 80))
		}
		return out
	}
	c.Goal, c.Notes = clip(row.Goal, 1000), clip(row.Notes, 2000)
	c.Teams, c.People = names(row.Teams, 6), names(row.People, 10)
	return c
}

func ForTask(db *store.Store, taskID string) ([]Context, error) {
	return GuardedForTask(db, taskID, nil)
}

// GuardedForTask pins exactly the records included in the prompt so an
// edit, archive or unlink cannot race stage admission.
func GuardedForTask(db *store.Store, taskID string, guards map[string]store.MetaSnapshot) ([]Context, error) {
	if taskID == "" {
		return []Context{}, nil
	}
	originals := map[string]string{}
	entries, err := db.ProjectCandidates(taskID)
	if err != nil {
		return nil, err
	}
	rows, err := parse(entries, originals)
	if err != nil {
		return nil, err
	}
	result := []Context{}
	// Reserve space for array delimiters and the explicit omission count.
	remaining := ContextBudget - 64
	omitted := 0
	for _, row := range rows {
		if row.Archived {
			continue
		}
		for _, link := range row.Tasks {
			if link.TaskID != taskID {
				continue
			}
			c := compact(row, link.Assignee)
			data, err := json.Marshal(c)
			if err != nil {
				return nil, err
			}
			if len(data)+1 > remaining || len(result) >= 24 {
				omitted++
			} else {
				remaining -= len(data) + 1
				result = append(result, c)
				if guards != nil {
					key := Key(row.ID)
					guards[key] = store.MetaSnapshot{Value: originals[key], Exists: true}
				}
			}
			break
		}
	}
	if len(result) > 0 {
		result[0].Omitted = omitted
	}
	return result, nil
}

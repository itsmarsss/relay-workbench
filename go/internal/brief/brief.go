// Package brief keeps one current, size-limited account of a task that people and agents both read:
// where it stands, what comes next, what was decided and why, what was ruled out and what is open.
// Agents write it as part of a stage result or while they work. What a person decided is never
// written here: View derives it from the task's own record, so it cannot drift.
package brief

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

const Prefix = "brief:"

// Limits keep the brief readable in one glance and cheap to put in every prompt.
const (
	maxState  = 700
	maxNext   = 300
	maxText   = 400
	maxFacts  = 14
	maxRuled  = 10
	maxChoice = 12
	maxOpen   = 6
)

// Note is one line of the brief. ID is short ("f3") so an agent can name it to correct or close it.
type Note struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Evidence  string `json:"evidence,omitempty"`
	Why       string `json:"why,omitempty"`
	Rejected  string `json:"rejected,omitempty"`
	At        string `json:"at"`
	Stage     string `json:"stage,omitempty"`
	AttemptID string `json:"attemptId,omitempty"`
	// FromTask is the earlier task a note was carried over from.
	FromTask string `json:"fromTask,omitempty"`
}

type Record struct {
	Revision  int    `json:"revision"`
	State     string `json:"state"`
	Next      string `json:"next"`
	UpdatedAt string `json:"updatedAt,omitempty"`
	Stage     string `json:"stage,omitempty"`
	AttemptID string `json:"attemptId,omitempty"`
	Facts     []Note `json:"facts"`
	RuledOut  []Note `json:"ruledOut"`
	Decisions []Note `json:"decisions"`
	Questions []Note `json:"questions"`
	// Dropped counts notes that made room for newer ones. The run that wrote them keeps the original.
	Dropped int `json:"dropped,omitempty"`
	Seq     int `json:"seq"`
}

// Author identifies the run an update came from.
type Author struct{ Stage, AttemptID string }

var ErrChanged = errors.New("the brief changed; read it again before updating")

func empty() Record {
	return Record{Facts: []Note{}, RuledOut: []Note{}, Decisions: []Note{}, Questions: []Note{}}
}

func Key(taskID string) string { return Prefix + taskID }

func Decode(raw string) (Record, error) {
	row := empty()
	if json.Unmarshal([]byte(raw), &row) != nil || row.Revision < 1 {
		return empty(), errors.New("invalid stored brief")
	}
	return row, nil
}

func Read(db *store.Store, taskID string) (Record, store.MetaSnapshot, error) {
	raw, exists, err := db.GetMeta(Key(taskID))
	snapshot := store.MetaSnapshot{Value: raw, Exists: exists}
	if err != nil || !exists {
		return empty(), snapshot, err
	}
	row, err := Decode(raw)
	return row, snapshot, err
}

func clip(value any, limit int) string {
	text, _ := value.(string)
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}

func same(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, ". "), strings.TrimRight(b, ". "))
}

func (r *Record) add(list *[]Note, prefix string, limit int, note Note) {
	if note.Text == "" {
		return
	}
	for i := range *list {
		if same((*list)[i].Text, note.Text) {
			if note.Evidence != "" {
				(*list)[i].Evidence = note.Evidence
			}
			return
		}
	}
	r.Seq++
	note.ID = fmt.Sprintf("%s%d", prefix, r.Seq)
	*list = append(*list, note)
	if extra := len(*list) - limit; extra > 0 {
		*list = append([]Note{}, (*list)[extra:]...)
		r.Dropped += extra
	}
}

func remove(list []Note, ids map[string]bool) []Note {
	kept := []Note{}
	for _, note := range list {
		if !ids[note.ID] {
			kept = append(kept, note)
		}
	}
	return kept
}

// Apply merges an agent's update. State and next replace; lists add; close removes notes that were
// wrong or answered. Fields that are missing or malformed change nothing: a sloppy update must never
// fail the work it describes. It reports whether anything changed.
func Apply(row Record, update any, author Author, now time.Time) (Record, bool) {
	fields, ok := update.(map[string]any)
	if !ok {
		return row, false
	}
	before, _ := json.Marshal(row)
	at := now.UTC().Format("2006-01-02T15:04:05.000Z")
	base := Note{At: at, Stage: author.Stage, AttemptID: author.AttemptID}
	closing := map[string]bool{}
	for _, value := range list(fields["close"]) {
		if id, _ := value.(string); id != "" {
			closing[id] = true
		}
	}
	if len(closing) > 0 {
		row.Facts, row.RuledOut = remove(row.Facts, closing), remove(row.RuledOut, closing)
		row.Decisions, row.Questions = remove(row.Decisions, closing), remove(row.Questions, closing)
	}
	if state := clip(fields["state"], maxState); state != "" {
		row.State = state
	}
	if next := clip(fields["next"], maxNext); next != "" {
		row.Next = next
	}
	// Copy before appending: the caller's record must not change under it.
	row.Facts, row.RuledOut = append([]Note{}, row.Facts...), append([]Note{}, row.RuledOut...)
	row.Decisions, row.Questions = append([]Note{}, row.Decisions...), append([]Note{}, row.Questions...)
	each := func(key string, fn func(map[string]any, Note)) {
		for i, value := range list(fields[key]) {
			if i == 8 {
				return
			}
			if plain, isText := value.(string); isText {
				value = map[string]any{"text": plain}
			}
			if item, isObject := value.(map[string]any); isObject {
				note := base
				note.Text = clip(item["text"], maxText)
				fn(item, note)
			}
		}
	}
	each("facts", func(item map[string]any, note Note) {
		note.Evidence = clip(item["evidence"], maxText)
		row.add(&row.Facts, "f", maxFacts, note)
	})
	each("ruledOut", func(item map[string]any, note Note) {
		note.Why = clip(item["why"], maxText)
		row.add(&row.RuledOut, "r", maxRuled, note)
	})
	each("decisions", func(item map[string]any, note Note) {
		note.Why, note.Rejected = clip(item["why"], maxText), clip(item["rejected"], maxText)
		row.add(&row.Decisions, "d", maxChoice, note)
	})
	each("questions", func(_ map[string]any, note Note) { row.add(&row.Questions, "q", maxOpen, note) })
	after, _ := json.Marshal(row)
	if string(before) == string(after) {
		return row, false
	}
	row.Revision++
	row.UpdatedAt, row.Stage, row.AttemptID = at, author.Stage, author.AttemptID
	return row, true
}

// Inherit is the brief a task starts with when it continues another from a point in the past. What
// was ruled out stays ruled out, whenever that was learned. Facts learned after that point may
// describe files the continuation does not have, so they stay behind. Where the other task stood
// and what it was asking are its own. It reports whether there was anything to carry over.
func Inherit(row Record, taskID, until string) (Record, bool) {
	out := empty()
	carry := func(notes []Note, until string) []Note {
		kept := []Note{}
		for _, note := range notes {
			if until != "" && note.At > until {
				continue
			}
			if note.FromTask == "" {
				note.FromTask = taskID
			}
			kept = append(kept, note)
		}
		return kept
	}
	out.Facts, out.RuledOut = carry(row.Facts, until), carry(row.RuledOut, "")
	// Ids stay as they were, so new notes must not reuse them.
	out.Revision, out.Seq = 1, row.Seq
	return out, len(out.Facts)+len(out.RuledOut) > 0
}

// Prepare returns the guard and write that commit an update together with a stage result.
func Prepare(db *store.Store, taskID string, update any, author Author, now time.Time) (guards map[string]store.MetaSnapshot, writes map[string]string, err error) {
	row, snapshot, err := Read(db, taskID)
	if err != nil {
		return nil, nil, err
	}
	next, changed := Apply(row, update, author, now)
	if !changed {
		return nil, nil, nil
	}
	data, err := json.Marshal(next)
	if err != nil {
		return nil, nil, err
	}
	return map[string]store.MetaSnapshot{Key(taskID): snapshot}, map[string]string{Key(taskID): string(data)}, nil
}

// Update applies a mid-run update on its own.
func Update(db *store.Store, taskID string, update any, author Author, now time.Time) (Record, error) {
	if _, err := db.Get(taskID); err != nil {
		return Record{}, err
	}
	saved := empty()
	err := db.UpdateMeta(Key(taskID), func(old string, exists bool) (string, error) {
		row := empty()
		if exists {
			var err error
			if row, err = Decode(old); err != nil {
				return "", err
			}
		}
		next, changed := Apply(row, update, author, now)
		saved = next
		if !changed && exists {
			return old, nil
		}
		if !changed {
			return "", errors.New("the update has nothing to record")
		}
		data, err := json.Marshal(next)
		return string(data), err
	})
	if err == nil {
		db.NotifyChange()
	}
	return saved, err
}

func list(value any) []any { a, _ := value.([]any); return a }

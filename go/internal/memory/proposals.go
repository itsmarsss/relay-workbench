package memory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

// ProposalBatch contains only inactive additions. The caller commits them with
// the exact stage result, so an interrupted or superseded attempt writes nothing.
type ProposalBatch struct {
	Guards                     map[string]store.MetaSnapshot
	Writes                     map[string]string
	Added, Invalid, Duplicates int
}

func (b ProposalBatch) Summary() string {
	if b.Added+b.Invalid+b.Duplicates == 0 {
		return ""
	}
	return fmt.Sprintf("Memory suggestions: %d pending review, %d invalid, %d duplicates.", b.Added, b.Invalid, b.Duplicates)
}

// The generation changes only on successful proposal insertion. Concurrent
// agents suggesting the same convention cannot both commit stale duplicate checks.
const proposalGeneration = "memory-suggestion-generation"

func Proposals(db *store.Store, raw any, taskID, attempt, stage, provider string, repositories []string) (ProposalBatch, error) {
	var batch ProposalBatch
	if raw == nil {
		return batch, nil
	}
	suggestions, ok := raw.([]any)
	if !ok {
		batch.Invalid++
		return batch, nil
	}
	if len(suggestions) == 0 {
		return batch, nil
	}
	if len(suggestions) > 3 {
		batch.Invalid = len(suggestions) - 3
		suggestions = suggestions[:3]
	}
	prior, exists, err := db.GetMeta(proposalGeneration)
	if err != nil {
		return batch, err
	}
	rows, err := List(db)
	if err != nil {
		return batch, err
	}
	batch.Guards = map[string]store.MetaSnapshot{proposalGeneration: {Value: prior, Exists: exists}}
	batch.Writes = map[string]string{}
	now := time.Now().UTC()
	known := newLibrary(rows, now)
	files := newChecker(db)
	for _, item := range suggestions {
		row, valid := suggestedRecord(item, taskID, repositories, now)
		if !valid {
			batch.Invalid++
			continue
		}
		if known.has(row) {
			batch.Duplicates++
			continue
		}
		known.add(row, now)
		var id [16]byte
		if _, err = rand.Read(id[:]); err != nil {
			return ProposalBatch{}, err
		}
		row.ID = hex.EncodeToString(id[:])
		row.Source = map[string]any{"type": "agent", "taskId": taskID, "stage": stage, "provider": provider, "attemptId": attempt}
		row.Citations = files.cite(row, taskID)
		encoded, err := json.Marshal(row)
		if err != nil {
			return ProposalBatch{}, err
		}
		batch.Guards["memory:"+row.ID] = store.MetaSnapshot{}
		batch.Writes["memory:"+row.ID] = string(encoded)
		batch.Writes[proposalGeneration] = row.ID
		batch.Added++
	}
	return batch, nil
}

// ErrDuplicate asks an agent to leave an existing entry alone.
var ErrDuplicate = errors.New("this is already in memory or was reviewed before")

// Propose saves one inactive suggestion made outside a stage.
func Propose(db *store.Store, body map[string]any) (Record, error) {
	var row Record
	raw, err := json.Marshal(body)
	if err != nil || json.Unmarshal(raw, &row) != nil {
		return Record{}, errors.New("invalid memory fields")
	}
	rows, err := List(db)
	if err != nil {
		return Record{}, err
	}
	if newLibrary(rows, time.Now()).has(row) {
		return Record{}, ErrDuplicate
	}
	return Save(db, "", body, true)
}

type library map[[3]string]bool

func newLibrary(rows []Record, now time.Time) library {
	result := library{}
	for _, row := range rows {
		result.add(row, now)
	}
	return result
}

// An entry already in force for all work also covers any narrower suggestion.
func (l library) add(row Record, now time.Time) {
	l[[3]string{row.Scope, row.TargetID, normalized(row.Content)}] = true
	if row.Scope == "global" && row.Status == "active" && row.ApprovedRevision == row.Revision {
		if row.ExpiresAt != nil {
			if at, err := time.Parse(time.RFC3339Nano, *row.ExpiresAt); err != nil || !at.After(now) {
				return
			}
		}
		l[[3]string{"", "", normalized(row.Content)}] = true
	}
}
func (l library) has(row Record) bool {
	text := normalized(row.Content)
	return l[[3]string{row.Scope, row.TargetID, text}] || l[[3]string{"", "", text}]
}

// Ignore case, spacing, quoting and closing punctuation. Keep every other symbol,
// because a flag or an operator can be the whole point of a memory.
func normalized(content string) string {
	words := strings.Fields(strings.ToLower(strings.NewReplacer("`", "", "\"", "", "'", "", "\u2018", "", "\u2019", "", "\u201c", "", "\u201d", "").Replace(content)))
	result := words[:0]
	for _, word := range words {
		if word = strings.TrimRight(word, ".,;:!?"); word != "" {
			result = append(result, word)
		}
	}
	return strings.Join(result, " ")
}

func suggestedRecord(item any, taskID string, repositories []string, now time.Time) (Record, bool) {
	fields, ok := item.(map[string]any)
	if !ok || len(fields) != 7 {
		return Record{}, false
	}
	values := map[string]string{}
	for _, name := range []string{"scope", "repositoryId", "kind", "title", "content", "evidence", "expiresAt"} {
		value, ok := fields[name].(string)
		if !ok {
			return Record{}, false
		}
		values[name] = value
	}
	created := now.Format(time.RFC3339Nano)
	row := Record{Scope: values["scope"], Kind: values["kind"], Title: values["title"], Content: values["content"], Evidence: values["evidence"], CreatedAt: created, UpdatedAt: created, Revision: 1, Status: "proposed"}
	if utf8.RuneCountInString(row.Title) > 120 || utf8.RuneCountInString(row.Content) > 2000 || utf8.RuneCountInString(row.Evidence) > 2000 {
		return Record{}, false
	}
	if repo := values["repositoryId"]; row.Scope == "project" {
		if !slices.Contains(repositories, repo) {
			return Record{}, false
		}
		row.TargetID = repo
	} else if repo != "" {
		return Record{}, false
	} else if row.Scope == "task" {
		row.TargetID = taskID
	}
	if expiry := values["expiresAt"]; expiry != "" {
		at, err := time.Parse(time.RFC3339Nano, expiry)
		if err != nil || !at.After(now) {
			return Record{}, false
		}
		row.ExpiresAt = &expiry
	}
	return row, validate(row) == nil
}

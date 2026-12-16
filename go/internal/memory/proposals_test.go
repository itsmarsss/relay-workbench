package memory

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/store"
)

func proposalStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.Save(json.RawMessage(`{"id":"a"}`), nil); err != nil {
		t.Fatal(err)
	}
	return db
}

func sampleSuggestion(content string) map[string]any {
	return map[string]any{"scope": "project", "repositoryId": "one", "kind": "observation", "title": "Test", "content": content, "evidence": "log", "expiresAt": ""}
}

func TestInvalidSuggestionsStayOutOfReview(t *testing.T) {
	db := proposalStore(t)
	for key, value := range map[string]any{"scope": "global", "repositoryId": "unrelated", "kind": "instruction", "title": "  ", "content": strings.Repeat("x", 2001), "evidence": 42, "status": "active", "expiresAt": "2001-01-01T00:00:00Z"} {
		item := sampleSuggestion("example")
		item[key] = value
		batch, err := Proposals(db, []any{item}, "a", "run", "plan", "provider", []string{"one"})
		if err != nil || batch.Invalid != 1 || len(batch.Writes) != 0 {
			t.Errorf("%s accepted or missing diagnostics: %+v %v", key, batch, err)
		}
	}
	batch, err := Proposals(db, []any{sampleSuggestion("hi"), sampleSuggestion(" hi "), sampleSuggestion("new"), sampleSuggestion("excess")}, "a", "run", "plan", "provider", []string{"one"})
	if err != nil || batch.Added != 2 || batch.Invalid != 1 || batch.Duplicates != 1 {
		t.Errorf("unexpected batch %+v %v", batch, err)
	}
}

func TestSimultaneousSuggestionsRecheckDuplicates(t *testing.T) {
	db := proposalStore(t)
	if err := db.Save(json.RawMessage(`{"id":"b"}`), nil); err != nil {
		t.Fatal(err)
	}
	prepare := func(id string) ProposalBatch {
		batch, err := Proposals(db, []any{sampleSuggestion("shared")}, id, "run", "plan", "provider", []string{"one"})
		if err != nil {
			t.Fatal(err)
		}
		return batch
	}
	commit := func(id string, batch ProposalBatch) error {
		raw, _ := db.Get(id)
		_, err := db.CompareAndSwapMetadata(id, raw, raw, nil, batch.Guards, batch.Writes)
		return err
	}
	first, second := prepare("a"), prepare("b")
	if err := commit("a", first); err != nil {
		t.Fatal(err)
	}
	if err := commit("b", second); !errors.Is(err, store.ErrMetadataChanged) {
		t.Fatalf("duplicate committed: %v", err)
	}
	if batch := prepare("b"); batch.Duplicates != 1 || batch.Added != 0 {
		t.Fatal("concurrent proposal was not recognized")
	}
}

func TestPromptGuardRejectsRevokedOrExpiredMemory(t *testing.T) {
	db := proposalStore(t)
	row, err := Save(db, "", map[string]any{"title": "Current", "content": "Active"}, false)
	if err != nil {
		t.Fatal(err)
	}
	records, _, guards, err := GuardedForPrompt(db, "a", nil)
	if err != nil || len(records) != 1 {
		t.Fatalf("guard selection: %v %v", records, err)
	}
	if err = Delete(db, row.ID, row.Revision); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Get("a")
	if _, err = db.CompareAndSwapWithMeta("a", raw, raw, nil, guards); !errors.Is(err, store.ErrMetadataChanged) {
		t.Fatalf("revoked memory replayed: %v", err)
	}
	past := time.Now().Add(-time.Second).Format(time.RFC3339Nano)
	records[0].ExpiresAt = &past
	if !errors.Is(CheckExpiry(records), store.ErrMetadataChanged) {
		t.Fatal("expired prompt remained valid")
	}
}

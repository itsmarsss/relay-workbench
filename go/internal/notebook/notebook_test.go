package notebook

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

func openDB(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

const id = "550e8400-e29b-41d4-a716-446655440000"

func TestNotebookScopedSuggestions(t *testing.T) {
	db := openDB(t)
	raw := json.RawMessage(`{"id":"` + id + `","description":"See [doc](https://example.org/Doc_(part_1)).","ticket":"https://example.org/issue","publication":{"url":"https://example.org/pr"},"messages":[{"text":"https://example.org/direction"}],"attempts":[{"transcript":"https://private.example.org/log"}]}`)
	if err := db.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
	project, err := projects.Save(db, "", map[string]any{"name": "Project", "notes": "https://example.org/project"})
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"task":      `{"taskId":"` + id + `","messages":[{"answer":"https://example.org/task-chat"}]}`,
		"project":   `{"projectId":"` + project.ID + `","messages":[{"question":"https://example.org/project-chat"}]}`,
		"workspace": `{"messages":[{"answer":"https://example.org/workspace"}]}`,
	} {
		if err := db.SetMeta("assistant:chat:"+key, value); err != nil {
			t.Fatal(err)
		}
	}
	address := "task:" + id
	page, err := Save(db, address, 0, "[reference](https://example.org/note) https://example.org/note https://example.org/download?token=secret https://user:pass@example.org/private", []string{"https://example.org/issue"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://example.org/note", "https://example.org/pr", "https://example.org/Doc_(part_1)", "https://example.org/direction", "https://example.org/task-chat"}
	if !slices.Equal(page.SuggestedLinks, want) {
		t.Fatalf("suggestions: %v", page.SuggestedLinks)
	}
	if p, err := Read(db, "relay"); err != nil || !slices.Equal(p.SuggestedLinks, []string{"https://example.org/workspace"}) {
		t.Fatalf("wrong relay scope: %v %v", p, err)
	}
	if p, err := Read(db, "project:"+project.ID); err != nil || !slices.Equal(p.SuggestedLinks, []string{"https://example.org/project", "https://example.org/project-chat"}) {
		t.Fatalf("wrong project scope: %v %v", p, err)
	}
	if p, err := ReadForAgent(db, address); err != nil || len(p.SuggestedLinks) != 0 || len(p.Links) != 1 {
		t.Fatalf("unapproved links in agent notebook: %v %v", p, err)
	}
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","migration":{"readOnly":true}}`), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(db, address, 1, "changed", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("imported task editable: %v", err)
	}
	if p, err := Context(db, address); err != nil || p.Markdown != "" || len(p.Links) != 0 {
		t.Fatal("imported task in agent context")
	}
}

func TestNotebookConcurrentEditsBoundsAndImport(t *testing.T) {
	db := openDB(t)
	for _, link := range []string{"file:///tmp/x", "javascript:alert(1)", "//host", "https://user@example.org", "https://example.org/\n", "https://example.org/" + strings.Repeat("x", 2048)} {
		if _, err := Save(db, "relay", 0, "", []string{link}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %q", link)
		}
	}
	if _, err := Save(db, "relay", 0, strings.Repeat("界", 32001), nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("oversize notes accepted")
	}
	links := []string{}
	for i := 0; i < 10; i++ {
		links = append(links, fmt.Sprintf("https://example.org/%d", i))
	}
	result := make(chan error, 8)
	for i := 0; i < cap(result); i++ {
		go func() { _, err := Save(db, "relay", 0, strings.Repeat("界", 32000), links); result <- err }()
	}
	count := 0
	for i := 0; i < cap(result); i++ {
		if err := <-result; err == nil {
			count++
		} else if !errors.Is(err, ErrStale) {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("%d concurrent saves won", count)
	}
	p, err := Context(db, "relay")
	if err != nil || !p.Truncated || len(p.Markdown) > 4096 || !utf8.ValidString(p.Markdown) || len(p.Links) != 8 {
		t.Fatalf("incorrectly truncated context: %v", err)
	}
	key := Prefix + "relay"
	raw, _, _ := db.GetMeta(key)
	imported, err := Import("relay", raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetMeta(key, imported); err != nil {
		t.Fatal(err)
	}
	if p, err = Context(db, "relay"); err != nil || p.Markdown != "" {
		t.Fatal("imported notes leaked into agent context")
	}
	if _, err = SaveForAgent(db, "relay", 1, "discard", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatal("agent reactivated unreviewed notes")
	}
	if p, err = Read(db, "relay"); err != nil || !p.NeedsReview || utf8.RuneCountInString(p.Markdown) != 32000 {
		t.Fatal("lost imported notes")
	}
	if p, err = Save(db, "relay", 1, "Reviewed", nil); err != nil || p.NeedsReview {
		t.Fatal("person could not review imported page")
	}
	if p, err = Context(db, "relay"); err != nil || p.Markdown != "Reviewed" {
		t.Fatal("reviewed page not available")
	}
}

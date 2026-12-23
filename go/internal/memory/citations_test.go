package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
)

type fixture struct {
	*testing.T
	db                  *store.Store
	checkout, workspace string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{t, proposalStore(t), filepath.Join(t.TempDir(), "checkout"), filepath.Join(t.TempDir(), "workspace")}
	for _, root := range []string{f.checkout, f.workspace} {
		f.write(root, "docs/guide.md", "one")
	}
	service := task.ConfigurationService{Store: f.db}
	config, err := service.Read()
	if err != nil {
		t.Fatal(err)
	}
	config.Value["repositories"] = []any{map[string]any{"id": "one", "name": "One", "path": f.checkout}}
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"id": "work", "repository": map[string]any{"id": "one"}, "workspaceRoot": f.workspace})
	if err = f.db.Save(data, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) write(root, name, content string) {
	f.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		f.Fatal(err)
	}
}

func (f fixture) save(id string, body map[string]any) Record {
	f.Helper()
	row, err := Save(f.db, id, body, false)
	if err != nil {
		f.Fatal(err)
	}
	return row
}

func (f fixture) add(evidence string) Record {
	return f.save("", map[string]any{"title": "Guide", "content": "Follow it", "scope": "project", "targetId": "one", "evidence": evidence})
}

func (f fixture) state(taskID, id string) Check {
	f.Helper()
	rows, _, err := Preview(f.db, taskID, []string{"one"})
	if err != nil {
		f.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == id {
			return *row.Check
		}
	}
	f.Fatal("memory was dropped")
	return Check{}
}

func (f fixture) prompt(taskID, id string) string {
	f.Helper()
	rows, _, _, err := GuardedForPrompt(f.db, taskID, []string{"one"})
	if err != nil {
		f.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == id {
			if row.Check != nil || row.Citations != nil {
				f.Fatal("bookkeeping reached the prompt")
			}
			return row.Content
		}
	}
	f.Fatal("memory was dropped")
	return ""
}

func (f fixture) backdate(row Record, age time.Duration) {
	f.Helper()
	row.ConfirmedAt, row.UpdatedAt = "", time.Now().Add(-age).UTC().Format(time.RFC3339Nano)
	data, _ := json.Marshal(row)
	if err := f.db.SetMeta("memory:"+row.ID, string(data)); err != nil {
		f.Fatal(err)
	}
}

func TestEvidenceCitesOnlyRealRepositoryFiles(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	f.write(filepath.Dir(outside), "outside.md", "private")
	f.write(f.checkout, ".env", "TOKEN=x")
	f.write(f.checkout, ".git/config", "x")
	f.write(f.checkout, "big.json", strings.Repeat("x", citedFileLimit+1))
	if err := os.Symlink(outside, filepath.Join(f.checkout, "link.md")); err != nil {
		t.Fatal(err)
	}
	row := f.add("See `docs/guide.md:12`, (./docs/guide.md#L3) and docs, docs/gone.md or https://example.com/docs/guide.md. " + outside + " ../outside.md .git/config log")
	if len(row.Citations) != 1 || row.Citations[0].Path != "docs/guide.md" || row.Citations[0].Line != 12 || row.Citations[0].Hash == "" {
		t.Fatalf("citations: %+v", row.Citations)
	}
	if got := f.state("a", row.ID); got.State != "checked" {
		t.Fatalf("unchanged file flagged: %+v", got)
	}
	if text := f.prompt("a", row.ID); text != "Follow it" {
		t.Fatalf("a checked memory was altered: %q", text)
	}
	for _, name := range []string{"link.md", ".env", "big.json"} {
		row = f.add(name)
		if len(row.Citations) != 1 || row.Citations[0].Hash != "" {
			t.Fatalf("%s was read: %+v", name, row.Citations)
		}
		if got := f.state("a", row.ID); got.State != "changed" || got.Files[0].Problem != "unreadable" {
			t.Fatalf("%s passed: %+v", name, got)
		}
	}
	many := []string{}
	for _, name := range strings.Split("abcdefghijkl", "") {
		f.write(f.checkout, "many/"+name+".md", name)
		many = append(many, "many/"+name+".md")
	}
	if row = f.add(strings.Join(many, " ")); len(row.Citations) != citationLimit {
		t.Fatalf("%d citations", len(row.Citations))
	}
	if row = f.add("I tried it"); row.Citations != nil || f.state("a", row.ID).State != "checked" {
		t.Fatal("free text evidence changed behaviour")
	}
}

func TestChangedAndMissingFilesAreSentUnverified(t *testing.T) {
	f := newFixture(t)
	row := f.add("docs/guide.md")
	f.write(f.checkout, "docs/guide.md", "two")
	if text := f.prompt("a", row.ID); !strings.HasPrefix(text, "[Unverified.") || !strings.Contains(text, "docs/guide.md changed") || !strings.HasSuffix(text, "\nFollow it") {
		t.Fatalf("changed: %q", text)
	}
	if text := f.prompt("work", row.ID); text != "Follow it" {
		t.Fatalf("the task workspace still matches: %q", text)
	}
	if rows, err := Select(f.db, "a", []string{"one"}); err != nil || !strings.HasPrefix(rows[0].Content, "[Unverified.") {
		t.Fatal("the chat tool presented a stale memory as fact")
	}
	row = f.save(row.ID, map[string]any{"revision": float64(row.Revision), "status": "active"})
	if got := f.state("a", row.ID); got.State != "checked" {
		t.Fatalf("confirming did not refresh: %+v", got)
	}
	if err := os.Remove(filepath.Join(f.checkout, "docs/guide.md")); err != nil {
		t.Fatal(err)
	}
	if text := f.prompt("a", row.ID); !strings.Contains(text, "docs/guide.md is missing") {
		t.Fatalf("missing: %q", text)
	}
	row = f.save(row.ID, map[string]any{"revision": float64(row.Revision), "status": "active"})
	if got := f.state("a", row.ID); got.State != "changed" || got.Files[0].Problem != "missing" {
		t.Fatalf("confirming hid a missing file: %+v", got)
	}
	row = f.save(row.ID, map[string]any{"revision": float64(row.Revision), "evidence": "Seen in review"})
	if row.Citations != nil || f.state("a", row.ID).State != "checked" {
		t.Fatal("a removed citation stayed")
	}
	row = f.add("docs/guide.md")
	if row.Citations != nil {
		t.Fatal("cited a missing file")
	}
}

func TestDamagedCitationsNeverFailOrEscape(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.checkout, "..", "private.md")
	f.write(filepath.Dir(outside), "private.md", "private")
	row := f.add("")
	for _, cited := range []Citation{
		{RepositoryID: "one", Path: "../private.md", Hash: "x"}, {RepositoryID: "one", Path: outside, Hash: "x"},
		{RepositoryID: "removed", Path: "docs/guide.md", Hash: "x"}, {RepositoryID: "one", Path: "../.env", Hash: "x"}, {},
	} {
		row.Citations = []Citation{cited}
		data, _ := json.Marshal(row)
		if err := f.db.SetMeta("memory:"+row.ID, string(data)); err != nil {
			t.Fatal(err)
		}
		if got := f.state("a", row.ID); got.State != "changed" || got.Files[0].Problem != "unreadable" {
			t.Fatalf("%+v: %+v", cited, got)
		}
	}
}

func TestReadingStopsAtTheSharedCeiling(t *testing.T) {
	f := newFixture(t)
	row := f.add("docs/guide.md")
	c := newChecker(f.db)
	c.remaining = 1
	if got := c.check(row, ""); got.State != "changed" || got.Files[0].Problem != "unreadable" {
		t.Fatalf("read past the ceiling: %+v", got)
	}
}

func TestOldObservationsNeedConfirming(t *testing.T) {
	f := newFixture(t)
	row := f.add("")
	f.backdate(row, 89*24*time.Hour)
	if got := f.state("a", row.ID); got.State != "checked" || got.Days != 89 {
		t.Fatalf("aged early: %+v", got)
	}
	f.backdate(row, 91*24*time.Hour)
	if got := f.state("a", row.ID); got.State != "old" || got.Days != 91 {
		t.Fatalf("did not age: %+v", got)
	}
	if text := f.prompt("a", row.ID); !strings.HasPrefix(text, "[Unverified. Last confirmed 20") {
		t.Fatalf("old observation sent as fact: %q", text)
	}
	row = f.save(row.ID, map[string]any{"revision": float64(row.Revision), "status": "active"})
	if got := f.state("a", row.ID); got.State != "checked" || got.Days != 0 {
		t.Fatalf("confirming did not refresh the date: %+v", got)
	}
	row.Kind = "preference"
	f.backdate(row, 900*24*time.Hour)
	if got := f.state("a", row.ID); got.State != "checked" {
		t.Fatalf("a preference aged: %+v", got)
	}
}

func TestOrderPutsCheckedEntriesFirstWithinEachScope(t *testing.T) {
	f := newFixture(t)
	want := []string{}
	for _, scope := range []struct{ name, target string }{{"task", "a"}, {"project", "one"}, {"global", ""}} {
		fresh := f.save("", map[string]any{"title": scope.name, "content": "fresh", "scope": scope.name, "targetId": scope.target})
		old := f.save("", map[string]any{"title": scope.name, "content": "old", "scope": scope.name, "targetId": scope.target})
		f.backdate(old, 200*24*time.Hour)
		want = append(want, fresh.ID, old.ID)
	}
	rows, omitted, err := ForPrompt(f.db, "a", []string{"one"})
	if err != nil || omitted != 0 || len(rows) != len(want) {
		t.Fatal(len(rows), omitted, err)
	}
	for index, row := range rows {
		if row.ID != want[index] {
			t.Fatalf("position %d is %s %s", index, row.Scope, row.Content)
		}
	}
}

func TestOneOversizedEntryDoesNotHideTheRest(t *testing.T) {
	f := newFixture(t)
	small := f.save("", map[string]any{"title": "Small", "content": "Keep", "scope": "global"})
	f.save("", map[string]any{"title": "Large", "content": strings.Repeat("<", 8000), "scope": "task", "targetId": "a"})
	rows, omitted, err := ForPrompt(f.db, "a", nil)
	if err != nil || omitted != 1 || len(rows) != 1 || rows[0].ID != small.ID {
		t.Fatal(rows, omitted, err)
	}
	largest := f.save("", map[string]any{"title": strings.Repeat("t", 480), "content": strings.Repeat("c", 8000), "evidence": strings.Repeat("e", 8000), "scope": "task", "targetId": "a"})
	if rows, _, _ = ForPrompt(f.db, "a", nil); len(rows) != 2 || rows[0].ID != largest.ID {
		t.Fatal("a full-size entry does not fit")
	}
}

func TestSuggestionsUseTheirOwnWorkspace(t *testing.T) {
	f := newFixture(t)
	f.write(f.workspace, "docs/new.md", "new")
	item := sampleSuggestion("Read the new guide")
	item["evidence"] = "docs/new.md:4"
	batch, err := Proposals(f.db, []any{item}, "work", "run", "plan", "provider", []string{"one"})
	if err != nil || batch.Added != 1 {
		t.Fatal(batch, err)
	}
	raw, _ := f.db.Get("work")
	if _, err = f.db.CompareAndSwapMetadata("work", raw, raw, nil, batch.Guards, batch.Writes); err != nil {
		t.Fatal(err)
	}
	rows, _ := List(f.db)
	if len(rows) != 1 || len(rows[0].Citations) != 1 || rows[0].Citations[0].Hash == "" {
		t.Fatalf("not cited: %+v", rows)
	}
	if got := WithChecks(f.db, rows)[0].Check; got.State != "checked" {
		t.Fatalf("suggestion judged against the wrong files: %+v", got)
	}
	row := f.save(rows[0].ID, map[string]any{"revision": 1.0, "status": "active"})
	if text := f.prompt("work", row.ID); text != "Read the new guide" {
		t.Fatalf("its own task: %q", text)
	}
	if text := f.prompt("a", row.ID); !strings.Contains(text, "docs/new.md is missing") {
		t.Fatalf("a task without the file: %q", text)
	}
}

func TestNearDuplicatesAreNotSuggestedAgain(t *testing.T) {
	f := newFixture(t)
	known := f.save("", map[string]any{"title": "Known", "content": "Run `make test` first.", "scope": "project", "targetId": "one"})
	f.save(known.ID, map[string]any{"revision": 1.0, "status": "disabled"})
	everywhere := f.save("", map[string]any{"title": "All", "content": "Prefer small commits", "scope": "global"})
	count := func(content string) int {
		t.Helper()
		batch, err := Proposals(f.db, []any{sampleSuggestion(content)}, "a", "run", "plan", "provider", []string{"one"})
		if err != nil {
			t.Fatal(err)
		}
		return batch.Duplicates
	}
	for _, same := range []string{"run  make test FIRST", "Run \u201cmake test\u201d first!", "prefer small commits."} {
		if count(same) != 1 {
			t.Errorf("%q was suggested again", same)
		}
	}
	for _, different := range []string{"Run make test -v first", "Run make lint first", "Run !make test first"} {
		if count(different) != 0 {
			t.Errorf("%q was treated as a duplicate", different)
		}
	}
	f.save(everywhere.ID, map[string]any{"revision": 1.0, "status": "disabled"})
	if count("Prefer small commits") != 0 {
		t.Error("a disabled global entry blocked a narrower suggestion")
	}
	if _, err := Save(f.db, "", map[string]any{"title": "X", "content": "RUN make test first", "scope": "project", "targetId": "one"}, true); err != ErrDuplicate {
		t.Fatalf("direct suggestion: %v", err)
	}
}

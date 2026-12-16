package memory

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"relay.local/relay/internal/store"
)

func TestScopeForCompactChatReferences(t *testing.T) {
	single := map[string]any{"repository": map[string]any{"id": "alpha"}}
	second := map[string]any{"repository": map[string]any{"id": "beta"}}
	for _, test := range []struct {
		task map[string]any
		want string
	}{
		{single, "alpha"},
		{map[string]any{"repositories": []any{single}}, "alpha"},
		{map[string]any{"repository": single["repository"], "repositories": []any{second}}, "alpha"},
		{map[string]any{"repositories": []any{single, second, second}}, "alpha,beta"},
		{map[string]any{}, ""},
	} {
		if got := strings.Join(RepositoryIDs(test.task), ","); got != test.want {
			t.Errorf("got %q, expected %q", got, test.want)
		}
	}
}

func TestPromptBudgetKeepsWholeRecordsInPriorityOrder(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 12; i++ {
		scope, target := "global", ""
		if i == 0 {
			scope, target = "task", "t"
		} else if i == 1 {
			scope, target = "project", "r"
		}
		if _, err := Save(db, "", map[string]any{"title": "Check", "content": strings.Repeat("<", 8000), "scope": scope, "targetId": target}, false); err != nil {
			t.Fatal(err)
		}
	}
	rows, omitted, err := ForPrompt(db, "t", []string{"r"})
	if err != nil || len(rows) < 2 || omitted == 0 || len(rows)+omitted != 12 || rows[0].Scope != "task" || rows[1].Scope != "project" {
		t.Fatalf("invalid selection %d omitted %d error %v", len(rows), omitted, err)
	}
	data, _ := json.Marshal(rows)
	if len(data) > contextLimit || len(rows[1].Content) != 8000 {
		t.Fatal("prompt too large or memory truncated")
	}
	if _, err := Save(db, "unknown", map[string]any{"title": "Missing", "content": "No revision"}, false); err == nil {
		t.Fatal("PATCH created a missing record")
	}
}

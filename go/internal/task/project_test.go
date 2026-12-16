package task

import (
	"errors"
	"strings"
	"testing"

	"relay.local/relay/internal/projects"
)

func TestDraftAndMembershipCommitTogether(t *testing.T) {
	s, _ := configService(t)
	id := strings.Repeat("a", 32)
	if err := s.Store.SetMeta(projects.Key(id), `{"id":"`+id+`","revision":1,"name":"Migration","teams":[],"people":[],"tasks":[]}`); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"title": "Outline", "demo": true}
	created, err := s.CreateProjectTask(body, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateProjectTask(body, id, 1); !errors.Is(err, projects.ErrStale) {
		t.Fatalf("stale membership: %v", err)
	}
	if _, err = s.CreateProjectTask(body, strings.Repeat("b", 32), 1); err == nil {
		t.Fatal("missing project accepted")
	}
	tasks, err := s.Store.All()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("orphan drafts: %d %v", len(tasks), err)
	}
	rows, err := projects.List(s.Store)
	if err != nil || len(rows) != 1 || rows[0].Revision != 2 || len(rows[0].Tasks) != 1 || rows[0].Tasks[0].TaskID != created["id"] {
		t.Fatalf("linked projects: %+v %v", rows, err)
	}
}

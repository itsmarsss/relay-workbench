package direction

import (
	"testing"
	"time"
)

var at = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func add(t *testing.T, task map[string]any, id, when string, standing bool) {
	t.Helper()
	if err := Append(task, id, "text "+id, when, standing, at); err != nil {
		t.Fatal(err)
	}
}

func states(task map[string]any) (out []string) {
	for _, row := range List(task) {
		out = append(out, row.State)
	}
	return
}

func TestDirectionMovesFromQueuedToShownToAddressed(t *testing.T) {
	task := map[string]any{}
	add(t, task, "a", Now, false)
	add(t, task, "b", Next, false)
	if rows := Waiting(task, "run-1"); len(rows) != 1 || rows[0].ID != "a" {
		t.Fatalf("only a direction for now interrupts a run: %#v", rows)
	}
	// An answer about a direction the run never saw is ignored.
	if n := Answer(task, "run-1", []any{map[string]any{"number": 1.0, "outcome": Addressed}}); n != 0 {
		t.Fatal("unseen direction was closed")
	}
	MarkShown(task, []string{"a"}, "run-1", true, at)
	if got := states(task); got[0] != Shown || got[1] != Queued || !List(task)[0].Live {
		t.Fatalf("receipts: %v", got)
	}
	if len(Waiting(task, "run-1")) != 0 {
		t.Fatal("a shown direction was offered twice")
	}
	if n := Answer(task, "run-2", []any{map[string]any{"number": 1.0, "outcome": Addressed}}); n != 0 {
		t.Fatal("another run answered for the one that saw it")
	}
	if n := Answer(task, "run-1", []any{map[string]any{"number": 1.0, "outcome": Addressed, "note": "renamed it"}}); n != 1 || states(task)[0] != Addressed || List(task)[0].Note != "renamed it" {
		t.Fatalf("answer not applied: %#v", List(task))
	}
	if rows := Binding(task); len(rows) != 1 || rows[0].ID != "b" {
		t.Fatalf("an addressed direction still binds: %#v", rows)
	}
}

func TestUnansweredAndPartlyDoneDirectionsReachTheNextRun(t *testing.T) {
	task := map[string]any{}
	add(t, task, "a", Now, false)
	add(t, task, "b", Now, false)
	MarkShown(task, []string{"a", "b"}, "run-1", false, at)
	Answer(task, "run-1", []any{map[string]any{"number": 2.0, "outcome": Partly}})
	if rows := Binding(task); len(rows) != 2 {
		t.Fatalf("unfinished directions were lost: %#v", rows)
	}
}

func TestStandingDirectionBindsUntilAPersonEndsIt(t *testing.T) {
	task := map[string]any{}
	add(t, task, "a", Next, true)
	MarkShown(task, []string{"a"}, "run-1", false, at)
	Answer(task, "run-1", []any{map[string]any{"number": 1.0, "outcome": Addressed}})
	if len(Binding(task)) != 1 {
		t.Fatal("an agent ended a standing direction")
	}
	if err := End(task, "a", at); err != nil || len(Binding(task)) != 0 || states(task)[0] != Ended {
		t.Fatalf("end: %v %v", err, states(task))
	}
	if End(task, "a", at) == nil {
		t.Fatal("ended twice")
	}
}

// Directions saved before receipts existed keep their meaning: delivered ones are history.
func TestLegacyMessagesNeedNoMigration(t *testing.T) {
	task := map[string]any{"messages": []any{
		map[string]any{"id": "x", "role": "user", "text": "old", "delivery": "delivered"},
		map[string]any{"id": "y", "role": "user", "text": "waiting", "delivery": "pending"},
	}}
	if got := states(task); got[0] != Shown || got[1] != Queued {
		t.Fatalf("legacy states %v", got)
	}
	if rows := Binding(task); len(rows) != 1 || rows[0].Number != 2 {
		t.Fatalf("legacy binding %#v", rows)
	}
}

func TestAppendRejectsBadInput(t *testing.T) {
	task := map[string]any{}
	for _, bad := range [][3]string{{"", "x", Now}, {"a", "  ", Now}, {"a", "x", "later"}} {
		if Append(task, bad[0], bad[1], bad[2], false, at) == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestNewerRunDoesNotInheritAnAnswer(t *testing.T) {
	task := map[string]any{}
	now := time.Now()
	if err := Append(task, "a", "Keep the API", "", true, now); err != nil {
		t.Fatal(err)
	}
	MarkShown(task, []string{"a"}, "run-1", false, now)
	Answer(task, "run-1", []any{map[string]any{"number": 1.0, "outcome": Addressed, "note": "Kept"}})
	MarkShown(task, []string{"a"}, "run-1", false, now)
	if row := List(task)[0]; row.State != Addressed {
		t.Fatalf("the same run lost its answer: %+v", row)
	}
	MarkShown(task, []string{"a"}, "run-2", false, now)
	row := List(task)[0]
	if row.State != Shown || row.Note != "" || row.Earlier == nil || row.Earlier.Outcome != Addressed || row.Earlier.Note != "Kept" {
		t.Fatalf("old answer attributed to the new run: %+v", row)
	}
	if !ShownTo(task, 1, "run-1") || !ShownTo(task, 1, "run-2") || ShownTo(task, 1, "run-3") || ShownTo(task, 9, "run-1") {
		t.Fatal("wrong record of who saw it")
	}
}

func TestUnshowReturnsAFailedHandOver(t *testing.T) {
	task := map[string]any{}
	now := time.Now()
	_ = Append(task, "a", "Stop", Now, false, now)
	MarkShown(task, []string{"a"}, "run-1", true, now)
	Unshow(task, []string{"a"}, "run-2")
	if len(Waiting(task, "run-1")) != 0 {
		t.Fatal("another run took it back")
	}
	Unshow(task, []string{"a"}, "run-1")
	if len(Waiting(task, "run-1")) != 1 || ShownTo(task, 1, "run-1") {
		t.Fatalf("not waiting again: %+v", List(task))
	}
}

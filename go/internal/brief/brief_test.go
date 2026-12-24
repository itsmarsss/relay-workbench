package brief

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func update(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestUpdatesAccumulateAndCorrect(t *testing.T) {
	row, changed := Apply(empty(), update(t, `{"state":"Found the cause","next":"Write the fix","facts":[{"text":"The parser drops NOT","evidence":"a.ts:3"},"Tests are slow"],"ruledOut":[{"text":"A cache bug","why":"cache is off here"}],"questions":["Keep the old flag?"]}`), Author{"investigate", "run-1"}, at)
	if !changed || row.Revision != 1 || len(row.Facts) != 2 || row.RuledOut[0].Why == "" || row.Questions[0].ID != "q4" {
		t.Fatalf("first update: %#v", row)
	}
	next, _ := Apply(row, update(t, `{"state":"Fixed","facts":["tests are slow."],"decisions":[{"text":"Push NOT down","why":"exact","rejected":"raw clause"}],"close":["q4","f1"]}`), Author{"implement", "run-2"}, at)
	if next.State != "Fixed" || next.Next != "Write the fix" || len(next.Facts) != 1 || len(next.Questions) != 0 || next.Decisions[0].Rejected != "raw clause" {
		t.Fatalf("second update: %#v", next)
	}
	if len(row.Facts) != 2 || row.State != "Found the cause" {
		t.Fatal("the previous record changed")
	}
}

func TestSloppyUpdatesAreHarmlessAndBounded(t *testing.T) {
	for _, raw := range []string{`null`, `"text"`, `[]`, `{}`, `{"facts":"x","state":5,"close":7,"decisions":[1,null,{}]}`} {
		if row, changed := Apply(empty(), update(t, raw), Author{}, at); changed || row.Revision != 0 {
			t.Fatalf("%s changed the brief: %#v", raw, row)
		}
	}
	row := empty()
	for i := 0; i < 40; i++ {
		row, _ = Apply(row, map[string]any{"facts": []any{fmt.Sprintf("fact %d %s", i, strings.Repeat("x", 900))}}, Author{}, at)
	}
	data, _ := json.Marshal(row)
	if len(row.Facts) != maxFacts || row.Dropped != 40-maxFacts || !strings.HasPrefix(row.Facts[maxFacts-1].Text, "fact 39") || len(data) > 16*1024 {
		t.Fatalf("unbounded brief: %d facts, %d bytes, %d dropped", len(row.Facts), len(data), row.Dropped)
	}
}

func TestViewDerivesWhatThePersonDecided(t *testing.T) {
	task := update(t, `{"title":"Keep filters","chosenApproach":{"title":"Push down"},"attempts":[
	 {"stage":"plan","finishedAt":"2026-01-01T00:00:00Z","handoff":{"summary":"Two options","options":[{"id":"a","title":"Push down"},{"id":"b","title":"Raw clause"}]}}],
	 "approvals":[{"type":"approach","at":"2026-01-01T01:00:00Z","option":{"id":"a","title":"Push down"},"note":"smallest change"},
	 {"type":"publication_revalidation","at":"2026-01-03T00:00:00Z"},{"type":"final","at":"2026-01-02T00:00:00Z","automation":true}],
	 "messages":[{"id":"m","role":"user","text":"Use tabs","delivery":"pending"}]}`).(map[string]any)
	view := Build(task, empty())
	if !view.Derived || view.State != "Two options" || view.Approach != "Push down" || len(view.Directions) != 1 {
		t.Fatalf("view: %#v", view)
	}
	if len(view.Decisions) != 2 || view.Decisions[0].By != "person" || view.Decisions[0].Rejected != "Raw clause" || view.Decisions[0].Why != "smallest change" || view.Decisions[1].By != "relay" {
		t.Fatalf("decisions: %#v", view.Decisions)
	}
}

func TestContinuationCarriesWhatWasLearned(t *testing.T) {
	early, late := at, at.Add(2*time.Hour)
	row, _ := Apply(empty(), update(t, `{"state":"Halfway","facts":["Early"],"ruledOut":["One"],"decisions":["Use tabs"],"questions":["Which?"]}`), Author{"investigate", "run-1"}, early)
	row, _ = Apply(row, update(t, `{"facts":["Late"],"ruledOut":["Two"]}`), Author{"implement", "run-2"}, late)
	next, ok := Inherit(row, "first", at.Add(time.Hour).Format("2006-01-02T15:04:05.000Z"))
	if !ok || next.State != "" || len(next.Decisions)+len(next.Questions) != 0 || len(next.Facts) != 1 || next.Facts[0].Text != "Early" || len(next.RuledOut) != 2 || next.RuledOut[1].FromTask != "first" {
		t.Fatalf("carried: %#v", next)
	}
	if row.Facts[0].FromTask != "" {
		t.Fatal("the earlier task's brief changed")
	}

	// It is stored like any brief, and new notes get ids of their own.
	data, _ := json.Marshal(next)
	next, err := Decode(string(data))
	if err != nil {
		t.Fatal(err)
	}
	next, _ = Apply(next, update(t, `{"facts":["New"]}`), Author{"plan", "run-3"}, late)
	ids := map[string]bool{}
	for _, note := range append(append([]Note{}, next.Facts...), next.RuledOut...) {
		ids[note.ID] = true
	}
	if len(ids) != 4 || next.Facts[1].FromTask != "" {
		t.Fatalf("ids: %#v", next)
	}
	// A continuation of the continuation still names where a note was learned.
	again, _ := Inherit(next, "second", "")
	if again.Facts[0].FromTask != "first" || again.Facts[1].FromTask != "second" {
		t.Fatalf("origin lost: %#v", again.Facts)
	}
	if _, ok = Inherit(empty(), "first", ""); ok {
		t.Fatal("an empty brief was carried over")
	}
}

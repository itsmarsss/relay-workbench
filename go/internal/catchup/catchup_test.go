package catchup

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/tasksummary"
)

var now = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// ago is a stored time this many minutes before now.
func ago(minutes int) string { return Stamp(now.Add(-time.Duration(minutes) * time.Minute)) }

type fields = map[string]any

func record(t testing.TB, id string, values fields) Record {
	t.Helper()
	task := fields{"id": id, "title": "Task " + id, "updatedAt": ago(5), "createdAt": ago(5000), "repository": fields{"id": "app", "name": "App"}}
	for key, value := range values {
		task[key] = value
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err = json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	summary, err := tasksummary.FromTask(stored)
	if err != nil {
		t.Fatal(err)
	}
	return New(stored, summary, "rev-"+id)
}

func run(stage, status, verdict string, minutes int, extra fields) fields {
	out := fields{"id": fmt.Sprintf("%s-%d", stage, minutes), "stage": stage, "status": status, "startedAt": ago(minutes + 5)}
	if status != "running" {
		out["finishedAt"] = ago(minutes)
		out["handoff"] = fields{"verdict": verdict, "summary": "Summary of " + stage + "."}
	}
	for key, value := range extra {
		out[key] = value
	}
	return out
}

func live(seen map[string]string) Live {
	return Live{Now: now, Baseline: ago(2880), Seen: seen}
}

func only(t *testing.T, view View, group string) Item {
	t.Helper()
	found := []Item{}
	for _, g := range view.Groups {
		if len(g.Items) > 0 && g.ID != group {
			t.Fatalf("%s holds %q, want it in %s", g.ID, g.Items[0].Title, group)
		}
		found = append(found, g.Items...)
	}
	if len(found) != 1 {
		t.Fatalf("%d items, want one in %s", len(found), group)
	}
	return found[0]
}

func texts(changes []Change) string {
	out := []string{}
	for _, c := range changes {
		out = append(out, c.Text)
	}
	return strings.Join(out, " | ")
}

func TestGroupsAreOrderedAndEachTaskAppearsOnce(t *testing.T) {
	done := run("investigate", "complete", "complete", 60, nil)
	records := []Record{
		record(t, "work", fields{"status": "running", "stage": "implement", "attempts": []any{run("implement", "running", "", 2, nil)}}),
		record(t, "changed", fields{"status": "running", "stage": "plan", "attempts": []any{done, run("plan", "running", "", 2, nil)}}),
		record(t, "stuck", fields{"status": "running", "stage": "implement", "attempts": []any{done, run("implement", "running", "", 45, nil)}}),
		record(t, "paused", fields{"status": "paused", "stage": "implement", "updatedAt": ago(4000), "attempts": []any{done}}),
		record(t, "plan", fields{"status": "awaiting_plan", "stage": "plan", "attempts": []any{run("plan", "complete", "complete", 30, nil)}}),
		record(t, "draft", fields{"status": "draft"}),
		record(t, "cancelled", fields{"status": "cancelled", "attempts": []any{done}}),
		record(t, "parked", fields{"status": "paused", "statusOverride": fields{"value": "parked", "lane": "parked"}}),
		record(t, "finished", fields{"status": "completed", "attempts": []any{run("review", "complete", "complete", 4000, nil)}}),
		record(t, "imported", fields{"status": "imported", "attempts": []any{done}}),
	}
	view := Build(records, live(nil))
	got := []string{}
	for _, group := range view.Groups {
		for _, item := range group.Items {
			got = append(got, group.ID+":"+item.TaskID)
		}
	}
	// A pause the person made waits longest but does not lead decisions that hold up work.
	if want := "needsYou:plan needsYou:paused changed:changed working:work quiet:stuck"; strings.Join(got, " ") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestSeenHidesOldNewsButNeverADecision(t *testing.T) {
	task := record(t, "a", fields{"status": "awaiting_plan", "stage": "plan", "attempts": []any{run("plan", "complete", "complete", 30, fields{"handoff": fields{
		"verdict": "complete", "recommendedOptionId": "x", "recommendationReason": "It is smaller.", "options": []any{fields{"id": "x", "title": "Small fix"}, fields{"id": "y", "title": "Rewrite"}}}})}})
	fresh := only(t, Build([]Record{task}, live(nil)), NeedsYou)
	if !fresh.New || texts(fresh.Changes) != "The plan is ready with 2 approaches" {
		t.Fatalf("fresh: %+v", fresh)
	}
	ask := fresh.Asks[0]
	if ask.Question != "Choose an approach. The planner recommends “Small fix”." || ask.Detail != "It is smaller." || ask.IfNothing == "" || ask.Since != ago(30) {
		t.Fatalf("ask: %+v", ask)
	}
	seen := only(t, Build([]Record{task}, live(map[string]string{"a": ago(1)})), NeedsYou)
	if seen.New || len(seen.Changes) != 0 || len(seen.Asks) != 1 {
		t.Fatalf("looking at a decision must not resolve it: %+v", seen)
	}
}

func TestFirstVisitDoesNotReportHistory(t *testing.T) {
	old := record(t, "old", fields{"status": "completed", "attempts": []any{run("review", "complete", "complete", 40000, nil)}})
	recent := record(t, "recent", fields{"status": "completed", "attempts": []any{run("review", "complete", "complete", 600, nil)}})
	if item := only(t, Build([]Record{old, recent}, live(nil)), Changed); item.TaskID != "recent" || !item.New {
		t.Fatalf("got %+v", item)
	}
}

func TestChangesAreFewMergedAndSpecific(t *testing.T) {
	task := record(t, "a", fields{"status": "running", "stage": "review", "approvals": []any{fields{"type": "approach", "at": ago(290), "option": fields{"id": "x", "title": "Small fix"}}},
		"messages": []any{
			fields{"id": "m1", "role": "user", "text": "Keep the old flag", "at": ago(200), "shownAt": ago(190), "attemptId": "implement-120", "outcome": "declined", "note": "The flag was already removed. It cannot return."},
			fields{"id": "m2", "role": "user", "text": "Add a test", "at": ago(200), "shownAt": ago(190), "attemptId": "implement-120", "outcome": "addressed"},
		},
		"attempts": []any{
			run("investigate", "complete", "complete", 400, nil), run("implement", "complete", "complete", 250, nil), run("verify", "complete", "changes_requested", 200, nil),
			run("implement", "complete", "complete", 120, nil), run("verify", "complete", "complete", 60, fields{"handoff": fields{"verdict": "complete", "checks": []any{fields{"code": 0}, fields{"code": 0}}}}),
			run("review", "running", "", 1, nil),
		}})
	input := live(map[string]string{"a": ago(300)})
	input.Briefs = func(string) brief.Record {
		return brief.Record{Revision: 1, State: "Checks pass. Review is next.", Next: "Wait for review", Decisions: []brief.Note{{ID: "d1", Text: "Keep the parser", At: ago(100)}}}
	}
	item := only(t, Build([]Record{task}, input), Changed)
	want := "Verification passed (2 checks) after 2 runs | The agent decided: Keep the parser | Direction 1 declined: The flag was already removed. | Direction 2 done: “Add a test”"
	if texts(item.Changes) != want {
		t.Fatalf("got  %s\nwant %s", texts(item.Changes), want)
	}
	if texts(item.MoreChanges) != "Implementation finished after 2 runs | You approved the approach “Small fix”" {
		t.Fatalf("more: %s", texts(item.MoreChanges))
	}
	if item.State != "Checks pass." || item.StateFrom != "brief" || item.Next != "Wait for review" {
		t.Fatalf("state: %+v", item)
	}
}

// What the person did themselves is context, not news.
func TestOwnDecisionsDoNotMakeATaskChanged(t *testing.T) {
	task := record(t, "a", fields{"status": "completed", "approvals": []any{fields{"type": "final", "at": ago(10)}}, "attempts": []any{run("review", "complete", "complete", 60, nil)}})
	view := Build([]Record{task}, live(map[string]string{"a": ago(30)}))
	for _, group := range view.Groups {
		if len(group.Items) > 0 {
			t.Fatalf("own approval reported in %s", group.ID)
		}
	}
}

func TestStuckSaysWhy(t *testing.T) {
	failing := []any{run("implement", "complete", "complete", 90, nil), run("verify", "failed", "", 80, nil), run("implement", "complete", "complete", 70, nil), run("verify", "complete", "changes_requested", 60, nil), run("implement", "running", "", 1, nil)}
	item := only(t, Build([]Record{record(t, "a", fields{"status": "running", "stage": "implement", "attempts": failing})}, live(map[string]string{"a": ago(1)})), Quiet)
	if strings.Join(item.Reasons, " ") != "Verification has not succeeded in 2 tries." {
		t.Fatalf("reasons: %q", item.Reasons)
	}

	// Runs the person paused or redirected are stored as failed. They are not failures.
	stopped := func(minutes int) fields {
		return run("implement", "failed", "", minutes, fields{"error": "execution cancelled\ncontext canceled", "handoff": nil})
	}
	redirected := record(t, "g", fields{"status": "running", "stage": "implement", "attempts": []any{stopped(30), stopped(20), run("implement", "running", "", 1, nil)}})
	if item = only(t, Build([]Record{redirected}, live(nil)), Working); texts(item.Changes) != "Implementation was stopped before it finished" {
		t.Fatalf("stopped runs: %s", texts(item.Changes))
	}

	message := fields{"id": "m1", "role": "user", "text": "Use the cache", "at": ago(100), "shownAt": ago(80), "attemptId": "implement-60"}
	attempts := []any{run("implement", "complete", "complete", 60, nil), run("verify", "running", "", 1, nil)}
	unanswered := record(t, "b", fields{"status": "running", "stage": "verify", "messages": []any{message}, "attempts": attempts})
	item = only(t, Build([]Record{unanswered}, live(map[string]string{"b": ago(1)})), Quiet)
	if strings.Join(item.Reasons, " ") != "The agent saw direction 1 but has not answered it." || item.Directions.Unanswered[0] != 1 {
		t.Fatalf("reasons: %q", item.Reasons)
	}
	// A run that is still working may yet answer.
	message["attemptId"] = "verify-1"
	reading := record(t, "c", fields{"status": "running", "stage": "verify", "messages": []any{message}, "attempts": attempts})
	only(t, Build([]Record{reading}, live(map[string]string{"c": ago(1)})), Working)

	// Triage hands work out and never answers.
	message["attemptId"] = "triage-60"
	picked := record(t, "e", fields{"status": "running", "stage": "investigate", "messages": []any{message}, "attempts": []any{run("triage", "complete", "complete", 60, nil), run("investigate", "running", "", 1, nil)}})
	only(t, Build([]Record{picked}, live(map[string]string{"e": ago(1)})), Working)
	// A standing direction is shown again to the next run; what the last one answered still counts.
	message["outcome"], message["standing"], message["attemptId"] = "addressed", true, "verify-1"
	standing := record(t, "f", fields{"status": "running", "stage": "review", "messages": []any{message}, "attempts": []any{run("implement", "complete", "complete", 60, fields{"messageIds": []any{"m1"}}), run("review", "running", "", 1, nil)}})
	if item = only(t, Build([]Record{standing}, live(nil)), Changed); !strings.Contains(texts(item.Changes), "Direction 1 done") {
		t.Fatalf("standing answer lost: %s", texts(item.Changes))
	}

	quiet := record(t, "d", fields{"status": "running", "stage": "implement", "attempts": []any{run("implement", "running", "", 45, nil)}})
	input := live(nil)
	if item = only(t, Build([]Record{quiet}, input), Quiet); item.Reasons[0] != "The agent has shown no activity for 50 minutes." {
		t.Fatalf("reasons: %q", item.Reasons)
	}
	input.LastActivity = func(string, string) string { return ago(3) }
	if item = only(t, Build([]Record{quiet}, input), Working); item.Run.LastActivityAt != ago(3) {
		t.Fatalf("run: %+v", item.Run)
	}
}

func TestPullRequestChangesComeFromWhatWasSeen(t *testing.T) {
	task := func(state, checks, updated string) Record {
		return record(t, "a", fields{"status": "completed", "updatedAt": updated, "publication": fields{"url": "https://example.test/pull/7", "number": 7, "state": state, "checks": checks, "review": "required", "checkedAt": ago(1)}, "delivery": fields{"status": "complete", "finishedAt": ago(500)}})
	}
	before := task("open", "passing", ago(200))
	marker := before.Marker(ago(100), "")
	if marker != ago(100)+" open/passing/-" {
		t.Fatalf("marker %q", marker)
	}
	seen := map[string]string{"a": marker}
	// Polling an unchanged pull request is not news, and neither are checks that started again.
	for _, checks := range []string{"passing", "pending"} {
		for _, group := range Build([]Record{task("open", checks, ago(1))}, live(seen)).Groups {
			if len(group.Items) > 0 {
				t.Fatalf("%s checks reported in %s", checks, group.ID)
			}
		}
	}
	failing := task("open", "failing", ago(1))
	if item := only(t, Build([]Record{failing}, live(seen)), Changed); texts(item.Changes) != "Pull request #7 has failing checks" {
		t.Fatalf("got %s", texts(item.Changes))
	}
	// Seen from a view read before the checks failed: the failure is still reported.
	late := failing.Marker(ago(50), marker)
	if item := only(t, Build([]Record{failing}, live(map[string]string{"a": late})), Changed); texts(item.Changes) != "Pull request #7 has failing checks" {
		t.Fatalf("got %s", texts(item.Changes))
	}
	if item := only(t, Build([]Record{task("merged", "passing", ago(1))}, live(seen)), Changed); texts(item.Changes) != "Pull request #7 was merged" {
		t.Fatalf("got %s", texts(item.Changes))
	}
}

func TestMergedWorkLeftPausedWaitsOnNobody(t *testing.T) {
	task := fields{"status": "paused", "pullRequestLink": fields{"url": "https://example.test/pull/7", "state": "merged"}}
	if waiting := Waiting(task); len(waiting) != 0 {
		t.Fatalf("waiting: %+v", waiting)
	}
	task["statusOverride"] = fields{"lane": "attention", "value": "blocked"}
	if waiting := Waiting(task); len(waiting) != 1 {
		t.Fatalf("a task moved to attention by hand waits: %+v", waiting)
	}
}

func TestSentence(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Fixed `a.ts:3` in v1.2. Then more.", "Fixed a.ts:3 in v1.2."},
		{"## Result\nBody", "Result"},
		{"- **Done**, see [the log](https://example.test/x)", "Done, see the log"},
		{"Uses a cache, e.g. the local one. Next", "Uses a cache, e.g. the local one."},
		{"The first clause is long enough, and the second one runs past the limit", "The first clause is long enough …"},
		{"", ""},
	} {
		if got := Sentence(tc.in, 50); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPausedTaskWaitsSinceItStoppedNotSinceTheLastCheck(t *testing.T) {
	stopped := run("implement", "interrupted", "", 600, fields{"handoff": nil})
	r := record(t, "a", fields{"status": "paused", "stage": "implement", "updatedAt": ago(1), "attempts": []any{stopped}, "publicationMonitor": fields{"finishedAt": ago(1)}})
	if item := only(t, Build([]Record{r}, live(nil)), NeedsYou); item.Since != ago(600) {
		t.Fatalf("waits since %s", item.Since)
	}
	// Markers still compare the time of the last write: what was on screen may be older than it.
	if r.UpdatedAt != ago(1) {
		t.Fatalf("last write %s", r.UpdatedAt)
	}
}

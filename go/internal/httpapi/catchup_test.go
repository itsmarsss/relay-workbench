package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/catchup"
	"relay.local/relay/internal/store"
)

func catchUpView(t testing.TB, app *Server) catchup.View {
	t.Helper()
	response := requestBody(app, "GET", "/api/catch-up", hex.EncodeToString(app.token[:]), "", "", "", "")
	var view catchup.View
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &view) != nil {
		t.Fatalf("catch-up %d: %s", response.Code, response.Body)
	}
	return view
}

func ids(view catchup.View, group string) string {
	out := []string{}
	for _, g := range view.Groups {
		if g.ID == group {
			for _, item := range g.Items {
				out = append(out, item.TaskID)
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func numbered(i int) string { return fmt.Sprintf("0a1b2c3d-0000-4000-8000-%012d", i) }

// The person must never see one number in the inbox and another on the overview.
func TestCatchUpNeedsExactlyWhatTheInboxHolds(t *testing.T) {
	app, db := setup(t)
	at := catchup.Stamp(time.Now().Add(-time.Hour))
	plan := `"attempts":[{"id":"p","stage":"plan","status":"complete","finishedAt":"` + at + `","handoff":{"verdict":"complete","summary":"Plan","options":[]}}]`
	accepted := `"chosenApproach":{"id":"x","title":"X"},"verifiedFingerprint":"f","reviewedFingerprint":"f","approvals":[{"type":"approach","at":"` + at + `","option":{"id":"x","title":"X"}},{"type":"final","at":"` + at + `","fingerprint":"f"}],"acceptedFingerprint":"f"`
	for i, body := range []string{
		`"status":"awaiting_plan",` + plan, `"status":"awaiting_final"`, `"status":"blocked","error":"No"`, `"status":"paused"`, `"status":"manual"`, `"status":"interrupted"`,
		`"status":"blocked","blockerDecision":{"id":"b","summary":"Which one?","resolved":false}`,
		`"status":"completed",` + accepted,
		`"status":"completed",` + accepted + `,"publication":{"url":"https://example.test/pull/1","state":"open"}`,
		`"status":"completed","preset":"investigate"`, `"status":"draft"`, `"status":"cancelled"`,
		`"status":"awaiting_plan","statusOverride":{"lane":"parked","value":"parked"}`,
		`"status":"paused","pullRequestLink":{"url":"https://example.test/pull/2","state":"merged"}`,
		`"status":"running","stage":"plan"`,
	} {
		if err := db.Save(json.RawMessage(`{"id":"`+numbered(i)+`","title":"T","stage":"implement","updatedAt":"`+at+`",`+body+`}`), nil); err != nil {
			t.Fatal(err)
		}
	}
	items, err := app.inboxItems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	waiting := map[string]bool{}
	for _, item := range items {
		waiting[text(item["taskId"])] = true
	}
	want := []string{}
	for id := range waiting {
		want = append(want, id)
	}
	sort.Strings(want)
	if got := ids(catchUpView(t, app), catchup.NeedsYou); got != strings.Join(want, " ") || len(want) != 8 {
		t.Fatalf("catch-up %s\ninbox    %s", got, strings.Join(want, " "))
	}
}

func TestSeenOnlyMovesForwardAndNeverPastTheView(t *testing.T) {
	app, db := setup(t)
	token := hex.EncodeToString(app.token[:])
	save := func(finished time.Time) {
		t.Helper()
		at := catchup.Stamp(finished)
		if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"T","status":"completed","updatedAt":"`+at+`","attempts":[{"id":"r","stage":"review","status":"complete","finishedAt":"`+at+`","handoff":{"verdict":"complete"}}]}`), nil); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(body string, want int) {
		t.Helper()
		if response := requestBody(app, "POST", "/api/catch-up/seen", token, "", "", "application/json", body); response.Code != want {
			t.Fatalf("%s: %d %s", body, response.Code, response.Body)
		}
	}
	seen := func() string { value, _, _ := db.GetMeta(store.SeenPrefix + id); return value }
	if response := request(app, "POST", "/api/catch-up/seen", "127.0.0.1:4311", "", ""); response.Code != 403 {
		t.Fatalf("no token: %d", response.Code)
	}
	if response := request(app, "GET", "/api/catch-up", "127.0.0.1:4311", "", ""); response.Code != 403 {
		t.Fatalf("no token: %d", response.Code)
	}

	save(time.Now().Add(-time.Minute))
	view := catchUpView(t, app)
	if ids(view, catchup.Changed) != id || view.LastSeenAt != "" {
		t.Fatalf("first view: %+v", view)
	}
	// Something finishes between the view and the click.
	time.Sleep(5 * time.Millisecond)
	save(time.Now())
	mark(`{"at":"`+view.At+`"}`, 200)
	if seen() != view.At {
		t.Fatalf("marker %q, want %q", seen(), view.At)
	}
	view = catchUpView(t, app)
	if ids(view, catchup.Changed) != id {
		t.Fatal("a change after the view was marked as seen")
	}
	mark(`{"taskIds":["`+id+`"],"at":"`+view.At+`"}`, 200)
	if again := catchUpView(t, app); ids(again, catchup.Changed) != "" || again.LastSeenAt != view.At {
		t.Fatalf("still changed: %+v", again)
	}
	mark(`{"at":"2020-01-01T00:00:00Z"}`, 200)
	if seen() != view.At {
		t.Fatal("the marker moved back")
	}
	mark(`{"taskIds":[],"at":"`+catchup.Stamp(time.Now())+`"}`, 200)
	if seen() != view.At {
		t.Fatal("an empty list marked every task")
	}
	for _, body := range []string{`{}`, `{"at":"yesterday"}`, `{"at":"2999-01-01T00:00:00Z"}`, `{"at":"` + view.At + `","taskIds":["x"]}`, `{"at":"` + view.At + `","taskIds":null}`, `{"at":"` + view.At + `","all":true}`} {
		mark(body, 400)
	}

	if err := db.DeleteTask(id); err != nil {
		t.Fatal(err)
	}
	mark(`{"taskIds":["`+id+`"],"at":"`+catchup.Stamp(time.Now())+`"}`, 200)
	if moved, err := db.MarkSeen(map[string]string{id: view.At}); err != nil || moved != 0 || seen() != "" {
		t.Fatalf("a deleted task kept a marker: %q %v", seen(), err)
	}
}

func TestLastActivityReadsAFixedNumberOfEvents(t *testing.T) {
	_, db := setup(t)
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"T","status":"running"}`), nil); err != nil {
		t.Fatal(err)
	}
	add := func(kind, at string) {
		t.Helper()
		if _, err := db.Event(id, json.RawMessage(`{"type":"`+kind+`","attemptId":"run","at":"`+at+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	last := func() string {
		t.Helper()
		at, err := db.LastActivity(id, "run")
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	if last() != "" {
		t.Fatal("activity without events")
	}
	add("activity", "2026-01-01T00:00:01.000Z")
	add("transcript", "2026-01-01T00:00:02.000Z")
	if got := last(); got != "2026-01-01T00:00:01.000Z" {
		t.Fatalf("output counted as activity: %s", got)
	}
	for range 250 {
		add("transcript", "2026-01-01T00:00:03.000Z")
	}
	if got := last(); got != "2026-01-01T00:00:03.000Z" {
		t.Fatalf("beyond the window: %s", got)
	}
}

// A board of 500 tasks of about 400 KB each, a tenth of them active, each with a stored brief.
func benchmarkBoard(b *testing.B) (*Server, *store.Store) {
	b.Helper()
	db, err := store.Open(filepath.Join(b.TempDir(), "state"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	app, err := New(db, 4311, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	for i := range 500 {
		attempts := []any{}
		for n := range 20 {
			stage := []string{"investigate", "implement", "verify", "review"}[n%4]
			at := now.Add(-time.Duration(20*(i%50)+20-n) * time.Minute)
			attempts = append(attempts, map[string]any{"id": fmt.Sprintf("%d-%d", i, n), "stage": stage, "status": "complete", "startedAt": catchup.Stamp(at.Add(-time.Minute)), "finishedAt": catchup.Stamp(at), "handoff": map[string]any{"verdict": "complete", "summary": "Finished the stage.", "details": strings.Repeat("Evidence with \"quotes\" and a path a/b.ts:3.\n", 440)}})
		}
		status := []string{"completed", "completed", "completed", "completed", "completed", "completed", "awaiting_plan", "blocked", "paused", "running"}[i%10]
		raw, _ := json.Marshal(map[string]any{"id": numbered(i), "title": fmt.Sprintf("Task %d", i), "status": status, "stage": "implement", "updatedAt": catchup.Stamp(now), "attempts": attempts})
		if err = db.Save(raw, nil); err != nil {
			b.Fatal(err)
		}
		if err = db.SetMeta("brief:"+numbered(i), `{"revision":1,"state":"Working.","next":"More.","facts":[],"ruledOut":[],"decisions":[],"questions":[],"seq":0}`); err != nil {
			b.Fatal(err)
		}
	}
	return app, db
}

func BenchmarkCatchUp(b *testing.B) {
	app, _ := benchmarkBoard(b)
	catchUpView(b, app)
	b.Run("unchanged", func(b *testing.B) {
		for range b.N {
			catchUpView(b, app)
		}
	})
	b.Run("after-restart", func(b *testing.B) {
		for range b.N {
			app.taskList.byID = nil
			catchUpView(b, app)
		}
	})
	b.Run("mark-all-seen", func(b *testing.B) {
		for range b.N {
			body := `{"at":"` + catchup.Stamp(time.Now()) + `"}`
			if response := requestBody(app, "POST", "/api/catch-up/seen", hex.EncodeToString(app.token[:]), "", "", "application/json", body); response.Code != 200 {
				b.Fatal(response.Body)
			}
		}
	})
	b.Run("task-list", func(b *testing.B) {
		for range b.N {
			request(app, "GET", "/api/tasks", "127.0.0.1:4311", "", "")
		}
	})
}

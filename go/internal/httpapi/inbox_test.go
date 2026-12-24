package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"relay.local/relay/internal/assistant"
	"relay.local/relay/internal/workspace"
)

type pendingAssistant struct{ items []map[string]any }

func (a pendingAssistant) Handle(context.Context, string, string, string, map[string]any) (any, error) {
	return nil, nil
}
func (a pendingAssistant) Pending() ([]map[string]any, error) { return a.items, nil }

func TestInboxListsEveryDecisionOnceInOrder(t *testing.T) {
	app, db := setup(t)
	app.SetCoordinator(&fakeCoordinator{})
	repo := map[string]any{"id": "repo", "name": "repo"}
	plan := map[string]any{"id": "11111111-1111-4111-8111-111111111111", "title": "Plan", "status": "awaiting_plan", "updatedAt": "2026-01-01T00:00:03Z", "repository": repo, "messages": []any{}, "approvals": []any{},
		"attempts": []any{map[string]any{"id": "plan-1", "stage": "plan", "status": "complete", "finishedAt": "2026-01-01T00:00:01Z", "handoff": map[string]any{"verdict": "complete", "recommendedOptionId": "a", "options": []any{map[string]any{"id": "a", "title": "Focused", "description": "d", "tradeoffs": "t"}}}}}}
	final := map[string]any{"id": "22222222-2222-4222-8222-222222222222", "title": "Final", "status": "awaiting_final", "updatedAt": "2026-01-01T00:00:02Z", "repository": repo, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "messages": []any{}, "approvals": []any{}, "attempts": []any{map[string]any{"stage": "review", "status": "complete", "finishedAt": "2026-01-01T00:00:02Z"}}}
	blocked := map[string]any{"id": "33333333-3333-4333-8333-333333333333", "title": "Blocked", "status": "blocked", "updatedAt": "2026-01-01T00:00:05Z", "repository": repo, "blockerDecision": map[string]any{"id": "d1", "summary": "Tests need a database", "createdAt": "2026-01-01T00:00:05Z"}}
	approvals := []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp", "at": "2026-01-01T00:00:04Z"}}
	accepted := map[string]any{"id": "44444444-4444-4444-8444-444444444444", "title": "Accepted", "status": "completed", "updatedAt": "2026-01-01T00:00:09Z", "repository": repo, "chosenApproach": map[string]any{"id": "a"}, "approvals": approvals, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "acceptedFingerprint": "fp", "branch": "relay/fix"}
	shipped := map[string]any{"id": "55555555-5555-4555-8555-555555555555", "title": "Shipped", "status": "completed", "repository": repo, "chosenApproach": map[string]any{"id": "a"}, "approvals": approvals, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "acceptedFingerprint": "fp", "publication": map[string]any{"url": "https://example.test/pull/1", "state": "open"}}
	parked := map[string]any{"id": "66666666-6666-4666-8666-666666666666", "title": "Parked", "status": "blocked", "repository": repo, "statusOverride": map[string]any{"value": "parked", "lane": "parked"}}
	for _, task := range []map[string]any{plan, final, blocked, accepted, shipped, parked} {
		raw, _ := json.Marshal(task)
		if err := db.Save(raw, json.RawMessage(`{"type":"test"}`)); err != nil {
			t.Fatal(err)
		}
	}
	app.SetAssistant(pendingAssistant{items: []map[string]any{
		// The operator waiting to accept the final task joins that task's card.
		{"kind": "confirmation", "id": "confirmation:c1", "taskId": final["id"], "operation": "accept", "at": "2026-01-01T00:00:06Z", "chatName": "Ops"},
		// A chat proposal for the plan joins the plan's card.
		{"kind": "proposal", "id": "proposal:p1", "taskId": plan["id"], "operation": "approve", "at": "2026-01-01T00:00:07Z", "proposal": assistant.Proposal{ID: "p1", Status: "pending"}},
		// One that is about nothing current stays its own card.
		{"kind": "proposal", "id": "proposal:p2", "taskId": plan["id"], "operation": "pause", "at": "2026-01-01T00:00:08Z", "proposal": assistant.Proposal{ID: "p2", Status: "pending"}},
	}})
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var body struct {
		Count int              `json:"count"`
		Items []map[string]any `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("inbox: %d %s", w.Code, w.Body.String())
	}
	kinds := []string{}
	for _, item := range body.Items {
		kinds = append(kinds, text(item["kind"])+":"+text(item["title"]))
	}
	want := []string{"plan:Plan", "final:Final", "publish:Accepted", "blocker:Blocked", "proposal:"}
	if body.Count != len(want) || len(kinds) != len(want) {
		t.Fatalf("items %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("items %v, want %v", kinds, want)
		}
	}
	if object(body.Items[1]["confirmation"]) == nil || len(list(body.Items[0]["proposals"])) != 1 {
		t.Fatalf("chat items were not folded into their task's card: %#v", body.Items[:2])
	}
	if text(object(object(body.Items[0]["plan"])["recommended"])["title"]) != "Focused" {
		t.Fatalf("plan card lacks its recommendation: %#v", body.Items[0])
	}
	if object(body.Items[1]["verification"])["current"] != true || body.Items[2]["branch"] != "relay/fix" {
		t.Fatalf("final or publish card lacks evidence: %#v", body.Items[1:3])
	}
}

func TestInboxOffersAnAcceptedUpdateForAnOpenPullRequest(t *testing.T) {
	app, db := setup(t)
	app.SetCoordinator(&fakeCoordinator{})
	repo := map[string]any{"id": "repo", "name": "repo"}
	approvals := []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp2", "at": "2026-01-02T00:00:00Z"}}
	reworked := map[string]any{"id": "77777777-7777-4777-8777-777777777777", "title": "Reworked", "status": "completed", "repository": repo, "chosenApproach": map[string]any{"id": "a"}, "approvals": approvals, "reviewedFingerprint": "fp2", "verifiedFingerprint": "fp2",
		"acceptedFingerprint": "a2", "pushedFingerprint": "a1", "remoteBranch": "team/rework", "publication": map[string]any{"url": "https://example.test/pull/9", "state": "open"}}
	pushed := map[string]any{"id": "88888888-8888-4888-8888-888888888888", "title": "Pushed", "status": "completed", "repository": repo, "chosenApproach": map[string]any{"id": "a"}, "approvals": approvals, "reviewedFingerprint": "fp2", "verifiedFingerprint": "fp2",
		"acceptedFingerprint": "a2", "pushedFingerprint": "a2", "publication": map[string]any{"url": "https://example.test/pull/10", "state": "open"}}
	for _, task := range []map[string]any{reworked, pushed} {
		raw, _ := json.Marshal(task)
		if err := db.Save(raw, json.RawMessage(`{"type":"test"}`)); err != nil {
			t.Fatal(err)
		}
	}
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var body struct{ Items []map[string]any }
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Items) != 1 {
		t.Fatalf("inbox: %s", w.Body.String())
	}
	item := body.Items[0]
	if item["kind"] != "push-update" || item["taskId"] != reworked["id"] || item["branch"] != "team/rework" || item["pullRequest"] != "https://example.test/pull/9" || item["repositoryId"] != "repo" || item["at"] != "2026-01-02T00:00:00Z" {
		t.Fatalf("push update card: %#v", item)
	}
}

func TestInboxGroupedConfirmationIsTheCardForItsTasks(t *testing.T) {
	app, db := setup(t)
	app.SetCoordinator(&fakeCoordinator{})
	ids := []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"}
	for _, id := range ids {
		raw, _ := json.Marshal(map[string]any{"id": id, "title": id[:4], "status": "awaiting_plan", "messages": []any{}, "approvals": []any{}})
		if err := db.Save(raw, json.RawMessage(`{"type":"test"}`)); err != nil {
			t.Fatal(err)
		}
	}
	app.SetAssistant(pendingAssistant{items: []map[string]any{{"kind": "confirmation", "id": "confirmation:c", "operation": "approve", "taskIds": ids[:2], "at": "2026-01-01T00:00:00Z"}}})
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var body struct{ Items []map[string]any }
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Items) != 2 || body.Items[0]["kind"] != "confirmation" || body.Items[1]["taskId"] != ids[2] {
		t.Fatalf("grouped confirmation: %s", w.Body.String())
	}
}

type diffCoordinator struct {
	fakeCoordinator
	diff  map[string]any
	calls atomic.Int32
}

func (c *diffCoordinator) InboxDiff(_ context.Context, _ string, repos []string) (map[string]any, error) {
	if strings.Join(repos, ",") != "untouched,changed" {
		return nil, errors.New("expected only repositories still awaiting publication")
	}
	c.calls.Add(1)
	return c.diff, nil
}

// A task over several repositories offers Publish only for a repository it changed.
func TestInboxOffersPublishOnlyForChangedRepositories(t *testing.T) {
	app, db := setup(t)
	coordinator := &diffCoordinator{diff: map[string]any{"repositories": []any{
		map[string]any{"repositoryId": "changed", "name": "changed", "diff": map[string]any{"stat": " a.go | 2 +-\n 1 file changed, 1 insertion(+), 1 deletion(-)\n"}},
		map[string]any{"repositoryId": "untouched", "name": "untouched", "diff": map[string]any{"stat": ""}},
	}}}
	app.SetCoordinator(coordinator)
	approvals := []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp", "at": "2026-01-01T00:00:04Z"}}
	entry := func(id string, published bool) map[string]any {
		row := map[string]any{"repository": map[string]any{"id": id, "name": id}, "acceptedFingerprint": "fp-" + id, "branch": "relay/" + id}
		if published {
			row["publication"] = map[string]any{"url": "https://example.test/pull/1", "state": "open"}
		}
		return row
	}
	task := map[string]any{"id": "99999999-9999-4999-8999-999999999999", "title": "Multi", "status": "completed", "repository": map[string]any{"id": "published", "name": "published"},
		"chosenApproach": map[string]any{"id": "a"}, "approvals": approvals, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "acceptedFingerprint": "fp",
		"repositories": []any{entry("published", true), entry("untouched", false), entry("changed", false)}}
	raw, _ := json.Marshal(task)
	if err := db.Save(raw, json.RawMessage(`{"type":"test"}`)); err != nil {
		t.Fatal(err)
	}
	updates, unsubscribe := db.Subscribe()
	defer unsubscribe()
	if items := readInbox(t, app); len(items) != 2 || items[0]["diffPending"] != true || items[1]["diffPending"] != true {
		t.Fatal("a publish decision was hidden before the checkout was inspected")
	}
	waitInboxUpdate(t, updates)
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var body struct{ Items []map[string]any }
	if json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("inbox: %s", w.Body.String())
	}
	publishing := []string{}
	for _, item := range body.Items {
		if item["kind"] == "publish" {
			if item["diffPending"] != nil || item["diffUnavailable"] != nil || item["diff"] == nil {
				t.Fatal("missing publish summary after the scan finished")
			}
			publishing = append(publishing, text(item["repositoryId"]))
		}
	}
	if len(publishing) != 1 || publishing[0] != "changed" {
		t.Fatalf("publish cards for %v, want only the changed repository: %s", publishing, w.Body.String())
	}
	if coordinator.calls.Load() != 1 {
		t.Fatal("a multi-repository task should need one scan")
	}
}

func TestInboxDiffRejectsUnexpectedRevisionsAndMissingCheckouts(t *testing.T) {
	job := &inboxDiffJob{key: inboxDiffKey{id, "current"}, repositories: []string{"repo"}}
	diff := inboxPreview()
	diff["taskRevision"] = "previous"
	if job.summarize(diff) != nil {
		t.Fatal("a changed task supplied the preview for an older approval")
	}
	diff["taskRevision"] = "current"
	preview := workspace.DiffPreview{Omitted: true, Text: "private patch"}
	diff["repositories"] = []map[string]any{{"repositoryId": "repo", "name": "Example", "diff": preview}}
	if result := job.summarize(diff); result == nil || unchanged(result["repo"]) {
		t.Fatal("a truncated preview hid a publication")
	}
	job.repositories = []string{"missing"}
	if job.summarize(diff) != nil {
		t.Fatal("missing repository treated as an unchanged checkout")
	}
}

type inboxCoordinator struct {
	fakeCoordinator
	fetch func(context.Context, string) (map[string]any, error)
}

func (c *inboxCoordinator) Diff(ctx context.Context, id string) (map[string]any, error) {
	return c.fetch(ctx, id)
}

func readInbox(t *testing.T, app *Server) []map[string]any {
	t.Helper()
	w := request(app, "GET", "/api/inbox", app.host, "", "")
	var body struct{ Items []map[string]any }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("inbox failed: %d", w.Code)
	}
	return body.Items
}

func waitInboxUpdate(t *testing.T, updates <-chan struct{}) {
	t.Helper()
	select {
	case <-updates:
	case <-time.After(3 * time.Second):
		t.Fatal("background scan did not notify subscribers")
	}
}

func finalInboxTask(t *testing.T, app *Server, id, title string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": id, "title": title, "status": "awaiting_final", "reviewedFingerprint": "reviewed", "verifiedFingerprint": "reviewed", "repository": map[string]any{"id": "repo", "name": "Example"}})
	if err := app.store.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
}

func inboxPreview() map[string]any {
	return map[string]any{"repositories": []map[string]any{{"repositoryId": "repo", "name": "Example", "diff": map[string]any{"stat": " file.go | 1 +\n 1 file changed\n", "text": "private patch"}}}}
}

func TestInboxReturnsDecisionsWhileScanningOnce(t *testing.T) {
	app, db := setup(t)
	finalInboxTask(t, app, id, "Review")
	updates, unsubscribe := db.Subscribe()
	defer unsubscribe()
	started, release := make(chan struct{}, 8), make(chan struct{})
	app.SetCoordinator(&inboxCoordinator{fetch: func(ctx context.Context, _ string) (map[string]any, error) {
		started <- struct{}{}
		select {
		case <-release:
			return inboxPreview(), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	defer app.inboxDiffs.stop()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(app, "GET", "/api/inbox", app.host, "", "") }()
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"diffPending":true`) {
			t.Fatal("initial decision did not mark its pending preview")
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP response blocked on the checkout")
	}
	waitInboxUpdate(t, started)
	first := readInbox(t, app)[0]
	for range 8 {
		item := readInbox(t, app)[0]
		if item["diffPending"] != true || item["diffUnavailable"] != nil || item["taskRevision"] != first["taskRevision"] || item["fingerprint"] != "reviewed" || object(item["verification"])["current"] != true {
			t.Fatalf("unstable decision during scan: %v", item)
		}
	}
	close(release)
	waitInboxUpdate(t, updates)
	item := readInbox(t, app)[0]
	if item["diffPending"] != nil || item["diffUnavailable"] != nil || text(object(item["diff"])["summary"]) != "1 file changed" || item["taskRevision"] != first["taskRevision"] || len(started) != 0 {
		t.Fatalf("expected one cached preview with the original approval revision: %v", item)
	}
	if raw, _ := json.Marshal(item); strings.Contains(string(raw), "private patch") {
		t.Fatal("exposed patch contents in an approval summary")
	}
}

func TestInboxUnavailableBacksOffAndRecovers(t *testing.T) {
	app, db := setup(t)
	finalInboxTask(t, app, id, "Review")
	updates, unsubscribe := db.Subscribe()
	defer unsubscribe()
	var calls atomic.Int32
	app.SetCoordinator(&inboxCoordinator{fetch: func(context.Context, string) (map[string]any, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("private checkout details")
		}
		return inboxPreview(), nil
	}})
	defer app.inboxDiffs.stop()
	if first := readInbox(t, app)[0]; first["diffPending"] != true {
		t.Fatal("missing pending marker")
	}
	waitInboxUpdate(t, updates)
	for range 6 {
		item := readInbox(t, app)[0]
		raw, _ := json.Marshal(item)
		if item["diffUnavailable"] != true || item["diffPending"] != nil || item["diff"] != nil || strings.Contains(string(raw), "private checkout details") {
			t.Fatal("failure leaked errors or left a pending decision")
		}
	}
	app.inboxDiffs.mu.Lock()
	for _, job := range app.inboxDiffs.jobs {
		if !job.retryAt.After(time.Now()) || job.cancel != nil {
			t.Error("checkout retried without backoff")
		}
		job.retryAt = time.Time{}
	}
	app.inboxDiffs.mu.Unlock()
	if calls.Load() != 1 {
		t.Fatal("refresh retried an unavailable checkout")
	}
	readInbox(t, app)
	waitInboxUpdate(t, updates)
	item := readInbox(t, app)[0]
	if item["diffUnavailable"] != nil || item["diffPending"] != nil || item["diff"] == nil || calls.Load() != 2 {
		t.Fatal("later refresh did not recover the summary")
	}
}

func TestInboxBoundsBackgroundScansAndCancelsOnShutdown(t *testing.T) {
	app, _ := setup(t)
	for _, name := range []string{"a", "b", "c", "d"} {
		finalInboxTask(t, app, name, "Review")
	}
	started, stopped := make(chan struct{}, 4), make(chan struct{}, 4)
	app.SetCoordinator(&inboxCoordinator{fetch: func(ctx context.Context, _ string) (map[string]any, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return nil, ctx.Err()
	}})
	defer app.inboxDiffs.stop()
	httpServer := &http.Server{}
	req := httptest.NewRequest("GET", "http://"+app.host+"/api/inbox", nil)
	ctx, cancel := context.WithCancel(context.WithValue(req.Context(), http.ServerContextKey, httpServer))
	defer cancel()
	app.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx))
	cancel()
	waitInboxUpdate(t, started)
	waitInboxUpdate(t, started)
	begin := time.Now()
	for range 20 {
		items := readInbox(t, app)
		if len(items) != 4 || items[0]["diffPending"] != true || items[3]["diffPending"] != true {
			t.Fatal("all decisions should remain visible while two scans are blocked")
		}
	}
	t.Logf("20 inbox requests with two blocked scans: %s", time.Since(begin))
	app.inboxDiffs.mu.Lock()
	if app.inboxDiffs.running != 2 || len(app.inboxDiffs.queue) != 2 {
		t.Error("missing concurrent scan limit")
	}
	app.inboxDiffs.mu.Unlock()
	if err := httpServer.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitInboxUpdate(t, stopped)
	waitInboxUpdate(t, stopped)
	if len(started) != 0 {
		t.Fatal("started queued scans after shutdown")
	}
}

func TestInboxInvalidatesScansAcrossTaskRevisions(t *testing.T) {
	app, db := setup(t)
	first, cancelled := make(chan struct{}, 1), make(chan struct{}, 1)
	var calls atomic.Int32
	app.SetCoordinator(&inboxCoordinator{fetch: func(ctx context.Context, _ string) (map[string]any, error) {
		if calls.Add(1) == 1 {
			first <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			return nil, ctx.Err()
		}
		return inboxPreview(), nil
	}})
	defer app.inboxDiffs.stop()
	finalInboxTask(t, app, id, "Original")
	before := readInbox(t, app)[0]
	waitInboxUpdate(t, first)
	finalInboxTask(t, app, id, "Revised")
	updates, unsubscribe := db.Subscribe()
	defer unsubscribe()
	after := readInbox(t, app)[0]
	if after["title"] != "Revised" || after["taskRevision"] == before["taskRevision"] || after["diffPending"] != true {
		t.Fatal("revision change reused an earlier preview")
	}
	waitInboxUpdate(t, cancelled)
	waitInboxUpdate(t, updates)
	if ready := readInbox(t, app)[0]; ready["diff"] == nil || ready["taskRevision"] != after["taskRevision"] || calls.Load() != 2 {
		t.Fatal("the latest decision did not get its own summary")
	}
}

func TestInboxNoticesATaskThatStartsWaiting(t *testing.T) {
	app, db := setup(t)
	save := func(status string) {
		raw, _ := json.Marshal(map[string]any{"id": id, "title": "Task", "status": status})
		if err := db.Save(raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		save("running")
		for range 2 {
			if items := readInbox(t, app); len(items) != 0 {
				t.Fatalf("a running task waits on the person: %v", items)
			}
		}
		save("awaiting_final")
		for range 2 {
			if items := readInbox(t, app); len(items) != 1 || items[0]["kind"] != "final" {
				t.Fatalf("missed a task that started waiting: %v", items)
			}
		}
	}
}

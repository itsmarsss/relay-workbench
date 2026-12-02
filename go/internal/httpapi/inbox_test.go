package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"relay.local/relay/internal/assistant"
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
	diff map[string]any
}

func (c *diffCoordinator) Diff(context.Context, string) (map[string]any, error) { return c.diff, nil }

// A task over several repositories offers Publish only for a repository it changed.
func TestInboxOffersPublishOnlyForChangedRepositories(t *testing.T) {
	app, db := setup(t)
	app.SetCoordinator(&diffCoordinator{diff: map[string]any{"repositories": []any{
		map[string]any{"repositoryId": "changed", "name": "changed", "diff": map[string]any{"stat": " a.go | 2 +-\n 1 file changed, 1 insertion(+), 1 deletion(-)\n"}},
		map[string]any{"repositoryId": "untouched", "name": "untouched", "diff": map[string]any{"stat": ""}},
	}}})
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
	w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
	var body struct{ Items []map[string]any }
	if json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("inbox: %s", w.Body.String())
	}
	publishing := []string{}
	for _, item := range body.Items {
		if item["kind"] == "publish" {
			publishing = append(publishing, text(item["repositoryId"]))
		}
	}
	if len(publishing) != 1 || publishing[0] != "changed" {
		t.Fatalf("publish cards for %v, want only the changed repository: %s", publishing, w.Body.String())
	}
}

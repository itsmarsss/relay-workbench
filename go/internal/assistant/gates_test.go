//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"relay.local/relay/internal/store"
)

// gateActions behaves like the workflow at its gates: every decision needs the task's current
// revision, as the coordinator checks it.
type gateActions struct {
	actions
	db    *store.Store
	mu    sync.Mutex
	log   []string
	block chan struct{}
}

func (a *gateActions) current(id, revision string) error {
	raw, err := a.db.Get(id)
	if err != nil {
		return err
	}
	if store.TaskRevision(raw) != revision {
		return store.ErrTaskChanged
	}
	return nil
}
func (a *gateActions) record(entry string) {
	a.mu.Lock()
	a.log = append(a.log, entry)
	a.mu.Unlock()
}
func (a *gateActions) calls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.log...)
}
func (a *gateActions) Approve(_ context.Context, id, option, _, attempt, revision string) (map[string]any, error) {
	if err := a.current(id, revision); err != nil {
		return nil, err
	}
	a.record("approve:" + id + ":" + option + ":" + attempt)
	return map[string]any{"id": id, "status": "running"}, nil
}
func (a *gateActions) Accept(ctx context.Context, id, revision string) (map[string]any, error) {
	if a.block != nil {
		select {
		case <-a.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := a.current(id, revision); err != nil {
		return nil, err
	}
	a.record("accept:" + id)
	return map[string]any{"id": id, "status": "completed"}, nil
}
func (a *gateActions) Publish(_ context.Context, id, revision, repositoryID string) (map[string]any, error) {
	if err := a.current(id, revision); err != nil {
		return nil, err
	}
	a.record("publish:" + id + ":" + repositoryID)
	return map[string]any{"id": id}, nil
}
func (a *gateActions) Resolve(_ context.Context, id, revision, decisionID, resolution, option, _ string) (map[string]any, error) {
	if err := a.current(id, revision); err != nil {
		return nil, err
	}
	a.record("resolve:" + id + ":" + decisionID + ":" + resolution + ":" + option)
	return map[string]any{"id": id}, nil
}
func (a *gateActions) Pause(id string) error { a.record("pause:" + id); return nil }
func (a *gateActions) Diff(context.Context, string) (map[string]any, error) {
	return map[string]any{"repositories": []map[string]any{{"repositoryId": "repo", "name": "repo", "diff": map[string]any{"stat": " calc.py | 4 +++-\n 1 file changed, 3 insertions(+), 1 deletion(-)\n", "untracked": []any{}}}}}, nil
}

func gateFixture(t *testing.T) (*Service, *store.Store, *gateActions, Chat) {
	t.Helper()
	s, db, _ := fixture(t)
	a := &gateActions{db: db}
	s.Actions = a
	chat, err := s.Create("Workspace", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, db, a, chat
}

const planID, finalID, doneID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"

func planTask(attempt string, recommended string) map[string]any {
	return map[string]any{"id": planID, "title": "Fix rounding", "status": "awaiting_plan", "stage": "plan", "messages": []any{}, "approvals": []any{}, "repository": map[string]any{"id": "repo", "name": "repo"},
		"attempts": []any{map[string]any{"id": attempt, "stage": "plan", "status": "complete", "finishedAt": "2026-01-01T00:00:00Z", "handoff": map[string]any{"verdict": "complete", "summary": "Two ways", "recommendedOptionId": recommended, "recommendationReason": "Smallest",
			"options": []any{map[string]any{"id": "focused", "title": "Focused fix", "description": "Round once", "tradeoffs": "Leaves old helper"}, map[string]any{"id": "broad", "title": "Rewrite helper", "description": "Replace", "tradeoffs": "Larger diff"}}}}}}
}

func save(t *testing.T, db *store.Store, value map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(value)
	if err := db.Save(raw, json.RawMessage(`{"type":"test"}`)); err != nil {
		t.Fatal(err)
	}
}

func settled(t *testing.T, s *Service, id string) Proposal {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ := s.Proposals("*")
		for _, p := range rows {
			if p.ID == id && p.Status != "applying" {
				return p
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("proposal is still applying")
	return Proposal{}
}

func propose(s *Service, chat Chat, taskID, operation string, body map[string]any) (Proposal, error) {
	value, err := s.call(context.Background(), chat, "propose_task_change", map[string]any{"taskId": taskID, "operation": operation, "body": body, "reason": "The person asked"})
	if err != nil {
		return Proposal{}, err
	}
	return value.(Proposal), nil
}

func TestProposalBodiesAreTypedAndGateIDsFilledIn(t *testing.T) {
	s, db, _, chat := gateFixture(t)
	save(t, db, planTask("plan-1", "focused"))
	// The model's guesses from the audit fail with what to send instead.
	for body, want := range map[string]string{
		`{"approachId":"a"}`:          `unexpected field "approachId"; allowed fields: optionId, note`,
		`{"optionId":"a"}`:            `"a" is not an option of the current plan; options: "focused" (Focused fix), "broad" (Rewrite helper)`,
		`{"planAttemptId":"plan-1"}`:  "do not send planAttemptId",
		`{"optionId":3}`:              "optionId must be a string",
		`{"note":"x","checkpoint":1}`: `unexpected field "checkpoint"`,
	} {
		var parsed map[string]any
		_ = json.Unmarshal([]byte(body), &parsed)
		if _, err := propose(s, chat, planID, "approve", parsed); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", body, err, want)
		}
	}
	p, err := propose(s, chat, planID, "approve", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Body["optionId"] != "focused" || p.Gate.PlanAttemptID != "plan-1" || p.Gate.Kind != "plan" {
		t.Fatalf("gate ids not filled: %#v %#v", p.Body, p.Gate)
	}
	if title := obj(p.Effect["option"])["title"]; title != "Focused fix" || p.Effect["recommended"] != true {
		t.Fatalf("effect does not show the option: %#v", p.Effect)
	}
	// Proposals that would do nothing are refused when made.
	for operation, want := range map[string]string{"accept": "not waiting for final approval", "publish": "accept its result before publishing", "start": "already started", "resume": "only a paused", "pause": "nothing running", "resolve": "resolution is required"} {
		if _, err := propose(s, chat, planID, operation, map[string]any{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", operation, err, want)
		}
	}
	if _, err := propose(s, chat, planID, "edit", map[string]any{"title": "Fix rounding"}); err == nil || !strings.Contains(err.Error(), "no field would change") {
		t.Fatalf("no-op edit: %v", err)
	}
	schema := obj(obj(obj(toolByName("propose_task_change").InputSchema["properties"])["body"]))
	if len(array(schema["anyOf"])) == 0 && len(schema["anyOf"].([]any)) == 0 {
		t.Fatal("body has no per-operation schemas")
	}
	for _, branch := range schema["anyOf"].([]any) {
		if obj(branch)["additionalProperties"] != false {
			t.Fatalf("open body schema: %#v", branch)
		}
	}
}

func toolByName(name string) tool {
	for _, t := range tools() {
		if t.Name == name {
			return t
		}
	}
	return tool{}
}

func TestApprovalIsPinnedToThePlanNotTheTaskRevision(t *testing.T) {
	s, db, a, chat := gateFixture(t)
	save(t, db, planTask("plan-1", "focused"))
	p, err := propose(s, chat, planID, "approve", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	// Unrelated changes to the task leave the decision valid.
	changed := planTask("plan-1", "focused")
	changed["updatedAt"], changed["latestSummary"] = "2026-01-02T00:00:00Z", "still waiting"
	save(t, db, changed)
	decided, err := s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": p.ID, "decision": "approve"})
	if err != nil || decided.Status != "applying" {
		t.Fatalf("decision: %#v %v", decided, err)
	}
	if done := settled(t, s, p.ID); done.Status != "applied" {
		t.Fatalf("applied: %#v", done)
	}
	if calls := a.calls(); len(calls) != 1 || calls[0] != "approve:"+planID+":focused:plan-1" {
		t.Fatalf("calls: %v", calls)
	}
	// A replaced plan fails with that reason, and a retry shows what changed before applying.
	save(t, db, planTask("plan-1", "focused"))
	p, _ = propose(s, chat, planID, "approve", map[string]any{})
	replaced := planTask("plan-2", "broad")
	save(t, db, replaced)
	_, _ = s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": p.ID, "decision": "approve"})
	failed := settled(t, s, p.ID)
	if failed.Status != "failed" || !strings.Contains(failed.Error, "the plan was replaced by a newer one") {
		t.Fatalf("stale plan: %#v", failed)
	}
	retried, err := s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": p.ID, "decision": "retry"})
	if err != nil || retried.Status != "pending" || len(retried.Changes) == 0 || !strings.Contains(strings.Join(retried.Changes, " "), `"Rewrite helper"`) {
		t.Fatalf("retry: %#v %v", retried, err)
	}
	if retried.Gate.PlanAttemptID != "plan-2" || retried.Body["optionId"] != "broad" {
		t.Fatalf("retry did not re-resolve: %#v", retried.Gate)
	}
	_, _ = s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": p.ID, "decision": "approve"})
	if done := settled(t, s, p.ID); done.Status != "applied" {
		t.Fatalf("after retry: %#v", done)
	}
}

func TestPauseNeedsNoPinAndAcceptAppliesInTheBackground(t *testing.T) {
	s, db, a, chat := gateFixture(t)
	running := map[string]any{"id": doneID, "title": "Running", "status": "running", "stage": "implement", "messages": []any{}, "approvals": []any{}}
	save(t, db, running)
	p, err := propose(s, chat, doneID, "pause", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	running["latestSummary"] = "progress"
	save(t, db, running)
	_, _ = s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": p.ID, "decision": "approve"})
	if done := settled(t, s, p.ID); done.Status != "applied" {
		t.Fatalf("pause on a running task: %#v", done)
	}
	final := map[string]any{"id": finalID, "title": "Final", "status": "awaiting_final", "stage": "review", "reviewedFingerprint": "fp-1", "verifiedFingerprint": "fp-1", "messages": []any{}, "approvals": []any{}, "repository": map[string]any{"id": "repo", "name": "repo"},
		"attempts": []any{map[string]any{"stage": "verify", "status": "complete", "handoff": map[string]any{"summary": "Checks pass", "checks": []any{map[string]any{"code": float64(0)}}}}, map[string]any{"stage": "review", "status": "complete", "handoff": map[string]any{"verdict": "complete", "summary": "Looks right"}}}}
	save(t, db, final)
	a.block = make(chan struct{})
	accept, err := propose(s, chat, finalID, "accept", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := obj(accept.Effect["diff"]); diff["summary"] != "1 file changed, 3 insertions(+), 1 deletion(-)" {
		t.Fatalf("accept effect has no diff: %#v", accept.Effect)
	}
	if verification := obj(accept.Effect["verification"]); verification["current"] != true || verification["checks"] != 1 {
		t.Fatalf("accept effect has no verification: %#v", accept.Effect["verification"])
	}
	// The request that approved it ends (the page closed); the acceptance carries on.
	ctx, cancel := context.WithCancel(context.Background())
	decided, err := s.Decide(ctx, chat.ID, map[string]any{"proposalId": accept.ID, "decision": "approve"})
	cancel()
	if err != nil || decided.Status != "applying" {
		t.Fatalf("accept: %#v %v", decided, err)
	}
	close(a.block)
	if done := settled(t, s, accept.ID); done.Status != "applied" {
		t.Fatalf("accept after the page closed: %#v", done)
	}
	// A changed result fails with that reason.
	save(t, db, final)
	accept, _ = propose(s, chat, finalID, "accept", map[string]any{})
	final["reviewedFingerprint"], final["verifiedFingerprint"] = "fp-2", "fp-2"
	save(t, db, final)
	_, _ = s.Decide(context.Background(), chat.ID, map[string]any{"proposalId": accept.ID, "decision": "approve"})
	if done := settled(t, s, accept.ID); done.Status != "failed" || !strings.Contains(done.Error, "the result changed since it was reviewed") {
		t.Fatalf("changed result: %#v", done)
	}
}

func TestOperatorDecisionsNeedTheExactConfirmation(t *testing.T) {
	s, db, a, _ := gateFixture(t)
	chat, message := runningTurn(t, s)
	save(t, db, planTask("plan-1", "focused"))
	second := planTask("plan-9", "broad")
	second["id"], second["title"] = finalID, "Second"
	save(t, db, second)
	input := map[string]any{"action": "approve_plan", "taskIds": []any{planID, finalID}}
	// Without the person's confirmation the action refuses.
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err == nil || !strings.Contains(err.Error(), "needs the person's confirmation") {
		t.Fatalf("unconfirmed decision ran: %v", err)
	}
	done := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_1"})
	waiting := pending(t, s, chat.ID)
	items := array(obj(toJSON(waiting.Preview))["items"])
	if len(items) != 2 || obj(obj(obj(items[1])["effect"])["option"])["title"] != "Rewrite helper" {
		t.Fatalf("grouped preview: %#v", waiting.Preview)
	}
	// The person keeps only the first task.
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": waiting.ID, "decision": "allow", "selected": []any{planID}}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, done); o.decision != "allow" {
		t.Fatalf("hook: %#v", o)
	}
	result, err := s.call(context.Background(), chat, "run_task_action", input)
	if err != nil {
		t.Fatal(err)
	}
	rows := array(obj(toJSON(result))["results"])
	if len(rows) != 2 || obj(rows[0])["done"] != true || obj(rows[1])["skipped"] == nil {
		t.Fatalf("results: %#v", result)
	}
	if calls := a.calls(); len(calls) != 1 || calls[0] != "approve:"+planID+":focused:plan-1" {
		t.Fatalf("calls: %v", calls)
	}
	// One confirmation runs once.
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err == nil {
		t.Fatal("confirmation replayed")
	}
	// A decision that cannot apply is refused before anyone is asked.
	refused := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": map[string]any{"action": "accept", "taskId": planID}, "tool_use_id": "toolu_2"})
	if o := answered(t, refused); o.decision != "deny" || !strings.Contains(o.reason, "not waiting for final approval") {
		t.Fatalf("refusal: %#v", o)
	}
	_ = message
}

// No remembered answer covers the person's own decisions: the next one asks again.
func TestOperatorDecisionsAlwaysAsk(t *testing.T) {
	s, db, _, _ := gateFixture(t)
	chat, _ := runningTurn(t, s)
	save(t, db, planTask("plan-1", "focused"))
	input := map[string]any{"action": "approve_plan", "taskId": planID}
	done := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_1"})
	waiting := pending(t, s, chat.ID)
	for _, scope := range []string{"chat", "task", "repository"} {
		if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": waiting.ID, "decision": "remember", "scope": scope}); err == nil {
			t.Fatalf("a plan approval was remembered for the %s", scope)
		}
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": waiting.ID, "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, done); o.decision != "allow" {
		t.Fatalf("hook: %#v", o)
	}
	again := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_2"})
	next := pending(t, s, chat.ID)
	if next.ID == waiting.ID {
		t.Fatal("the second decision did not ask")
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": next.ID, "decision": "deny"}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, again); o.decision != "deny" {
		t.Fatalf("second decision ignored: %#v", o)
	}
}

func TestOperatorPublishShowsThePullRequestItOpens(t *testing.T) {
	s, db, a, _ := gateFixture(t)
	chat, _ := runningTurn(t, s)
	accepted := map[string]any{"id": doneID, "title": "Accepted", "status": "completed", "repository": map[string]any{"id": "repo", "name": "repo"}, "branch": "relay/fix", "chosenApproach": map[string]any{"id": "a"}, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "acceptedFingerprint": "fp", "messages": []any{},
		"approvals": []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp"}}}
	save(t, db, accepted)
	input := map[string]any{"action": "publish", "taskId": doneID}
	done := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_p"})
	waiting := pending(t, s, chat.ID)
	effect := obj(obj(array(obj(toJSON(waiting.Preview))["items"])[0])["effect"])
	if effect["branch"] != "relay/fix" || effect["repository"] != "repo" || obj(effect["diff"])["summary"] == nil {
		t.Fatalf("publish preview: %#v", effect)
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": waiting.ID, "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	answered(t, done)
	// The publication finishes while the call waits for it.
	go func() {
		time.Sleep(100 * time.Millisecond)
		accepted["publication"] = map[string]any{"url": "https://example.test/pull/7", "number": "7", "state": "open", "draft": true}
		save(t, db, accepted)
	}()
	result, err := s.call(context.Background(), chat, "run_task_action", input)
	if err != nil || obj(obj(result)["pullRequest"])["url"] != "https://example.test/pull/7" {
		t.Fatalf("publish result: %#v %v", result, err)
	}
	if calls := a.calls(); len(calls) != 1 || calls[0] != "publish:"+doneID+":repo" {
		t.Fatalf("calls: %v", calls)
	}
}

func toJSON(value any) any {
	raw, _ := json.Marshal(value)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

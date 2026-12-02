//go:build darwin || linux

package assistant

import (
	"context"
	"strings"
	"testing"
	"time"
)

// pushActions adds the push preview and records what a push-update control carried.
type pushActions struct {
	*gateActions
	pushed []map[string]any
}

func (a *pushActions) PushUpdatePreview(_ context.Context, id, repositoryID, _ string) (map[string]any, error) {
	return map[string]any{"remoteBranch": "team/fix", "remote": "origin", "remoteHead": strings.Repeat("b", 40), "ahead": 0, "uncommitted": true, "blockers": []string{}, "remoteBranchEditable": false,
		"pullRequest": map[string]any{"url": "https://example.test/pull/7"}, "diff": map[string]any{"files": 2, "additions": 5, "deletions": 1},
		"plan": map[string]any{"remoteBranch": "team/fix", "remoteHead": strings.Repeat("b", 40), "commitMessage": "Address review feedback: add a test", "updateDescription": false, "body": "Drafted"}}, nil
}

func (a *pushActions) Control(_ context.Context, id, operation string, body map[string]any) (any, error) {
	if err := a.current(id, text(body["taskRevision"])); err != nil {
		return nil, err
	}
	a.record(operation + ":" + id + ":" + text(body["repositoryId"]))
	a.pushed = append(a.pushed, body)
	return map[string]any{"id": id, "status": "completed"}, nil
}

func reworkedTask() map[string]any {
	return map[string]any{"id": doneID, "title": "Reworked", "status": "completed", "repository": map[string]any{"id": "repo", "name": "repo"}, "branch": "relay/fix", "remoteBranch": "team/fix",
		"chosenApproach": map[string]any{"id": "a"}, "reviewedFingerprint": "fp2", "verifiedFingerprint": "fp2", "acceptedFingerprint": "a2", "pushedFingerprint": "a1", "messages": []any{},
		"publication": map[string]any{"url": "https://example.test/pull/7", "number": "7", "state": "open", "draft": false},
		"approvals":   []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp2"}}}
}

func TestOperatorPushUpdateAsksAndPushesExactlyWhatWasShown(t *testing.T) {
	s, db, base, _ := gateFixture(t)
	a := &pushActions{gateActions: base}
	s.Actions = a
	chat, _ := runningTurn(t, s)
	task := reworkedTask()
	save(t, db, task)
	if verdict := classifyRelay("run_task_action", map[string]any{"action": "push_update"}); verdict.Decision != verdictConfirm {
		t.Fatalf("push_update does not ask: %#v", verdict)
	}
	input := map[string]any{"action": "push_update", "taskId": doneID}
	// Without the person's confirmation nothing runs.
	if _, err := s.call(context.Background(), chat, "run_task_action", input); err == nil || !strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("unconfirmed push: %v", err)
	}
	done := ask(s, context.Background(), chat, map[string]any{"tool_name": "mcp__relay__run_task_action", "tool_input": input, "tool_use_id": "toolu_u"})
	waiting := pending(t, s, chat.ID)
	effect := obj(obj(array(obj(toJSON(waiting.Preview))["items"])[0])["effect"])
	if effect["type"] != "push-update" || effect["branch"] != "team/fix" || effect["commitMessage"] != "Address review feedback: add a test" || obj(effect["diff"])["summary"] != "2 files · +5 −1" {
		t.Fatalf("push effect: %#v", effect)
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": waiting.ID, "decision": "allow"}); err != nil {
		t.Fatal(err)
	}
	answered(t, done)
	go func() {
		time.Sleep(100 * time.Millisecond)
		task["pushUpdate"] = map[string]any{"status": "complete", "summary": "Pushed abc to origin/team/fix.", "commit": "abc"}
		save(t, db, task)
	}()
	result, err := s.call(context.Background(), chat, "run_task_action", input)
	if err != nil || obj(result)["push"] != "complete" {
		t.Fatalf("push result: %#v %v", result, err)
	}
	if calls := a.calls(); len(calls) != 1 || calls[0] != "push-update:"+doneID+":repo" {
		t.Fatalf("calls: %v", calls)
	}
	confirmed := obj(a.pushed[0]["confirmed"])
	if confirmed["remoteHead"] != strings.Repeat("b", 40) || confirmed["updateDescription"] != false || confirmed["commitMessage"] != "Address review feedback: add a test" {
		t.Fatalf("pinned plan: %#v", confirmed)
	}
}

func TestPushUpdateGateRefusesWhenNothingIsWaiting(t *testing.T) {
	task := reworkedTask()
	task["pushedFingerprint"] = "a2"
	if _, _, err := resolveGate(task, nil, "push-update", map[string]any{}); err == nil || !strings.Contains(err.Error(), "no accepted update waiting") {
		t.Fatalf("nothing to push: %v", err)
	}
	task = reworkedTask()
	task["status"] = "paused"
	if _, _, err := resolveGate(task, nil, "push-update", map[string]any{}); err == nil || !strings.Contains(err.Error(), "accept its result") {
		t.Fatalf("unaccepted: %v", err)
	}
	body, gate, err := resolveGate(reworkedTask(), nil, "push-update", map[string]any{"confirmed": map[string]any{"remoteHead": "forged"}})
	if err != nil || body["confirmed"] != nil || gate.Fingerprint != "a2" || body["repositoryId"] != "repo" {
		t.Fatalf("gate: %#v %#v %v", body, gate, err)
	}
	moved := reworkedTask()
	moved["acceptedFingerprint"], moved["pushedFingerprint"] = "a3", "a1"
	if err := checkGate(moved, nil, gate); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stale gate: %v", err)
	}
}

package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
)

// briefedFinal is a stage result with the brief and answers agents return.
func briefedFinal(brief map[string]any, answers ...any) string {
	handoff := map[string]any{"summary": "Found evidence", "details": "Relevant source", "files": []any{}, "evidence": []any{}, "risks": []any{}, "options": []any{map[string]any{"id": "a", "title": "Approach", "description": "Change", "tradeoffs": "None"}}, "findings": []any{}, "verdict": "complete", "brief": brief, "directionAnswers": answers}
	body, _ := json.Marshal(handoff)
	line, _ := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]any{"type": "agent_message", "text": string(body)}})
	return string(line)
}

func saveStageTask(t *testing.T, db *store.Store, change func(map[string]any)) {
	t.Helper()
	task := readStageTask(t, db)
	change(task)
	body, _ := json.Marshal(task)
	if err := db.Save(body, nil); err != nil {
		t.Fatal(err)
	}
}

// promptContext reads the task context out of a captured prompt.
func promptContext(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, body, found := strings.Cut(string(raw), "TASK CONTEXT:\n")
	var out map[string]any
	if !found || json.NewDecoder(strings.NewReader(body)).Decode(&out) != nil {
		t.Fatalf("no task context in prompt")
	}
	return out
}

func TestStageResultCarriesBriefAndDirectionsToTheNextRun(t *testing.T) {
	first := briefedFinal(map[string]any{"state": "Cause found.", "next": "Pick a fix.", "ruledOut": []any{map[string]any{"text": "The cache", "why": "Misses are normal"}}},
		map[string]any{"number": 1.0, "outcome": "addressed", "note": "Checked the parser"},
		map[string]any{"number": 2.0, "outcome": "addressed", "note": "Kept it"})
	runner, options, db := stageFixture(t, "investigate", 1, "cat > \"$RELAY_PROMPT\"\nprintf '%s\\n' '"+first+"'")
	prompt := filepath.Join(t.TempDir(), "prompt")
	options.Environment["RELAY_PROMPT"] = prompt
	saveStageTask(t, db, func(task map[string]any) {
		for i, standing := range []bool{false, true} {
			if err := direction.Append(task, []string{"one", "two"}[i], []string{"Check the parser", "Keep the public API"}[i], "", standing, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if got := promptContext(t, prompt); len(array(got["directions"])) != 2 || len(array(got["answeredDirections"])) != 0 || got["messages"] != nil || got["attempts"] != nil {
		t.Fatalf("first prompt: %v", got["directions"])
	}
	task := readStageTask(t, db)
	handoff := object(object(array(task["attempts"])[0])["handoff"])
	if handoff["brief"] != nil || handoff["directionAnswers"] != nil || handoff["summary"] != "Found evidence" || task["briefNotes"] != nil {
		t.Fatalf("task-level parts left in the run: %v", handoff)
	}
	row, _, err := brief.Read(db, stageTaskID)
	if err != nil || row.State != "Cause found." || len(row.RuledOut) != 1 || row.Stage != "investigate" {
		t.Fatalf("brief: %+v %v", row, err)
	}
	if task["stage"] != "plan" {
		t.Fatalf("stage: %v", task["stage"])
	}

	// The next agent reads the brief, still has the standing direction and can see the settled one.
	if err = runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	got := promptContext(t, prompt)
	page, bound, settled := object(got["brief"]), array(got["directions"]), array(got["answeredDirections"])
	if page["state"] != "Cause found." || len(array(page["ruledOut"])) != 1 {
		t.Fatalf("brief missing from the next prompt: %v", page)
	}
	if len(bound) != 1 || object(bound[0])["text"] != "Keep the public API" || object(bound[0])["standing"] != true {
		t.Fatalf("standing direction lost: %v", bound)
	}
	if len(settled) != 1 || object(settled[0])["text"] != "Check the parser" || object(settled[0])["note"] != "Checked the parser" {
		t.Fatalf("settled direction hidden: %v", settled)
	}
}

func TestUnansweredDirectionStaysBindingUntilARunAnswers(t *testing.T) {
	runner, options, db := stageFixture(t, "investigate", 1, "cat > \"$RELAY_PROMPT\"\nprintf '%s\\n' '"+stageFinal()+"'")
	prompt := filepath.Join(t.TempDir(), "prompt")
	options.Environment["RELAY_PROMPT"] = prompt
	saveStageTask(t, db, func(task map[string]any) {
		_ = direction.Append(task, "one", "Check the parser", "", false, time.Now())
	})
	for i := 0; i < 2; i++ {
		if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
			t.Fatal(err)
		}
	}
	bound := array(promptContext(t, prompt)["directions"])
	if len(bound) != 1 || text(object(bound[0])["earlierAnswer"]) == "" {
		t.Fatalf("ignored direction was dropped: %v", bound)
	}
	// Seen by a finished run, so it no longer blocks the plan gate.
	if _, err := (Service{Store: db}).Approve(stageTaskID, "a", "", Authorization{Human: true}); err != nil {
		t.Fatal(err)
	}
}

func TestDirectionStaysOpenUntilEveryRepositoryRan(t *testing.T) {
	final := briefedFinal(map[string]any{}, map[string]any{"number": 1.0, "outcome": "addressed", "note": "Done here"})
	runner, options, db := stageFixture(t, "investigate", 2, "cat >/dev/null\nprintf '%s\\n' '"+final+"'")
	saveStageTask(t, db, func(task map[string]any) {
		_ = direction.Append(task, "one", "Check both sides", "", false, time.Now())
	})
	for _, want := range []string{direction.Partly, direction.Addressed} {
		if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
			t.Fatal(err)
		}
		if row := direction.List(readStageTask(t, db))[0]; row.State != want {
			t.Fatalf("state %s, want %s", row.State, want)
		}
	}
}

func TestFailedRunKeepsDirectionAndBrief(t *testing.T) {
	runner, options, db := stageFixture(t, "plan", 1, "cat >/dev/null\nexit 3")
	saveStageTask(t, db, func(task map[string]any) {
		_ = direction.Append(task, "one", "Check the parser", "", false, time.Now())
	})
	if _, err := brief.Update(db, stageTaskID, map[string]any{"state": "Halfway"}, brief.Author{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = runner.Run(context.Background(), stageTaskID, options)
	task := readStageTask(t, db)
	if len(direction.Binding(task)) != 1 || !hasPending(task) {
		t.Fatalf("a failed run settled the direction: %v", task["messages"])
	}
	if row, _, err := brief.Read(db, stageTaskID); err != nil || row.State != "Halfway" {
		t.Fatalf("brief lost: %+v %v", row, err)
	}
}

func TestDamagedBriefDoesNotStopWork(t *testing.T) {
	runner, options, db := stageFixture(t, "plan", 1, "cat >/dev/null\nprintf '%s\\n' '"+briefedFinal(map[string]any{"state": "New"})+"'")
	if err := db.SetMeta(brief.Key(stageTaskID), "{broken"); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if task := readStageTask(t, db); task["status"] != "awaiting_plan" {
		t.Fatalf("status: %v", task["status"])
	}
}

func TestRunHistoryStaysBounded(t *testing.T) {
	attempts := []any{}
	for i := 0; i < 90; i++ {
		stage := []string{"implement", "verify", "review"}[i%3]
		attempts = append(attempts, map[string]any{"id": string(rune('a'+i%26)) + stage, "stage": stage, "status": "complete", "handoff": map[string]any{"summary": strings.Repeat("s", 2000), "details": strings.Repeat("d", 20000), "verdict": "complete"}})
	}
	attempts = append(attempts, map[string]any{"id": "last", "stage": "implement", "status": "failed", "error": "stopped"})
	recent, earlier := runHistory(attempts)
	if len(recent) != 4 || object(recent[3])["id"] != "last" || len(earlier) != 40 {
		t.Fatalf("recent %d earlier %d", len(recent), len(earlier))
	}
	body, _ := json.Marshal(earlier)
	if len(body) > 25000 || strings.Contains(string(body), "dddd") {
		t.Fatalf("one-line history is %d bytes", len(body))
	}
	if recent, earlier = runHistory(nil); recent == nil || earlier == nil {
		t.Fatal("empty history must encode as lists")
	}
}

// sendDuringRun runs the stage and sends a direction once the agent has started.
func sendDuringRun(t *testing.T, runner *StageRunner, options StageOptions, db *store.Store, id string) {
	t.Helper()
	dir := t.TempDir()
	options.Environment["RELAY_MARKER"], options.Environment["RELAY_RELEASE"] = filepath.Join(dir, "started"), filepath.Join(dir, "release")
	done := make(chan error, 1)
	go func() { done <- runner.Run(context.Background(), stageTaskID, options) }()
	waitFile(t, options.Environment["RELAY_MARKER"])
	saveStageTask(t, db, func(task map[string]any) {
		if err := direction.Append(task, id, "Sent while it ran", "", false, time.Now()); err != nil {
			t.Error(err)
		}
	})
	if err := os.WriteFile(options.Environment["RELAY_RELEASE"], nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

const waitingAgent = "touch \"$RELAY_MARKER\"\nwhile [ ! -f \"$RELAY_RELEASE\" ]; do sleep 0.05; done\ncat >/dev/null\nprintf '%s\\n' '"

func TestLastRepositoryCannotSettleDirectionTheFirstNeverSaw(t *testing.T) {
	final := briefedFinal(map[string]any{}, map[string]any{"number": 1.0, "outcome": "addressed", "note": "Done here"})
	runner, options, db := stageFixture(t, "investigate", 2, waitingAgent+final+"'")
	sendDuringRun(t, runner, options, db, "one")
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	task := readStageTask(t, db)
	if row := direction.List(task)[0]; row.State != direction.Partly || len(direction.Binding(task)) != 1 {
		t.Fatalf("settled by one repository: %+v", row)
	}
}

func TestInvestigationRunsAgainForDirectionThatArrivedDuringIt(t *testing.T) {
	runner, options, db := stageFixture(t, "investigate", 1, waitingAgent+stageFinal()+"'")
	saveStageTask(t, db, func(task map[string]any) { task["preset"] = "investigate" })
	sendDuringRun(t, runner, options, db, "one")
	if task := readStageTask(t, db); task["status"] != "queued" || task["stage"] != "investigate" {
		t.Fatalf("finished without delivering: %v %v", task["status"], task["stage"])
	}
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if task := readStageTask(t, db); task["status"] != "completed" || hasPending(task) {
		t.Fatalf("status %v", task["status"])
	}
}

func TestTriageNeitherSeesNorSettlesDirection(t *testing.T) {
	final := briefedFinal(map[string]any{"state": "Picked"}, map[string]any{"number": 1.0, "outcome": "addressed", "note": "Done"})
	final = strings.Replace(final, `\"verdict\"`, `\"routing\":{\"investigate\":\"codex\",\"plan\":\"codex\",\"implement\":\"codex\",\"review\":\"codex\"},\"verdict\"`, 1)
	runner, options, db := stageFixture(t, "triage", 1, "cat >/dev/null\nprintf '%s\\n' '"+final+"'")
	saveStageTask(t, db, func(task map[string]any) {
		_ = direction.Append(task, "one", "Check the parser", "", false, time.Now())
	})
	if err := runner.Run(context.Background(), stageTaskID, options); err != nil {
		t.Fatal(err)
	}
	if row := direction.List(readStageTask(t, db))[0]; row.State != direction.Queued {
		t.Fatalf("triage settled it: %+v", row)
	}
}

func TestDirectionSentWhileARunIsPreparedJoinsIt(t *testing.T) {
	runner, _, db := stageFixture(t, "plan", 1, "")
	before, err := db.Get(stageTaskID)
	if err != nil {
		t.Fatal(err)
	}
	saveStageTask(t, db, func(task map[string]any) {
		_ = direction.Append(task, "one", "Check the parser", "", false, time.Now())
	})
	if _, task, err := runner.onlyDirectionChanged(stageTaskID, before); err != nil || len(direction.Binding(task)) != 1 {
		t.Fatalf("direction stopped the start: %v", err)
	}
	saveStageTask(t, db, func(task map[string]any) { task["stage"] = "implement" })
	if _, _, err = runner.onlyDirectionChanged(stageTaskID, before); err == nil {
		t.Fatal("another change was ignored")
	}
}

func TestContinuationNoteIsContextNotDirection(t *testing.T) {
	task := map[string]any{"messages": []any{
		map[string]any{"id": "c", "role": "user", "text": "Continue from the checkpoint", "delivery": direction.Background},
		map[string]any{"id": "s", "role": "user", "text": "Keep the API", "delivery": "delivered", "shownAt": "2026-01-01T00:00:00.000Z", "standing": true},
	}}
	if rows := direction.List(task); len(rows) != 1 || rows[0].Number != 2 {
		t.Fatalf("directions: %+v", rows)
	}
	if notes := continuationNotes(task); len(notes) != 1 {
		t.Fatalf("notes: %v", notes)
	}
	// The terminal and publication agents get what the person set for every agent.
	if standing := array(anyList(agentTaskContext(task, nil)["standingDirections"])); len(standing) != 1 {
		t.Fatalf("standing: %v", standing)
	}
}

func anyList(value any) any {
	var out any
	_ = json.Unmarshal(mustJSON(value), &out)
	return out
}

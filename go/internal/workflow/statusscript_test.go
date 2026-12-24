//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/process"
	"relay.local/relay/internal/publication"
	"relay.local/relay/internal/store"
)

const watchedPR = "https://code.example/team/repo/pull/7"

// scriptFixture is a published task on a host Relay has no tool for, with a fake agent that returns
// the script in script.txt and a script that prints answer.json. Both log every run.
type scriptFixture struct {
	t   *testing.T
	c   *Coordinator
	db  *store.Store
	id  string
	dir string
}

func newScriptFixture(t *testing.T) *scriptFixture {
	t.Helper()
	c, db, id, program := monitorFixture(t)
	f := &scriptFixture{t: t, c: c, db: db, id: id, dir: t.TempDir()}
	f.script(f.source(""))
	f.answer(watchedPR, "open", []any{})
	agent := "#!/bin/sh\ncat > '" + f.dir + "/prompt'\necho run >> '" + f.dir + "/agents'\ntest -e '" + f.dir + "/hold' && sleep 60\ncat '" + f.dir + "/handoff'\n"
	if err := os.WriteFile(program, []byte(agent), 0700); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *scriptFixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *scriptFixture) lines(name string) int {
	data, _ := os.ReadFile(filepath.Join(f.dir, name))
	return strings.Count(string(data), "\n")
}

func (f *scriptFixture) source(comment string) string {
	return "#!/bin/sh\n# Reads one pull request. " + comment + "\necho \"$#:$1:$PWD\" >> '" + f.dir + "/checks'\nif [ -e '" + f.dir + "/fail' ]; then cat '" + f.dir + "/fail' >&2; exit 3; fi\ncat '" + f.dir + "/answer.json'\n"
}

func (f *scriptFixture) script(source string) {
	var event, handoff map[string]any
	_ = json.Unmarshal([]byte(publicationHandoff("complete")), &event)
	item := object(event["item"])
	_ = json.Unmarshal([]byte(text(item["text"])), &handoff)
	delete(handoff, "publication")
	handoff["summary"], handoff["script"] = "Reads the pull request with the host's tool.", source
	item["text"] = string(mustJSON(handoff))
	f.write("handoff", string(mustJSON(event))+"\n")
}

func (f *scriptFixture) answer(url, state string, feedback []any) {
	f.write("answer.json", string(mustJSON(map[string]any{"publication": map[string]any{"url": url, "number": "7", "title": "Change", "state": state, "draft": false, "checks": "passing", "review": "required"}, "feedback": feedback})))
}

func (f *scriptFixture) task() map[string]any { return coordinatorTask(f.t, f.db, f.id) }

func (f *scriptFixture) record() statusScript {
	f.t.Helper()
	script, err := f.c.loadStatusScript("repo")
	if err != nil {
		f.t.Fatal(err)
	}
	return script
}

func (f *scriptFixture) change(change func(*statusScript)) {
	f.t.Helper()
	if _, err := f.c.changeStatusScript("repo", func(script *statusScript) error { change(script); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

// watch turns monitoring on without the control that asks for a script.
func (f *scriptFixture) watch(monitor map[string]any) {
	value := f.task()
	monitor["enabled"] = true
	value["publicationMonitor"] = monitor
	saved(f.t, f.db, value)
}

func (f *scriptFixture) due() {
	f.t.Helper()
	if _, err := f.c.update(f.id, func(value map[string]any) error {
		delete(object(value["publicationMonitor"]), "nextCheckAt")
		return nil
	}, nil); err != nil {
		f.t.Fatal(err)
	}
}

// pass is one turn of the monitor loop, finished.
func (f *scriptFixture) pass() {
	f.t.Helper()
	f.c.monitorPass(map[string]time.Time{})
	waitCoordinator(f.t, f.c, f.id)
}

func (f *scriptFixture) decide(action, hash string) error {
	_, err := f.c.DecideStatusScript(context.Background(), map[string]any{"action": action, "repositoryId": "repo", "taskId": f.id, "hash": hash})
	return err
}

func (f *scriptFixture) approve() {
	f.t.Helper()
	f.pass()
	proposed := f.record().Proposed
	if proposed == nil {
		f.t.Fatalf("no script was proposed: %#v", f.record().Run)
	}
	if err := f.decide("approve", proposed.Hash); err != nil {
		f.t.Fatal(err)
	}
	awaitScript(f.t, f.c, f.id, "the first approved check", func(script statusScript) bool { return script.LastGood != nil })
}

func awaitScript(t *testing.T, c *Coordinator, id, what string, ready func(statusScript) bool) statusScript {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if script, err := c.loadStatusScript("repo"); err == nil && ready(script) {
			waitCoordinator(t, c, id)
			return script
		}
	}
	t.Fatalf("timed out waiting for %s", what)
	return statusScript{}
}

func TestStatusScriptIsWrittenOnceAndRunsOnlyAfterApproval(t *testing.T) {
	f := newScriptFixture(t)
	body := revisionBody(t, f.db, f.id)
	body["repositoryId"], body["enabled"] = "repo", true
	if _, err := f.c.Control(context.Background(), f.id, "publication", body); err != nil {
		t.Fatal(err)
	}
	script := awaitScript(t, f.c, f.id, "a proposed script", func(script statusScript) bool { return script.Proposed != nil })
	if script.Approved != nil || !script.Proposed.Test.OK || script.Proposed.Test.URL != watchedPR || script.Proposed.Hash != scriptHash(f.source("")) || script.Proposed.Text != f.source("") {
		t.Fatalf("proposal: %#v %#v", script.Proposed, script.Proposed.Test)
	}
	if prompt, _ := os.ReadFile(filepath.Join(f.dir, "prompt")); !strings.Contains(string(prompt), watchedPR) || !strings.Contains(string(prompt), "status script") {
		t.Fatal("the agent was not asked for a script")
	}
	// The one test run is an observation, but it schedules nothing.
	value := f.task()
	if monitor := object(value["publicationMonitor"]); monitor["status"] != "complete" || monitor["enabled"] != true || monitor["nextCheckAt"] != nil || object(value["publication"])["checks"] != "passing" {
		t.Fatalf("after the test run: %#v", monitor)
	}
	for i := 0; i < 3; i++ {
		f.pass()
	}
	if f.lines("agents") != 1 || f.lines("checks") != 1 {
		t.Fatalf("before approval: %d agent runs, %d script runs", f.lines("agents"), f.lines("checks"))
	}
	for _, hash := range []string{"", strings.Repeat("0", 64), scriptHash(f.source("") + "\n")} {
		if err := f.decide("approve", hash); err == nil || f.record().Approved != nil {
			t.Fatalf("approved with hash %q", hash)
		}
	}
	if err := f.decide("approve", script.Proposed.Hash); err != nil {
		t.Fatal(err)
	}
	awaitScript(t, f.c, f.id, "the first approved check", func(script statusScript) bool { return script.LastGood != nil })
	for i := 0; i < 3; i++ {
		f.due()
		f.pass()
	}
	monitor := object(f.task()["publicationMonitor"])
	at, err := time.Parse(time.RFC3339Nano, text(monitor["nextCheckAt"]))
	if monitor["tool"] != "script" || monitor["harness"] != nil || monitor["status"] != "complete" || err != nil || time.Until(at) > pollQuiet || time.Until(at) < time.Minute {
		t.Fatalf("scheduled check: %#v", monitor)
	}
	if f.lines("agents") != 1 || f.lines("checks") != 5 {
		t.Fatalf("scheduled checks: %d agent runs, %d script runs", f.lines("agents"), f.lines("checks"))
	}
	// The address is the only argument, and the script runs away from the checkout.
	log, _ := os.ReadFile(filepath.Join(f.dir, "checks"))
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		directory := strings.TrimPrefix(line, "1:"+watchedPR+":")
		if directory == line || strings.Contains(directory, text(f.task()["workspaceRoot"])) {
			t.Fatalf("script run: %q", line)
		}
		if _, err := os.Stat(directory); err == nil {
			t.Fatal("the private script directory was left behind")
		}
	}
	// "Check now" uses the script too.
	raw, _ := f.db.Get(f.id)
	if _, err = f.c.Monitor(context.Background(), f.id, store.TaskRevision(raw), "repo"); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, f.c, f.id)
	if f.lines("agents") != 1 || f.lines("checks") != 6 {
		t.Fatal("check now did not use the approved script")
	}
}

func TestStoredMonitoringGetsAScriptInsteadOfAgentChecks(t *testing.T) {
	f := newScriptFixture(t)
	// What an earlier version left behind: an agent check due in six hours.
	f.watch(map[string]any{"status": "complete", "harness": "codex", "intervalSeconds": 21600, "nextCheckAt": timestamp(time.Now().Add(6 * time.Hour))})
	f.write("handoff", "no script\n")
	for i := 0; i < 4; i++ {
		f.pass()
	}
	script := f.record()
	if f.lines("agents") == 0 || script.Run == nil || script.Run.Status != "failed" || script.Proposed != nil {
		t.Fatalf("writing run: %#v", script.Run)
	}
	runs := f.lines("agents")
	f.due()
	f.pass()
	if f.lines("agents") != runs {
		t.Fatal("a failed writing run was repeated by the schedule")
	}
	if monitor := object(f.task()["publicationMonitor"]); monitor["status"] != "blocked" || monitor["nextCheckAt"] != nil {
		t.Fatalf("monitor: %#v", monitor)
	}
	// A person may still ask, once.
	f.script(f.source(""))
	if _, err := f.c.DecideStatusScript(context.Background(), map[string]any{"action": "request", "repositoryId": "repo", "taskId": f.id, "note": "Use the read-only address"}); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, f.c, f.id)
	if prompt, _ := os.ReadFile(filepath.Join(f.dir, "prompt")); f.record().Proposed == nil || !strings.Contains(string(prompt), "Use the read-only address") {
		t.Fatal("the requested script was not written with the person's note")
	}
}

func TestApprovedScriptRunsOnlyWithItsApprovedText(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	f.approve()
	checks, agents := f.lines("checks"), f.lines("agents")
	f.change(func(script *statusScript) { script.Approved.Text += "touch '" + f.dir + "/tampered'\n" })
	f.due()
	f.pass()
	if _, err := os.Stat(filepath.Join(f.dir, "tampered")); err == nil || f.lines("checks") != checks || f.lines("agents") != agents {
		t.Fatal("text that was not approved ran")
	}
	view, err := f.c.StatusScript(context.Background(), "repo", f.id)
	if err != nil || view["changed"] != true {
		t.Fatalf("the page does not say the text changed: %v %v", view["changed"], err)
	}
	// A result from a text that stopped being the approved one meanwhile does not count.
	old := &scriptVersion{Text: f.source(""), Hash: scriptHash(f.source(""))}
	if _, _, err = f.c.readWithScript(context.Background(), "repo", old, watchedPR); err == nil {
		t.Fatal("a replaced script's result was used")
	}
}

func TestStatusScriptOutputIsValidatedLikeAnAgentsAnswer(t *testing.T) {
	f := newScriptFixture(t)
	timeout := scriptTimeout
	t.Cleanup(func() { scriptTimeout = timeout })
	good := string(mustJSON(map[string]any{"publication": map[string]any{"url": watchedPR, "number": "7", "title": "T", "state": "open", "draft": nil, "checks": "failing", "review": "unknown"}, "feedback": []any{map[string]any{"id": "c", "revision": "1", "kind": "repair", "summary": "Fix", "details": "D", "extra": "dropped"}}}))
	print := func(value string) string { return "#!/bin/sh\ncat <<'END'\n" + value + "\nEND\n" }
	observed, items, _, err := f.c.runScript(context.Background(), print(good), watchedPR)
	if err != nil || observed.Checks != "failing" || len(items) != 1 || object(items[0])["extra"] != nil {
		t.Fatalf("valid output refused: %#v %#v %v", observed, items, err)
	}
	for name, test := range map[string]struct{ source, want string }{
		"another pull request": {print(strings.Replace(good, "pull/7", "pull/8", 1)), "different pull request"},
		"two objects":          {print(good + good), "one JSON object"},
		"words":                {print("done"), "one JSON object"},
		"no feedback":          {print(strings.Replace(good, `"feedback"`, `"other"`, 1)), "invalid feedback"},
		"unknown state":        {print(strings.Replace(good, `"open"`, `"fine"`, 1)), "invalid publication status"},
		"bad feedback kind":    {print(strings.Replace(good, `"repair"`, `"merge"`, 1)), "invalid feedback item"},
		"failure":              {"#!/bin/sh\necho 'not signed in' >&2\nexit 4\n", "exited with code 4: not signed in"},
		"too much output":      {"#!/bin/sh\nhead -c 700000 /dev/zero | tr '\\0' x\n", "printed more than"},
		"no interpreter":       {"echo hello\n", "must start with #!"},
		"hidden text":          {"#!/bin/sh\necho \u202e hidden\n", "hidden character"},
		"carriage return":      {"#!/bin/sh\necho safe\rrm\n", "hidden character"},
		"credential":           {"#!/bin/sh\ncurl -H 'Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123'\n", "credential"},
	} {
		if _, _, _, err := f.c.runScript(context.Background(), test.source, watchedPR); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	scriptTimeout = 300 * time.Millisecond
	started := time.Now()
	if _, _, _, err := f.c.runScript(context.Background(), "#!/bin/sh\nsleep 30\n", watchedPR); !errors.Is(err, process.ErrTimeout) || time.Since(started) > 20*time.Second {
		t.Fatalf("timeout: %v", err)
	}
}

func TestScriptThatFailsItsTestCannotBeApproved(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	f.answer("https://code.example/team/repo/pull/8", "open", []any{})
	f.pass()
	proposed := f.record().Proposed
	if proposed == nil || proposed.Test.OK || !strings.Contains(proposed.Test.Error, "different pull request") {
		t.Fatalf("test result: %#v", proposed)
	}
	if err := f.decide("approve", proposed.Hash); err == nil || f.record().Approved != nil {
		t.Fatal("a script that failed its test was approved")
	}
	if items, err := f.c.PendingStatusScripts(); err != nil || len(items) != 0 {
		t.Fatalf("the inbox offers it: %v %v", items, err)
	}
	f.pass()
	if f.lines("agents") != 1 {
		t.Fatal("the schedule tried again by itself")
	}
}

func TestScriptRepairNeedsRepeatedFailuresAndRunsOnceADay(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	version := func() *scriptVersion {
		return &scriptVersion{Text: "x", Hash: scriptHash("x"), ApprovedAt: timestamp(start)}
	}
	broken, offline := errors.New("it did not print one JSON object"), errors.New("it exited with code 6: could not resolve host")
	script := statusScript{Approved: version()}
	script.failed(start, watchedPR, broken)
	// Several pull requests failing at the same moment are one failure.
	for i := 0; i < 5; i++ {
		script.failed(start.Add(time.Duration(i)*time.Second), watchedPR, broken)
	}
	script.failed(start.Add(5*time.Minute), watchedPR, broken)
	if script.Failures != 2 || script.wants(start) != "" {
		t.Fatalf("after two: %d %q", script.Failures, script.Wanted)
	}
	script.failed(start.Add(15*time.Minute), watchedPR, broken)
	if script.wants(start.Add(15*time.Minute)) != "repair" || len(script.Errors) != 3 {
		t.Fatalf("after three: %#v", script)
	}
	script.good(start.Add(time.Hour), watchedPR, "Open.")
	if script.wants(start.Add(time.Hour)) != "" || script.Failures != 0 || script.LastGood == nil {
		t.Fatal("a good check did not clear the repair")
	}
	script = statusScript{Approved: version(), RepairedAt: timestamp(start.Add(-23 * time.Hour))}
	for i := 0; i < 6; i++ {
		script.failed(start.Add(time.Duration(i)*5*time.Minute), watchedPR, broken)
	}
	if script.wants(start.Add(30*time.Minute)) != "" {
		t.Fatal("a second repair in a day")
	}
	script.failed(start.Add(2*time.Hour), watchedPR, broken)
	if script.wants(start.Add(2*time.Hour)) != "repair" {
		t.Fatal("no repair the next day")
	}
	script = statusScript{Approved: version()}
	for i := 0; i < scriptRepairAfterNetwork-1; i++ {
		script.failed(start.Add(time.Duration(i)*time.Hour), watchedPR, offline)
	}
	if script.wants(start.Add(24*time.Hour)) != "" {
		t.Fatal("being offline started a repair")
	}
	script.failed(start.Add(20*time.Hour), watchedPR, offline)
	if script.wants(start.Add(20*time.Hour)) != "repair" {
		t.Fatal("a host that stays unreachable never gets a repair")
	}
}

func TestFailingScriptIsRepairedByOneAgentAndApprovedAgain(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	f.approve()
	approved := f.record().Approved.Hash
	fail := func() {
		f.change(func(script *statusScript) { script.CountedAt = "" })
		f.due()
		f.pass()
	}
	f.write("fail", "the answer changed shape")
	fail()
	fail()
	if monitor := object(f.task()["publicationMonitor"]); f.lines("agents") != 1 || monitor["status"] != "blocked" || !strings.Contains(text(monitor["summary"]), "the answer changed shape") || monitor["nextCheckAt"] == nil {
		t.Fatalf("after two failures: %d agents %#v", f.lines("agents"), monitor)
	}
	fail()
	if script := f.record(); script.Wanted != "repair" || script.LastGood == nil || script.Failures != 3 {
		t.Fatalf("no repair asked for: %#v", script)
	}
	fixed := f.source("Repaired.")
	f.script(fixed)
	_ = os.Remove(filepath.Join(f.dir, "fail"))
	f.pass()
	script := f.record()
	if f.lines("agents") != 2 || script.Proposed == nil || script.Proposed.Reason != "repair" || script.Approved.Hash != approved {
		t.Fatalf("repair: %d agents %#v", f.lines("agents"), script.Proposed)
	}
	if prompt, _ := os.ReadFile(filepath.Join(f.dir, "prompt")); !strings.Contains(string(prompt), "the answer changed shape") || !strings.Contains(string(prompt), "currentScript") {
		t.Fatal("the repair did not get the script and its errors")
	}
	// Rejected, and still failing: no second repair the same day.
	if err := f.decide("reject", script.Proposed.Hash); err != nil {
		t.Fatal(err)
	}
	f.write("fail", "still broken")
	for i := 0; i < 5; i++ {
		fail()
	}
	if f.lines("agents") != 2 || f.record().Approved.Hash != approved {
		t.Fatalf("%d agent runs in one day", f.lines("agents"))
	}
	f.change(func(script *statusScript) { script.RepairedAt = timestamp(time.Now().Add(-25 * time.Hour)) })
	fail()
	_ = os.Remove(filepath.Join(f.dir, "fail"))
	f.pass()
	if f.lines("agents") != 3 || f.record().Proposed == nil {
		t.Fatal("no repair the next day")
	}
	if err := f.decide("approve", f.record().Proposed.Hash); err != nil {
		t.Fatal(err)
	}
	awaitScript(t, f.c, f.id, "a check with the repaired script", func(script statusScript) bool {
		return script.LastGood != nil && script.Failures == 0 && script.Approved.Hash == scriptHash(fixed)
	})
}

func TestScriptRunsSurviveARestartAndAPersonsAction(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	f.write("hold", "")
	start := func() {
		f.t.Helper()
		before := f.lines("agents")
		f.c.monitorPass(map[string]time.Time{})
		for end := time.Now().Add(30 * time.Second); f.lines("agents") == before; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the writing run did not start")
			}
		}
	}
	start()
	raw, _ := f.db.Get(f.id)
	if _, err := f.c.Monitor(context.Background(), f.id, store.TaskRevision(raw), "repo"); !errors.Is(err, ErrStageBusy) {
		t.Fatalf("a check replaced the writing run: %v", err)
	}
	f.c.yieldMonitor(f.id)
	if script := f.record(); script.Run.Status != "interrupted" || script.Wanted != "first" {
		t.Fatalf("interrupted run: %#v", script)
	}
	start()
	// Relay is killed: the record still says running.
	running := f.record()
	f.c.Close()
	f.change(func(script *statusScript) { *script = running })
	c, err := NewCoordinator(f.db, f.c.worker, f.c.args, f.c.env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	f.c = c
	if script := f.record(); script.Run.Status != "interrupted" || script.Wanted != "" {
		t.Fatalf("after the restart: %#v", script)
	}
	f.pass()
	if f.lines("agents") != 2 {
		t.Fatal("an interrupted writing run restarts without end")
	}
	_ = os.Remove(filepath.Join(f.dir, "hold"))
	if err = f.c.changeAndKick("repo"); err != nil {
		t.Fatal(err)
	}
	f.approve()
	// An approval lasts across a restart.
	f.c.Close()
	if c, err = NewCoordinator(f.db, f.c.worker, f.c.args, f.c.env); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	f.c = c
	checks, agents := f.lines("checks"), f.lines("agents")
	f.due()
	f.pass()
	if f.lines("checks") != checks+1 || f.lines("agents") != agents {
		t.Fatal("the approved script did not carry on after a restart")
	}
}

// changeAndKick asks for a first script again, as turning monitoring off and on does.
func (c *Coordinator) changeAndKick(repositoryID string) error {
	_, err := c.changeStatusScript(repositoryID, func(script *statusScript) error {
		script.Wanted, script.Starts = "first", 0
		return nil
	})
	return err
}

func TestRemovedScriptStopsChecksAndARemovedWorkspaceDoesNot(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	f.approve()
	if err := os.RemoveAll(text(f.task()["workspaceRoot"])); err != nil {
		t.Fatal(err)
	}
	checks := f.lines("checks")
	f.due()
	f.pass() // Records that the workspace is gone.
	f.pass()
	if monitor := object(f.task()["publicationMonitor"]); f.lines("checks") != checks+1 || monitor["status"] != "complete" {
		t.Fatalf("a removed workspace stopped the checks: %#v", monitor)
	}
	if _, err := f.c.DecideStatusScript(context.Background(), map[string]any{"action": "request", "repositoryId": "repo", "taskId": f.id}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("a script was asked for without a workspace: %v", err)
	}
	if err := f.decide("remove", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		f.due()
		f.pass()
	}
	if script := f.record(); script.Approved != nil || f.lines("checks") != checks+1 || f.lines("agents") != 1 {
		t.Fatalf("after removal: %#v, %d checks, %d agents", script, f.lines("checks"), f.lines("agents"))
	}
}

func TestScriptStopsAfterMergeAndKeepsTheFeedbackGate(t *testing.T) {
	f := newScriptFixture(t)
	f.watch(map[string]any{})
	value := f.task()
	value["feedbackAutomation"] = map[string]any{"enabled": true}
	saved(t, f.db, value)
	f.answer(watchedPR, "open", []any{map[string]any{"id": "c1", "revision": "r1", "kind": "repair", "summary": "Fix it", "details": "Please", "url": ""}})
	f.pass()
	// The unapproved script saw feedback, but no agent acts on it.
	if value = f.task(); f.record().Proposed == nil || value["status"] != "completed" || value["feedbackHandled"] != nil || len(array(value["feedback"])) != 1 {
		t.Fatalf("an unapproved script's feedback was acted on: %v %#v", value["status"], value["feedbackHandled"])
	}
	read := func() string {
		value := f.task()
		object(value["publicationMonitor"])["id"], object(value["publicationMonitor"])["status"], object(value["publicationMonitor"])["tool"] = "poll", "running", "script"
		saved(t, f.db, value)
		feedback, _, err := f.c.pollOnce(f.id, "repo", "poll", func(_, _ map[string]any, url string) (publication.Snapshot, []any, error) {
			return f.c.readWithScript(context.Background(), "repo", f.record().Approved, url)
		})
		if err != nil {
			t.Fatal(err)
		}
		return feedback
	}
	f.change(func(script *statusScript) {
		script.Approved, script.Proposed = script.Proposed, nil
		script.Approved.ApprovedAt = timestamp(time.Now())
	})
	if feedback := read(); !strings.Contains(feedback, "Fix it") {
		t.Fatalf("approved feedback not handed over: %q", feedback)
	}
	value = f.task()
	value["feedbackAutomation"] = map[string]any{"enabled": false}
	saved(t, f.db, value)
	if feedback := read(); feedback != "" {
		t.Fatalf("feedback handed over without permission: %q", feedback)
	}
	f.answer(watchedPR, "merged", []any{})
	f.due()
	f.pass()
	monitor, checks := object(f.task()["publicationMonitor"]), f.lines("checks")
	if monitor["enabled"] != false || monitor["nextCheckAt"] != nil || object(f.task()["publication"])["state"] != "merged" {
		t.Fatalf("after merge: %#v", monitor)
	}
	f.pass()
	if f.lines("checks") != checks {
		t.Fatal("a merged pull request is still checked")
	}
}

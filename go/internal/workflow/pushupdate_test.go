//go:build darwin || linux

package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workspace"
)

// publishedForUpdate is a task published through the stand-in GitHub CLI to team/fix-widget on
// a local bare remote.
func publishedForUpdate(t *testing.T) (*Coordinator, *store.Store, string, string, string, ghFixture) {
	t.Helper()
	c, db, id, _, remote, program := pushableFixture(t)
	gh := useFakeGH(t, db)
	plan := PublishPlan{Branch: "team/fix-widget", CommitMessage: "fix: widget", Title: "Fix the widget", Body: "First body", Base: "main", Draft: true}
	script := "#!/bin/sh\ncat >/dev/null\ngit add -A\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -m 'fix: widget'\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Get(id)
	if _, err := c.PublishConfirmed(context.Background(), id, store.TaskRevision(raw), "repo", &plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	waitIdle(t, c, id)
	value := coordinatorTask(t, db, id)
	if object(value["publication"])["url"] == "" || value["pushedFingerprint"] != value["acceptedFingerprint"] {
		t.Fatalf("not published: %#v", value["delivery"])
	}
	if PushUpdatePending(value, value) {
		t.Fatal("a fresh publication offers an update")
	}
	return c, db, id, remote, program, gh
}

// waitIdle waits for the refresh a push starts in the background.
func waitIdle(t *testing.T, c *Coordinator, id string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		c.mu.Lock()
		job := c.jobs[id]
		c.mu.Unlock()
		if job == nil {
			continue
		}
		waitCoordinator(t, c, id)
	}
}

// reaccept records a review round: the change is edited, then verified, reviewed and accepted again.
func reaccept(t *testing.T, c *Coordinator, db *store.Store, id string, change func(root string)) map[string]any {
	t.Helper()
	value := coordinatorTask(t, db, id)
	root := text(value["workspaceRoot"])
	change(root)
	inspector := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	snapshot, err := inspector.Snapshot(context.Background(), []workspace.Workspace{{RepositoryID: "repo", Root: root}})
	if err != nil {
		t.Fatal(err)
	}
	value["verifiedFingerprint"], value["reviewedFingerprint"] = snapshot.Combined, snapshot.Combined
	value["approvals"] = append(array(value["approvals"]), map[string]any{"type": "final", "fingerprint": snapshot.Combined, "at": timestamp(time.Now().Add(time.Second))})
	value["acceptedFingerprint"] = snapshot.Repositories["repo"]
	value["attempts"] = []any{map[string]any{"stage": "implement", "handoff": map[string]any{"summary": "Add the missing test.\n\nCovers the save handler."}}}
	saved(t, db, value)
	return value
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func previewOf(t *testing.T, c *Coordinator, id string) map[string]any {
	t.Helper()
	preview, err := c.PushUpdatePreview(context.Background(), id, "repo", "")
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(preview)
	out := map[string]any{}
	_ = json.Unmarshal(encoded, &out)
	return out
}

func pushConfirmed(c *Coordinator, db *store.Store, id string, plan map[string]any) error {
	raw, _ := db.Get(id)
	_, err := c.Control(context.Background(), id, "push-update", map[string]any{"taskRevision": store.TaskRevision(raw), "repositoryId": "repo", "confirmed": plan})
	return err
}

func TestPushUpdateCommitsAndPushesTheAcceptedRoundWithoutArtefacts(t *testing.T) {
	c, db, id, remote, _, gh := publishedForUpdate(t)
	value := reaccept(t, c, db, id, func(root string) {
		write(t, root, "file.txt", "addressed review feedback\n")
		write(t, root, "extra_test.txt", "new test\n")
		write(t, root, "__pycache__/mod.cpython-312.pyc", "bytecode")
		write(t, root, ".DS_Store", "finder")
	})
	if !PushUpdatePending(value, value) {
		t.Fatal("re-accepted work is not offered as an update")
	}
	before := gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget")
	preview := previewOf(t, c, id)
	plan := object(preview["plan"])
	if preview["ready"] != true || preview["remoteBranch"] != "team/fix-widget" || preview["remoteHead"] != before || preview["uncommitted"] != true || object(preview["provider"])["kind"] != "gh" {
		t.Fatalf("preview: %#v", preview)
	}
	if !strings.HasPrefix(text(plan["commitMessage"]), "Address review feedback: Add the missing test") || plan["updateDescription"] != false {
		t.Fatalf("drafted plan: %#v", plan)
	}
	paths := []string{}
	for _, item := range array(object(preview["diff"])["paths"]) {
		paths = append(paths, text(object(item)["path"]))
	}
	if strings.Join(paths, ",") != "file.txt,extra_test.txt" {
		t.Fatalf("artefacts in the preview diff: %v", paths)
	}
	plan["commitMessage"] = "test: cover the save handler\n\n#42 asked for it."
	plan["updateDescription"], plan["body"] = true, "Updated body"
	if err := pushConfirmed(c, db, id, map[string]any{"remoteBranch": "team/fix-widget"}); err == nil {
		t.Fatal("an incomplete plan was accepted")
	}
	if err := pushConfirmed(c, db, id, plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	waitIdle(t, c, id)
	value = coordinatorTask(t, db, id)
	record := object(value["pushUpdate"])
	root := text(value["workspaceRoot"])
	head := gitOutput(t, root, "rev-parse", "HEAD")
	if record["status"] != "complete" || gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget") != head {
		t.Fatalf("not pushed: %#v", record)
	}
	if got := gitOutput(t, root, "log", "-1", "--format=%B"); got != "test: cover the save handler\n\n#42 asked for it." {
		t.Fatalf("commit message: %q", got)
	}
	if gitOutput(t, root, "rev-parse", "HEAD^") != before {
		t.Fatal("the update is not one commit on top of the pull request")
	}
	files := gitOutput(t, root, "show", "--name-only", "--format=", "HEAD")
	if files != "extra_test.txt\nfile.txt" {
		t.Fatalf("committed files: %q", files)
	}
	if status := gitOutput(t, root, "status", "--porcelain"); !strings.Contains(status, "__pycache__/") || !strings.Contains(status, ".DS_Store") {
		t.Fatalf("artefacts were not left untracked: %q", status)
	}
	if body, _ := os.ReadFile(filepath.Join(gh.dir, "body.txt")); string(body) != "Updated body" {
		t.Fatalf("description: %q", body)
	}
	calls := gh.log(t)
	if strings.Contains(calls, "comment") || !strings.Contains(calls, "[pr][edit][https://github.com/acme/widget/pull/7][--body-file][-]") {
		t.Fatalf("pull request calls:\n%s", calls)
	}
	updates := array(object(value["publication"])["updates"])
	if len(updates) != 1 || object(updates[0])["commit"] != head || object(updates[0])["from"] != before || !strings.HasPrefix(text(object(updates[0])["message"]), "test: cover") {
		t.Fatalf("update not recorded: %#v", value["publication"])
	}
	if value["pushedFingerprint"] != value["acceptedFingerprint"] || PushUpdatePending(value, value) || object(value["publicationMonitor"])["enabled"] != true {
		t.Fatalf("pushed state: %#v %#v", value["pushedFingerprint"], value["publicationMonitor"])
	}
	// The pull request was read again after the push, and the record of updates survived it.
	if strings.Count(calls, "[pr][view][https://github.com/acme/widget/pull/7][--json][number") < 1 || object(value["publicationMonitor"])["status"] != "complete" {
		t.Fatalf("snapshot not refreshed: %#v\n%s", value["publicationMonitor"], calls)
	}
	value = pollNow(t, c, db, id)
	if len(array(object(value["publication"])["updates"])) != 1 {
		t.Fatal("a poll dropped the record of pushed updates")
	}
	// Nothing new is accepted: the preview says there is nothing to push.
	if preview := previewOf(t, c, id); preview["ready"] != false || !strings.Contains(strings.Join(stringList(preview["blockers"]), " "), "Nothing to push") {
		t.Fatalf("second preview: %#v", preview["blockers"])
	}
}

func stringList(value any) []string {
	out := []string{}
	for _, item := range array(value) {
		out = append(out, text(item))
	}
	return out
}

func TestPushUpdateRefusesWhenTheRemoteBranchMoved(t *testing.T) {
	c, db, id, remote, _, gh := publishedForUpdate(t)
	reaccept(t, c, db, id, func(root string) { write(t, root, "file.txt", "addressed review feedback\n") })
	stale := object(previewOf(t, c, id)["plan"])
	// A reviewer pushes a suggestion to the pull request's branch.
	other := filepath.Join(t.TempDir(), "other")
	gitFixture(t, filepath.Dir(other), "clone", "-q", "--branch", "team/fix-widget", remote, other)
	write(t, other, "suggestion.txt", "from a reviewer\n")
	gitFixture(t, other, "add", "suggestion.txt")
	gitFixture(t, other, "commit", "-q", "-m", "suggestion")
	gitFixture(t, other, "push", "-q", "origin", "HEAD:refs/heads/team/fix-widget")
	moved := gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget")
	err := pushConfirmed(c, db, id, stale)
	if err == nil || !strings.Contains(err.Error(), "Update the branch first") {
		t.Fatalf("push over a moved branch: %v", err)
	}
	preview := previewOf(t, c, id)
	if preview["ready"] != false || preview["updateBranchFirst"] != true || preview["behind"] != float64(1) {
		t.Fatalf("preview after the move: %#v", preview)
	}
	if gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget") != moved || strings.Contains(gh.log(t), "[pr][edit]") {
		t.Fatal("something was pushed or edited")
	}
}

func TestPushUpdateOnlyPushesTheAcceptedWorkspace(t *testing.T) {
	c, db, id, remote, _, _ := publishedForUpdate(t)
	value := reaccept(t, c, db, id, func(root string) { write(t, root, "file.txt", "addressed review feedback\n") })
	plan := object(previewOf(t, c, id)["plan"])
	// Edited after acceptance: not what the person accepted.
	write(t, text(value["workspaceRoot"]), "file.txt", "edited after acceptance\n")
	preview := previewOf(t, c, id)
	if preview["ready"] != false || !strings.Contains(strings.Join(stringList(preview["blockers"]), " "), "only the accepted result can be pushed") {
		t.Fatalf("preview: %#v", preview["blockers"])
	}
	before := gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget")
	if err := pushConfirmed(c, db, id, plan); err == nil || !strings.Contains(err.Error(), "accepted") {
		t.Fatalf("unaccepted workspace pushed: %v", err)
	}
	// Not accepted at all (sent back for changes): refused too.
	value = coordinatorTask(t, db, id)
	value["status"] = "paused"
	saved(t, db, value)
	if PushUpdatePending(value, value) {
		t.Fatal("an unaccepted task offers an update")
	}
	if err := pushConfirmed(c, db, id, plan); err == nil {
		t.Fatal("an unaccepted task was pushed")
	}
	if gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget") != before {
		t.Fatal("the remote branch moved")
	}
}

// agentPublished is a task whose pull request goes through an agent: published by hand to
// team/change on a local bare remote, then accepted again with a new change.
func agentPublished(t *testing.T, script func(message string) string) (*Coordinator, *store.Store, string, string, map[string]any) {
	t.Helper()
	c, db, id, _, remote, program := pushableFixture(t)
	value := coordinatorTask(t, db, id)
	root := text(value["workspaceRoot"])
	gitFixture(t, root, "add", "-A")
	gitFixture(t, root, "commit", "-q", "-m", "first round")
	gitFixture(t, root, "push", "-q", "origin", "HEAD:refs/heads/team/change")
	value = coordinatorTask(t, db, id)
	value["publication"] = map[string]any{"url": "https://code.example/team/repo/pull/7", "number": "7", "title": "Change", "state": "open", "draft": true, "checks": "unknown", "review": "unknown"}
	value["remoteBranch"], value["pushedFingerprint"] = "team/change", "first"
	saved(t, db, value)
	reaccept(t, c, db, id, func(root string) {
		write(t, root, "file.txt", "second round\n")
		write(t, root, "node_modules/.cache/x", "cache")
	})
	if err := os.WriteFile(program, []byte(script("fix: second round")), 0700); err != nil {
		t.Fatal(err)
	}
	preview := previewOf(t, c, id)
	if preview["ready"] != true || object(preview["provider"])["kind"] != "agent" {
		t.Fatalf("agent preview: %#v", preview)
	}
	plan := object(preview["plan"])
	plan["commitMessage"] = "fix: second round"
	return c, db, id, remote, plan
}

func TestPushUpdateThroughAnAgentIsVerifiedOnTheRemote(t *testing.T) {
	prompt := filepath.Join(t.TempDir(), "prompt")
	c, db, id, remote, plan := agentPublished(t, func(message string) string {
		return "#!/bin/sh\ncat > " + prompt + "\ngit add -u\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -m '" + message + "'\ngit push -q origin HEAD:refs/heads/team/change\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	})
	if err := pushConfirmed(c, db, id, plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	root := text(value["workspaceRoot"])
	if object(value["pushUpdate"])["status"] != "complete" || gitOutput(t, remote, "rev-parse", "refs/heads/team/change") != gitOutput(t, root, "rev-parse", "HEAD") {
		t.Fatalf("agent push: %#v", value["pushUpdate"])
	}
	data, _ := os.ReadFile(prompt)
	for _, want := range []string{"confirmed.remoteBranch", "Never force", "artifactPatterns", "Do not edit the pull request", `"remoteBranch":"team/change"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("prompt misses %q", want)
		}
	}
	if len(array(object(value["publication"])["updates"])) != 1 || value["pushedFingerprint"] != value["acceptedFingerprint"] {
		t.Fatalf("update not recorded: %#v", value["publication"])
	}
}

func TestPushUpdateThroughAnAgentThatDidNotPushFails(t *testing.T) {
	c, db, id, remote, plan := agentPublished(t, func(message string) string {
		return "#!/bin/sh\ncat >/dev/null\ngit add -u\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -m '" + message + "'\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	})
	before := gitOutput(t, remote, "rev-parse", "refs/heads/team/change")
	if err := pushConfirmed(c, db, id, plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	record := object(value["pushUpdate"])
	if record["status"] != "failed" || !strings.Contains(text(record["summary"]), "reported a push, but") || gitOutput(t, remote, "rev-parse", "refs/heads/team/change") != before {
		t.Fatalf("unverified push accepted: %#v", record)
	}
	if !PushUpdatePending(value, value) {
		t.Fatal("a failed push is no longer offered")
	}
}

func TestPublicationAgentCommittingArtefactsIsRefused(t *testing.T) {
	c, db, id, _, remote, program := pushableFixture(t)
	gh := useFakeGH(t, db)
	value := coordinatorTask(t, db, id)
	write(t, text(value["workspaceRoot"]), "__pycache__/x.pyc", "bytecode")
	script := "#!/bin/sh\ncat >/dev/null\ngit add -A\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -m 'fix: widget'\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	preview, err := c.PublishPreview(context.Background(), id, "repo")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range preview["diff"].(workspace.DiffStats).Paths {
		if strings.Contains(item.Path, "__pycache__") {
			t.Fatal("artefact in the publish preview")
		}
	}
	plan := PublishPlan{Branch: "team/fix-widget", CommitMessage: "fix: widget", Title: "Fix", Body: "", Base: "main", Draft: true}
	raw, _ := db.Get(id)
	if _, err := c.PublishConfirmed(context.Background(), id, store.TaskRevision(raw), "repo", &plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	delivery := object(coordinatorTask(t, db, id)["delivery"])
	if delivery["status"] != "blocked" || !strings.Contains(text(delivery["summary"]), "artefacts (__pycache__/x.pyc)") {
		t.Fatalf("committed artefact published: %#v", delivery)
	}
	if strings.Contains(gh.log(t), "create") || strings.Contains(gitOutput(t, remote, "branch", "--list"), "team/fix-widget") {
		t.Fatal("something was pushed or opened")
	}
}

func TestPushUpdatePendingForLinkedAndLegacyPullRequests(t *testing.T) {
	accepted := func() map[string]any {
		return map[string]any{"status": "completed", "chosenApproach": map[string]any{"id": "a"}, "reviewedFingerprint": "fp", "verifiedFingerprint": "fp", "acceptedFingerprint": "a1",
			"approvals": []any{map[string]any{"type": "approach", "option": map[string]any{"id": "a"}}, map[string]any{"type": "final", "fingerprint": "fp", "at": "2026-01-02T00:00:00.000Z"}}}
	}
	legacy := accepted()
	legacy["publication"] = map[string]any{"url": "https://x/pull/1", "state": "open"}
	legacy["delivery"] = map[string]any{"status": "complete", "finishedAt": "2026-01-01T00:00:00.000Z"}
	if !PushUpdatePending(legacy, legacy) {
		t.Fatal("acceptance after the publication is not pending")
	}
	object(legacy["delivery"])["finishedAt"] = "2026-01-03T00:00:00.000Z"
	if PushUpdatePending(legacy, legacy) {
		t.Fatal("acceptance before the publication is pending")
	}
	linked := accepted()
	linked["pullRequestLink"] = map[string]any{"url": "https://x/pull/2", "state": "open", "linkedAt": "2026-01-01T00:00:00.000Z"}
	if !PushUpdatePending(linked, linked) || PushUpdateBranch(linked) != "" {
		t.Fatal("linked pull request")
	}
	object(linked["pullRequestLink"])["state"] = "merged"
	if PushUpdatePending(linked, linked) {
		t.Fatal("a merged pull request takes updates")
	}
	reviewing := accepted()
	reviewing["publication"], reviewing["pushedFingerprint"] = map[string]any{"url": "https://x/pull/1", "state": "open"}, "a0"
	reviewing["branchUpdate"] = map[string]any{"status": "review"}
	if PushUpdatePending(reviewing, reviewing) {
		t.Fatal("pending while a branch update waits")
	}
	plan := map[string]any{"remoteBranch": "team/x", "remoteHead": strings.Repeat("a", 40), "commitMessage": "m", "updateDescription": false, "body": ""}
	if _, err := ParsePushUpdatePlan(plan); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(map[string]any){
		"force flag":     func(p map[string]any) { p["remoteBranch"] = "--force" },
		"no remote head": func(p map[string]any) { p["remoteHead"] = "" },
		"empty message":  func(p map[string]any) { p["commitMessage"] = " " },
		"empty body":     func(p map[string]any) { p["updateDescription"] = true },
		"extra field":    func(p map[string]any) { p["comment"] = "hi" },
	} {
		copy := map[string]any{}
		for key, item := range plan {
			copy[key] = item
		}
		change(copy)
		if _, err := ParsePushUpdatePlan(copy); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

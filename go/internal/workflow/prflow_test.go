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
	"relay.local/relay/internal/task"
)

// fakeGH is a stand-in GitHub CLI: it logs every call as [arg][arg]…, answers pr view from
// view.json, and records the description it was given on standard input.
const fakeGH = `#!/bin/sh
dir=$(dirname "$0")
printf '[%s]' "$@" >> "$dir/gh.log"
printf '\n' >> "$dir/gh.log"
case "$1 $2" in
"pr list") printf '[]\n' ;;
"pr create") cat > "$dir/body.txt"; printf 'Creating pull request\nhttps://github.com/acme/widget/pull/7\n' ;;
"pr edit") cat > "$dir/body.txt" ;;
"pr view") cat "$dir/view.json" ;;
"pr ready") sed 's/"isDraft":true/"isDraft":false/' "$dir/view.json" > "$dir/view.tmp" && mv "$dir/view.tmp" "$dir/view.json" ;;
*) echo "fake gh: unsupported $*" >&2; exit 1 ;;
esac
`

type ghFixture struct {
	dir string
}

func (f ghFixture) view(t *testing.T, value map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(value)
	if err := os.WriteFile(filepath.Join(f.dir, "view.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func (f ghFixture) log(t *testing.T) string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(f.dir, "gh.log"))
	return string(data)
}

func pullRequestView(state string, draft bool, checks []any, decision string, reviews []any) map[string]any {
	return map[string]any{"number": 7, "url": "https://github.com/acme/widget/pull/7", "title": "Fix the widget", "state": state, "isDraft": draft, "reviewDecision": decision, "statusCheckRollup": checks, "headRefName": "team/fix-widget", "headRefOid": "0123456789abcdef0123456789abcdef01234567", "baseRefName": "main", "reviews": reviews}
}

// useFakeGH configures the fixture repository's pull request command as the fake GitHub CLI.
func useFakeGH(t *testing.T, db *store.Store) ghFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(fakeGH), 0700); err != nil {
		t.Fatal(err)
	}
	service := task.ConfigurationService{Store: db}
	config, err := service.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range array(config.Value["repositories"]) {
		object(item)["prCommand"] = map[string]any{"command": filepath.Join(dir, "gh"), "args": []any{}}
	}
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	f := ghFixture{dir: dir}
	f.view(t, pullRequestView("OPEN", true, []any{}, "REVIEW_REQUIRED", []any{}))
	return f
}

// pushableFixture is an accepted task whose origin is a local bare repository with main on it.
func pushableFixture(t *testing.T) (*Coordinator, *store.Store, string, string, string, string) {
	t.Helper()
	c, db, id, source, program := acceptedPublicationFixture(t)
	for key, item := range map[string]string{"GIT_AUTHOR_NAME": "Fixture", "GIT_AUTHOR_EMAIL": "fixture@example.invalid", "GIT_COMMITTER_NAME": "Fixture", "GIT_COMMITTER_EMAIL": "fixture@example.invalid"} {
		c.env[key] = item
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitFixture(t, source, "init", "-q", "--bare", remote)
	gitFixture(t, source, "remote", "set-url", "origin", remote)
	gitFixture(t, source, "push", "-q", "origin", "HEAD:refs/heads/main")
	return c, db, id, source, remote, program
}

func TestPublishPreviewDraftsFromTheTask(t *testing.T) {
	c, db, id, _, _, _ := pushableFixture(t)
	useFakeGH(t, db)
	value := coordinatorTask(t, db, id)
	value["title"], value["ticket"] = "Fix the widget's crash on save!", "42"
	value["attempts"] = []any{
		map[string]any{"stage": "implement", "handoff": map[string]any{"summary": "Guard the save handler against a missing widget."}},
		map[string]any{"stage": "verify", "handoff": map[string]any{"summary": "Checks pass.", "verification": map[string]any{"checks": []any{map[string]any{"command": "go", "args": []any{"test", "./..."}, "code": float64(0)}}}}},
		map[string]any{"stage": "review", "handoff": map[string]any{"summary": "No findings."}},
	}
	value["chosenApproach"] = map[string]any{"id": "a", "title": "Small guard", "description": "Check for nil first."}
	saved(t, db, value)
	preview, err := c.PublishPreview(context.Background(), id, "repo")
	if err != nil {
		t.Fatal(err)
	}
	// Read it the way the page does.
	encoded, _ := json.Marshal(preview)
	preview = map[string]any{}
	_ = json.Unmarshal(encoded, &preview)
	plan := object(preview["plan"])
	if plan["branch"] != "relay/fix-the-widget-s-crash-on-save-"+id[:8] || plan["base"] != "main" || plan["title"] != "Fix the widget's crash on save!" || plan["draft"] != true {
		t.Fatalf("default plan: %#v", plan)
	}
	body := text(plan["body"])
	for _, want := range []string{"Guard the save handler", "**Approach:** Small guard", "#42", "`go test ./...`: passed", "No findings."} {
		if !strings.Contains(body, want) {
			t.Fatalf("body misses %q:\n%s", want, body)
		}
	}
	for _, credit := range []string{"Co-Authored", "Generated with", "Relay", "agent"} {
		if strings.Contains(body+text(plan["commitMessage"]), credit) {
			t.Fatalf("draft credits a tool (%q):\n%s", credit, body)
		}
	}
	if !strings.HasPrefix(text(plan["commitMessage"]), "Fix the widget's crash on save!\n\nGuard the save handler") {
		t.Fatalf("commit message: %q", plan["commitMessage"])
	}
	if object(preview["provider"])["kind"] != "gh" || preview["ready"] != true || preview["uncommitted"] != true || preview["localBranch"] != "relay/"+id {
		t.Fatalf("preview: %#v", preview)
	}
	diff := object(preview["diff"])
	// Untracked files are listed too: a commit of the accepted work would include them.
	if diff["files"] != float64(2) || diff["additions"] != float64(2) || diff["deletions"] != float64(1) || text(object(array(diff["paths"])[0])["path"]) != "file.txt" || object(array(diff["paths"])[1])["untracked"] != true {
		t.Fatalf("diff stats: %#v", preview["diff"])
	}
	// A repository's own prefix starts the proposed branch.
	service := task.ConfigurationService{Store: db}
	config, _ := service.Read()
	object(array(config.Value["repositories"])[0])["branchPrefix"] = "team/"
	if _, err = service.Replace(config.Revision, config.Value); err != nil {
		t.Fatal(err)
	}
	if preview, err = c.PublishPreview(context.Background(), id, "repo"); err != nil || !strings.HasPrefix(text(object(preview["plan"])["branch"]), "team/fix-the-widget") {
		t.Fatalf("prefix ignored: %#v %v", preview["plan"], err)
	}
}

func TestPublishPlanValidation(t *testing.T) {
	good := map[string]any{"branch": "team/fix-1", "commitMessage": "fix: one", "title": "Fix one", "body": "", "base": "main", "draft": true}
	if _, err := ParsePublishPlan(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(map[string]any){
		"branch injection": func(p map[string]any) { p["branch"] = "--force" },
		"branch dots":      func(p map[string]any) { p["branch"] = "a..b" },
		"same as base":     func(p map[string]any) { p["branch"] = "main" },
		"empty title":      func(p map[string]any) { p["title"] = " " },
		"multiline title":  func(p map[string]any) { p["title"] = "a\nb" },
		"empty commit":     func(p map[string]any) { p["commitMessage"] = "" },
		"missing draft":    func(p map[string]any) { delete(p, "draft") },
		"extra field":      func(p map[string]any) { p["force"] = true },
	} {
		plan := map[string]any{}
		for key, item := range good {
			plan[key] = item
		}
		change(plan)
		if _, err := ParsePublishPlan(plan); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if slug := branchSlug("  Ünïcode & Spaces -- here  "); slug != "n-code-spaces-here" {
		t.Fatalf("slug: %q", slug)
	}
	if slug := branchSlug(strings.Repeat("word ", 30)); len(slug) > 48 || strings.HasSuffix(slug, "-") {
		t.Fatalf("long slug: %q", slug)
	}
}

func TestPublishPushesAndOpensExactlyTheConfirmedPlan(t *testing.T) {
	c, db, id, _, remote, program := pushableFixture(t)
	gh := useFakeGH(t, db)
	gh.view(t, pullRequestView("OPEN", false, []any{map[string]any{"__typename": "CheckRun", "name": "ci", "status": "IN_PROGRESS", "conclusion": ""}}, "REVIEW_REQUIRED", []any{}))
	message := filepath.Join(t.TempDir(), "message")
	plan := PublishPlan{Branch: "team/fix-widget", CommitMessage: "fix: widget\n\nGuard the save handler.", Title: "Fix the widget", Body: "Body text\n\nCloses #1", Base: "main", Draft: false}
	if err := os.WriteFile(message, []byte(plan.CommitMessage+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(t.TempDir(), "prompt")
	script := "#!/bin/sh\ncat > " + prompt + "\ngit add -A\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -F " + message + "\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Get(id)
	if _, err := c.PublishConfirmed(context.Background(), id, store.TaskRevision(raw), "repo", &plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	delivery, observed := object(value["delivery"]), object(value["publication"])
	if delivery["status"] != "complete" || observed["url"] != "https://github.com/acme/widget/pull/7" || observed["draft"] != false || observed["checks"] != "pending" {
		t.Fatalf("publication: %#v %#v", delivery, observed)
	}
	root := text(value["workspaceRoot"])
	head := gitOutput(t, root, "rev-parse", "HEAD")
	if gitOutput(t, remote, "rev-parse", "refs/heads/team/fix-widget") != head {
		t.Fatal("HEAD was not pushed to the confirmed branch")
	}
	if got := gitOutput(t, root, "log", "-1", "--format=%B"); got != plan.CommitMessage {
		t.Fatalf("commit message: %q", got)
	}
	// The local branch keeps its name; the confirmed name is the remote branch it tracks.
	if gitOutput(t, root, "symbolic-ref", "--short", "HEAD") != "relay/"+id || value["remoteBranch"] != "team/fix-widget" {
		t.Fatalf("branches: %v", value["remoteBranch"])
	}
	if gitOutput(t, root, "config", "--get", "branch.relay/"+id+".merge") != "refs/heads/team/fix-widget" {
		t.Fatal("upstream not recorded")
	}
	calls := gh.log(t)
	if !strings.Contains(calls, "[pr][create][--head][team/fix-widget][--base][main][--title][Fix the widget][--body-file][-]\n") || strings.Contains(calls, "--draft") {
		t.Fatalf("pull request not opened as confirmed:\n%s", calls)
	}
	if body, _ := os.ReadFile(filepath.Join(gh.dir, "body.txt")); string(body) != plan.Body {
		t.Fatalf("description: %q", body)
	}
	if data, _ := os.ReadFile(prompt); !strings.Contains(string(data), "Do not push and do not create or edit a pull request") || !strings.Contains(string(data), `"title":"Fix the widget"`) {
		t.Fatal("the agent was not told Relay opens the pull request with the confirmed plan")
	}
	monitor := object(value["publicationMonitor"])
	if monitor["enabled"] != true || monitor["tool"] != "gh" || text(monitor["nextCheckAt"]) == "" {
		t.Fatalf("monitoring did not start with publication: %#v", monitor)
	}
	if saved, ok := planFromMap(value["publishPlan"]); !ok || saved != plan {
		t.Fatalf("confirmed plan not kept: %#v", value["publishPlan"])
	}
}

func TestPublishRefusesACommitMessageThatWasNotConfirmed(t *testing.T) {
	c, db, id, _, remote, program := pushableFixture(t)
	gh := useFakeGH(t, db)
	script := "#!/bin/sh\ncat >/dev/null\ngit add -A\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -q -m 'something else'\nprintf '%s\\n' '" + publicationHandoff("complete") + "'\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	plan := PublishPlan{Branch: "team/fix-widget", CommitMessage: "fix: widget", Title: "Fix the widget", Body: "", Base: "main", Draft: true}
	raw, _ := db.Get(id)
	if _, err := c.PublishConfirmed(context.Background(), id, store.TaskRevision(raw), "repo", &plan); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	if object(value["delivery"])["status"] != "blocked" || !strings.Contains(text(object(value["delivery"])["summary"]), "commit message differs") {
		t.Fatalf("mismatched commit was published: %#v", value["delivery"])
	}
	if strings.Contains(gh.log(t), "create") || strings.Contains(gitOutput(t, remote, "branch", "--list"), "team/fix-widget") {
		t.Fatal("something was pushed or opened")
	}
}

func pollNow(t *testing.T, c *Coordinator, db *store.Store, id string) map[string]any {
	t.Helper()
	raw, _ := db.Get(id)
	if _, err := c.Monitor(context.Background(), id, store.TaskRevision(raw), "repo"); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	return coordinatorTask(t, db, id)
}

func publishedWithGH(t *testing.T) (*Coordinator, *store.Store, string, ghFixture, string) {
	t.Helper()
	c, db, id, _, _, program := pushableFixture(t)
	gh := useFakeGH(t, db)
	value := coordinatorTask(t, db, id)
	value["publication"] = map[string]any{"url": "https://github.com/acme/widget/pull/7", "number": "7", "title": "Fix the widget", "state": "open", "draft": true, "checks": "unknown", "review": "unknown"}
	value["publicationMonitor"] = map[string]any{"enabled": true}
	saved(t, db, value)
	marker := filepath.Join(t.TempDir(), "agent-ran")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat >/dev/null\ntouch "+marker+"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return c, db, id, gh, marker
}

func TestPollerReadsStateWithoutAnAgentAndStopsAfterMerge(t *testing.T) {
	c, db, id, gh, marker := publishedWithGH(t)
	failing := []any{map[string]any{"__typename": "CheckRun", "name": "ci", "status": "COMPLETED", "conclusion": "FAILURE", "detailsUrl": "https://ci.example/1"}, map[string]any{"__typename": "StatusContext", "context": "lint", "state": "SUCCESS"}}
	gh.view(t, pullRequestView("OPEN", true, failing, "CHANGES_REQUESTED", []any{map[string]any{"id": "r1", "author": map[string]any{"login": "reviewer"}, "state": "CHANGES_REQUESTED", "body": "Please add a test.", "submittedAt": "2026-11-30T10:00:00Z"}}))
	value := pollNow(t, c, db, id)
	monitor, observed := object(value["publicationMonitor"]), object(value["publication"])
	if monitor["status"] != "complete" || monitor["tool"] != "gh" || observed["checks"] != "failing" || observed["review"] != "changes_requested" || observed["state"] != "open" {
		t.Fatalf("observation: %#v %#v", monitor, observed)
	}
	kinds := []string{}
	for _, item := range array(value["feedback"]) {
		kinds = append(kinds, text(object(item)["kind"])+":"+text(object(item)["id"]))
	}
	if strings.Join(kinds, ",") != "repair:check:ci,repair:review:r1" {
		t.Fatalf("feedback: %v", kinds)
	}
	if _, err := os.Stat(marker); err == nil || value["status"] != "completed" {
		t.Fatal("a poll started an agent without feedback automation")
	}
	if !strings.Contains(gh.log(t), "[pr][view][https://github.com/acme/widget/pull/7][--json]") {
		t.Fatal("poll did not read the pull request with the tool")
	}
	gh.view(t, pullRequestView("MERGED", false, []any{}, "APPROVED", []any{}))
	value = pollNow(t, c, db, id)
	monitor = object(value["publicationMonitor"])
	if object(value["publication"])["state"] != "merged" || monitor["enabled"] != false || monitor["nextCheckAt"] != nil {
		t.Fatalf("merge not detected or polling continued: %#v", monitor)
	}
	gh.view(t, pullRequestView("CLOSED", false, []any{}, "", []any{}))
	value = pollNow(t, c, db, id)
	if object(value["publication"])["state"] != "closed" {
		t.Fatal("close not detected")
	}
}

func TestPollerHandsFailingChecksToAnAgentOnlyWhenAllowed(t *testing.T) {
	c, db, id, gh, _ := publishedWithGH(t)
	gh.view(t, pullRequestView("OPEN", false, []any{map[string]any{"__typename": "CheckRun", "name": "ci", "status": "COMPLETED", "conclusion": "FAILURE"}}, "REVIEW_REQUIRED", []any{}))
	tool := &prTool{Executable: filepath.Join(gh.dir, "gh")}
	poll := func() string {
		value := coordinatorTask(t, db, id)
		object(value["publicationMonitor"])["id"], object(value["publicationMonitor"])["status"] = "poll", "running"
		saved(t, db, value)
		feedback, receipt, err := c.pollOnce(context.Background(), id, "repo", "poll", tool)
		if err != nil {
			t.Fatal(err)
		}
		if feedback != "" && (receipt.repositoryID != "repo" || len(receipt.keys) != 1) {
			t.Fatalf("receipt: %#v", receipt)
		}
		return feedback
	}
	if feedback := poll(); feedback != "" {
		t.Fatalf("feedback handed to an agent without permission: %q", feedback)
	}
	value := coordinatorTask(t, db, id)
	value["feedbackAutomation"] = map[string]any{"enabled": true}
	saved(t, db, value)
	if feedback := poll(); !strings.Contains(feedback, "Check “ci” failed") {
		t.Fatalf("failing check not handed over: %q", feedback)
	}
	// Once handled, the same failure on the same commit is not handed over again.
	value = coordinatorTask(t, db, id)
	value["feedbackHandled"] = map[string]any{feedbackKey("check:ci", "0123456789abcdef0123456789abcdef01234567"): true}
	saved(t, db, value)
	if feedback := poll(); feedback != "" {
		t.Fatalf("handled feedback repeated: %q", feedback)
	}
}

func TestPollBackoff(t *testing.T) {
	monitor := map[string]any{}
	apply := func(changed bool, checks string, failed bool) time.Duration {
		delay, schedule := nextPollAfter(monitor, changed, checks, failed)
		for key, item := range schedule {
			monitor[key] = item
		}
		return delay
	}
	got := []time.Duration{apply(true, "passing", false), apply(false, "passing", false), apply(false, "passing", false), apply(false, "passing", false), apply(false, "passing", false), apply(false, "passing", false)}
	want := []time.Duration{3 * time.Minute, 6 * time.Minute, 12 * time.Minute, 24 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("quiet backoff %d: %v, want %v", i, got, want)
		}
	}
	if apply(false, "pending", false) != 3*time.Minute {
		t.Fatal("running checks are not watched closely")
	}
	errors := []time.Duration{apply(false, "", true), apply(false, "", true), apply(false, "", true), apply(false, "", true), apply(false, "", true), apply(false, "", true)}
	if errors[0] != 5*time.Minute || errors[1] != 10*time.Minute || errors[4] != time.Hour || errors[5] != time.Hour {
		t.Fatalf("error backoff: %v", errors)
	}
	if apply(true, "passing", false) != 3*time.Minute || monitor["failures"] != float64(0) {
		t.Fatal("a good read does not reset the backoff")
	}
}

func TestAgentChecksAreRareAndSlowDown(t *testing.T) {
	// The schedule a pull request check left behind must not carry over.
	monitor := map[string]any{"intervalSeconds": float64(180)}
	apply := func(changed, failed bool) time.Duration {
		delay, schedule := nextAgentCheckAfter(monitor, changed, failed)
		for key, item := range schedule {
			monitor[key] = item
		}
		return delay
	}
	for i, want := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
		if got := apply(false, false); got != want {
			t.Fatalf("check %d: %v, want %v", i, got, want)
		}
	}
	if apply(true, false) != 30*time.Minute {
		t.Fatal("a change is not followed up")
	}
	if apply(false, true) != time.Hour || apply(false, true) != 2*time.Hour || monitor["failures"] != float64(2) {
		t.Fatal("failing agent checks do not slow down")
	}
}

func TestMarkReadyRunsTheToolDirectlyAndShowsTheResult(t *testing.T) {
	c, db, id, gh, marker := publishedWithGH(t)
	raw, _ := db.Get(id)
	result, err := c.Control(context.Background(), id, "ready", map[string]any{"taskRevision": store.TaskRevision(raw), "repositoryId": "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gh.log(t), "[pr][ready][https://github.com/acme/widget/pull/7]\n") {
		t.Fatalf("ready not run:\n%s", gh.log(t))
	}
	value := result.(map[string]any)
	if object(value["publication"])["draft"] != false || object(value["publicationMonitor"])["status"] != "complete" {
		t.Fatalf("result not refreshed: %#v", value["publication"])
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("marking ready started an agent")
	}
}

func TestMarkReadyNeedsADirectTool(t *testing.T) {
	c, db, id := monitorFixture2(t)
	raw, _ := db.Get(id)
	if _, err := c.Control(context.Background(), id, "ready", map[string]any{"taskRevision": store.TaskRevision(raw), "repositoryId": "repo"}); err == nil || !strings.Contains(err.Error(), "Give direction") {
		t.Fatalf("agent-only repository: %v", err)
	}
}

func monitorFixture2(t *testing.T) (*Coordinator, *store.Store, string) {
	c, db, id, _ := monitorFixture(t)
	return c, db, id
}

func TestObservationParsesProviderAnswer(t *testing.T) {
	pr := ghPullRequest{URL: "https://github.com/a/b/pull/3", Number: 3, Title: "T", State: "OPEN", IsDraft: false, ReviewDecision: "APPROVED", StatusCheckRollup: []ghCheck{{TypeName: "CheckRun", Name: "a", Status: "QUEUED"}, {TypeName: "StatusContext", Context: "b", State: "SUCCESS"}}, Reviews: []ghReview{{ID: "1", State: "CHANGES_REQUESTED", SubmittedAt: "1"}, {ID: "2", State: "APPROVED", SubmittedAt: "2"}, {ID: "3", State: "COMMENTED", Body: "Nice", SubmittedAt: "3"}}}
	for i := range pr.Reviews {
		pr.Reviews[i].Author.Login = "r"
	}
	observed, feedback, err := pr.observation()
	if err != nil || observed.Checks != "pending" || observed.Review != "approved" || observed.Number != "3" || *observed.Draft {
		t.Fatalf("snapshot: %#v %v", observed, err)
	}
	if len(feedback) != 1 || object(feedback[0])["kind"] != "question" {
		t.Fatalf("an approval did not supersede the earlier change request: %#v", feedback)
	}
	if observationSummary(observed) != "Open · ready for review · checks pending · review approved." {
		t.Fatalf("summary: %q", observationSummary(observed))
	}
}

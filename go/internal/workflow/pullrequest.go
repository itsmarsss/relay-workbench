package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"relay.local/relay/internal/process"
	"relay.local/relay/internal/publication"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/workspace"
)

// Pull request tooling. A repository names its pull request command in its profile (prCommand).
// When that command is the GitHub CLI, or when nothing is configured and the repository's remote is
// on GitHub with the CLI installed, Relay reads and changes pull requests with it directly: a status
// poll is one read, marking a pull request ready is one command, and opening one uses exactly the
// title, description and branch a person confirmed. Any other configured tool is driven by an
// agent that follows the repository's instructions, except that status checks run a script a person
// approved (see statusscript.go).

type prTool struct {
	Executable string
	// Repo is owner/name when the remote says it; commands that need a repository pass it.
	Repo string
}

// currentProfile is the repository's profile as configured now, falling back to the snapshot the
// task took when it was created.
func (c *Coordinator) currentProfile(entry map[string]any) map[string]any {
	snapshot := object(entry["repository"])
	id := text(snapshot["id"])
	if config, err := (task.ConfigurationService{Store: c.store}).Read(); err == nil {
		for _, item := range array(config.Value["repositories"]) {
			if profile := object(item); text(profile["id"]) == id {
				return profile
			}
		}
	}
	return snapshot
}

func githubRepository(remoteURL string) string {
	if match := githubRemote.FindStringSubmatch(remoteURL); match != nil {
		return match[1] + "/" + match[2]
	}
	return ""
}

// pullRequestTool resolves how Relay talks to this repository's pull requests; nil means through
// an agent.
func (c *Coordinator) pullRequestTool(ctx context.Context, entry map[string]any) *prTool {
	profile := c.currentProfile(entry)
	root := text(entry["workspaceRoot"])
	if root == "" {
		root = text(profile["path"])
	}
	repo := ""
	if root != "" && filepath.IsAbs(root) {
		git := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
		for _, name := range []string{"origin", "upstream"} {
			if url, err := git.RemoteURL(ctx, root, name); err == nil {
				if repo = githubRepository(url); repo != "" {
					break
				}
			}
		}
	}
	if command := object(profile["prCommand"]); command != nil {
		executable := text(command["command"])
		if filepath.Base(executable) != "gh" {
			return nil
		}
		// A configured --repo/-R names the repository explicitly.
		args := array(command["args"])
		for i := 0; i+1 < len(args); i++ {
			if flag := text(args[i]); flag == "--repo" || flag == "-R" {
				repo = text(args[i+1])
			}
		}
		return &prTool{Executable: executable, Repo: repo}
	}
	if repo == "" {
		return nil
	}
	if path, err := exec.LookPath("gh"); err != nil || path == "" {
		return nil
	}
	return &prTool{Executable: "gh", Repo: repo}
}

var prTimeout = 45 * time.Second

func (c *Coordinator) runPRTool(ctx context.Context, tool *prTool, dir string, input []byte, args ...string) (string, error) {
	if tool == nil {
		return "", errors.New("no pull request tool")
	}
	if dir == "" || !filepath.IsAbs(dir) {
		dir = os.TempDir()
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = os.TempDir()
	}
	env := map[string]string{}
	for key, value := range c.env {
		env[key] = value
	}
	env["GH_PROMPT_DISABLED"], env["GH_PAGER"], env["PAGER"], env["NO_COLOR"], env["GH_NO_UPDATE_NOTIFIER"] = "1", "cat", "cat", "1", "1"
	result, err := process.Run(ctx, process.Options{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: env, Command: tool.Executable, Args: args, Directory: dir, Input: input, Timeout: prTimeout, MaxOutputBytes: 4 * 1024 * 1024})
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		detail := strings.TrimSpace(result.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(result.Stdout)
		}
		if len(detail) > 1500 {
			detail = detail[:1500] + "…"
		}
		return "", fmt.Errorf("%s %s failed: %s", filepath.Base(tool.Executable), strings.Join(args[:min(2, len(args))], " "), detail)
	}
	return result.Stdout, nil
}

const prViewFields = "number,url,title,state,isDraft,reviewDecision,statusCheckRollup,headRefName,headRefOid,baseRefName,reviews"

type ghCheck struct {
	TypeName   string `json:"__typename"`
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	DetailsURL string `json:"detailsUrl"`
	TargetURL  string `json:"targetUrl"`
}

type ghReview struct {
	ID     string `json:"id"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	State       string `json:"state"`
	Body        string `json:"body"`
	SubmittedAt string `json:"submittedAt"`
}

type ghPullRequest struct {
	Number            int        `json:"number"`
	URL               string     `json:"url"`
	Title             string     `json:"title"`
	State             string     `json:"state"`
	IsDraft           bool       `json:"isDraft"`
	ReviewDecision    string     `json:"reviewDecision"`
	StatusCheckRollup []ghCheck  `json:"statusCheckRollup"`
	HeadRefName       string     `json:"headRefName"`
	HeadRefOid        string     `json:"headRefOid"`
	BaseRefName       string     `json:"baseRefName"`
	Reviews           []ghReview `json:"reviews"`
}

func checkOutcome(check ghCheck) string {
	if check.TypeName == "StatusContext" || (check.State != "" && check.Status == "") {
		switch strings.ToUpper(check.State) {
		case "SUCCESS":
			return "pass"
		case "FAILURE", "ERROR":
			return "fail"
		}
		return "pending"
	}
	if strings.ToUpper(check.Status) != "COMPLETED" {
		return "pending"
	}
	switch strings.ToUpper(check.Conclusion) {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return "pass"
	}
	return "fail"
}

func checkName(check ghCheck) string {
	if check.Name != "" {
		return check.Name
	}
	if check.Context != "" {
		return check.Context
	}
	return "check"
}

// observation turns the provider's answer into Relay's provider-neutral snapshot and the
// feedback worth a person's (or, when allowed, an agent's) attention.
func (pr ghPullRequest) observation() (publication.Snapshot, []any, error) {
	state := map[string]string{"OPEN": "open", "MERGED": "merged", "CLOSED": "closed"}[strings.ToUpper(pr.State)]
	if state == "" {
		state = "unknown"
	}
	review := map[string]string{"APPROVED": "approved", "CHANGES_REQUESTED": "changes_requested", "REVIEW_REQUIRED": "required"}[strings.ToUpper(pr.ReviewDecision)]
	if review == "" {
		review = "unknown"
	}
	checks, failing, pending := "unknown", 0, 0
	feedback := []any{}
	revision := pr.HeadRefOid
	if revision == "" {
		revision = "head"
	}
	seenCheck := map[string]bool{}
	for _, check := range pr.StatusCheckRollup {
		switch checkOutcome(check) {
		case "fail":
			failing++
			link := check.DetailsURL
			if link == "" {
				link = check.TargetURL
			}
			details := "Conclusion: " + strings.ToLower(strings.TrimSpace(check.Conclusion+" "+check.State))
			if link != "" {
				details += "\nDetails: " + link
			}
			if len(feedback) < 20 && !seenCheck[checkName(check)] {
				seenCheck[checkName(check)] = true
				feedback = append(feedback, map[string]any{"id": "check:" + checkName(check), "revision": revision, "kind": "repair", "summary": "Check “" + checkName(check) + "” failed", "details": details})
			}
		case "pending":
			pending++
		}
	}
	if failing > 0 {
		checks = "failing"
	} else if pending > 0 {
		checks = "pending"
	} else if len(pr.StatusCheckRollup) > 0 {
		checks = "passing"
	}
	// A reviewer's latest decision stands for them; a comment afterwards does not withdraw it.
	decisions, comments := map[string]ghReview{}, []ghReview{}
	reviews := append([]ghReview(nil), pr.Reviews...)
	sort.SliceStable(reviews, func(i, j int) bool { return reviews[i].SubmittedAt < reviews[j].SubmittedAt })
	for _, item := range reviews {
		switch item.State {
		case "CHANGES_REQUESTED", "APPROVED":
			decisions[item.Author.Login] = item
		case "DISMISSED":
			delete(decisions, item.Author.Login)
		case "COMMENTED":
			if strings.TrimSpace(item.Body) != "" {
				comments = append(comments, item)
			}
		}
	}
	logins := make([]string, 0, len(decisions))
	for login := range decisions {
		logins = append(logins, login)
	}
	sort.Strings(logins)
	for _, login := range logins {
		if item := decisions[login]; item.State == "CHANGES_REQUESTED" && review == "changes_requested" && len(feedback) < 30 {
			feedback = append(feedback, reviewFeedback(item, "repair"))
		}
	}
	if len(comments) > 5 {
		comments = comments[len(comments)-5:]
	}
	for _, item := range comments {
		if len(feedback) < 30 {
			feedback = append(feedback, reviewFeedback(item, "question"))
		}
	}
	draft := pr.IsDraft
	snapshot := map[string]any{"url": pr.URL, "number": strconv.Itoa(pr.Number), "title": pr.Title, "state": state, "draft": draft, "checks": checks, "review": review}
	observed, err := publication.ParseSnapshot(snapshot)
	return observed, feedback, err
}

func reviewFeedback(item ghReview, kind string) map[string]any {
	id := item.ID
	if id == "" {
		id = item.Author.Login + ":" + item.SubmittedAt
	}
	revision := item.SubmittedAt
	if revision == "" {
		revision = "1"
	}
	body := strings.TrimSpace(item.Body)
	if len(body) > 19000 {
		body = body[:19000] + "…"
	}
	summary := "@" + item.Author.Login + " requested changes"
	if kind == "question" {
		summary = "@" + item.Author.Login + " commented"
	}
	if body == "" {
		body = summary + "."
	}
	return map[string]any{"id": "review:" + id, "revision": revision, "kind": kind, "summary": summary, "details": body}
}

func (c *Coordinator) viewPullRequest(ctx context.Context, tool *prTool, dir, url string) (ghPullRequest, error) {
	output, err := c.runPRTool(ctx, tool, dir, nil, "pr", "view", url, "--json", prViewFields)
	if err != nil {
		return ghPullRequest{}, err
	}
	var pr ghPullRequest
	if err = json.Unmarshal([]byte(strings.TrimSpace(output)), &pr); err != nil || pr.URL == "" {
		return ghPullRequest{}, errors.New("the pull request tool returned an unreadable answer")
	}
	return pr, nil
}

func observationSummary(observed publication.Snapshot) string {
	parts := []string{map[string]string{"open": "Open", "merged": "Merged", "closed": "Closed"}[observed.State]}
	if parts[0] == "" {
		parts[0] = "State unknown"
	}
	if observed.State == "open" && observed.Draft != nil {
		if *observed.Draft {
			parts = append(parts, "draft")
		} else {
			parts = append(parts, "ready for review")
		}
	}
	if observed.Checks != "unknown" {
		parts = append(parts, "checks "+observed.Checks)
	}
	if observed.Review != "unknown" {
		parts = append(parts, "review "+strings.ReplaceAll(observed.Review, "_", " "))
	}
	return strings.Join(parts, " · ") + "."
}

// Poll scheduling: a pull request that just changed, or whose checks are still running, is looked at
// again in a few minutes; a quiet one less and less often; a failing read backs off further.
const (
	pollQuick    = 3 * time.Minute
	pollQuiet    = 30 * time.Minute
	pollErrorMax = time.Hour
)

func nextPollAfter(monitor map[string]any, changed bool, checks string, failed bool) (time.Duration, map[string]any) {
	failures, _ := monitor["failures"].(float64)
	interval, _ := monitor["intervalSeconds"].(float64)
	if failed {
		failures++
		delay := 5 * time.Minute
		for i := 1; i < int(failures) && delay < pollErrorMax; i++ {
			delay *= 2
		}
		if delay > pollErrorMax {
			delay = pollErrorMax
		}
		return delay, map[string]any{"failures": failures, "intervalSeconds": interval}
	}
	delay := time.Duration(interval) * time.Second
	if changed || checks == "pending" || delay <= 0 {
		delay = pollQuick
	} else if delay *= 2; delay > pollQuiet {
		delay = pollQuiet
	}
	return delay, map[string]any{"failures": float64(0), "intervalSeconds": delay.Seconds()}
}

// scheduleNext records when a pull request is looked at again. Only the repository's own tool and an
// approved status script run on a schedule. A check through an agent happens when a person asks for
// it, so it leaves nothing scheduled.
func scheduleNext(monitor map[string]any, changed bool, checks string, failed bool) {
	if tool := text(monitor["tool"]); tool != "gh" && tool != "script" {
		for _, key := range []string{"nextCheckAt", "intervalSeconds", "failures"} {
			delete(monitor, key)
		}
		return
	}
	delay, schedule := nextPollAfter(monitor, changed, checks, failed)
	for key, item := range schedule {
		monitor[key] = item
	}
	monitor["nextCheckAt"] = timestamp(time.Now().Add(delay))
}

var prNumberInURL = regexp.MustCompile(`/pull/([0-9]+)/?$`)

// MarkReady takes a draft pull request out of draft with the repository's own tool, then reads it
// again so the task shows the result.
func (c *Coordinator) MarkReady(ctx context.Context, id string, body map[string]any) (any, error) {
	if err := fields(body, "repositoryId"); err != nil {
		return nil, err
	}
	c.yieldMonitor(id)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("Relay is shutting down")
	}
	if job := c.jobs[id]; job != nil {
		c.mu.Unlock()
		return nil, busyLocked(job)
	}
	_, value, err := c.inspected(id, body)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	repositoryID := text(body["repositoryId"])
	if repositoryID == "" {
		repositoryID = text(object(value["repository"])["id"])
	}
	entry := publicationEntry(value, repositoryID)
	if entry == nil {
		return nil, errors.New("select a task repository")
	}
	url, _ := watchedPullRequest(value, entry)
	if url == "" {
		return nil, errors.New("publish or link a pull request first")
	}
	watched := object(entry["publication"])
	if text(watched["url"]) != url {
		watched = object(entry["pullRequestLink"])
	}
	if state := text(watched["state"]); state == "merged" || state == "closed" {
		return nil, errors.New("this pull request is " + state)
	}
	tool := c.pullRequestTool(ctx, entry)
	if tool == nil {
		return nil, errors.New("this repository's pull requests go through an agent; use Give direction to mark it ready")
	}
	if _, err = c.runPRTool(ctx, tool, text(entry["workspaceRoot"]), nil, "pr", "ready", url); err != nil {
		return nil, err
	}
	_, _ = c.store.Event(id, mustJSON(map[string]any{"type": "publication", "source": "user", "stage": "monitor", "repositoryId": repositoryID, "summary": "Marked the pull request ready for review."}))
	return c.refreshPullRequest(ctx, id, repositoryID, true)
}

// refreshPullRequest reads a repository's pull request now instead of at its next scheduled check;
// with wait it returns the task once the read finished.
func (c *Coordinator) refreshPullRequest(ctx context.Context, id, repositoryID string, wait bool) (map[string]any, error) {
	var value map[string]any
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		var raw json.RawMessage
		if raw, err = c.store.Get(id); err != nil {
			return nil, err
		}
		if value, err = c.monitor(ctx, id, store.TaskRevision(raw), repositoryID, false); !errors.Is(err, store.ErrTaskChanged) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	if !wait {
		return value, nil
	}
	c.mu.Lock()
	job := c.jobs[id]
	c.mu.Unlock()
	if job != nil && job.kind == "monitor" {
		select {
		case <-job.done:
		case <-time.After(prTimeout + 15*time.Second):
		case <-ctx.Done():
		}
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &value) != nil {
		return nil, errors.New("invalid task state")
	}
	value["taskRevision"] = store.TaskRevision(raw)
	return value, nil
}

// refreshAfter reads every watched pull request of a task once the given job has finished, so a
// push or a follow-up shows its effect on the pull request without waiting for the next poll.
func (c *Coordinator) refreshAfter(id string, job *coordinatorJob) {
	if job != nil {
		<-job.done
	}
	raw, err := c.store.Get(id)
	if err != nil {
		return
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return
	}
	entries := array(value["repositories"])
	if len(entries) <= 1 {
		entries = []any{value}
	}
	for _, item := range entries {
		entry := object(item)
		if url, _ := watchedPullRequest(value, entry); url == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), prTimeout+30*time.Second)
		// A read through an agent costs a full run; only a person starts one.
		if c.pullRequestTool(ctx, entry) == nil && c.approvedScript(text(object(entry["repository"])["id"])) == nil {
			cancel()
			continue
		}
		_, _ = c.refreshPullRequest(ctx, id, text(object(entry["repository"])["id"]), true)
		cancel()
	}
}

// BranchUpdateDiff shows a branch update's merge commit against both of its parents, and the
// combined diff where the result differs from both: the conflict resolution itself.
func (c *Coordinator) BranchUpdateDiff(ctx context.Context, id, repositoryID string) (map[string]any, error) {
	raw, err := c.store.Get(id)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid task state")
	}
	if repositoryID == "" {
		repositoryID = text(object(value["repository"])["id"])
	}
	entry := publicationEntry(value, repositoryID)
	if entry == nil {
		return nil, errors.New("select a task repository")
	}
	record := object(entry[branchUpdateKey])
	commit, root := text(record["commit"]), text(entry["workspaceRoot"])
	if commit == "" || root == "" {
		return nil, errors.New("there is no merged update to show")
	}
	git := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	combined, branch, mainline, err := git.MergeDiffs(ctx, root, commit)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"commit": commit, "remote": record["remote"], "mainline": record["mainline"], "conflicts": record["conflicts"], "clean": record["clean"] == true}
	for key, diff := range map[string]string{"combined": combined, "againstBranch": branch, "againstMainline": mainline} {
		if len(diff) > 2*1024*1024 {
			diff, result[key+"Truncated"] = diff[:2*1024*1024], true
		}
		result[key] = diff
	}
	return result, nil
}

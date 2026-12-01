package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/publication"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/workspace"
)

// A publish plan is what a person confirmed before anything leaves their machine: the branch the
// work is pushed to, the commit message, the pull request's title, description and base, and
// whether it opens as a draft. Relay publishes exactly that; an agent may still rebase or resolve
// conflicts, but the words and names are the person's.
type PublishPlan struct {
	Branch        string `json:"branch"`
	CommitMessage string `json:"commitMessage"`
	Title         string `json:"title"`
	Body          string `json:"body"`
	Base          string `json:"base"`
	Draft         bool   `json:"draft"`
}

const defaultBranchPrefix = "relay/"

func (p PublishPlan) toMap() map[string]any {
	return map[string]any{"branch": p.Branch, "commitMessage": p.CommitMessage, "title": p.Title, "body": p.Body, "base": p.Base, "draft": p.Draft}
}

func cleanText(value string) string {
	return strings.ReplaceAll(strings.TrimSpace(value), "\r\n", "\n")
}

// ParsePublishPlan reads a confirmed plan from an HTTP body; every field is required.
func ParsePublishPlan(value any) (PublishPlan, error) {
	item, ok := value.(map[string]any)
	if !ok || item == nil {
		return PublishPlan{}, errors.New("confirm the branch, commit message, title, description, base and draft state")
	}
	for key := range item {
		switch key {
		case "branch", "commitMessage", "title", "body", "base", "draft":
		default:
			return PublishPlan{}, errors.New("unexpected publish field: " + key)
		}
	}
	plan := PublishPlan{}
	for key, target := range map[string]*string{"branch": &plan.Branch, "commitMessage": &plan.CommitMessage, "title": &plan.Title, "body": &plan.Body, "base": &plan.Base} {
		v, ok := item[key].(string)
		if !ok {
			return PublishPlan{}, errors.New("confirm the pull request " + key)
		}
		*target = v
	}
	draft, ok := item["draft"].(bool)
	if !ok {
		return PublishPlan{}, errors.New("choose whether the pull request opens as a draft")
	}
	plan.Draft = draft
	plan.Branch, plan.Base = strings.TrimSpace(plan.Branch), strings.TrimSpace(plan.Base)
	plan.CommitMessage, plan.Title, plan.Body = cleanText(plan.CommitMessage), strings.TrimSpace(plan.Title), cleanText(plan.Body)
	return plan, plan.validate()
}

func planFromMap(value any) (PublishPlan, bool) {
	item := object(value)
	if item == nil {
		return PublishPlan{}, false
	}
	draft, _ := item["draft"].(bool)
	plan := PublishPlan{Branch: text(item["branch"]), CommitMessage: text(item["commitMessage"]), Title: text(item["title"]), Body: text(item["body"]), Base: text(item["base"]), Draft: draft}
	return plan, plan.validate() == nil
}

func (p PublishPlan) validate() error {
	if !workspace.SafeRef(p.Branch) || strings.Contains(p.Branch, "//") || strings.HasSuffix(p.Branch, ".") || strings.Contains(p.Branch, "@{") {
		return errors.New("choose a branch name of letters, digits, '.', '_', '-' and '/'")
	}
	if !workspace.SafeRef(p.Base) {
		return errors.New("choose a valid base branch")
	}
	if p.Branch == p.Base {
		return errors.New("the branch to publish must differ from its base")
	}
	if p.Title == "" || utf8.RuneCountInString(p.Title) > 256 || strings.ContainsAny(p.Title, "\x00\n\r") {
		return errors.New("give the pull request a one-line title of at most 256 characters")
	}
	if utf8.RuneCountInString(p.Body) > 60000 || strings.ContainsRune(p.Body, 0) {
		return errors.New("the pull request description is too long")
	}
	if p.CommitMessage == "" || utf8.RuneCountInString(p.CommitMessage) > 10000 || strings.ContainsRune(p.CommitMessage, 0) {
		return errors.New("give the commit a message of at most 10,000 characters")
	}
	return nil
}

// branchSlug turns a task title into a short branch name.
func branchSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 48 {
		slug = slug[:48]
		if cut := strings.LastIndexByte(slug, '-'); cut > 24 {
			slug = slug[:cut]
		}
		slug = strings.Trim(slug, "-")
	}
	if slug == "" {
		slug = "task"
	}
	return slug
}

func branchPrefix(profile map[string]any) string {
	if value, ok := profile["branchPrefix"].(string); ok {
		return value
	}
	return defaultBranchPrefix
}

// defaultBranch keeps the task id in the name, so two tasks with one title never share a branch.
func defaultBranch(profile map[string]any, title, id string) string {
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return branchPrefix(profile) + branchSlug(title) + "-" + short
}

func clipText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

func latestHandoff(value map[string]any, stage string) map[string]any {
	attempts := array(value["attempts"])
	for i := len(attempts) - 1; i >= 0; i-- {
		attempt := object(attempts[i])
		if text(attempt["stage"]) == stage && text(attempt["role"]) != "debug" && object(attempt["handoff"]) != nil {
			return object(attempt["handoff"])
		}
	}
	return nil
}

func ticketLine(ticket string) string {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return ""
	}
	if strings.HasPrefix(ticket, "http://") || strings.HasPrefix(ticket, "https://") || strings.HasPrefix(ticket, "#") {
		return ticket
	}
	if strings.Trim(ticket, "0123456789") == "" {
		return "#" + ticket
	}
	return ticket
}

// draftBody drafts the pull request description from the task: what changed, the linked issue,
// and what verification and review found. It credits no tool or agent (harness.NoSelfCredit).
func draftBody(value map[string]any) string {
	sections := []string{}
	summary := text(latestHandoff(value, "implement")["summary"])
	if summary == "" {
		summary = text(value["latestSummary"])
	}
	if summary == "" {
		summary = clipText(text(value["description"]), 1500)
	}
	if summary = clipText(summary, 3000); summary != "" {
		sections = append(sections, "## Summary\n\n"+summary)
	}
	if approach := object(value["chosenApproach"]); text(approach["title"]) != "" {
		line := "**Approach:** " + clipText(text(approach["title"]), 200)
		if description := clipText(text(approach["description"]), 800); description != "" {
			line += "\n\n" + description
		}
		sections = append(sections, line)
	}
	if ticket := ticketLine(text(value["ticket"])); ticket != "" {
		sections = append(sections, "## Linked issue\n\n"+ticket)
	}
	verify := latestHandoff(value, "verify")
	checks := array(object(verify["verification"])["checks"])
	if len(checks) == 0 {
		checks = array(verify["checks"])
	}
	lines := []string{}
	for _, item := range checks {
		check := object(item)
		command := strings.TrimSpace(text(check["command"]))
		for _, arg := range array(check["args"]) {
			command += " " + text(arg)
		}
		label := clipText(text(check["name"]), 120)
		if label == "" && command != "" {
			label = "`" + clipText(command, 160) + "`"
		}
		if label == "" {
			label = clipText(text(check["summary"]), 160)
		}
		if label == "" {
			continue
		}
		result := "passed"
		if code, ok := check["code"].(float64); ok && code != 0 {
			result = fmt.Sprintf("failed (exit %d)", int(code))
		}
		lines = append(lines, "- "+label+": "+result)
		if len(lines) == 12 {
			break
		}
	}
	if len(lines) > 0 {
		sections = append(sections, "## Verification\n\n"+strings.Join(lines, "\n"))
	} else if s := clipText(text(verify["summary"]), 800); s != "" {
		sections = append(sections, "## Verification\n\n"+s)
	}
	if review := latestHandoff(value, "review"); review != nil {
		if s := clipText(text(review["summary"]), 1200); s != "" {
			sections = append(sections, "## Review\n\n"+s)
		}
	}
	return strings.Join(sections, "\n\n")
}

func defaultCommitMessage(value map[string]any) string {
	subject := clipText(text(value["title"]), 72)
	if subject == "" {
		subject = "Update"
	}
	if summary := clipText(text(latestHandoff(value, "implement")["summary"]), 1000); summary != "" {
		return subject + "\n\n" + summary
	}
	return subject
}

func defaultPlan(value, profile map[string]any, base string) PublishPlan {
	title := clipText(text(value["title"]), 256)
	if title == "" {
		title = "Update"
	}
	return PublishPlan{Branch: defaultBranch(profile, text(value["title"]), text(value["id"])), CommitMessage: defaultCommitMessage(value), Title: title, Body: draftBody(value), Base: base, Draft: true}
}

// publishContext is what a publish preview and the publication itself both need to know.
type publishContext struct {
	value       map[string]any
	raw         json.RawMessage
	entry       map[string]any
	profile     map[string]any
	tool        *prTool
	state       workspace.GitState
	remote      string
	mainline    string
	plan        PublishPlan
	saved       bool
	blockers    []string
	warnings    []string
	baseCommit  string
	workspaceOK bool
}

func (c *Coordinator) loadPublishContext(ctx context.Context, id, repositoryID string) (*publishContext, error) {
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
	pc := &publishContext{value: value, raw: raw, entry: entry, profile: c.currentProfile(entry), blockers: []string{}, warnings: []string{}, baseCommit: text(entry["baseCommit"])}
	if !harness.HasFinalApproval(value) {
		pc.blockers = append(pc.blockers, "Accept the verified result before publishing.")
	}
	if hasPending(value) {
		pc.blockers = append(pc.blockers, "Pending direction must be processed before publishing.")
	}
	if err := publication.Prerequisites(value, repositoryID); err != nil {
		pc.blockers = append(pc.blockers, err.Error())
	}
	if snapshot := object(entry["publication"]); text(snapshot["url"]) != "" && (text(snapshot["state"]) == "open" || text(snapshot["state"]) == "merged") {
		pc.blockers = append(pc.blockers, "This repository already has a pull request.")
	}
	if delivery := object(entry["delivery"]); text(delivery["status"]) == "running" || text(delivery["status"]) == "queued" {
		pc.blockers = append(pc.blockers, "Publication is already running.")
	}
	root := text(entry["workspaceRoot"])
	git := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
	if root == "" || object(entry["workspaceCleanup"])["status"] == "removed" {
		pc.blockers = append(pc.blockers, "The task's workspace is unavailable.")
	} else if state, err := git.GitState(ctx, root); err != nil {
		pc.blockers = append(pc.blockers, "Could not read the workspace: "+err.Error())
	} else {
		pc.state, pc.workspaceOK = state, true
		if remotes, err := git.Remotes(ctx, root); err == nil && len(remotes) == 0 {
			pc.blockers = append(pc.blockers, "This repository has no remote, so there is nowhere to publish; add one (git remote add origin <url>) first.")
		}
		if remote, mainline, err := git.Upstream(ctx, root, state.Branch); err == nil {
			pc.remote, pc.mainline = remote, mainline
		} else {
			pc.remote, pc.mainline = "origin", "main"
			pc.warnings = append(pc.warnings, "Could not find the remote's main branch ("+err.Error()+"); check the base branch.")
		}
		pc.tool = c.pullRequestTool(ctx, entry)
	}
	if saved, ok := planFromMap(entry["publishPlan"]); ok {
		pc.plan, pc.saved = saved, true
	} else {
		base := pc.mainline
		if base == "" {
			base = "main"
		}
		pc.plan = defaultPlan(value, pc.profile, base)
	}
	return pc, nil
}

// PublishPreview shows exactly what publishing would push and open, before anything happens. The
// same shape backs the task page's publish sheet and any other confirmation of a publication.
func (c *Coordinator) PublishPreview(ctx context.Context, id, repositoryID string) (map[string]any, error) {
	pc, err := c.loadPublishContext(ctx, id, repositoryID)
	if err != nil {
		return nil, err
	}
	repository := object(pc.entry["repository"])
	provider := map[string]any{"kind": "agent", "label": "Publication agent, following the repository's instructions"}
	if pc.tool != nil {
		provider = map[string]any{"kind": "gh", "label": "GitHub CLI", "repository": pc.tool.Repo}
	}
	result := map[string]any{
		"taskId": id, "taskRevision": store.TaskRevision(pc.raw),
		"repository": map[string]any{"id": repository["id"], "name": repository["name"]},
		"provider":   provider, "remote": pc.remote, "mainline": pc.mainline,
		"localBranch": pc.state.Branch, "head": pc.state.Head, "baseCommit": pc.baseCommit,
		"branchPrefix": branchPrefix(pc.profile), "plan": pc.plan.toMap(), "savedPlan": pc.saved,
		"defaults":    defaultPlan(pc.value, pc.profile, pc.plan.Base).toMap(),
		"uncommitted": pc.workspaceOK && !pc.state.Clean,
		"blockers":    pc.blockers, "warnings": pc.warnings, "ready": len(pc.blockers) == 0,
	}
	if pc.workspaceOK && isCommitID(pc.baseCommit) {
		git := workspace.Runner{WorkerExecutable: c.worker, WorkerArgs: c.args, Environment: c.env}
		if stats, err := git.DiffStats(ctx, pc.state.Root, pc.baseCommit); err == nil {
			result["diff"] = stats
		} else {
			result["diff"] = nil
			result["warnings"] = append(pc.warnings, "Could not summarize the changes: "+err.Error())
		}
		if commits, total, err := git.CommitsBetween(ctx, pc.state.Root, pc.baseCommit, pc.state.Head, 20); err == nil {
			result["commits"], result["commitCount"] = commits, total
		}
	}
	return result, nil
}

func isCommitID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

// resolvePlan decides what a publication publishes: the plan a person confirmed, else the plan
// confirmed for an earlier attempt of this repository, else (Auto's delegated draft publication)
// the drafted defaults, always as a draft.
func (c *Coordinator) resolvePlan(ctx context.Context, id, repositoryID string, confirmed *PublishPlan) (PublishPlan, error) {
	if confirmed != nil {
		return *confirmed, confirmed.validate()
	}
	pc, err := c.loadPublishContext(ctx, id, repositoryID)
	if err != nil {
		return PublishPlan{}, err
	}
	plan := pc.plan
	if !pc.saved {
		plan.Draft = true
	}
	return plan, plan.validate()
}

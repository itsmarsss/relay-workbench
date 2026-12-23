package catchup

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/process"
)

// Record is everything catch-up needs from one stored task. It does not depend on the time or on
// what the person has seen, so callers keep it for as long as the task's revision is unchanged.
type Record struct {
	ID, Title, Status, Stage, Lane string
	UpdatedAt, CreatedAt, Revision string
	Repositories                   []string

	state, stateFrom string
	active           bool
	run              *Run
	round            int
	asks             []ask
	events           []event
	decisions        []brief.Decision
	failing          string // the stage that keeps failing
	failures         int
	unanswered       []int // directions a finished run saw and did not answer
	waiting          int   // directions no agent has seen yet
	pulls            []pull
}

type Run struct {
	ID        string `json:"id"`
	Stage     string `json:"stage"`
	Role      string `json:"role,omitempty"`
	Harness   string `json:"harness,omitempty"`
	StartedAt string `json:"startedAt,omitempty"`
	// LastActivityAt is when the agent last did something, for a running agent.
	LastActivityAt string `json:"lastActivityAt,omitempty"`
}

type ask struct {
	Decision
	question, detail, ifNothing string
}

// event is one dated thing that happened. Weight 0 is context the person already knows, such as
// their own approval: it never makes a task count as changed.
type event struct {
	at, kind, text, key string
	weight              int
	last                bool
}

type pull struct{ id, number, url, state, checks, review, openedAt, at string }

var stageNames = map[string]string{"triage": "Triage", "investigate": "Investigation", "plan": "Planning", "implement": "Implementation", "verify": "Verification", "review": "Independent review", "publish": "Publishing", "followup": "Follow-up"}

func stageName(stage string) string {
	if name := stageNames[stage]; name != "" {
		return name
	}
	return "The run"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// New reads one decoded task. summary is its task-list summary, which already knows the current
// run and which board lane data applies.
func New(task, summary map[string]any, revision string) Record {
	r := Record{ID: text(task["id"]), Title: text(task["title"]), Status: text(task["status"]), Stage: text(task["stage"]), UpdatedAt: text(task["updatedAt"]), CreatedAt: text(task["createdAt"]), Revision: revision, Repositories: []string{}}
	for _, entry := range Entries(task) {
		if name := text(object(entry["repository"])["name"]); name != "" {
			r.Repositories = append(r.Repositories, name)
		}
	}
	if override := object(task["statusOverride"]); override != nil {
		r.Lane = first(override["lane"], override["value"])
	}
	if round, ok := task["round"].(float64); ok {
		r.round = int(round)
	}
	current := object(summary["currentRun"])
	r.active = r.Status == "running" || r.Status == "queued" || current["status"] == "running" || current["status"] == "queued"
	if current["status"] == "running" {
		r.run = &Run{ID: text(current["id"]), Stage: text(current["stage"]), Role: text(current["role"]), Harness: text(current["harness"]), StartedAt: text(current["startedAt"])}
	}
	view := brief.Build(task, brief.Record{})
	if view.State != "" {
		r.state, r.stateFrom = view.State, "result"
	}
	r.decisions = view.Decisions
	for _, waiting := range Waiting(task) {
		waiting.At = first(waiting.At, r.UpdatedAt)
		item := describe(task, waiting)
		item.Entry = nil // the decoded task must not outlive this call
		r.asks = append(r.asks, item)
	}
	r.readRuns(task)
	r.readDirections(task, view.Directions)
	r.readPulls(task)
	sort.SliceStable(r.events, func(i, j int) bool { return r.events[i].at < r.events[j].at })
	if extra := len(r.events) - 80; extra > 0 {
		r.events = append([]event{}, r.events[extra:]...)
	}
	return r
}

// describe puts a waiting decision in words: what is asked, and what happens if nobody answers.
func describe(task map[string]any, waiting Decision) ask {
	out := ask{Decision: waiting}
	stage := strings.ToLower(stageName(text(task["stage"])))
	switch waiting.Kind {
	case "plan":
		out.question, out.ifNothing = "Choose an approach.", "Nothing is built until you choose."
		var handoff map[string]any
		for _, value := range array(task["attempts"]) {
			if run := object(value); text(run["stage"]) == "plan" && text(run["finishedAt"]) == waiting.At {
				handoff = object(run["handoff"])
			}
		}
		for _, value := range array(handoff["options"]) {
			if option := object(value); text(option["id"]) != "" && option["id"] == handoff["recommendedOptionId"] {
				out.question = "Choose an approach. The planner recommends “" + Sentence(text(option["title"]), 120) + "”."
			}
		}
		out.detail = Sentence(text(handoff["recommendationReason"]), 240)
	case "final":
		out.question, out.ifNothing = "Review the result, then accept it or ask for changes.", "Nothing is published until you accept."
	case "blocker":
		decision := object(task["blockerDecision"])
		out.question, out.ifNothing = Sentence(first(decision["summary"], task["error"]), 240), "The task stays stopped. Its work is kept."
		if out.question == "" {
			out.question = "Decide how to continue after " + stage + " stopped."
		}
		if required := array(decision["required"]); len(required) > 0 {
			out.detail = Sentence(text(required[0]), 240)
		}
	case "stopped":
		out.ifNothing = "The task stays stopped. Its work is kept."
		switch text(task["status"]) {
		case "paused":
			out.question = "Paused during " + stage + ". Resume it when you are ready."
		case "manual":
			out.question, out.ifNothing = "You have the terminal. Return control when you are done.", "Relay does nothing more on this task."
		case "interrupted":
			out.question = "Interrupted during " + stage + ". Resume it to carry on."
			if interruption := object(task["interruption"]); text(interruption["reason"]) == "restart" {
				out.question = "A Relay restart stopped " + stage + ". Resume it to carry on."
				out.At = first(interruption["at"], waiting.At)
			}
		default:
			out.question, out.detail = stageName(text(task["stage"]))+" stopped. Look at why, then retry it.", Sentence(text(task["error"]), 240)
		}
	case "branch-update":
		out.question, out.ifNothing = "Review the branch update before it is pushed.", "The pull request keeps its current version."
	case "push-update":
		out.question, out.ifNothing = "Push the newly accepted changes to the pull request.", "The pull request keeps the older version."
	case "publish":
		out.question, out.ifNothing = "Publish the accepted result as a pull request.", "It stays on this machine."
		if name := text(object(waiting.Entry["repository"])["name"]); len(Entries(task)) > 1 && name != "" {
			out.question = "Publish the accepted result for " + name + " as a pull request."
		}
		out.detail = Sentence(text(object(waiting.Entry["delivery"])["error"]), 240)
	}
	return out
}

// outcome is the run's status. A run stopped by a pause or a redirect is stored as failed with the
// cancellation as its error; the person stopped it, so it did not fail.
func outcome(run map[string]any) string {
	status := text(run["status"])
	if reason, _, _ := strings.Cut(text(run["error"]), "\n"); status == "failed" && (reason == process.ErrCancelled.Error() || reason == context.Canceled.Error()) {
		return "interrupted"
	}
	return status
}

func bad(run map[string]any) bool {
	verdict := text(object(run["handoff"])["verdict"])
	return outcome(run) == "failed" || verdict == "blocked" || verdict == "changes_requested" || verdict == "repair_requested"
}

func (r *Record) readRuns(task map[string]any) {
	runs := []map[string]any{}
	for _, value := range array(task["attempts"]) {
		if run := object(value); run != nil && run["inherited"] != true {
			runs = append(runs, run)
		}
	}
	// Failures in a row: a passing check or review breaks the streak, an implementation between
	// two failed checks does not.
	streak := true
	for i := len(runs) - 1; i >= 0 && streak; i-- {
		stage, status := text(runs[i]["stage"]), outcome(runs[i])
		switch {
		case status != "complete" && status != "failed", text(runs[i]["role"]) == "debug":
		case bad(runs[i]):
			if r.failures == 0 {
				r.failing = stage
			}
			r.failures++
		case stage != "implement":
			streak = false
		}
	}
	for _, value := range array(task["deliveryRuns"]) {
		if run := object(value); text(run["stage"]) == "followup" || text(run["stage"]) == "publish" && text(run["status"]) != "complete" {
			runs = append(runs, run)
		}
	}
	for i, run := range runs {
		if e, ok := runEvent(run); ok {
			e.last = i == len(runs)-1
			r.events = append(r.events, e)
		}
	}
}

// runEvent says how a finished run turned out.
func runEvent(run map[string]any) (event, bool) {
	stage, status, handoff := text(run["stage"]), outcome(run), object(run["handoff"])
	e := event{at: text(run["finishedAt"]), kind: "stage", key: "stage:" + stage}
	name, why := stageName(stage), Sentence(first(run["error"], handoff["summary"], run["summary"]), 160)
	if e.at == "" || status == "running" || status == "queued" {
		return e, false
	}
	verdict := text(handoff["verdict"])
	switch {
	case status == "interrupted" || status == "paused" || status == "cancelled":
		e.text = name + " was stopped before it finished"
	case text(run["role"]) == "debug":
		e.key, e.text = "debug", "A debugging agent looked into the problem"
	case status == "failed":
		e.weight, e.text = 4, name+" failed"
	case verdict == "blocked" || status == "blocked":
		e.weight, e.text = 4, name+" could not continue"
	case verdict == "changes_requested" && stage == "review":
		e.weight, e.text, why = 4, "The review asked for changes", ""
		if n := len(array(handoff["findings"])); n > 0 {
			e.text += " (" + plural(n, "finding", "findings") + ")"
		}
	case verdict == "changes_requested" || verdict == "repair_requested":
		e.weight, e.text, why = 4, name+" found problems to fix", ""
	case status != "complete":
		return e, false
	case stage == "triage":
		return e, false
	case stage == "plan":
		e.weight, e.text = 3, "The plan is ready"
		if n := len(array(handoff["options"])); n > 0 {
			e.text += " with " + plural(n, "approach", "approaches")
		}
	case stage == "verify":
		e.weight, e.text = 3, "Verification passed"
		checks := array(handoff["checks"])
		if checks == nil {
			checks = array(object(handoff["verification"])["checks"])
		}
		if len(checks) > 0 {
			e.text += " (" + plural(len(checks), "check", "checks") + ")"
		}
	case stage == "review":
		e.weight, e.text = 3, "The independent review passed"
	case stage == "implement":
		e.weight, e.text = 2, "Implementation finished"
		if n := len(array(handoff["files"])); n > 0 {
			e.text += " (" + plural(n, "file", "files") + ")"
		}
	default:
		e.weight, e.text = 2, name+" finished"
	}
	if (status == "failed" || verdict == "blocked" || status == "blocked") && why != "" {
		e.text += ": " + why
	}
	return e, true
}

func (r *Record) readDirections(task map[string]any, rows []direction.Entry) {
	// When the run that saw a direction ended. Triage only picks agents and is told not to answer. A
	// standing direction is shown to every run, so its answer dates from the last one that ended.
	finished, answered := map[string]string{}, map[string]string{}
	for _, value := range array(task["attempts"]) {
		run := object(value)
		if text(run["status"]) != "complete" || text(run["stage"]) == "triage" {
			continue
		}
		finished[text(run["id"])] = text(run["finishedAt"])
		for _, id := range array(run["messageIds"]) {
			answered[text(id)] = text(run["finishedAt"])
		}
	}
	for _, row := range rows {
		name := fmt.Sprintf("Direction %d", row.Number)
		if row.State == direction.Shown && row.Earlier != nil && finished[row.AttemptID] == "" {
			// A newer run is still working on it. What the last one answered is the news so far.
			row.State, row.Note = row.Earlier.Outcome, row.Earlier.Note
		}
		e := event{at: finished[row.AttemptID], kind: "direction", key: fmt.Sprintf("direction:%d", row.Number), weight: 3}
		note := Sentence(row.Note, 160)
		if note == "" {
			note = "“" + Sentence(row.Text, 120) + "”"
		}
		if e.at == "" && row.State != direction.Shown {
			e.at = answered[row.ID]
		}
		switch row.State {
		case direction.Queued:
			r.waiting++
			continue
		case direction.Addressed:
			e.text = name + " done: " + note
		case direction.Partly:
			e.text = name + " partly done: " + note
		case direction.Declined:
			e.weight, e.text = 4, name+" declined: "+note
		case direction.Shown:
			// Only a run that has ended can be said not to have answered.
			if row.ShownAt == "" || e.at == "" {
				continue
			}
			e.weight, e.text = 4, name+" was shown to the agent, which did not say what it did about it"
			r.unanswered = append(r.unanswered, row.Number)
		default:
			continue
		}
		if e.at != "" {
			r.events = append(r.events, e)
		}
	}
}

func (r *Record) readPulls(task map[string]any) {
	for _, entry := range Entries(task) {
		record := pullRecord(entry)
		if record == nil {
			continue
		}
		p := pull{id: text(object(entry["repository"])["id"]), url: text(record["url"]), number: text(record["number"]), state: text(record["state"]), checks: text(record["checks"]), review: text(record["review"])}
		if n, ok := record["number"].(float64); ok {
			p.number = fmt.Sprintf("%.0f", n)
		}
		p.openedAt = first(record["linkedAt"], object(entry["delivery"])["finishedAt"])
		p.at = first(record["checkedAt"], object(entry["publicationMonitor"])["finishedAt"], p.openedAt)
		r.pulls = append(r.pulls, p)
	}
}

// signature is what a person saw of the task's pull requests. Relay does not record when a check
// started failing, so the last-seen marker carries this to tell what is different now. Checks that
// are running are left out: they are on their way to an answer.
func (r Record) signature() string {
	parts := []string{}
	for _, p := range r.pulls {
		checks, review := p.checks, p.review
		if checks != "passing" && checks != "failing" {
			checks = "-"
		}
		if review != "approved" && review != "changes_requested" {
			review = "-"
		}
		parts = append(parts, strings.Join([]string{p.state, checks, review}, "/"))
	}
	return strings.Join(parts, ",")
}

// pullEvents compares the pull requests with what the person last saw of them.
func (r Record) pullEvents(since, seen string) []event {
	out := []event{}
	before := strings.Split(seen, ",")
	for i, p := range r.pulls {
		was := []string{"", "", ""}
		if seen != "" && len(before) == len(r.pulls) {
			if parts := strings.Split(before[i], "/"); len(parts) == 3 {
				was = parts
			}
		}
		name := "The pull request"
		if p.number != "" {
			name = "Pull request #" + p.number
		}
		add := func(weight int, words, at string) {
			out = append(out, event{at: at, kind: "pull", key: "pull:" + p.id, text: name + " " + words, weight: weight})
		}
		// Polling stops when a pull request closes, so for one never seen the last check is when.
		ended := was[0] != "" && was[0] != p.state || was[0] == "" && p.at > since
		switch {
		case p.state == "merged" && ended:
			add(4, "was merged", p.at)
			continue
		case p.state == "closed" && ended:
			add(4, "was closed without merging", p.at)
			continue
		case p.state != "open":
			continue
		}
		opened := was[0] == "" && p.openedAt > since
		known := was[0] != ""
		switch {
		case p.checks == "failing" && (known && was[1] != "failing" || opened):
			add(4, "has failing checks", p.at)
		case p.review == "changes_requested" && (known && was[2] != "changes_requested" || opened):
			add(4, "has changes requested by a reviewer", p.at)
		case p.review == "approved" && known && was[2] != "approved":
			add(3, "was approved", p.at)
		case p.checks == "passing" && known && was[1] == "failing":
			add(3, "has passing checks again", p.at)
		case opened:
			add(3, "was opened", p.openedAt)
		}
	}
	return out
}

var (
	markdownLink = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	markdownMark = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*")
	leading      = regexp.MustCompile(`^(#+|[-*>]|\d+[.)])\s+`)
)

// Sentence returns the first sentence of agent text as plain words. Text is never cut in the middle
// of a phrase: a longer sentence ends at its last clause that fits and says there is more.
func Sentence(value string, limit int) string {
	line := ""
	for _, part := range strings.Split(value, "\n") {
		if part = strings.TrimSpace(leading.ReplaceAllString(strings.TrimSpace(part), "")); part != "" {
			line = part
			break
		}
	}
	line = markdownMark.ReplaceAllString(markdownLink.ReplaceAllString(line, "$1"), "$1$2")
	line = strings.Join(strings.Fields(line), " ")
	runes := []rune(line)
	for i, c := range runes {
		if (c == '.' || c == '!' || c == '?') && i+2 < len(runes) && runes[i+1] == ' ' && !unicode.IsLower(runes[i+2]) {
			runes = runes[:i+1]
			break
		}
	}
	if len(runes) <= limit {
		return string(runes)
	}
	cut := string(runes[:limit])
	for _, mark := range []string{"; ", " — ", ": ", ", ", " "} {
		if i := strings.LastIndex(cut, mark); i > 0 && (mark == " " || utf8.RuneCountInString(cut[:i]) >= limit/3) {
			return strings.TrimRight(cut[:i], " ,;:") + " …"
		}
	}
	return cut + "…"
}

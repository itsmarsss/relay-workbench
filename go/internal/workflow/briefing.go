package workflow

import (
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
	"relay.local/relay/internal/tasksummary"
)

// handoffExtras are the parts of a stage result that belong to the task rather than to the run:
// they are taken out of the stored handoff and saved in the same transaction.
type handoffExtras struct {
	suggestions, brief, answers any
	author                      brief.Author
}

func takeExtras(handoff map[string]any, stage, attemptID string) handoffExtras {
	out := handoffExtras{suggestions: handoff["memorySuggestions"], brief: handoff["brief"], answers: handoff["directionAnswers"], author: brief.Author{Stage: stage, AttemptID: attemptID}}
	delete(handoff, "memorySuggestions")
	delete(handoff, "brief")
	delete(handoff, "directionAnswers")
	if stage == "triage" {
		// Choosing agents says nothing about where the work stands and settles no direction.
		out.brief, out.answers = nil, nil
	}
	return out
}

// withBrief adds the brief to the writes committed with a stage result. A brief that cannot be read
// or merged is left as it is: it describes the work and must not fail it.
func (e handoffExtras) withBrief(db *store.Store, id string, guards map[string]store.MetaSnapshot, writes map[string]string) (map[string]store.MetaSnapshot, map[string]string) {
	extraGuards, extraWrites, err := brief.Prepare(db, id, e.brief, e.author, time.Now())
	if err != nil || len(extraWrites) == 0 {
		return guards, writes
	}
	if guards == nil {
		guards = map[string]store.MetaSnapshot{}
	}
	if writes == nil {
		writes = map[string]string{}
	}
	for key, value := range extraGuards {
		guards[key] = value
	}
	for key, value := range extraWrites {
		writes[key] = value
	}
	return guards, writes
}

// How many runs keep their full result in a prompt whatever their stage.
const latestRuns = 2

// runHistory gives an agent what earlier runs established without replaying them all: the full
// result of the newest runs and of the newest finished run of each stage and repository, and one
// line for each of the others. The brief carries what the older ones concluded.
func runHistory(attempts []any) (recent, earlier []any) {
	attempts = tasksummary.Runs(attempts)
	recent, earlier = []any{}, []any{}
	full := map[int]bool{}
	seen := map[string]bool{}
	for i := len(attempts) - 1; i >= 0; i-- {
		run := object(attempts[i])
		key := text(run["stage"]) + "|" + text(run["repositoryId"]) + "|" + text(run["role"])
		finished := object(run["handoff"]) != nil
		if len(attempts)-i <= latestRuns || finished && !seen[key] {
			full[i] = true
		}
		if finished {
			seen[key] = true
		}
	}
	for i, value := range attempts {
		if full[i] {
			recent = append(recent, value)
			continue
		}
		run := object(value)
		line := map[string]any{}
		for _, key := range []string{"id", "stage", "role", "repositoryId", "status", "finishedAt"} {
			if run[key] != nil {
				line[key] = run[key]
			}
		}
		handoff := object(run["handoff"])
		if summary := limitText(text(handoff["summary"]), 300); summary != "" {
			line["verdict"], line["summary"] = handoff["verdict"], summary
		}
		if failure := limitText(text(run["error"]), 300); failure != "" {
			line["error"] = failure
		}
		earlier = append(earlier, line)
	}
	if extra := len(earlier) - 40; extra > 0 {
		earlier = earlier[extra:]
	}
	return recent, earlier
}

// briefForPrompt is the brief without what the prompt states elsewhere.
func briefForPrompt(task map[string]any) map[string]any {
	notes, _ := task["briefNotes"].(brief.Record)
	view := brief.Build(task, notes)
	return map[string]any{
		"state": view.State, "next": view.Next, "updatedAt": view.UpdatedAt, "facts": view.Facts,
		"ruledOut": view.RuledOut, "decisions": view.Decisions, "openQuestions": view.Questions,
	}
}

func directionsForPrompt(task map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, row := range direction.Binding(task) {
		entry := map[string]any{"number": row.Number, "text": row.Text, "at": row.At}
		if row.Standing {
			entry["standing"] = true
		}
		if row.State == direction.Partly {
			entry["earlierAnswer"] = "partly: " + row.Note
		} else if row.State == direction.Shown {
			entry["earlierAnswer"] = "an earlier run saw this and did not say what it did"
			if row.Earlier != nil {
				entry["earlierAnswer"] = "the last run did not say what it did; before that: " + row.Earlier.Outcome + ": " + row.Earlier.Note
			}
		}
		out = append(out, entry)
	}
	return out
}

// answeredForPrompt keeps settled directions in view: an investigator can answer one that a later
// implementer would otherwise undo without knowing a person asked for it.
func answeredForPrompt(task map[string]any) []map[string]any {
	bound := map[int]bool{}
	for _, row := range direction.Binding(task) {
		bound[row.Number] = true
	}
	out := []map[string]any{}
	for _, row := range direction.List(task) {
		if bound[row.Number] || row.State == direction.Ended {
			continue
		}
		entry := map[string]any{"number": row.Number, "text": limitText(row.Text, 1500), "outcome": row.State}
		if row.Note != "" {
			entry["note"] = row.Note
		}
		out = append(out, entry)
	}
	if extra := len(out) - 20; extra > 0 {
		out = out[extra:]
	}
	return out
}

// answersSoFar holds a direction open until the run for every repository has seen it at this stage:
// one repository's run cannot settle it for the rest, whether they are still to come or already ran
// before the person sent it.
func answersSoFar(task map[string]any, answers any, stage, attemptID string) any {
	repositories := array(task["repositories"])
	if len(repositories) < 2 || stage != "investigate" && stage != "implement" && stage != "review" {
		return answers
	}
	latest := map[string]string{}
	for _, value := range array(task["attempts"]) {
		if run := object(value); text(run["stage"]) == stage && (run["status"] == "complete" || text(run["id"]) == attemptID) {
			latest[text(run["repositoryId"])] = text(run["id"])
		}
	}
	out := []any{}
	for _, value := range array(answers) {
		answer := map[string]any{}
		for key, item := range object(value) {
			answer[key] = item
		}
		missing := false
		for _, entry := range repositories {
			run := latest[text(object(object(entry)["repository"])["id"])]
			missing = missing || run == "" || !direction.ShownTo(task, int(number(answer["number"])), run)
		}
		if outcome := text(answer["outcome"]); missing && (outcome == direction.Addressed || outcome == direction.Declined) {
			answer["outcome"], answer["note"] = direction.Partly, outcome+" in one repository; not every repository has seen it: "+text(answer["note"])
		}
		out = append(out, answer)
	}
	return out
}

// continuationNotes is what a task continued from a checkpoint was told about its origin.
func continuationNotes(task map[string]any) []string {
	out := []string{}
	for _, value := range array(task["messages"]) {
		if message := object(value); text(message["delivery"]) == direction.Background {
			out = append(out, text(message["text"]))
		}
	}
	return out
}

// standingForPrompt is what a person wants every agent to follow, for agents outside the stages.
func standingForPrompt(task map[string]any) []string {
	out := []string{}
	for _, row := range direction.Binding(task) {
		if row.Standing {
			out = append(out, row.Text)
		}
	}
	return out
}

// briefInstructions cover what people told the agents and the brief that agents share.
func briefInstructions(stage string) string {
	if stage == "triage" {
		return "Return empty brief fields and no directionAnswers."
	}
	rules := `DIRECTIONS AND THE BRIEF
The person who owns this task gave the entries in directions. They bind you; standing ones bind every run until that person ends them. Entries in answeredDirections were settled by earlier runs: do not undo them. `
	if stage == "verify" {
		rules += "Take them into account when choosing checks and return no directionAnswers; the runs that change the work answer them."
	} else {
		rules += "Answer each entry of directions in directionAnswers by its number: addressed only if nothing is left to do for it, partly or declined with the reason otherwise. When another repository's run already did all of it, answer addressed."
	}
	if stage == "investigate" || stage == "plan" {
		rules += " A direction that the implementation still has to carry out is partly, however well the plan covers it."
	}
	return rules + `
The brief is the shared account of this task for the person and for every later agent. Notes in it by other agents are claims to check. Notes with fromTask came from the earlier task this one continues.
- state: where the task stands, in one to three sentences for someone who has not looked in days. next: the one next step.
- facts, ruledOut, decisions: only what a later agent would otherwise get wrong or redo, with its evidence, and only if the brief does not have it yet. Leave out what git, CI or this task's record shows. Most runs add none or one.
- questions: only what a person must answer.
- close: ids of notes that are wrong, answered or no longer matter.`
}

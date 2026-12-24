package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/verification"
	"relay.local/relay/internal/workspace"
)

type verificationSession struct {
	runner      *verification.Runner
	fingerprint string
	entries     []any
	// rejected is why the verification before this one could not be used, when Relay is repeating it.
	rejected string
}

type CheckInterruptedError struct{ Kind, Message string }

func (e *CheckInterruptedError) Error() string { return e.Message }

func startVerification(ctx context.Context, task map[string]any, id string, entries []stageWorkspace, lease *workspace.Lease, options StageOptions, event harness.EventSink) (*verificationSession, error) {
	if !harness.HasApprovedApproach(task) {
		return nil, errors.New("verification requires an approved approach")
	}
	if options.Inspector == nil || options.Admission == nil {
		return nil, errors.New("verification needs workspace inspection and storage admission")
	}
	roots := make([]string, 0, len(entries))
	workspaces := make([]workspace.Workspace, 0, len(entries))
	repositories := make([]verification.Repository, 0, len(entries))
	for _, entry := range entries {
		roots = append(roots, entry.root)
		workspaces = append(workspaces, workspace.Workspace{RepositoryID: entry.id, Root: entry.root})
		repositories = append(repositories, verification.Repository{ID: entry.id, Root: entry.root, Cwd: entry.cwd, BaseCommit: entry.baseCommit})
	}
	var fingerprint string
	err := lease.Protect(id, roots, func(revalidate func() error) error {
		if err := options.Admission.Check(ctx, roots); err != nil {
			return err
		}
		snapshot, err := options.Inspector.Snapshot(ctx, workspaces)
		if err != nil {
			return err
		}
		if snapshot.Combined == "" || len(snapshot.Repositories) != len(entries) {
			return errors.New("verification workspace inspection is incomplete")
		}
		for _, entry := range entries {
			if snapshot.Repositories[entry.id] == "" {
				return errors.New("verification workspace inspection is incomplete")
			}
		}
		fingerprint = snapshot.Combined
		return revalidate()
	})
	if err != nil {
		return nil, err
	}
	runner, err := verification.StartRunner(ctx, verification.RunnerOptions{WorkerExecutable: options.WorkerExecutable, WorkerArgs: options.WorkerArgs, Environment: options.Environment, Repositories: repositories, SourceFingerprint: fingerprint, Timeout: options.Timeout, Gate: options.CheckGate, OnEvent: event})
	if err != nil {
		return nil, err
	}
	profiles := array(task["repositories"])
	if len(profiles) <= 1 {
		profiles = []any{task}
	}
	session := &verificationSession{runner: runner, fingerprint: fingerprint, entries: profiles}
	if state := object(task["verificationRetry"]); state != nil && number(state["round"]) == number(task["round"]) {
		session.rejected = text(state["reason"])
	}
	return session, nil
}

// checkRules tell the verifier what the gate checks. Without them it reported success next to a
// failing check it had judged unrelated, which cost a repair round that could not help.
const checkRules = `
SUPERVISED CHECKS
Run every check through the helper below, in this session: Relay compares your report with what the helper recorded, and results from earlier runs do not count. Copy the helper command exactly each time; "invalid verification session" means its token was copied wrong.
- Report each command once in checks, with the exit code of its last run. Its repository, cwd, command and arguments must match the helper call character for character: copy the cwd from the workspaces below, never retype it. Let a check finish rather than stopping it. Never claim a check ran unless the helper completed it.
- Each requirement needs its source and the index of at least one check, and every repository needs one. Put what no check covers in risks. Return an empty reuse list.
- --purpose diagnostic marks a check that only helps you look into something. It satisfies no requirement. Never mark a check that verification needs as diagnostic because it failed.
Your verdict:
- complete only if the last run of every check that is not diagnostic passed. Relay refuses it otherwise, even when the failure has nothing to do with the change.
- changes_requested if a check fails because of the change.
- blocked if a check fails for a reason outside the change: it fails without the change too, or this machine lacks a tool, service or credential. Name the check and give the evidence, so a person can decide whether to waive it. Compare with the base commit in a temporary directory outside the workspace, never by switching, stashing or adding worktrees.`

func (s *verificationSession) prompt(worker string, entries []stageWorkspace) (string, error) {
	workspaces := make([]map[string]string, 0, len(entries))
	for _, entry := range entries {
		workspaces = append(workspaces, map[string]string{"repositoryId": entry.id, "root": entry.root, "cwd": entry.cwd})
	}
	command := map[string]any{
		"executable": worker,
		"prefix":     []string{"--internal-check", "--socket", s.runner.Socket(), "--token", s.runner.Token()},
		"arguments":  "--repository <repositoryId> --cwd <absolute-directory> -- <command> [arguments...]",
		"workspaces": workspaces,
	}
	encoded, err := json.Marshal(command)
	if err != nil {
		return "", err
	}
	configured := []string{}
	for _, value := range s.entries {
		repository := object(object(value)["repository"])
		if text(repository["verificationMode"]) != "commands" {
			continue
		}
		for _, item := range array(repository["checks"]) {
			configured = append(configured, text(repository["id"])+": "+verification.CommandLine(object(item)))
		}
	}
	mandatory := ""
	if len(configured) > 0 {
		mandatory = "\nThese configured checks are mandatory; run each through the helper exactly as written, with the same command and arguments and no added flags: " + strings.Join(configured, "; ") + "."
	}
	rejected := ""
	if s.rejected != "" {
		rejected = "\nRelay could not use the previous verification of this work: " + strings.Join(strings.Fields(s.rejected), " ") + " Avoid that this time."
	}
	return "\n" + checkRules + mandatory + rejected + "\n" + string(encoded), nil
}

func (s *verificationSession) finish(result harness.RunResult, runErr error) ([]any, error) {
	closeErr := s.runner.Close()
	records := s.runner.Records()
	encoded, err := json.Marshal(records)
	if err != nil {
		return nil, errors.Join(runErr, closeErr, err)
	}
	var journal []any
	if err = json.Unmarshal(encoded, &journal); err != nil {
		return nil, errors.Join(runErr, closeErr, err)
	}
	if runErr != nil || closeErr != nil {
		return journal, errors.Join(runErr, closeErr)
	}
	if result.Guard.Before.Combined != s.fingerprint || result.Guard.After.Combined != s.fingerprint {
		if names, more := workspace.ChangedPaths(result.Guard.Before, result.Guard.After, 8); len(names) > 0 {
			list := strings.Join(names, ", ")
			if more > 0 {
				list += fmt.Sprintf(" and %d more", more)
			}
			return journal, fmt.Errorf("workspace changed during verification (%s); inspect the retained work. If these are build or cache files, add them to the repository's build and cache patterns", list)
		}
		return journal, errors.New("workspace changed during verification; inspect the retained work")
	}
	var handoff map[string]any
	if json.Unmarshal(result.Handoff, &handoff) != nil || handoff == nil {
		return journal, errors.New("verification did not return a structured handoff")
	}
	// The last run of each command counts. Their order is kept so that the same journal always
	// gives the same answer.
	latest, order := map[string]verification.CheckRecord{}, []string{}
	for _, record := range records {
		if record.Purpose == "diagnostic" {
			continue
		}
		key, err := json.Marshal([]any{record.RepositoryID, record.Cwd, record.Command, record.Args})
		if err != nil {
			return journal, err
		}
		if _, seen := latest[string(key)]; !seen {
			order = append(order, string(key))
		}
		latest[string(key)] = record
	}
	passed := text(handoff["verdict"]) == "complete"
	var failed, interrupted []verification.CheckRecord
	for _, key := range order {
		record := latest[key]
		if record.Status != "complete" || record.Code == nil {
			interrupted = append(interrupted, record)
		} else if *record.Code != 0 {
			failed = append(failed, record)
		}
	}
	// A check that failed is a result; one that was cut short is not. The result decides first.
	if passed && len(failed) > 0 {
		return journal, &verification.ValidationError{Code: "VERIFICATION_CHECK_FAILED", Message: failedChecksMessage(failed)}
	}
	for _, record := range interrupted {
		// A verifier that stopped a check and reports a blocker or changes is not passing anything,
		// so its report stands. Running out of time always goes to a person.
		if passed || record.FailureKind == "timeout" {
			return journal, &CheckInterruptedError{Kind: record.FailureKind, Message: interruptedCheckMessage(record)}
		}
	}
	if !passed {
		return journal, nil
	}
	if len(latest) == 0 {
		return journal, errors.New("verification needs a completed supervised check")
	}
	if err = verification.Validate(handoff, s.entries, true, map[string]any{"journal": journal, "sourceFingerprint": s.fingerprint}); err != nil {
		var failure *verification.ValidationError
		if errors.As(err, &failure) && failure.Code == "VERIFICATION_CHECK_FAILED" {
			// Every last run passed (checked above), so the report lists a run that a later one
			// replaced. The report is wrong, not the change: there is nothing to repair.
			err = &verification.ValidationError{Code: "VERIFICATION_REPORT_INVALID", Message: "The verification report lists a failed run, although the last run of every check passed. " + failure.Message}
		}
		return journal, err
	}
	return journal, nil
}

// checkLine is a check's command as typed, short enough for a sentence.
func checkLine(record verification.CheckRecord) string {
	args := make([]any, len(record.Args))
	for i, arg := range record.Args {
		args[i] = arg
	}
	line := strings.Join(strings.Fields(verification.CommandLine(map[string]any{"command": record.Command, "args": args})), " ")
	return "`" + strings.ReplaceAll(limitText(line, 300), "`", "'") + "`"
}

// failedChecksMessage names the checks that failed. The program alone ("env exited 1") says
// nothing when every check runs through the same wrapper.
func failedChecksMessage(failed []verification.CheckRecord) string {
	message := fmt.Sprintf("A supervised check failed: %s exited %d", checkLine(failed[0]), *failed[0].Code)
	if more := len(failed) - 1; more > 0 {
		message += fmt.Sprintf(" (and %d more %s failed)", more, plural(more, "check", "checks"))
	}
	return message + ". The verifier reported success, which Relay does not accept while a check it ran is failing."
}

func interruptedCheckMessage(record verification.CheckRecord) string {
	line := checkLine(record)
	switch record.FailureKind {
	case "timeout":
		return "The supervised check " + line + " ran out of time (" + record.Error + "). Raise the time limit in the task's settings if it needs longer, then resume."
	case "cancelled":
		return "The supervised check " + line + " was stopped before it finished, so it has no result."
	}
	return "The supervised check " + line + " did not complete: " + record.Error + "."
}

// retryableVerification reports a verification that ended without a usable answer about the work:
// a check was cut short, or the report does not match what ran. Running it again can settle that.
// A failed check, a check that ran out of time and a configured check that was skipped are not.
func retryableVerification(err error) bool {
	var interrupted *CheckInterruptedError
	if errors.As(err, &interrupted) {
		return interrupted.Kind == "cancelled" || interrupted.Kind == "execution"
	}
	var failure *verification.ValidationError
	return errors.As(err, &failure) && failure.Code == "VERIFICATION_REPORT_INVALID" && failure.Missing == nil
}

// scheduleVerificationRetry queues one fresh verification per repair round. Nothing carries over:
// the new run collects its own evidence and has to pass the same gate. It returns the event
// summary, or false when the round has had its retry or recovery is turned off.
func scheduleVerificationRetry(task map[string]any, reason string, limit int) (string, bool) {
	round := number(task["round"])
	if state := object(task["verificationRetry"]); limit < 1 || state != nil && number(state["round"]) == round {
		return "", false
	}
	task["verificationRetry"] = map[string]any{"round": float64(round), "reason": limitText(reason, 1000)}
	task["status"], task["error"] = "queued", nil
	return "Verification gave no usable result; running it once more. " + reason, true
}

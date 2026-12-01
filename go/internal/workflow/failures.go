package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/process"
	"relay.local/relay/internal/verification"
	"relay.local/relay/internal/workspace"
)

// Failures that cannot be repaired by more of the same work stop at a decision for a person.
// None of these advance the task: each leaves it blocked until someone chooses, and choosing to
// waive or accept is recorded as an approval of its own.

var stageLabels = map[string]string{"triage": "Triage", "investigate": "Investigation", "plan": "Planning", "implement": "Implementation", "verify": "Verification", "review": "Review"}

func latestAttemptID(task map[string]any, fallback string) string {
	attempts := array(task["attempts"])
	if len(attempts) > 0 {
		if id := text(object(attempts[len(attempts)-1])["id"]); id != "" {
			return id
		}
	}
	return fallback
}

// repairLimitDecision is the decision once repair rounds run out. A failed verification check
// may be the environment's rather than the change's, so the waiver is offered there.
func repairLimitDecision(task map[string]any, reason string, rounds int) map[string]any {
	stage := text(task["stage"])
	label := stageLabels[stage]
	if label == "" {
		label = "This stage"
	}
	summary := fmt.Sprintf("%s still fails after %d repair %s.", label, rounds, plural(rounds, "round", "rounds"))
	required := []any{"Try again starts a fresh diagnosis and allows one more repair round.", "Revise approach returns to planning.", "Pause keeps the work as it is."}
	if stage == "verify" {
		summary = fmt.Sprintf("Verification still fails after %d repair %s. If the failing check is not caused by this change (it fails on the mainline too, a local service is missing), you can waive it.", rounds, plural(rounds, "round", "rounds"))
		required = append([]any{"Waive as environmental sends the work to independent review with your reason recorded; say why in the direction box."}, required...)
	}
	return map[string]any{"id": latestAttemptID(task, fmt.Sprintf("%s:%d:repair-limit", stage, number(task["round"]))), "kind": "repair_limit", "stage": stage, "summary": summary, "explanation": reason, "evidence": []any{}, "required": required, "options": []any{}, "waiver": stage == "verify", "resolved": false}
}

func number(value any) int {
	n, _ := value.(float64)
	return int(n)
}

// configuredCheckDecision explains a configured command that verification did not run, and
// names the closest command it did run so a person can accept it as equivalent or make it the
// configured check. Relay never treats the two as the same on its own.
func configuredCheckDecision(task map[string]any, attemptID string, failure *verification.ValidationError) (string, map[string]any) {
	missing := verification.CommandLine(failure.Missing)
	message := "Verification did not run the configured check `" + missing + "`."
	decision := map[string]any{"id": attemptID, "kind": "configured_check", "stage": task["stage"], "explanation": "Configured checks are mandatory for this repository, and each must run exactly as configured.", "evidence": []any{}, "options": []any{}, "waiver": false, "resolved": false, "repositoryId": failure.RepositoryID, "missing": failure.Missing}
	required := []any{"Try again starts a fresh diagnosis; the verifier is told to run the configured check exactly."}
	if failure.Closest != nil {
		closest := verification.CommandLine(failure.Closest)
		message += " The closest command it ran was `" + closest + "`, which passed."
		decision["closest"] = failure.Closest
		required = append([]any{"Accept this equivalent command records that `" + closest + "` stands in for `" + missing + "` for this result, and sends the work to review.", "Update the configured check makes `" + closest + "` the repository's configured check and sends the work to review."}, required...)
	}
	decision["summary"], decision["required"] = message, required
	return message, decision
}

// baseCheck is a configured check that failed in a task's workspace and was run again on the
// commit the task started from.
type baseCheck struct {
	RepositoryID, Command, Commit string
	Args                          []string
	Code                          int
	Output                        string
}

func (b *baseCheck) commandLine() string {
	args := make([]any, len(b.Args))
	for i, arg := range b.Args {
		args[i] = arg
	}
	return verification.CommandLine(map[string]any{"command": b.Command, "args": args})
}

// baseFailureDecision offers the waiver straight away: the check fails without this change too,
// so repair rounds on the change cannot make it pass.
func baseFailureDecision(task map[string]any, attemptID string, base *baseCheck) (string, map[string]any) {
	commit := base.Commit
	if len(commit) > 12 {
		commit = commit[:12]
	}
	summary := fmt.Sprintf("The configured check `%s` also fails on the base commit %s (exit %d), so the failure is probably not caused by this change.", base.commandLine(), commit, base.Code)
	evidence := []any{}
	if output := strings.TrimSpace(base.Output); output != "" {
		evidence = append(evidence, "Output on the base commit:\n"+output)
	}
	note := fmt.Sprintf("`%s` fails on the base commit %s too (exit %d).", base.commandLine(), commit, base.Code)
	return summary, map[string]any{"id": attemptID, "kind": "base_failure", "stage": task["stage"], "summary": summary, "explanation": "Relay ran the failing configured check again in a separate checkout of the commit this task started from. No repair round has been used.", "evidence": evidence, "required": []any{"Waive as environmental sends the work to independent review with your reason recorded.", "Try again starts a fresh diagnosis, which may still repair the change.", "Revise approach returns to planning."}, "options": []any{}, "waiver": true, "suggestedNote": note, "repositoryId": base.RepositoryID, "resolved": false}
}

// providerRetryDelay is how long to wait before retrying a provider failure: what the provider
// asked for, or an exponential backoff from 15 seconds, at most five minutes.
var providerRetryDelay = func(attempt int, hint time.Duration) time.Duration {
	delay := 15 * time.Second << attempt
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	if hint > delay {
		delay = hint
	}
	if delay > 10*time.Minute {
		delay = 10 * time.Minute
	}
	return delay
}

// retryableProvider reports a provider or transport failure that a fresh attempt may pass:
// only an agent that ran and failed that way, never a workspace change or a cancellation.
func retryableProvider(err error) (*harness.AgentError, bool) {
	var agent *harness.AgentError
	if !errors.As(err, &agent) || !agent.Transient {
		return nil, false
	}
	if errors.Is(err, workspace.ErrReadOnlyChanged) || errors.Is(err, workspace.ErrOtherWorkspaceChanged) || errors.Is(err, context.Canceled) || errors.Is(err, process.ErrCancelled) {
		return nil, false
	}
	return agent, true
}

// scheduleProviderRetry queues the same stage again after a provider failure, up to the task's
// recovery attempts. It returns the event summary, or "" when the limit is reached.
func scheduleProviderRetry(task map[string]any, stage string, cursor int, failure *harness.AgentError, limit int, now time.Time) (string, bool) {
	key := fmt.Sprintf("%s:%d:%d", stage, cursor, number(task["round"]))
	state := object(task["providerRetry"])
	attempts := 0
	if text(state["key"]) == key {
		attempts = number(state["attempts"])
	}
	if attempts >= limit {
		return fmt.Sprintf("%s (Relay retried %d %s; the provider is still failing.)", strings.TrimSpace(failure.Message), attempts, plural(attempts, "time", "times")), false
	}
	delay := providerRetryDelay(attempts, failure.RetryAfter)
	task["providerRetry"] = map[string]any{"key": key, "attempts": attempts + 1, "retryAt": timestamp(now.Add(delay)), "reason": limitText(failure.Message, 600)}
	task["status"], task["error"] = "queued", nil
	return fmt.Sprintf("The %s provider failed (%s); retrying in %s (attempt %d of %d).", failure.Provider, limitText(failure.Message, 300), delay.Round(time.Second), attempts+1, limit), true
}

func limitText(value string, max int) string {
	value = strings.TrimSpace(value)
	if runes := []rune(value); len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return value
}

// waitForProviderRetry holds a queued retry until its backoff has passed.
func waitForProviderRetry(ctx context.Context, task map[string]any) error {
	at, err := time.Parse("2006-01-02T15:04:05.000Z", text(object(task["providerRetry"])["retryAt"]))
	if err != nil {
		return nil
	}
	delay := time.Until(at)
	if delay <= 0 {
		return nil
	}
	if delay > 10*time.Minute {
		delay = 10 * time.Minute
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

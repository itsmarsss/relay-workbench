package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
)

// Redirect stops the agent that is running, waits until it has really stopped, and queues the stage
// again with a person's direction. The direction is saved in the same write that queues the stage,
// so an error always means it was not saved and nothing was started.
//
// It only ever resumes a paused or failed run. A run that finished before it could be stopped keeps
// its result: at an approval gate the decision still waits for the person.
func (c *Coordinator) Redirect(id string, body map[string]any) (map[string]any, error) {
	if err := fields(body, "message", "standing"); err != nil {
		return nil, err
	}
	standing, valid := body["standing"].(bool)
	if _, present := body["standing"]; present && !valid {
		return nil, errors.New("standing must be true or false")
	}
	messageID, err := stageUUID()
	if err != nil {
		return nil, err
	}
	add := func(value map[string]any) error {
		return direction.Append(value, messageID, text(body["message"]), direction.Next, standing, time.Now())
	}
	attemptID, err := c.stopRunning(id, text(body["taskRevision"]), add)
	if err != nil {
		return nil, err
	}
	// Pausing frees the task, so a pull request check may have started on it since.
	c.yieldMonitor(id)
	result, err := c.enqueueWith(id, true, false, func(value map[string]any) error {
		if err := stoppedForRedirect(value); err != nil {
			return err
		}
		return add(value)
	})
	if err != nil {
		return nil, fmt.Errorf("the run ended, but the stage was not started again: %w. Your direction was not saved", err)
	}
	summary := "Stopped the run and started the stage again with new direction."
	if attemptCompleted(result, attemptID) {
		summary = "The run finished before it could be stopped. Its result is kept and the next run gets the new direction."
	}
	_, _ = c.store.Event(id, mustJSON(map[string]any{"type": "redirect", "source": "user", "stage": result["stage"], "summary": summary}))
	return result, nil
}

// stopRunning stops the task's running stage and returns its attempt. It refuses before stopping
// anything when no agent is running, something else holds the task, or check rejects the change.
func (c *Coordinator) stopRunning(id, revision string, check func(map[string]any) error) (string, error) {
	c.mu.Lock()
	locked := true
	defer func() {
		if locked {
			c.mu.Unlock()
		}
	}()
	raw, err := c.store.Get(id)
	if err != nil {
		return "", err
	}
	if revision != "" && revision != store.TaskRevision(raw) {
		return "", store.ErrTaskChanged
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", errors.New("invalid stored task")
	}
	job := c.jobs[id]
	if job != nil && job.kind != "" || value["status"] == "manual" {
		return "", c.activeErrorLocked(id, value)
	}
	if job == nil || value["status"] != "running" {
		return "", errors.New("no agent is running on this task, so there is nothing to redirect; send the direction and the next run gets it")
	}
	if err = check(value); err != nil {
		return "", err
	}
	attempts := array(value["attempts"])
	attemptID := ""
	if len(attempts) > 0 {
		attemptID = text(object(attempts[len(attempts)-1])["id"])
	}
	locked = false
	c.stopLocked(job)
	return attemptID, nil
}

// stoppedForRedirect allows only a run that stopped short. Everything else has moved on without
// the redirect: to a decision that is the person's, or into their own hands.
func stoppedForRedirect(value map[string]any) error {
	switch value["status"] {
	case "paused", "blocked":
		return nil
	case "awaiting_plan":
		return errors.New("it finished first and its plan is waiting for your decision; approve it or ask for a new plan")
	case "awaiting_final":
		return errors.New("it finished first and its result is waiting for your decision; accept it or request changes")
	case "completed":
		return errors.New("it finished first and the task is complete")
	}
	return errors.New("the task is " + text(value["status"]) + " now")
}

func attemptCompleted(value map[string]any, attemptID string) bool {
	for _, item := range array(value["attempts"]) {
		if attempt := object(item); text(attempt["id"]) == attemptID {
			return attempt["status"] == "complete"
		}
	}
	return false
}

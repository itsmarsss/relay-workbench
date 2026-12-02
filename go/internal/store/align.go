package store

import (
	"bytes"
	"encoding/json"
)

// repositoryFields are the per-repository fields a task keeps on each entry of `repositories`.
// A task with one repository also keeps them at its top level, and the workflow writes them
// there; the entry must say the same, since readers that walk `repositories` read it.
var repositoryFields = []string{
	"acceptedFingerprint", "baseCommit", "branch", "branchUpdate", "delivery", "feedback",
	"feedbackAutomation", "feedbackHandled", "publication", "publicationMonitor", "publishPlan",
	"pullRequestLink", "pushUpdate", "pushedFingerprint", "remoteBranch", "setupCompleted",
	"setupFailed", "setupRunning", "updatedSinceVerification", "workspace", "workspaceCleanup",
	"workspaceDraft", "workspaceHead", "workspaceRoot",
}

// alignSingleRepository copies a single-repository task's top-level repository fields onto its
// one `repositories` entry, so the two copies never disagree. Other tasks are returned as given.
func alignSingleRepository(task json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(task, &fields) != nil || fields == nil {
		return task
	}
	var entries []map[string]json.RawMessage
	if raw, ok := fields["repositories"]; !ok || json.Unmarshal(raw, &entries) != nil || len(entries) != 1 || entries[0] == nil {
		return task
	}
	entry, changed := entries[0], false
	for _, key := range repositoryFields {
		top, atTop := fields[key]
		current, inEntry := entry[key]
		switch {
		case atTop && (!inEntry || !bytes.Equal(top, current)):
			entry[key], changed = top, true
		case !atTop && inEntry:
			delete(entry, key)
			changed = true
		}
	}
	if !changed {
		return task
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		return task
	}
	fields["repositories"] = encoded
	aligned, err := json.Marshal(fields)
	if err != nil {
		return task
	}
	return aligned
}

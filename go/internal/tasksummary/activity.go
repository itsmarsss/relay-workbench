package tasksummary

import "time"

const stampFormat = "2006-01-02T15:04:05.000Z"

// ActivityAt is when something last happened on a task that a person would call activity: a run
// started or ended, someone decided or said something, work was published. updatedAt is the time of
// the last write of any kind, and checking a pull request writes too. The time comes from the
// record itself, so tasks stored before this existed get a true one; touchedAt covers a person's
// edits and stops, which leave no other time behind.
func ActivityAt(task map[string]any) string {
	switch stringValue(task["status"]) {
	case "queued", "running":
		// Pull requests are not checked while something works on the task, so every write is activity.
		return stringValue(task["updatedAt"])
	}
	var latest time.Time
	note := func(values ...any) {
		for _, value := range values {
			if at, err := time.Parse(time.RFC3339Nano, stringValue(value)); err == nil && at.After(latest) {
				latest = at
			}
		}
	}
	note(task["createdAt"], task["touchedAt"])
	for _, key := range []string{"approvals", "messages", "reviewComments"} {
		for _, value := range array(task[key]) {
			note(object(value)["at"])
		}
	}
	for _, key := range []string{"statusOverride", "interruption", "fork", "checkpointRestore"} {
		note(object(task[key])["at"])
	}
	for _, key := range []string{"attempts", "deliveryRuns"} {
		for _, value := range array(task[key]) {
			if run := object(value); stringValue(run["stage"]) != "monitor" {
				note(run["startedAt"], run["finishedAt"])
			}
		}
	}
	entries := append([]any{task}, array(task["repositories"])...)
	for _, value := range entries {
		entry := object(value)
		for _, key := range []string{"delivery", "branchUpdate", "pushUpdate"} {
			note(object(entry[key])["startedAt"], object(entry[key])["finishedAt"])
		}
		note(object(entry["pullRequestLink"])["linkedAt"])
	}
	if latest.IsZero() {
		return stringValue(task["updatedAt"])
	}
	return latest.UTC().Format(stampFormat)
}

//go:build darwin || linux

package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"relay.local/relay/internal/task"
)

// An agent's tests once set up Git with the task's own Git directory and a temporary folder. That
// folder went away, and every task in the repository failed with errors that named neither.
func TestChangedGitSettingsStopTheTaskAndExplainTheOthers(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "once")
	script := `cat >/dev/null
if [ ! -e '` + marker + `' ]; then
  : > '` + marker + `'
  copy=$(mktemp -d)
  GIT_DIR=$(git rev-parse --absolute-git-dir) GIT_WORK_TREE=$copy git init -q
  rm -rf "$copy"
fi
printf '%s\n' '` + stageFinal() + `'`
	c, db, id, source := coordinatorFixture(t, script)
	second, err := task.ConfigurationService{Store: db}.CreateTask(map[string]any{"title": "Another", "repositoryId": "repo", "routing": map[string]any{"investigate": "codex", "plan": "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	other := text(second["id"])
	if source, err = filepath.EvalSymlinks(source); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(source, ".git", "config")

	if _, err = c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	value := coordinatorTask(t, db, id)
	message := text(value["error"])
	command := "git config --file '" + config + "' --unset-all core.worktree"
	if value["status"] != "blocked" || value["stage"] != "investigate" || !strings.Contains(message, "core.worktree in "+config+" changed from not set to ") || !strings.HasSuffix(message, command) {
		t.Fatalf("the change was not explained: %v %v %q", value["status"], value["stage"], message)
	}
	if attempts := array(value["attempts"]); len(attempts) != 1 || object(attempts[0])["error"] != message {
		t.Fatalf("the run does not carry the cause, or another one started: %#v", attempts)
	}
	broken, err := os.ReadFile(config)
	if err != nil || !strings.Contains(string(broken), "worktree = ") {
		t.Fatalf("the settings were not broken: %s %v", broken, err)
	}

	if _, err = c.Start(other); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, other)
	value = coordinatorTask(t, db, other)
	message = text(value["error"])
	if value["status"] != "blocked" || !strings.Contains(message, "a folder that does not exist") || !strings.HasSuffix(message, command) || strings.Contains(message, "lstat") {
		t.Fatalf("another task got no clear cause: %v %q", value["status"], message)
	}
	if after, _ := os.ReadFile(config); string(after) != string(broken) {
		t.Fatalf("Relay edited the settings: %s", after)
	}

	if out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	for _, blocked := range []string{id, other} {
		if _, err = c.Resume(blocked); err != nil {
			t.Fatal(err)
		}
		waitCoordinator(t, c, blocked)
		if value = coordinatorTask(t, db, blocked); value["status"] != "awaiting_plan" {
			t.Fatalf("the task did not go on after the repair: %v %v", value["status"], value["error"])
		}
	}
}

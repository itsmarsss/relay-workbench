package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"relay.local/relay/internal/harness"
	"relay.local/relay/internal/process"
)

// failedConfiguredCheck is the first configured check (repository settings, not one the verifier
// chose) that failed in a verification journal, with the workspace it ran in.
func failedConfiguredCheck(task map[string]any, entries []stageWorkspace, journal []any) (stageWorkspace, map[string]any, bool) {
	profiles := array(task["repositories"])
	if len(profiles) <= 1 {
		profiles = []any{task}
	}
	for _, value := range journal {
		record := object(value)
		code, ok := record["code"].(float64)
		if record == nil || text(record["status"]) != "complete" || text(record["purpose"]) == "diagnostic" || !ok || code == 0 {
			continue
		}
		for _, profile := range profiles {
			repository := object(object(profile)["repository"])
			if text(repository["id"]) != text(record["repositoryId"]) {
				continue
			}
			for _, item := range array(repository["checks"]) {
				configured := object(item)
				args := array(configured["args"])
				if args == nil {
					args = []any{}
				}
				recorded := array(record["args"])
				if recorded == nil {
					recorded = []any{}
				}
				if text(configured["command"]) != text(record["command"]) || !reflect.DeepEqual(args, recorded) {
					continue
				}
				for _, entry := range entries {
					if entry.id == text(record["repositoryId"]) && entry.baseCommit != "" {
						return entry, record, true
					}
				}
			}
		}
	}
	return stageWorkspace{}, nil, false
}

// checkOnBase runs a failed configured check again on the commit the task started from, in a
// separate detached checkout that is removed afterwards. The task's own workspace, and any
// uncommitted work in it, is not touched. It returns nil when the check passes on the base or
// the comparison could not be made (setup failed there, say): only a clear failure on the base
// is evidence that the change did not cause it.
func checkOnBase(ctx context.Context, task map[string]any, entries []stageWorkspace, journal []any, options StageOptions, event harness.EventSink) *baseCheck {
	entry, record, found := failedConfiguredCheck(task, entries, journal)
	if !found {
		return nil
	}
	args := []string{}
	for _, value := range array(record["args"]) {
		args = append(args, text(value))
	}
	root, err := filepath.EvalSymlinks(entry.root)
	if err != nil {
		return nil
	}
	cwd, err := filepath.EvalSymlinks(text(record["cwd"]))
	if err != nil {
		return nil
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || filepath.IsAbs(relative) {
		return nil
	}
	result := &baseCheck{RepositoryID: entry.id, Command: text(record["command"]), Args: args, Commit: entry.baseCommit}
	_ = event(ctx, map[string]any{"type": "recovery", "source": "relay", "repositoryId": entry.id, "summary": fmt.Sprintf("Checking whether `%s` also fails on the base commit %s before repairing.", result.commandLine(), shortCommit(entry.baseCommit))})
	parent, err := os.MkdirTemp("", "relay-base-check-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(parent)
	checkout := filepath.Join(parent, "checkout")
	git := func(args ...string) (process.Result, error) {
		return process.Run(ctx, process.Options{WorkerExecutable: options.WorkerExecutable, WorkerArgs: options.WorkerArgs, Command: "git", Args: append([]string{"-C", root}, args...), Directory: root, Environment: options.Environment, Timeout: options.Timeout, MaxOutputBytes: 1024 * 1024})
	}
	locked := func(ctx context.Context, operation string, fn func(context.Context) error) error {
		if options.GitLock == nil {
			return fn(ctx)
		}
		return options.GitLock(ctx, operation, fn)
	}
	if err := locked(ctx, "adding a base-commit check worktree", func(context.Context) error {
		added, err := git("worktree", "add", "--quiet", "--detach", checkout, entry.baseCommit)
		if err == nil && added.ExitCode != 0 {
			err = errors.New("git worktree add failed")
		}
		return err
	}); err != nil {
		return nil
	}
	defer func() {
		// The checkout holds nothing of the task's; remove it and its worktree record.
		_ = locked(context.Background(), "removing a base-commit check worktree", func(ctx context.Context) error {
			_, err := process.Run(ctx, process.Options{WorkerExecutable: options.WorkerExecutable, WorkerArgs: options.WorkerArgs, Command: "git", Args: []string{"-C", root, "worktree", "remove", "--force", checkout}, Directory: root, Environment: options.Environment, Timeout: options.Timeout, MaxOutputBytes: 1024 * 1024})
			return err
		})
	}()
	directory := filepath.Join(checkout, relative)
	environment := map[string]string{}
	for key, value := range options.Environment {
		environment[key] = value
	}
	dirs, _ := json.Marshal(map[string]string{entry.id: filepath.Join(checkout, profileCwd(entry))})
	environment["RELAY_WORKSPACES_JSON"] = string(dirs)
	run := func(command string, args []string, dir string) (process.Result, error) {
		executable, found := movedCommand(command)
		if !found {
			return process.Result{}, errors.New("command not found")
		}
		return process.Run(ctx, process.Options{WorkerExecutable: options.WorkerExecutable, WorkerArgs: options.WorkerArgs, Command: executable, Args: args, Directory: dir, Environment: environment, Timeout: options.Timeout, MaxOutputBytes: 4 * 1024 * 1024})
	}
	// The base checkout needs the repository's setup (installed dependencies) to be comparable.
	for _, item := range array(repositoryProfile(task, entry.id)["setup"]) {
		command := object(item)
		setupArgs, valid := stringsFromArray(command["args"])
		if !valid {
			return nil
		}
		setupDir := filepath.Join(checkout, profileCwd(entry))
		if outcome, err := run(text(command["command"]), setupArgs, setupDir); err != nil || outcome.ExitCode != 0 {
			_ = event(ctx, map[string]any{"type": "recovery", "source": "relay", "repositoryId": entry.id, "summary": "Could not prepare the base commit for comparison; repairing as usual."})
			return nil
		}
	}
	outcome, err := run(result.Command, args, directory)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	if outcome.ExitCode == 0 {
		_ = event(ctx, map[string]any{"type": "recovery", "source": "relay", "repositoryId": entry.id, "summary": fmt.Sprintf("`%s` passes on the base commit, so the change is repaired.", result.commandLine())})
		return nil
	}
	result.Code = outcome.ExitCode
	result.Output = lastLines(outcome.Stdout+"\n"+outcome.Stderr, 20, 4000)
	return result
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func repositoryProfile(task map[string]any, id string) map[string]any {
	entries := array(task["repositories"])
	if len(entries) <= 1 {
		entries = []any{task}
	}
	for _, value := range entries {
		if repository := object(object(value)["repository"]); text(repository["id"]) == id {
			return repository
		}
	}
	return nil
}

// profileCwd is the repository's working subdirectory relative to its root.
func profileCwd(entry stageWorkspace) string {
	root, rootErr := filepath.EvalSymlinks(entry.root)
	cwd, cwdErr := filepath.EvalSymlinks(entry.cwd)
	if rootErr != nil || cwdErr != nil {
		return "."
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "."
	}
	return relative
}

// lastLines keeps the end of command output: at most lines lines and max bytes.
func lastLines(output string, lines, max int) string {
	output = strings.TrimRight(output, "\n\r\t ")
	parts := strings.Split(output, "\n")
	kept := []string{}
	for i := len(parts) - 1; i >= 0 && len(kept) < lines; i-- {
		if strings.TrimSpace(parts[i]) == "" && len(kept) == 0 {
			continue
		}
		kept = append([]string{parts[i]}, kept...)
	}
	result := strings.Join(kept, "\n")
	if len(result) > max {
		result = "…" + result[len(result)-max:]
	}
	return strings.TrimSpace(result)
}

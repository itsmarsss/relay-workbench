package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"relay.local/relay/internal/process"
)

// Every checkout of a repository shares one Git config file. A copy of a task checkout keeps its
// .git pointer, so a test suite that sets up a repository inside the copy writes to that file, and
// Git then fails in checkouts that have nothing to do with the task. Relay reads the settings that
// can do this, says what changed and how to undo it, and never edits them itself.

// guardedSettings decide where Git works and which programs it runs.
var guardedSettings = []string{"core.worktree", "core.bare", "core.hooksPath", "core.fsmonitor", "core.sshCommand"}

// GitSettings are the guarded settings of each shared config file: by file, then by name.
type GitSettings map[string]map[string]string

// GitSettingsError is a shared Git setting that breaks a repository, or that changed while an
// agent worked. Its message ends with the command that undoes it, for the person to run.
type GitSettingsError struct{ problem, command string }

func (e *GitSettingsError) Error() string {
	return e.problem + " Relay does not change Git settings itself. To undo this, run the following in a terminal, then resume the task: " + e.command
}

// GitSettings reads the guarded settings that the workspaces' repositories share.
func (r Runner) GitSettings(ctx context.Context, entries []Workspace) (GitSettings, error) {
	settings := GitSettings{}
	for _, entry := range entries {
		_, common, err := sharedGitDirectory(entry.Root)
		if err != nil {
			return nil, err
		}
		file := filepath.Join(common, "config")
		if settings[file] != nil {
			continue
		}
		if settings[file], err = r.readGitSettings(ctx, file); err != nil {
			return nil, err
		}
	}
	return settings, nil
}

// sharedGitDirectory finds a checkout's own Git directory and the one all checkouts share, without
// running Git, which may be what is broken.
func sharedGitDirectory(root string) (own, common string, err error) {
	if own, err = gitDirectory(root); err != nil {
		return "", "", err
	}
	if own, err = filepath.EvalSymlinks(own); err != nil {
		return "", "", err
	}
	common = own
	if content, err := os.ReadFile(filepath.Join(own, "commondir")); err == nil {
		common = strings.TrimSpace(string(content))
		if !filepath.IsAbs(common) {
			common = filepath.Join(own, common)
		}
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	common, err = filepath.EvalSymlinks(common)
	return own, common, err
}

func (r Runner) readGitSettings(ctx context.Context, file string) (map[string]string, error) {
	directory := filepath.Dir(file)
	result, err := process.Run(ctx, process.Options{WorkerExecutable: r.WorkerExecutable, WorkerArgs: r.WorkerArgs, Command: "git", Args: []string{"-C", directory, "config", "--file", file, "--null", "--list"}, Directory: directory, Environment: r.Environment, Timeout: 2 * time.Minute, MaxOutputBytes: 8 * 1024 * 1024})
	if err != nil {
		return nil, fmt.Errorf("could not read the Git settings in %s: %w", file, err)
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("could not read the Git settings in %s: %s", file, strings.TrimSpace(result.Stderr))
	}
	values := map[string]string{}
	for _, record := range strings.Split(result.Stdout, "\x00") {
		// A name without a value means true.
		name, value, assigned := strings.Cut(record, "\n")
		if !assigned {
			value = "true"
		}
		for _, guarded := range guardedSettings {
			if strings.EqualFold(name, guarded) {
				values[guarded] = value
			}
		}
	}
	if values["core.bare"] == "false" {
		// Git writes this default when it sets a repository up again; it means the same as unset.
		delete(values, "core.bare")
	}
	return values, nil
}

// Changed reports the settings that differ in after, or nil.
func (before GitSettings) Changed(after GitSettings) error {
	changes, commands := []string{}, []string{}
	files := make([]string, 0, len(before))
	for file := range before {
		files = append(files, file)
	}
	sort.Strings(files)
	for _, file := range files {
		for _, name := range guardedSettings {
			old, had := before[file][name]
			value, has := after[file][name]
			if had == has && old == value {
				continue
			}
			changes = append(changes, fmt.Sprintf("%s in %s changed from %s to %s", name, file, shownSetting(old, had), shownSetting(value, has)))
			commands = append(commands, restoreSetting(file, name, old, had))
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return &GitSettingsError{"Git settings that every checkout of this repository shares changed while the agent worked: " + strings.Join(changes, "; ") + ". If you made this change on purpose, just resume.", strings.Join(commands, " && ")}
}

func shownSetting(value string, set bool) string {
	if !set {
		return "not set"
	}
	return strconv.Quote(value)
}

func restoreSetting(file, name, value string, set bool) string {
	command := "git config --file " + shellQuote(file)
	if !set && name == "core.bare" {
		value, set = "false", true
	}
	if !set {
		return command + " --unset-all " + name
	}
	return command + " --replace-all " + name + " " + shellQuote(value)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// explain replaces a failure of Git in dir with its cause when that is a shared setting which
// points Git away from the checkout. Any other failure is returned as it is.
func (r Runner) explain(ctx context.Context, dir string, failure error) error {
	if failure == nil || ctx.Err() != nil {
		return failure
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return failure
	}
	for {
		if _, err = os.Lstat(filepath.Join(root, ".git")); err == nil {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			return failure
		}
		root = parent
	}
	own, common, err := sharedGitDirectory(root)
	// Linked worktrees ignore both settings, so they are not why Git failed there.
	if err != nil || own != common {
		return failure
	}
	file := filepath.Join(common, "config")
	settings, err := r.readGitSettings(ctx, file)
	if err != nil {
		return failure
	}
	problem := func(name, reason string) error {
		return &GitSettingsError{fmt.Sprintf("Git does not work in %s because of a setting in %s: %s is %s, %s. This happens when Git runs in a copy of a checkout.", root, file, name, strconv.Quote(settings[name]), reason), restoreSetting(file, name, "", false)}
	}
	if target := settings["core.worktree"]; target != "" {
		if !filepath.IsAbs(target) {
			target = filepath.Join(common, target)
		}
		if target, err = filepath.EvalSymlinks(target); err != nil {
			return problem("core.worktree", "a folder that does not exist")
		}
		// A submodule names its own folder here, which is right.
		if targetOwn, _, err := sharedGitDirectory(target); (err != nil || targetOwn != common) && !within(target, root) {
			return problem("core.worktree", "which is not this repository's folder")
		}
	}
	// A repository that is bare on purpose has no index of its own.
	if _, err = os.Stat(filepath.Join(common, "index")); err == nil && settings["core.bare"] != "" {
		return problem("core.bare", "so Git treats this checkout as having no files")
	}
	return failure
}

// detachCopies makes a new checkout's .git pointer relative. Git accepts either form, but in a
// copy of the folder somewhere else the relative one usually leads nowhere: Git then refuses to
// run there instead of changing the person's repository. A pointer it cannot safely rewrite stays.
func detachCopies(root string) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return
	}
	pointer := filepath.Join(root, ".git")
	content, err := os.ReadFile(pointer)
	if err != nil {
		return
	}
	target, found := strings.CutPrefix(strings.TrimSpace(string(content)), "gitdir: ")
	if !found || !filepath.IsAbs(target) {
		return
	}
	if target, err = filepath.EvalSymlinks(target); err != nil {
		return
	}
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return
	}
	// Written next to the checkout, so that the rename is atomic and leaves nothing inside it.
	temporary := root + ".git-pointer"
	if err = os.WriteFile(temporary, []byte("gitdir: "+filepath.ToSlash(relative)+"\n"), 0644); err != nil {
		_ = os.Remove(temporary)
		return
	}
	if err = os.Rename(temporary, pointer); err != nil {
		_ = os.Remove(temporary)
	}
}

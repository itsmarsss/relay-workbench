package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shell runs a script the way an agent or a person would, and returns its output.
func shell(t *testing.T, dir, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file", "GIT_AUTHOR_NAME=F", "GIT_AUTHOR_EMAIL=f@example.invalid", "GIT_COMMITTER_NAME=F", "GIT_COMMITTER_EMAIL=f@example.invalid")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustShell(t *testing.T, dir, script string) string {
	t.Helper()
	out, err := shell(t, dir, script)
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return out
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// setUpInCopy is what broke a repository: a test suite that sets up Git in a plain copy of a
// linked worktree, with the Git directory it found there.
const setUpInCopy = `GIT_DIR=$(git rev-parse --absolute-git-dir) && export GIT_DIR && GIT_WORK_TREE="$PWD" git init -q && git add .`

func undoCommand(t *testing.T, err error) string {
	t.Helper()
	var settings *GitSettingsError
	if !errors.As(err, &settings) {
		t.Fatalf("not explained by a Git setting: %v", err)
	}
	return settings.command
}

func TestGitSetUpInACopyIsNamedAndExplained(t *testing.T) {
	ctx, r := context.Background(), runner(t)
	root, err := filepath.EvalSymlinks(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	parent := realTempDir(t)
	tree, dir := filepath.Join(parent, "task"), filepath.Join(parent, "copy")
	gitFixture(t, root, "worktree", "add", "-q", "-b", "task", tree)
	entries := []Workspace{{RepositoryID: "one", Root: tree}}
	before, err := r.GitSettings(ctx, entries)
	if err != nil {
		t.Fatal(err)
	}
	mustShell(t, parent, "cp -R task copy && cd copy && "+setUpInCopy)
	after, err := r.GitSettings(ctx, entries)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, ".git", "config")
	changed := before.Changed(after)
	if changed == nil || !strings.Contains(changed.Error(), "core.worktree in "+file+` changed from not set to "`+dir+`"`) {
		t.Fatalf("change not named: %v", changed)
	}
	want := "git config --file '" + file + "' --unset-all core.worktree"
	if undoCommand(t, changed) != want || !strings.HasSuffix(changed.Error(), want) {
		t.Fatalf("no command to undo it: %v", changed)
	}
	// Git reads the wrong folder while the copy exists and fails once it is gone. Both name the
	// setting, and the linked worktree, which ignores it, still works.
	for _, reason := range []string{"which is not this repository's folder", "a folder that does not exist"} {
		_, inspectErr := r.Inspect(ctx, Profile{Path: root})
		if undoCommand(t, inspectErr) != want || !strings.Contains(inspectErr.Error(), reason) || !strings.Contains(inspectErr.Error(), dir) {
			t.Fatalf("not explained: %v", inspectErr)
		}
		if _, err = r.Snapshot(ctx, entries); err != nil {
			t.Fatal(err)
		}
		if err = os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	for name, run := range map[string]func() error{
		"fingerprint": func() error {
			_, err := r.Snapshot(ctx, []Workspace{{RepositoryID: "one", Root: root}})
			return err
		},
		"command": func() error { _, err := r.RunGit(ctx, root, []string{"status"}, nil, nil); return err },
		"step":    func() error { _, err := r.step(ctx, root, "status"); return err },
		"input":   func() error { _, err := r.stepInput(ctx, root, nil, "status"); return err },
	} {
		if err := run(); undoCommand(t, err) != want {
			t.Fatalf("%s: %v", name, err)
		}
	}
	mustShell(t, root, want)
	if _, err = r.Inspect(ctx, Profile{Path: root}); err != nil {
		t.Fatalf("the command did not repair the repository: %v", err)
	}
	// With the settings in order, a failure keeps its own explanation.
	var settings *GitSettingsError
	if _, err = r.RunGit(ctx, root, []string{"rev-parse", "missing"}, nil, nil); err == nil || errors.As(err, &settings) {
		t.Fatalf("an ordinary failure was blamed on the settings: %v", err)
	}
}

func TestChangedGitSettingsCanBePutBack(t *testing.T) {
	ctx, r, root := context.Background(), runner(t), fixture(t)
	entries := []Workspace{{RepositoryID: "one", Root: root}}
	read := func() GitSettings {
		t.Helper()
		settings, err := r.GitSettings(ctx, entries)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	gitFixture(t, root, "config", "core.hooksPath", "it's here")
	before := read()
	// Settings of no concern, and Git writing out a default, are not changes.
	gitFixture(t, root, "config", "user.name", "Someone")
	gitFixture(t, root, "config", "--unset", "core.bare")
	if err := before.Changed(read()); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, root, "config", "core.hooksPath", "/elsewhere")
	gitFixture(t, root, "config", "core.bare", "true")
	changed := before.Changed(read())
	if changed == nil || !strings.Contains(changed.Error(), `changed from "it's here" to "/elsewhere"`) || !strings.Contains(changed.Error(), "core.bare in ") {
		t.Fatalf("changes not named: %v", changed)
	}
	if _, err := r.Inspect(ctx, Profile{Path: root}); !strings.Contains(undoCommand(t, err), "core.bare 'false'") {
		t.Fatalf("bare repository not explained: %v", err)
	}
	mustShell(t, root, undoCommand(t, changed))
	if err := before.Changed(read()); err != nil {
		t.Fatalf("the command did not put the settings back: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GitSettings(ctx, entries); err == nil || !strings.Contains(err.Error(), "could not read the Git settings in ") {
		t.Fatalf("damaged settings not reported: %v", err)
	}
}

// Submodules name their folder in core.worktree, and some people keep a bare repository with a
// worktree for each branch. Neither is a fault.
func TestOrdinaryRepositoryLayoutsAreNotBlamed(t *testing.T) {
	ctx, r, source, parent := context.Background(), runner(t), fixture(t), realTempDir(t)
	mustShell(t, parent, `git init -q super && cd super && git -c protocol.file.allow=always submodule --quiet add "`+source+`" sub`)
	mustShell(t, parent, `mkdir hub && git clone -q --bare "`+source+`" hub/.git && git -C hub worktree add -q -b work tree`)
	var settings *GitSettingsError
	for _, dir := range []string{"super/sub", "hub/tree", "hub"} {
		root := filepath.Join(parent, dir)
		if dir != "hub" {
			if _, err := r.Inspect(ctx, Profile{Path: root}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.RunGit(ctx, root, []string{"rev-parse", "missing"}, nil, nil); err == nil || errors.As(err, &settings) {
			t.Fatalf("%s: %v", dir, err)
		}
	}
}

func TestCopyOfANewCheckoutCannotReachTheRepository(t *testing.T) {
	ctx, r, root := context.Background(), runner(t), fixture(t)
	_, area := experimentalArea(t)
	draft, err := r.CreateWorktree(ctx, area, Profile{Path: root}, sampleTask, "repo", "", allowSpace, func(WorktreeDraft) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".git", "config")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	parent := realTempDir(t)
	mustShell(t, parent, `cp -R "`+draft.Root+`" copy`)
	for _, script := range []string{"git init -q", setUpInCopy, "git config core.hooksPath x", "git add ."} {
		if out, err := shell(t, filepath.Join(parent, "copy"), script); err == nil {
			t.Fatalf("%s ran in a copy: %s", script, out)
		}
	}
	if after, err := os.ReadFile(config); err != nil || string(after) != string(before) {
		t.Fatalf("a copy changed the repository's settings: %s %v", after, err)
	}
	// The checkout itself works as before, and Git still knows it.
	mustShell(t, draft.Root, "echo more >> tracked.txt && git commit -qam change && git worktree prune && git status")
	if out := mustShell(t, root, "git worktree list"); !strings.Contains(out, draft.Root) {
		t.Fatalf("checkout lost: %s", out)
	}
	if leftovers, _ := filepath.Glob(draft.Root + ".*"); len(leftovers) != 0 {
		t.Fatalf("left behind: %v", leftovers)
	}
	gitFixture(t, root, "worktree", "remove", draft.Root)
}

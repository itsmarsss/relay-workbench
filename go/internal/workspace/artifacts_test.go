package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestArtifactPatternsMatchBuildAndCacheFilesOnly(t *testing.T) {
	for name, want := range map[string]bool{
		"__pycache__/calc.cpython-312.pyc": true,
		"pkg/__pycache__/x.pyc":            true,
		"calc.pyc":                         true,
		".pytest_cache/v/cache/nodeids":    true,
		"node_modules/.cache/babel/x.json": true,
		"web/node_modules/.cache/x":        true,
		"target/debug/app":                 true,
		".DS_Store":                        true,
		"docs/.DS_Store":                   true,
		"calc.py":                          false,
		"__pycache__":                      false,
		"src/target/main.rs":               false,
		"node_modules/left-pad/index.js":   false,
		"pycache.txt":                      false,
	} {
		if got := IsArtifact(DefaultArtifactPatterns, name); got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	if !IsArtifact(DefaultArtifactPatterns, "__pycache__/") {
		t.Error("an untracked __pycache__ directory listing is an artefact")
	}
	if IsArtifact([]string{}, "__pycache__/x.pyc") {
		t.Error("an empty pattern list still matched")
	}
}

// Running Python in a repository without a .gitignore writes __pycache__/; a read-only stage that
// did so has not changed the work, but a new source file still has.
func TestFingerprintIgnoresUntrackedBuildArtefacts(t *testing.T) {
	root := fixture(t)
	r := runner(t)
	entries := []Workspace{{RepositoryID: "repo", Root: root}}
	before, err := r.Snapshot(context.Background(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(root, "__pycache__"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"__pycache__/calc.cpython-312.pyc", ".DS_Store"} {
		if err = os.WriteFile(filepath.Join(root, name), []byte("bytecode"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	after, err := r.Snapshot(context.Background(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if after.Combined != before.Combined {
		t.Fatal("build artefacts changed the fingerprint")
	}
	if err = os.WriteFile(filepath.Join(root, "new.py"), []byte("print(1)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := r.Snapshot(context.Background(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Combined == before.Combined {
		t.Fatal("a new source file was ignored")
	}
	if names, more := ChangedPaths(before, changed, 8); !reflect.DeepEqual(names, []string{"new.py", "tracked.txt"}) || more != 0 {
		t.Fatalf("changed paths: %v %d", names, more)
	}
	// A repository's own patterns replace the defaults for its checkout.
	if err = SetArtifactPatterns(root, []string{}); err != nil {
		t.Fatal(err)
	}
	if got := ArtifactPatterns(root); len(got) != 0 {
		t.Fatalf("own patterns ignored: %v", got)
	}
	strict, err := r.Snapshot(context.Background(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if strict.Combined == changed.Combined {
		t.Fatal("artefacts stayed ignored without patterns")
	}
	if err = SetArtifactPatterns(root, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ArtifactPatterns(root), DefaultArtifactPatterns) {
		t.Fatal("defaults were not restored")
	}
	status, err := r.git(context.Background(), root, "status", "--porcelain")
	if err != nil || strings.Contains(status, "relay-artifact-patterns") {
		t.Fatalf("pattern file is visible to the work: %q %v", status, err)
	}
}

func TestReadOnlyGuardNamesTheChangedPaths(t *testing.T) {
	root := t.TempDir()
	lease, err := NewRegistry().Acquire("task", []string{root})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	before := FingerprintSnapshot{Combined: "before", Repositories: map[string]string{"repo": "before"}, Paths: map[string]map[string]string{"repo": {"kept.py": "a"}}}
	after := FingerprintSnapshot{Combined: "after", Repositories: map[string]string{"repo": "after"}, Paths: map[string]map[string]string{"repo": {"kept.py": "a", "out.log": "b", "calc.py": "c"}}}
	inspector := &sequenceInspector{snapshots: []FingerprintSnapshot{before, after}}
	_, err = GuardedRun(context.Background(), lease, "task", []Workspace{{RepositoryID: "repo", Root: root}}, ReadOnly, "", allowSpace, inspector, func(context.Context) error { return nil })
	if !errors.Is(err, ErrReadOnlyChanged) || !strings.Contains(err.Error(), "changed calc.py, out.log") || strings.Contains(err.Error(), "kept.py") {
		t.Fatalf("read-only change not explained: %v", err)
	}
}

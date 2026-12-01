package workspace

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DefaultArtifactPatterns are untracked build and cache files that tools leave in a checkout
// when its repository does not ignore them: running Python writes __pycache__/, a test runner
// its cache, a build its output. They are not part of a change, so a read-only stage that
// leaves them behind has not modified the workspace. A tracked file is never an artefact.
var DefaultArtifactPatterns = []string{
	"__pycache__/", "*.pyc", "*.pyo", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/", ".hypothesis/", ".tox/", ".nox/", ".coverage", ".coverage.*",
	"node_modules/.cache/", ".eslintcache", "*.tsbuildinfo", ".parcel-cache/", ".turbo/", ".next/cache/",
	"/target/", ".gradle/", ".DS_Store", "Thumbs.db",
}

// artifactFile holds a task checkout's own patterns, in the checkout's Git directory where
// neither the work nor a commit can include it. Without it the defaults apply.
const artifactFile = "relay-artifact-patterns"

// gitDirectory is the checkout's own Git directory: .git itself, or the per-worktree directory a
// linked worktree's .git file points to.
func gitDirectory(root string) (string, error) {
	dot := filepath.Join(root, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return dot, nil
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", errors.New("unexpected .git entry")
	}
	content, err := os.ReadFile(dot)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(content))
	if !strings.HasPrefix(line, "gitdir:") {
		return "", errors.New("unexpected .git file")
	}
	dir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}

// ArtifactPatterns are the build and cache patterns that apply to a checkout.
func ArtifactPatterns(root string) []string {
	dir, err := gitDirectory(root)
	if err != nil {
		return DefaultArtifactPatterns
	}
	content, err := os.ReadFile(filepath.Join(dir, artifactFile))
	if err != nil {
		return DefaultArtifactPatterns
	}
	patterns := []string{}
	for _, line := range strings.Split(string(content), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			patterns = append(patterns, line)
		}
	}
	return patterns
}

// SetArtifactPatterns records a repository's own patterns for its task checkout; nil restores the
// defaults. A checkout keeps the patterns of the repository settings its task was created with.
func SetArtifactPatterns(root string, patterns []string) error {
	dir, err := gitDirectory(root)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, artifactFile)
	if patterns == nil {
		if err = os.Remove(file); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	content := strings.Join(patterns, "\n") + "\n"
	if existing, err := os.ReadFile(file); err == nil && string(existing) == content {
		return nil
	}
	temporary := file + ".tmp"
	if err = os.WriteFile(temporary, []byte(content), 0600); err != nil {
		return err
	}
	return os.Rename(temporary, file)
}

// IsArtifact reports whether an untracked repository-relative path (slash separated) matches a
// pattern. Patterns read like .gitignore lines: one ending in / names a directory and covers
// everything beneath it, any other names a file or directory; either matches at any depth
// unless a leading / anchors it at the repository root. Several components (node_modules/.cache/)
// match as a sequence.
func IsArtifact(patterns []string, name string) bool {
	name = filepath.ToSlash(name)
	// A listed directory (git status shows an untracked one as dir/) may match a directory pattern.
	isDirectory := strings.HasSuffix(name, "/")
	parts := strings.Split(strings.Trim(name, "/"), "/")
	for _, pattern := range patterns {
		directory, anchored := strings.HasSuffix(pattern, "/"), strings.HasPrefix(pattern, "/")
		pattern = strings.Trim(pattern, "/")
		if pattern == "" {
			continue
		}
		depth := strings.Count(pattern, "/") + 1
		for start := 0; start+depth <= len(parts) && (start == 0 || !anchored); start++ {
			end := start + depth
			// A directory pattern needs the path to lie beneath it, or to be that directory.
			if directory && end == len(parts) && !isDirectory {
				break
			}
			if ok, _ := path.Match(pattern, strings.Join(parts[start:end], "/")); ok {
				return true
			}
		}
	}
	return false
}

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Helpers for showing a person exactly what a publication or a branch update will push, and for
// pushing it to the branch name they chose. All of them name their refs explicitly.

// SafeRef reports whether a branch or remote name is one Relay passes to git.
func SafeRef(name string) bool { return safeRef(name) }

type FileStat struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	Untracked bool   `json:"untracked,omitempty"`
}

type DiffStats struct {
	Files     int        `json:"files"`
	Additions int        `json:"additions"`
	Deletions int        `json:"deletions"`
	Paths     []FileStat `json:"paths"`
	Truncated bool       `json:"truncated,omitempty"`
}

// DiffStats summarizes a checkout's changes against a base commit, untracked files included: the
// files a commit of the accepted work will contain.
func (r Runner) DiffStats(ctx context.Context, root, base string) (DiffStats, error) {
	stats := DiffStats{Paths: []FileStat{}}
	if !filepath.IsAbs(root) || !commitPattern.MatchString(base) {
		return stats, errors.New("workspace and base commit are required")
	}
	env := map[string]string{}
	for key, value := range r.Environment {
		env[key] = value
	}
	env["GIT_OPTIONAL_LOCKS"] = "0"
	quiet := Runner{WorkerExecutable: r.WorkerExecutable, WorkerArgs: r.WorkerArgs, Environment: env}
	output, err := quiet.git(ctx, root, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base, "--")
	if err != nil {
		return stats, err
	}
	for _, record := range strings.Split(output, "\x00") {
		fields := strings.SplitN(record, "\t", 3)
		if len(fields) != 3 || fields[2] == "" {
			continue
		}
		item := FileStat{Path: fields[2]}
		if fields[0] == "-" {
			item.Binary = true
		} else {
			item.Additions, _ = strconv.Atoi(fields[0])
			item.Deletions, _ = strconv.Atoi(fields[1])
		}
		stats.add(item)
	}
	untracked, err := quiet.git(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return stats, err
	}
	for _, name := range strings.Split(untracked, "\x00") {
		if name == "" {
			continue
		}
		item := FileStat{Path: name, Untracked: true}
		full := filepath.Join(root, name)
		if within(root, full) {
			if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() && info.Size() <= 4*1024*1024 {
				if data, err := os.ReadFile(full); err == nil {
					if strings.ContainsRune(string(data), 0) {
						item.Binary = true
					} else if len(data) > 0 {
						item.Additions = strings.Count(string(data), "\n")
						if !strings.HasSuffix(string(data), "\n") {
							item.Additions++
						}
					}
				}
			}
		}
		stats.add(item)
	}
	return stats, nil
}

func (s *DiffStats) add(item FileStat) {
	s.Files++
	s.Additions += item.Additions
	s.Deletions += item.Deletions
	if len(s.Paths) < 200 {
		s.Paths = append(s.Paths, item)
	} else {
		s.Truncated = true
	}
}

type CommitInfo struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	Merge   bool   `json:"merge,omitempty"`
}

// CommitsBetween lists the commits reachable from to but not from (newest first), at most limit of
// them, and how many there are in all. An empty from lists to's whole history.
func (r Runner) CommitsBetween(ctx context.Context, root, from, to string, limit int) ([]CommitInfo, int, error) {
	if !filepath.IsAbs(root) || !commitPattern.MatchString(to) || (from != "" && !commitPattern.MatchString(from)) || limit < 1 {
		return nil, 0, errors.New("valid workspace and commits are required")
	}
	span := to
	if from != "" {
		span = from + ".." + to
	}
	counted, err := r.git(ctx, root, "rev-list", "--count", span)
	if err != nil {
		return nil, 0, err
	}
	total, _ := strconv.Atoi(strings.TrimSpace(counted))
	output, err := r.git(ctx, root, "log", "--no-color", "--format=%H%x00%P%x00%s", "-n", strconv.Itoa(limit), span, "--")
	if err != nil {
		return nil, 0, err
	}
	commits := []CommitInfo{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.SplitN(line, "\x00", 3)
		if len(fields) != 3 || !commitPattern.MatchString(fields[0]) {
			continue
		}
		commits = append(commits, CommitInfo{Commit: fields[0], Subject: fields[2], Merge: len(strings.Fields(fields[1])) > 1})
	}
	return commits, total, nil
}

// CommitMessage is a commit's full message, without trailing whitespace.
func (r Runner) CommitMessage(ctx context.Context, root, commit string) (string, error) {
	if !filepath.IsAbs(root) || !commitPattern.MatchString(commit) {
		return "", errors.New("valid workspace and commit are required")
	}
	output, err := r.git(ctx, root, "log", "-1", "--no-color", "--format=%B", commit, "--")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(output, " \t\r\n"), nil
}

// MergeDiffs shows what a merge commit did: the combined diff (only where the result differs from
// both parents, which is the conflict resolution), and the diff against each parent.
func (r Runner) MergeDiffs(ctx context.Context, root, merge string) (combined, branch, mainline string, err error) {
	if !filepath.IsAbs(root) || !commitPattern.MatchString(merge) {
		return "", "", "", errors.New("valid workspace and merge commit are required")
	}
	parents, err := r.git(ctx, root, "rev-list", "--parents", "-n", "1", merge)
	if err != nil {
		return "", "", "", err
	}
	fields := strings.Fields(parents)
	if len(fields) != 3 || !commitPattern.MatchString(fields[1]) || !commitPattern.MatchString(fields[2]) {
		return "", "", "", errors.New("the update is not a two-parent merge commit")
	}
	common := []string{"--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/"}
	if combined, err = r.git(ctx, root, append(append([]string{"show"}, common...), "--format=", "--cc", merge, "--")...); err != nil {
		return "", "", "", err
	}
	if branch, err = r.git(ctx, root, append(append([]string{"diff"}, common...), fields[1], merge, "--")...); err != nil {
		return "", "", "", err
	}
	if mainline, err = r.git(ctx, root, append(append([]string{"diff"}, common...), fields[2], merge, "--")...); err != nil {
		return "", "", "", err
	}
	return combined, branch, mainline, nil
}

// RemoteURL is a remote's configured URL as written, before any insteadOf rewriting, which is
// what names the hosting provider.
func (r Runner) RemoteURL(ctx context.Context, root, remote string) (string, error) {
	if !filepath.IsAbs(root) || !safeRef(remote) || strings.Contains(remote, "/") {
		return "", errors.New("invalid remote")
	}
	output, err := r.git(ctx, root, "config", "--get", "remote."+remote+".url")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

// TrackRemoteBranch records which remote branch a local branch publishes to, so later fetches,
// pushes and a person's own git commands agree with the name chosen at publication.
func (r Runner) TrackRemoteBranch(ctx context.Context, root, local, remote, branch string) error {
	if !filepath.IsAbs(root) || !safeRef(local) || !safeRef(remote) || strings.Contains(remote, "/") || !safeRef(branch) {
		return errors.New("invalid branch tracking")
	}
	if _, err := r.git(ctx, root, "config", "branch."+local+".remote", remote); err != nil {
		return err
	}
	_, err := r.git(ctx, root, "config", "branch."+local+".merge", "refs/heads/"+branch)
	return err
}

// RemoteBranchHead returns the commit a remote branch points at, fetching it first. A branch the
// remote does not have yet is reported as missing.
func (r Runner) RemoteBranchHead(ctx context.Context, root, remote, branch string) (string, bool, error) {
	return r.FetchBranch(ctx, root, remote, branch)
}

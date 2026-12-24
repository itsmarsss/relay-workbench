package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// An answer may come long after the question: the agent works on, or Relay restarts. So each ask
// records what the call would act on (askState): the branches a push would send, the uncommitted
// work a reset would drop, the files a post would carry. A later answer is used only while that is
// unchanged; otherwise Relay asks again about what is there now.

func gitRead(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// No setting of the repository may start a program while Relay looks.
	command := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return command.Output()
}

// kept says whether git still has everything deleting path would remove: it is tracked, and there
// is nothing changed, untracked or ignored under it.
func kept(ctx context.Context, cwd string) func(string) bool {
	return func(path string) bool {
		if cwd == "" || path == "" {
			return false
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		dir := filepath.Dir(filepath.Clean(path))
		tracked, err := gitRead(ctx, dir, "ls-files", "-z", "--", path)
		if err != nil || len(tracked) == 0 {
			return false
		}
		changed, err := gitRead(ctx, dir, "status", "--porcelain", "--ignored", "--untracked-files=all", "-z", "--", path)
		return err == nil && len(changed) == 0
	}
}

// askState is a digest of what a call acts on, or "" when Relay cannot tell.
func askState(ctx context.Context, cwd, tool string, input map[string]any, steps []askStep) string {
	sum := sha256.New()
	command := text(input["command"])
	if command == "" {
		raw, _ := json.Marshal(input)
		_, _ = sum.Write(raw)
		return hex.EncodeToString(sum.Sum(nil))
	}
	commands, _, err := readShell(command, nil)
	if err != nil {
		return ""
	}
	dirs, files := []string{cwd}, []string{}
	at := func(path string) string {
		if filepath.IsAbs(path) || cwd == "" {
			return path
		}
		return filepath.Join(cwd, path)
	}
	for _, c := range commands {
		for i, arg := range c.argv {
			if i > 0 && (c.argv[i-1] == "-C" || c.argv[0] == "cd" && i == 1) {
				if unknown(arg) || strings.HasPrefix(arg, "~") {
					return ""
				}
				dirs = append(dirs, at(arg))
			}
			if _, value, ok := strings.Cut(arg, "="); ok {
				files = append(files, strings.TrimPrefix(value, "@"))
			}
			files = append(files, strings.TrimPrefix(arg, "@"))
		}
		for _, r := range c.redirects {
			if strings.HasPrefix(r.op, "<") {
				files = append(files, r.target)
			}
		}
	}
	local := false
	for _, step := range steps {
		local = local || step.Where != placeRemote
	}
	for _, dir := range dirs {
		if _, err := gitRead(ctx, dir, "rev-parse", "--git-dir"); err != nil {
			continue
		}
		reads := [][]string{{"symbolic-ref", "-q", "HEAD"}, {"for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags", "refs/stash"}, {"rev-parse", "HEAD"}}
		if local {
			reads = append(reads, []string{"status", "--porcelain", "-z"}, []string{"diff", "--no-ext-diff", "--no-textconv", "HEAD"})
		}
		for _, args := range reads {
			// A detached or empty branch makes some of these fail; that is part of the state.
			out, err := gitRead(ctx, dir, args...)
			if ctx.Err() != nil {
				return ""
			}
			if err != nil {
				out = []byte("none")
			}
			_, _ = sum.Write(append(out, 0))
		}
		if local {
			// Files git has no copy of: a cleanup would lose what was written since.
			out, _ := gitRead(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
			for i, name := range strings.Split(string(out), "\x00") {
				if i > 20000 {
					return ""
				}
				if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && name != "" {
					fmt.Fprintf(sum, "%s %d %d\x00", name, info.Size(), info.ModTime().UnixNano())
				}
			}
		}
	}
	total := int64(0)
	for _, path := range files {
		if path == "" || unknown(path) || strings.ContainsRune(path, freshTemp) || len(path) > 1000 {
			continue
		}
		for _, dir := range dirs {
			full := path
			if !filepath.IsAbs(full) {
				full = filepath.Join(dir, path)
			}
			info, err := os.Stat(full)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if total += info.Size(); total > 32*1024*1024 {
				return ""
			}
			file, err := os.Open(full)
			if err != nil {
				return ""
			}
			_, err = io.Copy(sum, file)
			_ = file.Close()
			if err != nil {
				return ""
			}
		}
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

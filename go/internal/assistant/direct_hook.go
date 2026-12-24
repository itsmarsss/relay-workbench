package assistant

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// DirectHook is the check for a Claude terminal the person opened from a task. It can only save
// a question: for a call it knows to be a plain read, a Git step that can be undone, or an edit
// inside the checkout it answers "allow". For anything else, and whenever something is off, it
// says nothing and Claude asks as it always does. Tests, builds, linters and formatters follow
// the operator chat's rule (testsOrBuilds).
func DirectHook(args []string, input io.Reader, output io.Writer) int {
	var event map[string]any
	var lines []any
	data, err := io.ReadAll(io.LimitReader(input, 4*1024*1024))
	if err != nil || json.Unmarshal(data, &event) != nil || len(args) != 1 || json.Unmarshal([]byte(args[0]), &lines) != nil {
		return 0
	}
	rules := []string{}
	for _, line := range lines {
		rules = append(rules, text(line))
	}
	root := os.Getenv("CLAUDE_PROJECT_DIR")
	if root == "" {
		root = text(event["cwd"])
	}
	if reason := directlyAllowed(text(event["tool_name"]), obj(event["tool_input"]), root, parseRules(rules)); reason != "" {
		raw, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "allow", "permissionDecisionReason": reason}})
		fmt.Fprintln(output, string(raw))
	}
	return 0
}

func directlyAllowed(tool string, input map[string]any, root string, rules []confirmRule) string {
	v := classify(tool, input, rules)
	if v.Decision != verdictAllow || v.Unsure {
		return ""
	}
	switch {
	case tool == "Bash" && strings.TrimSpace(text(input["command"])) != "":
		return "Relay: this only reads, tests, builds, lints or formats, or is a Git step that can be undone"
	case editTools[tool]:
		path := text(input["file_path"])
		if path == "" {
			path = text(input["notebook_path"])
		}
		if insideCheckout(root, path) && !secretPath(path) {
			return "Relay: this edits a file in the task's checkout"
		}
	}
	return ""
}

// insideCheckout follows links, so a link in the repository cannot lead an edit out of it.
func insideCheckout(root, path string) bool {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	path = filepath.Clean(path)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return false
	}
	parent, rest := filepath.Dir(path), filepath.Base(path)
	for {
		found, err := filepath.EvalSymlinks(parent)
		if err == nil {
			path = filepath.Join(found, rest)
			break
		}
		if !os.IsNotExist(err) || parent == filepath.Dir(parent) {
			return false
		}
		if _, err := os.Lstat(parent); err == nil {
			return false // A link to somewhere that does not exist yet.
		}
		parent, rest = filepath.Dir(parent), filepath.Join(filepath.Base(parent), rest)
	}
	relative, err := filepath.Rel(real, path)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, "../") && classifyWrite(path).Decision == verdictAllow
}

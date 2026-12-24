//go:build darwin || linux

package assistant

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectHookOnlySavesSafeQuestions(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "f"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "f"), filepath.Join(root, "file-link")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	run := func(tool string, input map[string]any, rules string) string {
		raw, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": input, "cwd": root})
		var out bytes.Buffer
		if code := DirectHook([]string{rules}, bytes.NewReader(raw), &out); code != 0 {
			t.Fatal(code)
		}
		return out.String()
	}
	for _, command := range []string{"git status && git diff | head", "rg foo . | sort | uniq -c", "git add -A && git commit -m x", "git -C sub log", "gh pr view 3", "ls 2>/dev/null",
		"go test ./... 2>&1 | tail -20", "npm run lint && npm test", "pnpm exec eslint src", "npx prettier --check .", "make test", "./gradlew test", "cargo clippy", "gofmt -l .", "python3 -m pytest -q", "FOO=1 go build ./..."} {
		if !strings.Contains(run("Bash", map[string]any{"command": command}, "[]"), `"allow"`) {
			t.Errorf("still asks: %s", command)
		}
	}
	for _, command := range []string{
		"git push", "git push -f", "rm x", "python3 x.py", "python3 -c 'print(1)'", "npm install", "npm run start", "npx cowsay", "make deploy", "make test deploy", "npm run test-publish", "go run .", "go test -exec ./x ./...", "go test ./... > /tmp/x", "go build -o .git/hooks/pre-commit", "docker run x", "tool status", "tool report", "./build.sh", "curl https://example.com", "git fetch https://example.com/x", "cat ~/.ssh/id_rsa", "echo x > file", "sed -i s/a/b/ f", "mv a b",
		"sh -c 'git push'", "git status $(curl https://example.com)", "git st", "git reset --hard", "gh pr comment 1 -b x", "kill 1", "tee x", "",
	} {
		if out := run("Bash", map[string]any{"command": command}, "[]"); out != "" {
			t.Errorf("answered for the person: %s %s", command, out)
		}
	}
	if out := run("Bash", map[string]any{"command": "git log"}, `["git log"]`); out != "" {
		t.Error("the person's own rule was passed over")
	}
	for path, want := range map[string]bool{
		"a.go": true, "new/dir/a.go": true, ".git/hooks/pre-commit": false, ".env": false, ".claude/settings.json": false, "../x": false, "link/x": false, "link/new/x": false, "file-link": false,
	} {
		if got := run("Write", map[string]any{"file_path": filepath.Join(root, path)}, "[]") != ""; got != want {
			t.Errorf("%s: allowed %v, want %v", path, got, want)
		}
	}
	if run("Write", map[string]any{"file_path": filepath.Join(outside, "x")}, "[]") != "" || run("Write", map[string]any{"file_path": "a.go"}, "[]") != "" {
		t.Error("an edit outside the checkout was allowed")
	}
	var out bytes.Buffer
	DirectHook([]string{"[]"}, strings.NewReader("not json"), &out)
	DirectHook(nil, strings.NewReader("{}"), &out)
	if out.Len() != 0 {
		t.Error("a broken event was answered")
	}
}

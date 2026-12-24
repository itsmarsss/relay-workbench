package assistant

import (
	"reflect"
	"testing"
)

func TestShellCommandsReadsEveryStepWithoutRunningIt(t *testing.T) {
	got, err := shellCommands(`cd /tmp && FOO=1 git -C repo status 2>&1 | head -5; echo "$(git push origin main)" > out.txt`)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"cd", "/tmp"}, {"FOO=1", "git", "-C", "repo", "status"}, {"head", "-5"}, {"git", "push", "origin", "main"}, {"echo", "$(…)"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	if _, err = shellCommands(`echo "unterminated`); err == nil {
		t.Fatal("an unclosed quote was accepted")
	}
}

func TestClassifierAsksBeforeOutwardSteps(t *testing.T) {
	rules := parseRules([]string{"deploytool ship", "!dangerous wipe", "mcp__chat__post_*", "# a comment", ""})
	cases := []struct {
		command, decision, rule string
	}{
		{"git status", verdictAllow, ""},
		{"git diff --stat && git log --oneline -5", verdictAllow, ""},
		{"go test ./... && pnpm test", verdictAllow, ""},
		{"echo 'git push'", verdictAllow, ""},
		{"git commit -m 'git push later'", verdictAllow, ""},
		{"git push", verdictConfirm, "git push"},
		{"git push origin feature", verdictConfirm, "git push"},
		{"git -C /some/repo push -u origin HEAD", verdictConfirm, "git push"},
		{"cd repo && git push", verdictConfirm, "git push"},
		{"git fetch && git merge origin/main && git push", verdictConfirm, "git push"},
		{"sh -c 'git push origin x'", verdictConfirm, "git push"},
		{`bash -lc "cd x; git push"`, verdictConfirm, "git push"},
		{"echo $(git push)", verdictConfirm, "git push"},
		{"echo `git push`", verdictConfirm, "git push"},
		{"env GIT_TRACE=1 git push", verdictConfirm, "git push"},
		{"sudo -u me git push", verdictConfirm, "sudo"},
		{"timeout 30 git push", verdictConfirm, "git push"},
		{"eval git push", verdictConfirm, "git push"},
		{"/usr/bin/git push", verdictConfirm, "git push"},
		{"git push --force", verdictBlock, "git push --force"},
		{"git push -f origin x", verdictBlock, "git push --force"},
		{"git push --force-with-lease", verdictBlock, "git push --force"},
		{"git push origin +main", verdictBlock, "git push --force"},
		{"git push origin --delete old", verdictConfirm, "git push --delete"},
		{"git push origin :old", verdictConfirm, "git push --delete"},
		{"git reset --hard HEAD~1", verdictConfirm, "git reset --hard"},
		{"git reset HEAD file", verdictAllow, ""},
		{"git clean -fd", verdictConfirm, "git clean"},
		{"git branch -D old", verdictConfirm, "git branch -D"},
		{"git branch -d merged", verdictAllow, ""},
		{"git restore --staged file", verdictAllow, ""},
		{"git restore file", verdictConfirm, "git restore"},
		{"gh pr view 12", verdictAllow, ""},
		{"gh pr checks", verdictAllow, ""},
		{"gh pr list --state open", verdictAllow, ""},
		{"gh pr create --title x --body y", verdictConfirm, "gh pr create"},
		{"gh pr ready", verdictConfirm, "gh pr ready"},
		{"gh pr edit 3 --add-label x", verdictConfirm, "gh pr edit"},
		{"gh pr comment 3 --body hi", verdictConfirm, "gh pr comment"},
		{"gh pr review --approve", verdictConfirm, "gh pr review"},
		{"gh -R o/r pr create", verdictConfirm, "gh pr create"},
		{"gh pr merge 3 --squash", verdictBlock, "gh pr merge"},
		{"gh issue comment 5 -b hi", verdictConfirm, "gh issue comment"},
		{"gh workflow run ci.yml", verdictConfirm, "gh workflow run"},
		{"gh api repos/o/r/pulls", verdictAllow, ""},
		{"gh api repos/o/r/pulls --jq '.[].number'", verdictAllow, ""},
		{"gh api -X GET search/issues -f q=x", verdictAllow, ""},
		{"gh api repos/o/r/issues/1/comments -f body=hi", verdictConfirm, "gh api (write)"},
		{"gh api --method PATCH repos/o/r/pulls/1", verdictConfirm, "gh api (write)"},
		{"gh api -XDELETE repos/o/r/git/refs/heads/x", verdictConfirm, "gh api (write)"},
		{"gh api graphql -f query='mutation { x }'", verdictConfirm, "gh api (write)"},
		{"curl -s https://example.com", verdictAllow, ""},
		{"curl -X POST https://example.com", verdictConfirm, "curl (write)"},
		{"curl -d a=b https://example.com", verdictConfirm, "curl (write)"},
		{"rm -rf build", verdictConfirm, "rm -r"},
		{"rm file.txt", verdictConfirm, "rm"},
		{"rm /tmp/run.txt build.log", verdictAllow, ""},
		{"deploytool ship --now", verdictConfirm, "deploytool ship"},
		{"deploytool status", verdictAllow, ""},
		{"dangerous wipe all", verdictBlock, "dangerous wipe"},
		{"echo ok; dangerous wipe; git push", verdictBlock, "dangerous wipe"},
		{`echo "unterminated`, verdictConfirm, "unreadable command"},
	}
	for _, c := range cases {
		v := classifyIn("Bash", map[string]any{"command": c.command}, checkContext{rules: rules, installed: func(name string) bool { return name == "deploytool" }})
		if v.Decision != c.decision || v.Rule != c.rule {
			t.Errorf("%s: got %s %q, want %s %q", c.command, v.Decision, v.Rule, c.decision, c.rule)
		}
	}
	tools := []struct {
		name     string
		input    map[string]any
		decision string
	}{
		{"Read", map[string]any{"file_path": "/x"}, verdictAllow},
		{"Edit", map[string]any{}, verdictAllow},
		{"Write", map[string]any{}, verdictAllow},
		{"mcp__relay__get_task", map[string]any{}, verdictAllow},
		{"mcp__relay__catch_up", map[string]any{}, verdictAllow},
		{"mcp__relay__run_task_action", map[string]any{"action": "start"}, verdictAllow},
		{"mcp__relay__run_task_action", map[string]any{"action": "update_branch"}, verdictConfirm},
		{"mcp__relay__run_task_action", map[string]any{"action": "push_branch_update"}, verdictConfirm},
		{"mcp__relay__run_task_action", map[string]any{"action": "push_update"}, verdictConfirm},
		{"mcp__relay__run_task_action", map[string]any{"action": "discard_update"}, verdictConfirm},
		{"mcp__github__get_pull_request", map[string]any{}, verdictAllow},
		{"mcp__github__search_issues", map[string]any{}, verdictAllow},
		{"mcp__github__create_pull_request", map[string]any{}, verdictConfirm},
		{"mcp__github__addIssueComment", map[string]any{}, verdictConfirm},
		{"mcp__chat__post_message", map[string]any{}, verdictConfirm},
		{"mcp__mystery__frobnicate", map[string]any{}, verdictConfirm},
	}
	for _, c := range tools {
		if v := classify(c.name, c.input, rules); v.Decision != c.decision {
			t.Errorf("%s %v: got %s, want %s", c.name, c.input, v.Decision, c.decision)
		}
	}
}

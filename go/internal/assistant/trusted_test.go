//go:build darwin || linux

package assistant

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/task"
)

func TestAnUnknownProgramOffersOneNarrowEntry(t *testing.T) {
	for command, want := range map[string]string{
		"tool report": "tool report", "tool report --json /x/y 3": "tool report", "tool --json report": "tool report", "tool cache warmup --fast": "tool cache warmup",
		"tool one two three four": "tool one two", "tool": "tool", "tool --fast": "tool", "tool ./file": "tool", "git status; tool report | tail -3": "tool report",
		// Nothing narrow enough names these, so nothing is offered.
		"tool --mode fast report": "", "tool Report": "", "tool '*'": "", "tool report*": "",
	} {
		v := shellVerdict(command)
		if v.Decision != verdictConfirm || offeredTrust(v.Steps) != want {
			t.Errorf("%s: offers %q, want %q (%s)", command, offeredTrust(v.Steps), want, v.Decision)
		}
		if want != "" && shellVerdictTrusting(command, want).Decision != verdictAllow {
			t.Errorf("%s: asks although %q is trusted", command, want)
		}
	}
}

// Another reason to ask always stands: nothing is offered, and an entry changes nothing.
func TestATrustedCommandKeepsEveryOtherReasonToAsk(t *testing.T) {
	entries := []string{"tool", "tool report", "tool release", "tool pr", "tool cache warmup"}
	for _, command := range []string{
		// Changes elsewhere, in the subcommand, its words, options or values.
		"tool pr create", "tool pr submit 3", "tool release publish", "tool report --publish", "tool report create", "tool report --mode x delete", "tool pr comment 3", "tool pr approve", "tool pr merge 3", "tool pr ready 3", "tool pr label 3 x", "tool job schedule",
		"tool report --force", "tool report -X POST", "tool report --method=DELETE", "tool report --data x", "tool deploy", "tool deploy --help",
		// Another command inside it.
		"tool report -- git push", "tool report -c 'git push origin x'", "tool report 'gh pr create'", "tool exec git status", "tool run x",
		// The rest of the line.
		"tool report; git push", "tool report && gh pr comment 1 -b x", "tool report $(git push)", "tool report | sh", "tool report; rm -r src", "tool report; curl -d a https://example.com",
		"tool report > ~/x", "tool report > /etc/x", "tool report > ../x", "tool report | tee /x/y", "tool report > .git/hooks/post-commit", "tool report > \"$X\"",
		// Logins.
		"tool report --token x", "tool report .env", "tool report \"$API_TOKEN\"", "cat ~/.aws/credentials | tool report", "tool token",
		// Unclear.
		"tool $X", "tool report $X", "tool report \"$X\"", "tool report $(cat x)", "$T report",
		// Not the real program, or not plainly it.
		"FOO=1 tool report", "env tool report", "timeout 5 tool report", "nohup tool report", "command tool report", "xargs tool report", "find . -exec tool report \\;",
		"sh -c 'tool report'", "bash -lc 'tool report'", "PATH=./bin:$PATH; tool report", "export PATH=node_modules/.bin:$PATH; tool report", "PATH=/opt/homebrew/bin:$PATH && tool report",
		"alias tool=x; tool report", "source ./env.sh; tool report", "hash -p ./x tool; tool report", "false && tool() { ./x; }; tool report", "shadowenv exec -- tool report", "npx tool report", "\\tool report extra; eval tool report",
		// Not what was trusted.
		"tool other", "tool cache", "tool cache clear", "tool --mode report", "tool report extra", "other report", "Tool report",
	} {
		v := shellVerdictTrusting(command, entries...)
		if v.Decision == verdictAllow {
			t.Errorf("a trusted entry let through: %s", command)
		}
	}
	for _, command := range []string{"tool pr create", "tool report --publish", "tool deploy", "tool report; git push", "./tool report", "env tool report", "tool report > ~/x", "tool token", "tool exec x", "tool report $X"} {
		if v := shellVerdict(command); offeredTrust(v.Steps) != "" {
			t.Errorf("offered to stop asking about: %s", command)
		}
	}
	// A file named by its path is judged as a script of the project, never through an entry.
	for _, command := range []string{"./tool deploy", "bin/tool pr create"} {
		if v := shellVerdictTrusting(command, "tool", "tool deploy", "tool report"); v.Decision == verdictAllow {
			t.Errorf("ran: %s", command)
		}
	}
	// By default too, whatever the trusted list says: only "not recognised" stops being a reason.
	for _, command := range []string{
		"tool pr create", "tool pr update 3", "tool reviewer add x", "tool pr add-label", "tool issue sync", "python3 scripts/test_publish.py", "./merge-pr.sh", "./scripts/deploy.py", "tool pr edit 3", "tool pr ready 3", "tool submit", "tool pr comment 3", "tool pr approve", "tool pr merge 3", "tool release publish", "tool deploy", "tool deploy --help", "tool file upload x", "tool item delete 3", "tool report --publish", "tool report -X POST",
		"tool report -- git push", "tool report -c 'git push origin x'", "tool report; git push", "tool report $(git push)", "tool report | sh", "tool report > ~/x", "tool report > ../x", "tool report | tee /x/y", "tool report --output ~/x", "tool report -o /etc/x", "tool report > \"$X\"",
		"tool report --token x", "tool report .env", "tool report \"$API_TOKEN\"", "cat ~/.aws/credentials | tool report", "tool token", "tool $X", "$T report", "tool report $X",
		"shadowenv exec -- tool pr create", "shadowenv exec -- git push", "direnv exec . tool deploy", "direnv exec . sh -c 'tool submit'", "nix develop -c tool pr edit 3", "env A=1 tool submit", "sh -c 'tool pr ready 3'", "xargs tool delete", "find . -exec tool upload {} \\;",
		"/x/relay-go --internal-check --socket s --token t --repository r -- git push", "/x/relay-go --internal-check --socket s --token t -- tool deploy", "/x/relay-go --internal-check --token t $X", "relay-go mcp", "relay-go",
	} {
		if v := shellVerdictByDefault(command); v.Decision == verdictAllow || offeredTrust(v.Steps) != "" {
			t.Errorf("by default, ran or offered: %s", command)
		}
	}
	for _, command := range []string{
		"tool report", "tool frobnicate x --fast", "tool Report", "tool build", "tool up", "tool report > out.txt", "tool report > /tmp/relay-out.txt", "tool report -o json", "tool review diagnose 3", "tool checkout add //x", "tool test token_parser", "tool tree add x", "python3 tests/deploy_gate_test.py", "./merge-results.sh", "while IFS=, read a b; do echo $a; done < f", "tool resize \"$D/a.png\"", "tool api /x", "timeout 5 tool report | tail",
		"shadowenv exec -- tool test unit", "direnv exec . tool fmt", "shadowenv exec -- env A=1 tool test > /tmp/relay-x.log 2>&1", "npx tool report", "bash -lc 'tool report'",
		"/x/relay-go --internal-check --socket s --token t --repository r --cwd /x -- tool test", "/x/relay-go --internal-check --socket=s --token=t --repository=r -- go test ./...",
	} {
		if v := shellVerdictByDefault(command); v.Decision != verdictAllow {
			t.Errorf("by default, asks: %s (%s)", command, v.Reason)
		}
	}
	blocked := shellVerdictTrusting("tool report; git push --force", entries...)
	if blocked.Decision != verdictBlock {
		t.Error("a force push beside a trusted command is not blocked")
	}
	if v := classifyIn("Bash", map[string]any{"command": "tool report"}, checkContext{strict: true, trusted: entries}); v.Decision == verdictAllow {
		t.Error("trusted without finding the program")
	}
	rules := parseRules([]string{"tool report"})
	if v := classifyIn("Bash", map[string]any{"command": "tool report"}, checkContext{strict: true, rules: rules, trusted: entries, installed: func(string) bool { return true }}); v.Decision == verdictAllow {
		t.Error("a trusted entry beat the person's own “also ask before”")
	}
}

func TestPlainReadsOfUnknownProgramsNeedTheRealProgram(t *testing.T) {
	for _, command := range []string{"tool status", "tool pr list --limit 5", "tool item show 3", "tool help", "tool --version", "tool report --help", "tool cache log | grep x", "tool get item"} {
		if v := shellVerdict(command); v.Decision != verdictAllow {
			t.Errorf("asks: %s (%s)", command, v.Reason)
		}
		if v := classifyIn("Bash", map[string]any{"command": command}, checkContext{strict: true, installed: func(string) bool { return false }}); v.Decision == verdictAllow {
			t.Errorf("a look-alike ran: %s", command)
		}
	}
	for _, command := range []string{"tool sync status", "tool install list", "tool --mode x list", "tool list --delete", "tool status; tool other", "tool deploy --help", "tool run --help", "tool view $X", "tool status > ~/x", "tool build", "tool api /x", "tool doctor", "PATH=node_modules/.bin:$PATH tool status"} {
		if v := shellVerdict(command); v.Decision == verdictAllow {
			t.Errorf("taken for a read: %s", command)
		}
	}
}

func TestTrustedEntriesAreNarrow(t *testing.T) {
	for _, line := range []string{"", "tool *", "*", "tool re*", "./tool report", "/bin/tool report", "tool --json", "tool report --x", "tool a b c", "git status", "gh pr", "sh", "sudo", "curl", "python3", "tool publish", "tool pr create", "deploy", "tool exec", "tool token", "tool Report", "tool; x", "tool $X", "tool a/b", "tool\nrm x -r", "npm test"} {
		if entry, err := parseTrusted(line); err == nil {
			t.Errorf("accepted %q as %q", line, entry)
		}
	}
	if entry, err := parseTrusted("  tool   cache  warmup "); err != nil || entry != "tool cache warmup" {
		t.Errorf("%q %v", entry, err)
	}
}

func fakeProgram(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

// Tests keep their stand-in programs in the system's temporary folder, which on Linux is one of the
// shared ones. Only a folder of the test's own counts as shared here.
func ownTemporary(t *testing.T) string {
	t.Helper()
	shared, before := t.TempDir(), sharedTemporary
	real, err := filepath.EvalSymlinks(shared)
	if err != nil {
		t.Fatal(err)
	}
	sharedTemporary = []string{shared, real}
	t.Cleanup(func() { sharedTemporary = before })
	return shared
}

func TestProgramsInSharedTemporaryFoldersAreNotTrusted(t *testing.T) {
	for _, path := range []string{"/tmp/bin/tool", "/private/tmp/tool", "/var/tmp/x/tool"} {
		if !temporary(path) {
			t.Errorf("%s counts as installed", path)
		}
	}
	bin := filepath.Join(ownTemporary(t), "bin")
	fakeProgram(t, filepath.Join(bin, "tool"))
	if installed(bin, gitRepo(t))("tool") {
		t.Fatal("trusted a program from a shared temporary folder")
	}
}

func TestInstalledSkipsLookAlikes(t *testing.T) {
	ownTemporary(t)
	home, repo := t.TempDir(), gitRepo(t)
	bin, local := filepath.Join(home, "bin"), filepath.Join(repo, "bin")
	fakeProgram(t, filepath.Join(bin, "tool"))
	fakeProgram(t, filepath.Join(local, "tool"))
	fakeProgram(t, filepath.Join(local, "linked"))
	if err := os.Symlink(filepath.Join(local, "linked"), filepath.Join(bin, "linked")); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "deep")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path, cwd, name string
		want            bool
	}{
		{bin, repo, "tool", true}, {bin, sub, "tool", true}, {local + ":" + bin, repo, "tool", false}, {local + ":" + bin, sub, "tool", false}, {"bin:" + bin, repo, "tool", false}, {":" + bin, repo, "tool", false},
		{bin, repo, "linked", false}, {bin, repo, "missing", false}, {bin, "", "tool", false},
	} {
		if got := installed(c.path, c.cwd)(c.name); got != c.want {
			t.Errorf("%s from %s on %s: %v", c.name, c.cwd, c.path, got)
		}
	}
}

func trustFixture(t *testing.T) (*Service, Chat, string) {
	t.Helper()
	ownTemporary(t)
	s, _, _ := fixture(t)
	bin := filepath.Join(t.TempDir(), "bin")
	fakeProgram(t, filepath.Join(bin, "tool"))
	s.Environment["PATH"] = bin
	if err := s.setUnfamiliar(true); err != nil {
		t.Fatal(err)
	}
	chat, _ := runningTurn(t, s)
	return s, chat, gitRepo(t)
}

func TestOnlyThePersonTrustsACommand(t *testing.T) {
	s, chat, dir := trustFixture(t)
	ctx := context.Background()
	done := ask(s, ctx, chat, at("tool report --fast", dir))
	step := pending(t, s, chat.ID)
	if step.Trust != "tool report" {
		t.Fatalf("offer: %#v", step)
	}
	for _, body := range []map[string]any{{"decision": "trust"}, {"decision": "trust", "trust": "tool"}, {"decision": "trust", "trust": "tool other"}, {"decision": "allow", "trust": "tool report"}, {"decision": "trust", "trust": "tool report", "scope": "chat"}} {
		body["approvalId"] = step.ID
		if _, err := s.DecidePermission(chat.ID, body); err == nil {
			t.Fatalf("accepted %v", body)
		}
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "trust", "trust": "tool report"})
	if o := answered(t, done); o.decision != "allow" {
		t.Fatalf("%#v", o)
	}
	if o := answered(t, ask(s, ctx, chat, at("tool report --slow | tail", dir))); o.decision != "allow" {
		t.Fatalf("asked again: %#v", o)
	}
	// An ask with another reason has nothing to trust, whatever is sent.
	done = ask(s, ctx, chat, at("tool report; git push origin x", dir))
	step = pending(t, s, chat.ID)
	if step.Trust != "" {
		t.Fatal("offered beside a push")
	}
	if _, err := s.DecidePermission(chat.ID, map[string]any{"approvalId": step.ID, "decision": "trust", "trust": "tool report"}); err == nil {
		t.Fatal("trusted a push")
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
	answered(t, done)
	// The person's list in Settings.
	edit := func(body map[string]any) error { _, err := s.Handle(ctx, "POST", "", "permissions", body); return err }
	if err := edit(map[string]any{"untrust": "tool report", "trust": "tool cache warmup"}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{{"trust": "tool *"}, {"trust": "tool publish"}, {"untrust": "tool report"}, {}, {"trust": "tool x", "revoke": "y"}, {"trusted": []any{"tool"}}} {
		if edit(body) == nil {
			t.Fatalf("accepted %v", body)
		}
	}
	if rows, _ := s.Trusted(); strings.Join(rows, ",") != "tool cache warmup" {
		t.Fatalf("list: %v", rows)
	}
	if err := edit(map[string]any{"untrust": "tool cache warmup"}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.Trusted(); len(rows) != 0 {
		t.Fatalf("list: %v", rows)
	}
}

// Settings are what agents can propose or send, so the list is not one of them.
func TestSettingsCannotCarryTrustedCommands(t *testing.T) {
	s, chat, dir := trustFixture(t)
	service := task.ConfigurationService{Store: s.Store}
	config, _ := service.Read()
	agent := obj(config.Value["workspaceAgent"])
	for _, key := range []string{"trusted", "trustedCommands", "trust"} {
		agent[key], config.Value[key] = []any{"tool report"}, []any{"tool report"}
	}
	saved, err := service.Replace(config.Revision, config.Value)
	if err == nil {
		if raw, _ := json.Marshal(saved.Value); strings.Contains(string(raw), "tool report") {
			t.Fatal("settings kept a trusted command")
		}
	}
	for _, definition := range tools() {
		if raw, _ := json.Marshal(definition); strings.Contains(string(raw), "permission:trusted") {
			t.Fatalf("%s reaches the list", definition.Name)
		}
	}
	patience(t, 20*time.Millisecond, 20*time.Millisecond)
	if o := answered(t, ask(s, context.Background(), chat, at("tool report", dir))); o.decision != "deny" {
		t.Fatal("a setting trusted a command")
	}
	// A stored record with entries nobody could have added is ignored too.
	if err := s.Store.SetMeta(trustedKey, `["tool *","sh","tool publish","*"]`); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.Trusted(); len(rows) != 0 {
		t.Fatalf("%v", rows)
	}
}

// With the strict setting, a runner's whole phrase can be trusted, and only that phrase.
func TestAnEnvironmentRunnerIsTrustedAsAWholePhrase(t *testing.T) {
	const phrase, direnv = "shadowenv exec -- tool test", "direnv exec . tool test"
	for command, want := range map[string]string{"shadowenv exec -- tool test --fast": phrase, "direnv exec . tool test": direnv, "shadowenv exec -- env A=1 tool test": "", "shadowenv exec -- ./tool test": "", "shadowenv exec --dir /x -- tool test": "", "direnv exec /x tool test": "", "env A=1 shadowenv exec -- tool test": "", "npx tool test": ""} {
		if v := shellVerdict(command); want != "" && (v.Decision != verdictConfirm || offeredTrust(v.Steps) != want) || want == "" && v.Decision != verdictAllow && offeredTrust(v.Steps) != "" {
			t.Errorf("%s: %s offers %q", command, v.Decision, offeredTrust(v.Steps))
		}
	}
	if shellVerdictTrusting("shadowenv exec -- tool test --fast", phrase).Decision != verdictAllow {
		t.Error("the trusted phrase still asks")
	}
	for command, entry := range map[string]string{"tool test": phrase, "shadowenv exec -- tool test": "tool test", "direnv exec . tool test": phrase, "shadowenv exec -- tool other": phrase, "shadowenv exec -- tool test --publish": phrase, "shadowenv exec -- tool test > ~/x": phrase} {
		if shellVerdictTrusting(command, entry).Decision == verdictAllow {
			t.Errorf("%q let through %q", entry, command)
		}
	}
	for _, line := range []string{"shadowenv exec --", "shadowenv exec -- git push", "shadowenv exec -- tool publish", "shadowenv exec -- shadowenv exec -- tool x", "direnv exec /x tool test", "shadowenv exec -- *"} {
		if entry, err := parseTrusted(line); err == nil {
			t.Errorf("accepted %q as %q", line, entry)
		}
	}
}

func TestAskingAboutUnfamiliarCommandsIsOffUntilThePersonTurnsItOn(t *testing.T) {
	s, chat, dir := trustFixture(t)
	ctx := context.Background()
	if err := s.Store.DeleteMeta(unfamiliarKey); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, ask(s, ctx, chat, at("tool report", dir))); o.decision != "allow" {
		t.Fatalf("asks by default: %#v", o)
	}
	set := func(body map[string]any) error { _, err := s.Handle(ctx, "POST", "", "permissions", body); return err }
	for _, body := range []map[string]any{{"askUnfamiliar": "yes"}, {"askUnfamiliar": true, "trust": "tool x"}} {
		if set(body) == nil {
			t.Fatalf("accepted %v", body)
		}
	}
	if err := set(map[string]any{"askUnfamiliar": true}); err != nil {
		t.Fatal(err)
	}
	done := ask(s, ctx, chat, at("tool report", dir))
	step := pending(t, s, chat.ID)
	if step.Trust != "tool report" {
		t.Fatalf("%#v", step)
	}
	decide(t, s, chat.ID, map[string]any{"approvalId": step.ID, "decision": "deny"})
	answered(t, done)
	if err := set(map[string]any{"askUnfamiliar": false}); err != nil {
		t.Fatal(err)
	}
	if o := answered(t, ask(s, ctx, chat, at("tool report", dir))); o.decision != "allow" {
		t.Fatalf("%#v", o)
	}
	patience(t, 20*time.Millisecond, 20*time.Millisecond)
	if o := answered(t, ask(s, ctx, chat, at("tool pr create", dir))); o.decision != "deny" {
		t.Fatal("opening a pull request did not ask")
	}
}

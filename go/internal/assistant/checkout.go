package assistant

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A task operator's turn reads its task's checkout freely, even while Relay runs a stage there.
// Its first step that could change the checkout reserves it (WorkspaceReserver) for the rest of the
// turn: refused while Relay is working on the task, and once held, Relay starts no job of the task
// until the turn ends. Deciding "could change" errs towards yes; a wrong yes only takes the
// reservation a little early.

// checkoutClaim is one turn's reservation of its task's checkout, taken on first need.
type checkoutClaim struct {
	mu       sync.Mutex
	reserver WorkspaceReserver
	taskID   string
	release  func()
}

// claimWait bounds how long a step waits for another operator chat on the same task to finish its
// turn before it is refused.
var claimWait = 30 * time.Second

func (c *checkoutClaim) take(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.release != nil {
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, claimWait)
	defer cancel()
	release, err := c.reserver.ReserveWorkspace(waitCtx, c.taskID)
	if err != nil {
		if ctx.Err() == nil && waitCtx.Err() != nil {
			return errorString("another operator chat on this task is changing its checkout; try again when its turn ends")
		}
		return err
	}
	c.release = release
	return nil
}

func (c *checkoutClaim) done() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.release != nil {
		c.release()
		c.release = nil
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

// startClaim prepares the turn's reservation for a task chat; finish releases it.
func (s *Service) startClaim(chat Chat) (finish func()) {
	reserver, ok := s.Actions.(WorkspaceReserver)
	if chat.TaskID == "" || !ok {
		return func() {}
	}
	claim := &checkoutClaim{reserver: reserver, taskID: chat.TaskID}
	s.pmu.Lock()
	if s.claims == nil {
		s.claims = map[string]*checkoutClaim{}
	}
	s.claims[chat.ID] = claim
	s.pmu.Unlock()
	return func() {
		s.pmu.Lock()
		if s.claims[chat.ID] == claim {
			delete(s.claims, chat.ID)
		}
		s.pmu.Unlock()
		claim.done()
	}
}

// claimFor reserves the checkout before a step that could change it runs. It returns why not when
// the checkout cannot be reserved now.
func (s *Service) claimFor(ctx context.Context, chat Chat, tool string, input map[string]any) error {
	s.pmu.Lock()
	claim := s.claims[chat.ID]
	s.pmu.Unlock()
	if claim == nil || !changesCheckout(tool, input) {
		return nil
	}
	return claim.take(ctx)
}

var readOnlyTools = map[string]bool{"Read": true, "Glob": true, "Grep": true, "LS": true, "WebFetch": true, "WebSearch": true, "TodoWrite": true, "TodoRead": true, "Task": true, "Agent": true, "ToolSearch": true, "ExitPlanMode": true, "BashOutput": true, "KillShell": true, "KillBash": true, "ListMcpResourcesTool": true, "ReadMcpResourceTool": true}

// changesCheckout reports whether a tool call could change files or Git state in the checkout.
// Other MCP servers' tools act outside the checkout; outward steps are confirmed separately.
func changesCheckout(tool string, input map[string]any) bool {
	switch {
	case readOnlyTools[tool], strings.HasPrefix(tool, "mcp__"):
		return false
	case tool == "Bash" || tool == "PowerShell":
		return shellChangesCheckout(text(input["command"]))
	}
	return true
}

// Redirections that write nowhere in the checkout.
var harmlessRedirects = strings.NewReplacer("2>&1", "", "1>&2", "", ">&2", "", "&>/dev/null", "", "2>/dev/null", "", ">/dev/null", "", "> /dev/null", "", "2> /dev/null", "")

var readCommands = map[string]bool{"cat": true, "head": true, "tail": true, "less": true, "more": true, "wc": true, "grep": true, "egrep": true, "fgrep": true, "rg": true, "ag": true, "ls": true, "tree": true, "fd": true, "stat": true, "file": true, "du": true, "df": true, "pwd": true, "echo": true, "printf": true, "which": true, "type": true, "command": true, "whereis": true, "printenv": true, "date": true, "uname": true, "whoami": true, "id": true, "hostname": true, "ps": true, "jq": true, "uniq": true, "cut": true, "tr": true, "column": true, "diff": true, "cmp": true, "comm": true, "basename": true, "dirname": true, "realpath": true, "readlink": true, "true": true, "false": true, "test": true, "[": true, "sleep": true, "awk": true, "xxd": true, "od": true, "hexdump": true, "md5": true, "md5sum": true, "shasum": true, "sha256sum": true, "nl": true, "tac": true, "rev": true, "fold": true, "seq": true, "cd": true, "gh": true, "curl": true, "wget": true}

var readGit = map[string]bool{"status": true, "log": true, "diff": true, "show": true, "rev-parse": true, "ls-files": true, "ls-tree": true, "blame": true, "grep": true, "describe": true, "cat-file": true, "merge-base": true, "rev-list": true, "shortlog": true, "for-each-ref": true, "show-ref": true, "name-rev": true, "whatchanged": true, "count-objects": true, "check-ignore": true, "var": true, "help": true, "version": true, "range-diff": true}

func shellChangesCheckout(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	if strings.ContainsAny(harmlessRedirects.Replace(command), ">") {
		return true
	}
	commands, err := shellCommands(command)
	if err != nil {
		return true
	}
	for _, argv := range commands {
		if argvChangesCheckout(unwrap(argv)) {
			return true
		}
	}
	return false
}

func argvChangesCheckout(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	args := argv[1:]
	has := func(options ...string) bool {
		for _, arg := range args {
			for _, option := range options {
				if arg == option || strings.HasPrefix(arg, option+"=") {
					return true
				}
			}
		}
		return false
	}
	switch argv[0] {
	case "git":
		return gitChangesCheckout(args)
	case "gh":
		// Pull requests, issues and the API are outside the checkout; these write into it.
		return len(args) > 1 && (args[0] == "pr" && args[1] == "checkout" || args[0] == "repo" && (args[1] == "clone" || args[1] == "sync") || args[1] == "download" || args[0] == "gist" && args[1] == "clone")
	case "curl", "wget":
		return has("-o", "-O", "--output", "--remote-name", "--output-document", "-P", "--directory-prefix")
	case "sed":
		for _, arg := range args {
			if arg == "-i" || strings.HasPrefix(arg, "-i") || strings.HasPrefix(arg, "--in-place") || strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "i") {
				return true
			}
		}
		return false
	case "find":
		return has("-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls")
	case "sort":
		return has("-o", "--output")
	case "awk":
		// awk can write files from its program (print > "f", system()).
		for _, arg := range args {
			if strings.Contains(arg, "system") || strings.Contains(arg, ">") {
				return true
			}
		}
		return false
	}
	return !readCommands[argv[0]]
}

func gitChangesCheckout(args []string) bool {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option := args[0]
		args = args[1:]
		if (option == "-C" || option == "-c" || option == "--git-dir" || option == "--work-tree" || option == "--namespace") && len(args) > 0 {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return false
	}
	sub, rest := args[0], args[1:]
	plain := []string{}
	for _, arg := range rest {
		if !strings.HasPrefix(arg, "-") {
			plain = append(plain, arg)
		}
	}
	flag := func(options ...string) bool {
		for _, arg := range rest {
			for _, option := range options {
				if arg == option {
					return true
				}
			}
		}
		return false
	}
	switch {
	case readGit[sub]:
		return false
	case sub == "branch":
		return len(plain) > 0 && !flag("--list", "-l", "--contains", "--merged", "--no-merged", "--points-at")
	case sub == "tag":
		return len(plain) > 0 && !flag("--list", "-l", "--contains", "--merged", "--no-merged", "--points-at")
	case sub == "remote":
		return len(rest) > 0 && rest[0] != "-v" && rest[0] != "show" && rest[0] != "get-url"
	case sub == "config":
		return !flag("--get", "--get-all", "--get-regexp", "--list", "-l", "--show-origin")
	case sub == "stash":
		return len(rest) == 0 || rest[0] != "list" && rest[0] != "show"
	case sub == "worktree":
		return len(rest) == 0 || rest[0] != "list"
	case sub == "reflog":
		return len(rest) > 0 && rest[0] != "show"
	}
	return true
}

// unwrap removes leading environment assignments and commands that only run another command.
func unwrap(argv []string) []string {
	for len(argv) > 0 {
		if assignment.MatchString(argv[0]) {
			argv = argv[1:]
			continue
		}
		name := filepath.Base(argv[0])
		switch name {
		case "sudo", "doas", "command", "builtin", "exec", "nohup", "time", "caffeinate", "chronic", "unbuffer", "stdbuf", "nice", "ionice", "timeout", "gtimeout", "env", "xargs", "then", "do", "else", "elif", "if", "while", "until", "!", "{", "watch":
			argv = argv[1:]
			// Skip the wrapper's own options and their values.
			for len(argv) > 0 && (strings.HasPrefix(argv[0], "-") || (name == "env" && assignment.MatchString(argv[0]))) {
				option := argv[0]
				argv = argv[1:]
				if len(argv) > 0 && ((name == "sudo" && (option == "-u" || option == "-g")) || (name == "env" && (option == "-u" || option == "-C")) || (name == "nice" && option == "-n") || (name == "xargs" && (option == "-I" || option == "-n" || option == "-P" || option == "-L" || option == "-d")) || (name == "stdbuf") || (name == "watch" && option == "-n")) {
					if name != "stdbuf" {
						argv = argv[1:]
					}
				}
			}
			if (name == "timeout" || name == "gtimeout") && len(argv) > 0 {
				argv = argv[1:]
			}
			continue
		}
		argv[0] = name
		return argv
	}
	return argv
}

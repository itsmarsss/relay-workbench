package assistant

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
)

// The operator runs with the person's own tools. Each tool call passes Relay's check first (a
// PreToolUse hook, see permission.go): reads and local edits run, outward or irreversible steps
// wait for the person to allow them in the chat, and a few never run. Shell commands are read as
// argument lists, never executed or expanded, so a step hidden in a pipeline, a subshell, a
// command substitution or `sh -c` is still found.

const (
	verdictAllow   = "allow"
	verdictConfirm = "confirm"
	verdictBlock   = "block"
)

type verdict struct {
	Decision string `json:"decision"`
	// Rule names what matched ("git push"); it is also what "allow for this chat" remembers.
	Rule string `json:"rule,omitempty"`
	// Why, in the person's words.
	Reason string `json:"reason,omitempty"`
}

func allowed() verdict { return verdict{Decision: verdictAllow} }

// stricter keeps the more cautious of two verdicts; the first one found wins a tie.
func stricter(a, b verdict) verdict {
	rank := map[string]int{verdictAllow: 0, verdictConfirm: 1, verdictBlock: 2}
	if rank[b.Decision] > rank[a.Decision] {
		return b
	}
	return a
}

// confirmRule is one configured command prefix ("deploytool ship") or tool pattern
// ("mcp__chat__send_*"). A leading "!" blocks it instead of asking.
type confirmRule struct {
	words []string
	tool  *regexp.Regexp
	block bool
	text  string
}

func parseRules(lines []string) []confirmRule {
	rules := []confirmRule{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		block := strings.HasPrefix(line, "!")
		line = strings.TrimSpace(strings.TrimPrefix(line, "!"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := confirmRule{block: block, text: line}
		if strings.HasPrefix(line, "mcp__") && !strings.ContainsAny(line, " \t") {
			pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(line), `\*`, ".*") + "$"
			rule.tool = regexp.MustCompile(pattern)
		} else {
			rule.words = strings.Fields(line)
		}
		rules = append(rules, rule)
	}
	return rules
}

// classify decides one tool call. Rules come from settings (workspaceAgent.confirmCommands).
func classify(tool string, input map[string]any, rules []confirmRule) verdict {
	switch {
	case tool == "Bash" || tool == "PowerShell":
		return classifyShell(text(input["command"]), rules)
	case strings.HasPrefix(tool, "mcp__relay__"):
		return classifyRelay(strings.TrimPrefix(tool, "mcp__relay__"), input)
	case strings.HasPrefix(tool, "mcp__"):
		for _, rule := range rules {
			if rule.tool != nil && rule.tool.MatchString(tool) {
				if rule.block {
					return verdict{verdictBlock, rule.text, "Blocked in Relay's settings."}
				}
				return verdict{verdictConfirm, tool, "Listed in Relay's settings as needing confirmation."}
			}
		}
		return classifyExternalTool(tool)
	}
	return allowed()
}

// Relay's own task actions: the person's decisions (approve, accept, publish, resolve, delete) and
// the ones that push or throw work away ask first.
func classifyRelay(name string, input map[string]any) verdict {
	if name == "update_notebook" {
		return verdict{verdictConfirm, "relay update_notebook", "Replaces a personal notebook and its pinned links."}
	}
	if name != "run_task_action" {
		return allowed()
	}
	action := text(input["action"])
	if operation := gatedOperations[action]; operation != "" {
		return verdict{verdictConfirm, "relay " + action, gatedReasons[operation]}
	}
	switch action {
	case "update_branch":
		return verdict{verdictConfirm, "relay update_branch", "Updates the task's branch with main and pushes a clean merge."}
	case "push_branch_update":
		return verdict{verdictConfirm, "relay push_branch_update", "Pushes the resolved branch update."}
	case "discard_update":
		return verdict{verdictConfirm, "relay discard_update", "Throws away the branch update in progress."}
	}
	return allowed()
}

var readVerbs = map[string]bool{"get": true, "list": true, "search": true, "read": true, "query": true, "fetch": true, "view": true, "describe": true, "find": true, "inspect": true, "lookup": true, "show": true, "stats": true, "status": true, "info": true, "whoami": true, "who": true, "explain": true, "estimate": true, "parse": true, "check": true, "diff": true, "compare": true, "download": true, "export": true, "count": true, "browse": true}
var writeVerbs = map[string]bool{"create": true, "post": true, "send": true, "publish": true, "merge": true, "delete": true, "remove": true, "push": true, "update": true, "edit": true, "comment": true, "reply": true, "submit": true, "approve": true, "close": true, "write": true, "upload": true, "cancel": true, "archive": true, "transfer": true, "move": true, "rename": true, "set": true, "add": true, "invite": true, "share": true, "deploy": true, "run": true, "trigger": true, "execute": true, "schedule": true, "mark": true, "apply": true, "replace": true, "insert": true, "complete": true, "save": true, "import": true, "clone": true, "extend": true, "react": true, "assign": true, "resolve": true, "dismiss": true, "request": true, "start": true, "stop": true, "restart": true, "rerun": true, "retry": true, "revert": true, "batch": true, "format": true, "sort": true, "clear": true, "quick": true, "upgrade": true, "generate": true}

var camel = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// Another MCP server's tool: one that reads runs; one that writes, sends or changes something
// outside this machine asks first. Unknown verbs ask too.
func classifyExternalTool(tool string) verdict {
	parts := strings.SplitN(tool, "__", 3)
	name := tool
	if len(parts) == 3 {
		name = parts[2]
	}
	words := strings.FieldsFunc(strings.ToLower(camel.ReplaceAllString(name, "${1}_${2}")), func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	// The first verb names the action: get_pull_request reads, create_pull_request writes.
	for _, word := range words {
		if readVerbs[word] {
			return allowed()
		}
		if writeVerbs[word] {
			return verdict{verdictConfirm, tool, "This tool can change things outside this machine."}
		}
	}
	return verdict{verdictConfirm, tool, "Relay cannot tell whether this tool only reads."}
}

func classifyShell(command string, rules []confirmRule) verdict {
	if strings.TrimSpace(command) == "" {
		return allowed()
	}
	commands, err := shellCommands(command, 0)
	if err != nil {
		return verdict{verdictConfirm, "unreadable command", "Relay could not read this command (" + err.Error() + ")."}
	}
	result := allowed()
	for _, argv := range commands {
		result = stricter(result, classifyArgv(argv, rules))
		if result.Decision == verdictBlock {
			return result
		}
	}
	return result
}

// classifyArgv checks one simple command, after wrappers (env, sudo, timeout…) are removed.
func classifyArgv(argv []string, rules []confirmRule) verdict {
	argv = unwrap(argv)
	if len(argv) == 0 {
		return allowed()
	}
	result := allowed()
	for _, rule := range rules {
		if rule.words != nil && matchesWords(argv, rule.words) {
			if rule.block {
				return verdict{verdictBlock, rule.text, "Blocked in Relay's settings."}
			}
			result = stricter(result, verdict{verdictConfirm, rule.text, "Listed in Relay's settings as needing confirmation."})
		}
	}
	name := argv[0]
	switch name {
	case "git":
		result = stricter(result, classifyGit(argv[1:]))
	case "gh":
		result = stricter(result, classifyGH(argv[1:]))
	case "curl", "wget", "http", "https", "xh":
		result = stricter(result, classifyHTTPClient(name, argv[1:]))
	case "rm":
		for _, arg := range argv[1:] {
			if arg == "--recursive" || (strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, "rR")) {
				result = stricter(result, verdict{verdictConfirm, "rm -r", "Deletes files and directories recursively."})
				break
			}
		}
	}
	return result
}

// matchesWords matches a rule's words against the command's leading non-option words; "*" is any
// one word.
func matchesWords(argv, words []string) bool {
	plain := []string{}
	for _, arg := range argv {
		if !strings.HasPrefix(arg, "-") {
			plain = append(plain, arg)
		}
	}
	if len(plain) < len(words) {
		return false
	}
	for i, word := range words {
		if word != "*" && word != plain[i] {
			return false
		}
	}
	return true
}

func classifyGit(args []string) verdict {
	// Global options come before the subcommand: -C <path>, -c <name=value>, --git-dir=…
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option := args[0]
		args = args[1:]
		if (option == "-C" || option == "-c" || option == "--git-dir" || option == "--work-tree" || option == "--namespace" || option == "--exec-path" || option == "--config-env") && len(args) > 0 {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return allowed()
	}
	sub, rest := args[0], args[1:]
	has := func(options ...string) bool {
		for _, arg := range rest {
			for _, option := range options {
				if arg == option || strings.HasPrefix(option, "--") && strings.HasPrefix(arg, option+"=") {
					return true
				}
			}
		}
		return false
	}
	shortFlag := func(letter string) bool {
		for _, arg := range rest {
			if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg[1:], letter) {
				return true
			}
		}
		return false
	}
	switch sub {
	case "push":
		if has("--force", "--force-with-lease", "--force-if-includes", "--mirror") || shortFlag("f") {
			return verdict{verdictBlock, "git push --force", "Force pushes are blocked in Relay chats; run one yourself if you mean it."}
		}
		for _, arg := range rest {
			if strings.HasPrefix(arg, "+") {
				return verdict{verdictBlock, "git push --force", "A + refspec force pushes; force pushes are blocked in Relay chats."}
			}
		}
		if has("--delete") || shortFlag("d") {
			return verdict{verdictConfirm, "git push --delete", "Deletes a branch or tag on the remote."}
		}
		for _, arg := range rest {
			if strings.HasPrefix(arg, ":") && len(arg) > 1 {
				return verdict{verdictConfirm, "git push --delete", "Deletes a branch or tag on the remote."}
			}
		}
		return verdict{verdictConfirm, "git push", "Pushes commits to a remote."}
	case "send-email", "request-pull":
		return verdict{verdictConfirm, "git " + sub, "Sends changes to other people."}
	case "reset":
		if has("--hard", "--merge", "--keep") {
			return verdict{verdictConfirm, "git reset --hard", "Discards uncommitted work."}
		}
	case "clean":
		if has("--force") || shortFlag("f") {
			return verdict{verdictConfirm, "git clean", "Deletes untracked files."}
		}
	case "checkout", "switch":
		if has("--force", "--discard-changes") || (sub == "checkout" && shortFlag("f")) {
			return verdict{verdictConfirm, "git " + sub + " --force", "Discards uncommitted work."}
		}
		if sub == "checkout" && has("--", ".") {
			for i, arg := range rest {
				if arg == "--" && i+1 < len(rest) {
					return verdict{verdictConfirm, "git checkout -- <paths>", "Discards uncommitted changes to these files."}
				}
			}
		}
	case "restore":
		if !has("--staged") || has("--worktree") {
			return verdict{verdictConfirm, "git restore", "Discards uncommitted changes to these files."}
		}
	case "branch":
		if has("-D", "--delete") && (has("-D") || has("--force") || shortFlag("f")) {
			return verdict{verdictConfirm, "git branch -D", "Deletes a branch that may hold unmerged work."}
		}
	case "stash":
		if len(rest) > 0 && (rest[0] == "drop" || rest[0] == "clear") {
			return verdict{verdictConfirm, "git stash " + rest[0], "Deletes stashed work."}
		}
	case "tag":
		if has("-d", "--delete") {
			return verdict{verdictConfirm, "git tag --delete", "Deletes a tag."}
		}
	case "worktree":
		if len(rest) > 0 && rest[0] == "remove" {
			return verdict{verdictConfirm, "git worktree remove", "Deletes a checkout."}
		}
	case "filter-branch", "filter-repo":
		return verdict{verdictConfirm, "git " + sub, "Rewrites history."}
	}
	return allowed()
}

var ghWrites = map[string]map[string]bool{
	"pr":       {"create": true, "ready": true, "edit": true, "comment": true, "review": true, "close": true, "reopen": true, "lock": true, "unlock": true, "update-branch": true, "revert": true},
	"issue":    {"create": true, "comment": true, "edit": true, "close": true, "reopen": true, "delete": true, "transfer": true, "lock": true, "unlock": true, "pin": true, "unpin": true, "develop": true},
	"release":  {"create": true, "delete": true, "edit": true, "upload": true, "delete-asset": true},
	"repo":     {"create": true, "delete": true, "edit": true, "rename": true, "archive": true, "unarchive": true, "fork": true, "sync": true, "deploy-key": true},
	"workflow": {"run": true, "enable": true, "disable": true},
	"run":      {"rerun": true, "cancel": true, "delete": true},
	"secret":   {"set": true, "delete": true},
	"variable": {"set": true, "delete": true},
	"label":    {"create": true, "edit": true, "delete": true, "clone": true},
	"gist":     {"create": true, "edit": true, "delete": true, "rename": true},
	"cache":    {"delete": true},
	"ruleset":  {},
	"project":  {"create": true, "edit": true, "delete": true, "close": true, "copy": true, "item-add": true, "item-archive": true, "item-create": true, "item-delete": true, "item-edit": true, "field-create": true, "field-delete": true, "link": true, "unlink": true, "mark-template": true},
}

func classifyGH(args []string) verdict {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option := args[0]
		args = args[1:]
		if (option == "-R" || option == "--repo" || option == "--hostname") && len(args) > 0 {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return allowed()
	}
	group := args[0]
	sub := ""
	for _, arg := range args[1:] {
		if !strings.HasPrefix(arg, "-") {
			sub = arg
			break
		}
	}
	if group == "pr" && sub == "merge" {
		return verdict{verdictBlock, "gh pr merge", "Merging pull requests is blocked in Relay chats; merge it yourself."}
	}
	if group == "api" {
		return classifyGHAPI(args[1:])
	}
	if group == "auth" && (sub == "logout" || sub == "refresh" || sub == "setup-git" || sub == "switch") {
		return verdict{verdictConfirm, "gh auth " + sub, "Changes how this machine signs in to GitHub."}
	}
	if writes, ok := ghWrites[group]; ok && writes[sub] {
		return verdict{verdictConfirm, "gh " + group + " " + sub, ghReason(group, sub)}
	}
	return allowed()
}

func ghReason(group, sub string) string {
	switch {
	case group == "pr" && sub == "create":
		return "Opens a pull request."
	case group == "pr" && sub == "ready":
		return "Marks the pull request ready for review."
	case sub == "comment" || sub == "review":
		return "Posts to GitHub."
	}
	return "Changes something on GitHub."
}

// gh api reads with GET unless a method is set or fields are sent (which make it a POST).
func classifyGHAPI(args []string) verdict {
	method := ""
	fields := false
	endpoint := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() string {
			if eq := strings.IndexByte(arg, '='); eq > 0 && strings.HasPrefix(arg, "--") {
				return arg[eq+1:]
			}
			if len(arg) > 2 && !strings.HasPrefix(arg, "--") {
				return arg[2:]
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case arg == "-X" || arg == "--method" || strings.HasPrefix(arg, "--method=") || (strings.HasPrefix(arg, "-X") && len(arg) > 2):
			method = strings.ToUpper(value())
		case arg == "-f" || arg == "-F" || arg == "--field" || arg == "--raw-field" || arg == "--input" || strings.HasPrefix(arg, "--field=") || strings.HasPrefix(arg, "--raw-field=") || strings.HasPrefix(arg, "--input="):
			fields = true
			value()
		case (strings.HasPrefix(arg, "-f") || strings.HasPrefix(arg, "-F")) && len(arg) > 2:
			fields = true
		case arg == "-H" || arg == "--header" || arg == "-q" || arg == "--jq" || arg == "-t" || arg == "--template" || arg == "--cache" || arg == "--hostname" || arg == "-p" || arg == "--preview":
			value()
		case !strings.HasPrefix(arg, "-") && endpoint == "":
			endpoint = arg
		}
	}
	if method == "" && fields {
		method = "POST"
	}
	if endpoint == "graphql" && fields {
		// A GraphQL query is sent as a POST too; only a mutation writes, but Relay does not parse
		// GraphQL, so it asks unless the method is GET.
		if method == "GET" {
			return allowed()
		}
		return verdict{verdictConfirm, "gh api (write)", "Sends a GraphQL request that may change something on GitHub."}
	}
	if method == "" || method == "GET" || method == "HEAD" {
		return allowed()
	}
	return verdict{verdictConfirm, "gh api (write)", "Sends a " + method + " request to the GitHub API."}
}

func classifyHTTPClient(name string, args []string) verdict {
	for i, arg := range args {
		lower := strings.ToLower(arg)
		switch {
		case arg == "-X" || arg == "--request" || lower == "--method":
			if i+1 < len(args) {
				method := strings.ToUpper(args[i+1])
				if method != "GET" && method != "HEAD" && method != "OPTIONS" {
					return verdict{verdictConfirm, name + " (write)", "Sends a " + method + " request."}
				}
			}
		case strings.HasPrefix(arg, "-X") && len(arg) > 2:
			method := strings.ToUpper(arg[2:])
			if method != "GET" && method != "HEAD" && method != "OPTIONS" {
				return verdict{verdictConfirm, name + " (write)", "Sends a " + method + " request."}
			}
		case arg == "-d" || arg == "-F" || arg == "-T" || strings.HasPrefix(arg, "--data") || arg == "--form" || strings.HasPrefix(arg, "--form-") || arg == "--json" || arg == "--upload-file" || strings.HasPrefix(arg, "--post-") || (strings.HasPrefix(arg, "-d") && len(arg) > 2):
			return verdict{verdictConfirm, name + " (write)", "Sends data to a server."}
		}
	}
	return allowed()
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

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

// shellCommands splits a shell command line into its simple commands' argument lists. Quotes and
// escapes are honoured; substitutions and `sh -c`/`eval` bodies are read as further commands.
// Nothing is expanded or run.
func shellCommands(source string, depth int) ([][]string, error) {
	if depth > 6 {
		return nil, errors.New("nested too deeply")
	}
	commands := [][]string{}
	nested := []string{}
	current := []string{}
	word := strings.Builder{}
	inWord := false
	redirect := false
	endWord := func() {
		if inWord {
			if redirect {
				redirect = false
			} else {
				current = append(current, word.String())
			}
			word.Reset()
			inWord = false
		}
	}
	endCommand := func() {
		endWord()
		redirect = false
		if len(current) > 0 {
			commands = append(commands, current)
		}
		current = []string{}
	}
	runes := []rune(source)
	// substitution reads a $( … ) body from i (just after the opening parenthesis) and returns
	// the index of its closing parenthesis.
	substitution := func(i int) (int, error) {
		depth, quote := 1, rune(0)
		for j := i; j < len(runes); j++ {
			r := runes[j]
			switch {
			case quote == '\'':
				if r == '\'' {
					quote = 0
				}
			case r == '\\':
				j++
			case quote == '"':
				if r == '"' {
					quote = 0
				}
			case r == '\'' || r == '"':
				quote = r
			case r == '(':
				depth++
			case r == ')':
				depth--
				if depth == 0 {
					nested = append(nested, string(runes[i:j]))
					return j, nil
				}
			}
		}
		return 0, errors.New("unclosed $(")
	}
	backtick := func(i int) (int, error) {
		for j := i; j < len(runes); j++ {
			if runes[j] == '\\' {
				j++
				continue
			}
			if runes[j] == '`' {
				nested = append(nested, string(runes[i:j]))
				return j, nil
			}
		}
		return 0, errors.New("unclosed backtick")
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\':
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' {
					word.WriteRune(runes[i])
					inWord = true
				}
			}
		case r == '\'':
			inWord = true
			closing := -1
			for j := i + 1; j < len(runes); j++ {
				if runes[j] == '\'' {
					closing = j
					break
				}
			}
			if closing < 0 {
				return nil, errors.New("unclosed quote")
			}
			word.WriteString(string(runes[i+1 : closing]))
			i = closing
		case r == '"':
			inWord = true
			closed := false
			for i++; i < len(runes); i++ {
				c := runes[i]
				if c == '\\' && i+1 < len(runes) && strings.ContainsRune("\"\\$`\n", runes[i+1]) {
					i++
					word.WriteRune(runes[i])
					continue
				}
				if c == '"' {
					closed = true
					break
				}
				if c == '$' && i+1 < len(runes) && runes[i+1] == '(' {
					end, err := substitution(i + 2)
					if err != nil {
						return nil, err
					}
					word.WriteString("$(…)")
					i = end
					continue
				}
				if c == '`' {
					end, err := backtick(i + 1)
					if err != nil {
						return nil, err
					}
					word.WriteString("$(…)")
					i = end
					continue
				}
				word.WriteRune(c)
			}
			if !closed {
				return nil, errors.New("unclosed quote")
			}
		case r == '$' && i+1 < len(runes) && runes[i+1] == '(':
			end, err := substitution(i + 2)
			if err != nil {
				return nil, err
			}
			word.WriteString("$(…)")
			inWord = true
			i = end
		case r == '`':
			end, err := backtick(i + 1)
			if err != nil {
				return nil, err
			}
			word.WriteString("$(…)")
			inWord = true
			i = end
		case (r == '<' || r == '>') && i+1 < len(runes) && runes[i+1] == '(':
			// Process substitution: its body is another command.
			end, err := substitution(i + 2)
			if err != nil {
				return nil, err
			}
			endWord()
			i = end
		case r == '#' && !inWord:
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			endCommand()
		case r == ';' || r == '&' || r == '|' || r == '\n' || r == '(' || r == ')':
			endCommand()
		case r == '<' || r == '>':
			// A redirection: neither a descriptor number before it (2>) nor its target is one of
			// the command's arguments.
			if inWord && isDigits(word.String()) {
				word.Reset()
				inWord = false
			}
			endWord()
			for i+1 < len(runes) && (runes[i+1] == '>' || runes[i+1] == '&' || runes[i+1] == '|' || runes[i+1] == '<') {
				i++
			}
			redirect = true
		case r == ' ' || r == '\t':
			endWord()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	endCommand()
	// sh -c 'body', bash -lc "body", eval body: the body is more commands.
	for _, argv := range commands {
		argv = unwrap(append([]string{}, argv...))
		if len(argv) == 0 {
			continue
		}
		switch argv[0] {
		case "sh", "bash", "zsh", "dash", "ksh", "fish":
			for i, arg := range argv[1:] {
				if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c") && i+2 < len(argv) {
					nested = append(nested, argv[i+2])
					break
				}
			}
		case "eval":
			nested = append(nested, strings.Join(argv[1:], " "))
		}
	}
	for _, body := range nested {
		inner, err := shellCommands(body, depth+1)
		if err != nil {
			return nil, err
		}
		commands = append(commands, inner...)
	}
	return commands, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

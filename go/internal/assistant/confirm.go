package assistant

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// The operator runs with the person's own tools. Each tool call passes Relay's check first (a
// PreToolUse hook, see permission.go): reads and local edits run, outward or irreversible steps
// wait for the person to allow them, and a few never run. Shell commands are read (shell.go),
// never executed or expanded, so a step hidden in a pipeline, a subshell, a substitution or
// `sh -c` is still found, and a command Relay cannot read asks.
//
// The rules live in this file and in confirm_shell.go. Nothing in a repository, an issue or a web
// page is an input to them: only the call itself and the person's own settings are.

const (
	verdictAllow   = "allow"
	verdictConfirm = "confirm"
	verdictBlock   = "block"
)

// askStep is one thing a call would do that needs the person.
type askStep struct {
	// Rule names what matched ("git push").
	Rule string `json:"rule"`
	// What will happen, where, and whether it can be undone: together, the ask's one line.
	What  string `json:"what"`
	Where string `json:"where,omitempty"`
	Undo  string `json:"undo,omitempty"`
	// Remember is the kind of step one answer may cover for a while (grants.go). It is set only
	// for steps known to stay on this machine; empty means the person answers every time.
	Remember string `json:"remember,omitempty"`
	// Trust is the entry "don't ask again" would save (trusted.go). It is set only when the
	// program not being recognised is the reason for this step.
	Trust string `json:"trust,omitempty"`
}

type verdict struct {
	Decision string    `json:"decision"`
	Rule     string    `json:"rule,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Steps    []askStep `json:"steps,omitempty"`
	// Fix tells the agent how to write a refused step so that Relay can check it.
	Fix string `json:"-"`
	// Unsure marks a call that runs in an operator chat but is more than a plain read or a Git
	// step: it runs project code, writes files, uses the network or touches a login (DirectHook).
	Unsure bool `json:"-"`
}

const (
	undoNo      = "Cannot be undone"
	undoSeen    = "Others can see it at once"
	undoMaybe   = "May not be undoable"
	placeRemote = "Outside this machine"
	placeLocal  = "On this machine"
)

func allowed() verdict { return verdict{Decision: verdictAllow} }
func unsure() verdict  { return verdict{Decision: verdictAllow, Unsure: true} }
func block(rule, reason string) verdict {
	return verdict{Decision: verdictBlock, Rule: rule, Reason: reason}
}
func needs(rule, what, where, undo string) verdict {
	return verdict{Decision: verdictConfirm, Rule: rule, Reason: what, Steps: []askStep{{Rule: rule, What: what, Where: where, Undo: undo}}}
}

// lasting marks a step one answer may cover for a while.
func (v verdict) lasting(kind string) verdict {
	v.Steps[0].Remember = kind
	return v
}

// stricter keeps the more cautious of two verdicts, and every step that needs the person: a
// remembered answer for one step must not carry another through.
func stricter(a, b verdict) verdict {
	rank := map[string]int{verdictAllow: 0, verdictConfirm: 1, verdictBlock: 2}
	if rank[b.Decision] > rank[a.Decision] {
		a, b = b, a
	}
	a.Unsure = a.Unsure || b.Unsure
	if a.Decision == verdictConfirm {
		a.Steps = append([]askStep{}, a.Steps...)
		for _, step := range b.Steps {
			known := false
			for _, have := range a.Steps {
				known = known || have == step
			}
			if !known {
				a.Steps = append(a.Steps, step)
			}
		}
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

// builtinTools are the coding agent's own tools that read, plan, or edit local files.
var builtinTools = map[string]bool{"Read": true, "NotebookRead": true, "Glob": true, "Grep": true, "LS": true, "LSP": true, "WebFetch": true, "WebSearch": true, "TodoWrite": true, "TodoRead": true, "Task": true, "Agent": true, "TaskCreate": true, "TaskUpdate": true, "TaskList": true, "TaskGet": true, "TaskOutput": true, "TaskStop": true, "ToolSearch": true, "EnterPlanMode": true, "ExitPlanMode": true, "EnterWorktree": true, "ExitWorktree": true, "BashOutput": true, "KillShell": true, "KillBash": true, "ListMcpResourcesTool": true, "ReadMcpResourceTool": true, "Skill": true, "SlashCommand": true, "AskUserQuestion": true, "StructuredOutput": true, "SendMessage": true, "ScheduleWakeup": true}
var editTools = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

// classify decides one tool call. Rules come from settings (workspaceAgent.confirmCommands).
func classify(tool string, input map[string]any, rules []confirmRule) verdict {
	return classifyIn(tool, input, checkContext{rules: rules})
}

func classifyIn(tool string, input map[string]any, within checkContext) verdict {
	switch {
	case strings.HasPrefix(tool, "mcp__relay__"):
		return classifyRelay(strings.TrimPrefix(tool, "mcp__relay__"), input)
	case strings.HasPrefix(tool, "mcp__"):
		for _, rule := range within.rules {
			if rule.tool != nil && rule.tool.MatchString(tool) {
				if rule.block {
					return block(rule.text, "Blocked in Relay's settings.")
				}
				return needs(tool, "Uses "+toolLabel(tool)+", which your settings ask about", "", undoMaybe)
			}
		}
		return classifyExternalTool(tool)
	case text(input["command"]) != "" || tool == "Bash" || tool == "PowerShell":
		// Any tool that takes a command runs it, whatever the tool is called.
		return classifyShell(text(input["command"]), within)
	case editTools[tool]:
		path := text(input["file_path"])
		if path == "" {
			path = text(input["notebook_path"])
		}
		return classifyWrite(path)
	case builtinTools[tool]:
		return allowed()
	}
	reads := set("read list")[text(input["action"])]
	outward := tool == "Artifact" && !reads
	for _, word := range nameWords(tool) {
		outward = outward || outwardWords[word] || unknownWrites[word]
	}
	if outward {
		return needs(tool, "Uses "+tool+", which looks like it can send or change something elsewhere", placeRemote, undoMaybe)
	}
	if !within.strict {
		return unsure()
	}
	return needs(tool, "Uses "+tool+", a tool Relay does not know", "", undoMaybe)
}

// Relay's own task actions: the person's decisions (approve, accept, publish, resolve, delete) and
// the ones that push or throw work away ask first.
func classifyRelay(name string, input map[string]any) verdict {
	if name == "update_notebook" {
		return needs("relay update_notebook", "Replaces a personal notebook and its pinned links", "In Relay", "The old text is not kept").lasting("notebook")
	}
	if name != "run_task_action" {
		return allowed()
	}
	action := text(input["action"])
	if operation := gatedOperations[action]; operation != "" {
		undo := map[string]string{"publish": undoSeen, "push-update": undoSeen, "delete": undoNo}[operation]
		return needs("relay "+action, strings.TrimSuffix(gatedReasons[operation], "."), "In Relay", undo)
	}
	switch action {
	case "update_branch":
		return needs("relay update_branch", "Updates the task's branch with main and pushes a clean merge", placeRemote, undoSeen)
	case "push_branch_update":
		return needs("relay push_branch_update", "Pushes the resolved branch update", placeRemote, undoSeen)
	case "discard_update":
		return needs("relay discard_update", "Throws away the branch update in progress", placeLocal, undoNo)
	}
	return allowed()
}

var readVerbs = map[string]bool{"get": true, "list": true, "search": true, "read": true, "query": true, "fetch": true, "view": true, "describe": true, "find": true, "inspect": true, "lookup": true, "show": true, "stats": true, "status": true, "info": true, "whoami": true, "who": true, "explain": true, "estimate": true, "parse": true, "check": true, "diff": true, "compare": true, "download": true, "export": true, "count": true, "browse": true}
var writeVerbs = map[string]bool{"create": true, "post": true, "send": true, "publish": true, "merge": true, "delete": true, "remove": true, "push": true, "update": true, "edit": true, "comment": true, "reply": true, "submit": true, "approve": true, "close": true, "write": true, "upload": true, "cancel": true, "archive": true, "transfer": true, "move": true, "rename": true, "set": true, "add": true, "invite": true, "share": true, "deploy": true, "run": true, "trigger": true, "execute": true, "schedule": true, "mark": true, "apply": true, "replace": true, "insert": true, "complete": true, "save": true, "import": true, "clone": true, "extend": true, "react": true, "assign": true, "resolve": true, "dismiss": true, "request": true, "start": true, "stop": true, "restart": true, "rerun": true, "retry": true, "revert": true, "batch": true, "format": true, "sort": true, "clear": true, "quick": true, "upgrade": true, "generate": true}

var camel = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// readNouns end the name of a tool that lists or shows something: job_log, failed_builds.
var readNouns = map[string]bool{"log": true, "logs": true, "info": true, "details": true, "failure": true, "failures": true, "jobs": true, "builds": true, "pipelines": true, "artifacts": true, "annotations": true, "results": true, "history": true, "metadata": true, "schema": true, "summary": true}
var secretWord = regexp.MustCompile(`(?i)(token|secret|passw|credential|private_?key|api_?key|access_?key|auth(?:$|orization|_)|cookie|session_?id)`)

func nameWords(name string) []string {
	return strings.FieldsFunc(strings.ToLower(camel.ReplaceAllString(name, "${1}_${2}")), func(r rune) bool { return r == '_' || r == '-' || r == '.' || r == ':' })
}

func toolLabel(tool string) string {
	parts := strings.SplitN(tool, "__", 3)
	if len(parts) != 3 {
		return tool
	}
	return strings.Join(nameWords(parts[2]), " ") + " (" + parts[1] + ")"
}

// Another MCP server's tool: one that reads runs; one that writes, sends or changes something
// outside this machine asks first. Unknown verbs ask too.
func classifyExternalTool(tool string) verdict {
	parts := strings.SplitN(tool, "__", 3)
	name, label := tool, toolLabel(tool)
	if len(parts) == 3 {
		name = parts[2]
	}
	if secretWord.MatchString(name) {
		return needs(tool, "Handles credentials with "+label, placeRemote, undoMaybe)
	}
	words := nameWords(name)
	writes := needs(tool, "Changes or sends something with "+label, placeRemote, undoMaybe)
	// The first verb names the action: get_pull_request reads, create_pull_request writes, and
	// fetch_and_post does both.
	for i, word := range words {
		if readVerbs[word] {
			for j := i + 1; j+1 < len(words); j++ {
				if (words[j] == "and" || words[j] == "or" || words[j] == "then") && writeVerbs[words[j+1]] {
					return writes
				}
			}
			return allowed()
		}
		if writeVerbs[word] {
			return writes
		}
	}
	if len(words) > 1 && readNouns[words[len(words)-1]] {
		return allowed()
	}
	return needs(tool, "Uses "+label+"; Relay cannot tell whether it only reads", placeRemote, undoMaybe)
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

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// shellCommands lists a command line's simple commands as argument lists.
func shellCommands(source string) ([][]string, error) {
	parsed, err := parseShell(source)
	if err != nil {
		return nil, err
	}
	out := [][]string{}
	for _, c := range parsed {
		argv := []string{}
		for _, word := range c.argv {
			argv = append(argv, strings.NewReplacer(string(unknownText), "$(…)", string(unknownWords), "$(…)").Replace(word))
		}
		if len(argv) > 0 {
			out = append(out, argv)
		}
	}
	return out, nil
}

// approvalPin identifies the exact call an answer is for, so an answer given later covers that
// call and nothing else.
func approvalPin(tool string, input map[string]any) string {
	if command := text(input["command"]); command != "" {
		return tool + "\x00" + command
	}
	raw, _ := json.Marshal(input)
	return tool + "\x00" + string(raw)
}

func programName(word string) string { return filepath.Base(word) }

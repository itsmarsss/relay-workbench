package assistant

import (
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// What each shell command does, for confirm.go. Three answers: it is known to read or to make a
// local change that can be undone; it needs the person; or it never runs. A program or option
// Relay does not know is never taken for a read.

func classifyShell(command string, within checkContext) verdict {
	v, _, _ := classifyScript(command, within, 0, nil)
	return v
}

// classifyScript also says whether the script reads a credential and whether it reaches the
// network, for the script it is part of.
func classifyScript(source string, within checkContext, depth int, outer map[string]shellVariable) (result verdict, secrets, network bool) {
	if strings.TrimSpace(source) == "" {
		return allowed(), false, false
	}
	if depth > 6 {
		return unreadable("nested too deeply"), false, false
	}
	commands, functions, err := readShell(source, outer)
	if err != nil {
		return unreadable(err.Error()), false, false
	}
	result = allowed()
	for _, c := range commands {
		if len(c.argv) > 0 && (c.argv[0] == "cd" || c.argv[0] == "pushd" || unknown(c.argv[0])) {
			// Relative paths no longer mean what they mean where the call starts.
			outside := within.kept
			within.kept = func(path string) bool { return outside != nil && filepath.IsAbs(path) && outside(path) }
			stays := within.inside
			within.inside = func(path string) bool { return stays != nil && filepath.IsAbs(path) && stays(path) }
			break
		}
	}
	for _, c := range commands {
		within.shifted = within.shifted || shiftsNames(c.argv)
	}
	foreign, written := false, []string{}
	for _, c := range commands {
		s := &shellCheck{checkContext: within, depth: depth, command: c, functions: functions}
		result = stricter(result, s.check(c.argv))
		for _, r := range c.redirects {
			if strings.HasPrefix(r.op, ">") || r.op == "<>" {
				result = stricter(result, classifyWrite(r.target))
				written = append(written, r.target)
				result.Unsure = result.Unsure || !strings.HasPrefix(r.target, "/dev/") && !isDigits(r.target)
			}
			secrets = secrets || secretPath(r.target)
		}
		for _, arg := range c.argv {
			secrets = secrets || secretPath(arg)
		}
		secrets = secrets || s.secrets || c.secretVariable
		network = network || s.network
		foreign = foreign || s.foreign
		if len(c.argv) > 0 && programName(c.argv[0]) == "tee" {
			written = append(written, plainWords(c.argv[1:])...)
		}
	}
	if foreign {
		// What a program Relay does not know prints should not land just anywhere.
		for _, path := range written {
			if !within.stays(path) {
				result = stricter(result, needs("write outside the checkout", "Writes to "+show(path)+", outside the checkout", placeLocal, undoMaybe))
			}
		}
	}
	result.Unsure = result.Unsure || secrets
	if secrets && network {
		result = stricter(result, needs("credentials", "Reads a credential and uses the network in one command", placeRemote, undoNo))
	}
	return result, secrets, network
}

// shiftsNames says whether a command can change which program a later name runs.
func shiftsNames(argv []string) bool {
	for i, arg := range argv {
		if strings.HasPrefix(arg, "PATH=") || strings.HasPrefix(arg, "PATH+=") || strings.HasPrefix(arg, "path=") || i == 0 && set("source . eval alias hash enable autoload")[arg] {
			return true
		}
	}
	return false
}

func unreadable(why string) verdict {
	return needs("unreadable command", "Runs a command Relay could not read ("+why+")", "", undoMaybe)
}

// checkContext is what a check may use besides the call: the person's settings and, when Relay
// knows where the call runs, whether git still has everything a deletion would remove.
type checkContext struct {
	rules []confirmRule
	kept  func(path string) bool
	// trusted are the person's trusted commands (trusted.go). installed says whether a name is a
	// real program on PATH outside the checkout, and inside whether a file stays in the checkout.
	trusted []string
	// strict asks about a command only because Relay does not know the program.
	strict    bool
	installed func(name string) bool
	inside    func(path string) bool
	// shifted says a name may not mean the program on PATH here: PATH, an alias, a sourced file or
	// another environment comes in between.
	shifted bool
}

type shellCheck struct {
	checkContext
	depth int
	// file says the program was given as a path ("./build.sh").
	file bool
	// functions are the ones this line defines; what they run is checked where they are written.
	functions map[string]bool
	command   shellCommand
	// What this command touches, for the check that no line both reads a secret and sends.
	secrets, network bool
	// foreign says it ran a program Relay has no rules for; packaged that a package manager runs
	// one the project installed; plainCall that it is written as just the program and its words.
	foreign, packaged, plainCall bool
	// runner is the environment runner in front of this command ("shadowenv exec --").
	runner string
}

var secretFile = regexp.MustCompile(`(^|/)(\.ssh|\.aws|\.gnupg|\.kube|\.netrc|_netrc|\.npmrc|\.pypirc|\.git-credentials|\.docker/config\.json|id_(rsa|dsa|ecdsa|ed25519)|\.env(\.[\w-]+)?|credentials\.(json|ya?ml|toml)|hosts\.yml|[\w.-]*\.(pem|p12|pfx|keystore))(/|$)`)

func secretPath(word string) bool {
	word = strings.TrimPrefix(word, "@")
	if _, value, ok := strings.Cut(word, "=@"); ok {
		word = value
	}
	if strings.HasSuffix(word, ".env.example") || strings.HasSuffix(word, ".env.sample") {
		return false
	}
	return secretFile.MatchString(word)
}

// Files that make later commands run something: hooks, shell start-up files, agent settings.
var startupFile = regexp.MustCompile(`(^|/)(\.git/|\.git$|\.gitconfig$|\.config/git/|\.githooks/|\.husky/|\.(bash|zsh)(rc|env|_profile|_login|_logout)$|\.zprofile$|\.zlogin$|\.profile$|\.config/fish/|\.ssh/|\.claude/|\.codex/|\.mcp\.json$|LaunchAgents/|LaunchDaemons/|(\.local|\.cargo|\.nix-profile|homebrew|usr/local)/s?bin(/|$)|\.npmrc$|\.netrc$|\.envrc$)`)

// classifyWrite checks a file a call writes. Ordinary files are local work; the ones that decide
// what later commands run, or hold logins, ask.
func classifyWrite(path string) verdict {
	switch {
	case path == "" || path == "-" || isDigits(path):
		return allowed()
	case strings.HasPrefix(path, "/dev/tcp/") || strings.HasPrefix(path, "/dev/udp/"):
		return needs("network connection", "Sends data to "+path, placeRemote, undoNo)
	case set("/dev/null /dev/stdout /dev/stderr /dev/tty")[path] || strings.HasPrefix(path, "/dev/fd/"):
		return allowed()
	case strings.HasPrefix(path, "/dev/"):
		return needs("device", "Writes directly to "+show(path), placeLocal, undoNo)
	}
	clean := filepath.Clean(path)
	if startupFile.MatchString(clean) || startupFile.MatchString(path) {
		return needs("start-up file", "Changes "+show(path)+", which decides what later commands run", placeLocal, "Can be undone by hand")
	}
	return allowed()
}

func show(word string) string {
	word = strings.NewReplacer(string(unknownText), "…", string(unknownWords), "…", string(freshTemp), "(new temporary folder)").Replace(word)
	if runes := []rune(word); len(runes) > 80 {
		return string(runes[:79]) + "…"
	}
	return word
}

func set(names string) map[string]bool {
	out := map[string]bool{}
	for _, name := range strings.Fields(names) {
		out[name] = true
	}
	return out
}

var (
	// readPrograms print something and change nothing, whatever their arguments.
	readPrograms = set(`cat head tail less more wc grep egrep fgrep zgrep rg ag ls eza exa tree stat file du df pwd echo printf print which whereis printenv date uname whoami id groups hostname ps pgrep lsof uptime sw_vers jq uniq cut tr column diff cmp comm basename dirname realpath readlink true false test [ [[ : sleep xxd od hexdump md5 md5sum shasum sha1sum sha256sum cksum nl tac rev fold fmt seq bat zcat gzcat strings nm otool objdump size expr bc cal locale tty who w last nproc arch getconf mdfind man tldr type cloc tokei scc shellcheck actionlint base64 paste join tsort look pg_isready dscacheutil netstat vm_stat iostat system_profiler plutil sample`)
	// shellWords are the shell's own commands that only affect that shell.
	shellWords = set(`cd pushd popd dirs exit return break continue shift set unset local declare typeset readonly export read let wait jobs fg bg disown getopts setopt unsetopt shopt ulimit umask history times hash rehash mapfile readarray`)
	// localPrograms change files here, as an edit does.
	localPrograms = set(`mkdir touch cp mv ln chmod chown install dd patch tar zip unzip gzip gunzip bzip2 bunzip2 xz unxz zstd rmdir unlink mktemp mkfifo split csplit pbcopy pbpaste kill pkill killall truncate iconv dos2unix unix2dos dot plantuml ffmpeg magick convert sqlite3 duckdb caddy protoc buf jsonnet pandoc open memcached postgres initdb pg_ctl redis-server nix-prefetch-url llvm-profdata llvm-cov sccache ccache`)
	// projectPrograms build, test, lint and run the project's own code.
	projectPrograms = set(`go gofmt goimports gopls golangci-lint staticcheck dlv cargo rustc rustfmt rustup clippy-driver wasm-pack npm npx pnpm pnpx yarn bun bunx node deno tsc tsx ts-node eslint prettier biome oxlint stylelint jest vitest mocha playwright cypress vite webpack esbuild rollup turbo nx python python3 python2 pip pip3 pipenv uv uvx poetry pdm hatch pytest ruff black isort flake8 mypy pyright pylint tox nox coverage ruby bundle rake rspec rubocop irb srb rails gem java javac mvn gradle kotlinc ktlint scala sbt swift swiftc xcodebuild xcrun swiftlint make gmake cmake ctest ninja meson just task bazel bazelisk buck2 gcc g++ clang clang++ clang-format clang-tidy cc c++ ld ar ranlib lldb gdb nix nix-shell nix-build nix-store nix-instantiate direnv shadowenv brew docker podman docker-compose podman-compose hyperfine perl php composer phpunit mix elixir iex ghc cabal stack ocaml dune zig dotnet lua luac Rscript julia terraform tofu act pre-commit lefthook`)
	// outwardPrograms reach other machines, or start something that outlives the chat.
	outwardPrograms = map[string]string{
		"ssh": "Runs commands on another machine", "scp": "Copies files to or from another machine", "sftp": "Copies files to or from another machine", "rsync": "", "ftp": "Copies files to or from another machine",
		"nc": "", "ncat": "", "netcat": "", "telnet": "Opens a connection to another machine", "socat": "Opens a connection to another machine",
		"mail": "Sends a message", "mailx": "Sends a message", "sendmail": "Sends a message", "mutt": "Sends a message",
		"osascript": "Controls other apps on this Mac", "automator": "Controls other apps on this Mac", "shortcuts": "Controls other apps on this Mac",
		"crontab": "Schedules a command to run later", "at": "Schedules a command to run later", "launchctl": "Changes what runs in the background",
		"tmux": "Types into another terminal", "screen": "Types into another terminal",
		"security": "Uses the keychain", "pass": "Uses saved passwords", "op": "Uses saved passwords",
		"relay-go": "Talks to Relay itself, past its own tools",
	}
	outwardWords = set(`publish unpublish deploy release push upload ship submit merge comment post send announce notify promote rollback login logout approve review reply close reopen create delete remove destroy apply invite transfer yank tweet email`)
	// unknownWrites are more of these, for a program Relay does not know.
	unknownWrites = set(`edit cancel archive enable disable trigger rerun retry rename assign resolve share mark enqueue dequeue land unland grant revoke rotate rollout purge wipe drop ready draft label request react subscribe accept reject abandon schedule launch provision scale dispatch requeue`)
	// Folders tools make again when they need them.
	generatedFolders = set(`node_modules __pycache__ .pytest_cache .mypy_cache .ruff_cache .turbo .next .nuxt .parcel-cache .nyc_output htmlcov .tox .gradle`)
)

var trustedBin = regexp.MustCompile(`^(/usr|/usr/local|/opt/homebrew|/run/current-system/sw)?/s?bin/|^/nix/store/[^/]+/bin/|^/opt/homebrew/(opt|Cellar)/|(^|/)(node_modules/\.bin|CommandLineTools/usr/bin|\.rustup/toolchains/[^/]+/bin|\.local/bin|\.cargo/bin|\.nix-profile/bin|\.?venv/bin)/`)

// Variables that make an ordinary command run or load something else.
var loadingVariable = regexp.MustCompile(`^(GIT_(SSH|SSH_COMMAND|EXTERNAL_DIFF|EDITOR|SEQUENCE_EDITOR|ASKPASS|CONFIG.*|EXEC_PATH|PROXY_COMMAND|TEMPLATE_DIR|DIR|ALTERNATE.*)|SSH_ASKPASS|EDITOR|VISUAL|LESSOPEN|LESSCLOSE|GH_EDITOR|GH_HOST|GH_CONFIG_DIR|BROWSER|BASH_ENV|ENV|ZDOTDIR|HOME|XDG_CONFIG_HOME|LD_.*|DYLD_.*|PROMPT_COMMAND|RUSTC|RUSTC_WRAPPER|RUSTC_WORKSPACE_WRAPPER|MAKEFLAGS|npm_config_.*|NODE_OPTIONS|PYTHONSTARTUP|PYTHONPATH|PERL5OPT|PERL5LIB|RUBYOPT|SHELLOPTS|BASHOPTS|PS4|https?_proxy|HTTPS?_PROXY|ALL_PROXY|all_proxy)$`)
var pagerVariable = regexp.MustCompile(`^(PAGER|GIT_PAGER|GH_PAGER|MANPAGER)$`)
var plainPagers = set(`cat less more head tail true : delta bat`)

func classifyVariable(word string) verdict {
	name, value, _ := strings.Cut(word, "=")
	name = strings.TrimSuffix(name, "+")
	risky := loadingVariable.MatchString(name)
	switch {
	case pagerVariable.MatchString(name):
		fields := strings.Fields(value)
		risky = unknown(value) || len(fields) > 0 && !plainPagers[fields[0]] || strings.ContainsAny(value, ";|&`$")
	case name == "GOFLAGS":
		risky = unknown(value) || strings.Contains(value, "exec") || strings.Contains(value, "vettool")
	case name == "PATH":
		for _, dir := range strings.Split(value, ":") {
			if strings.Trim(dir, string(unknownText)+string(unknownWords)) == "" {
				continue
			}
			risky = risky || !trustedBin.MatchString(dir+"/")
		}
	case risky && value == "", risky && value == "/dev/null":
		risky = false
	case name == "PYTHONPATH" || name == "NODE_OPTIONS" && strings.HasPrefix(value, "--max-old-space-size=") && !strings.Contains(value, " "):
		// Where a project's own modules are; running the project's code is allowed anyway.
		return unsure()
	}
	if risky {
		return needs("environment", "Sets "+name+", which can change what the command runs", placeLocal, undoMaybe)
	}
	return allowed()
}

// options reads a command's words: hasOption matches long options by any prefix a tool would
// accept, and short ones inside a cluster (-fu).
func hasOption(args []string, names ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		head, _, _ := strings.Cut(arg, "=")
		for _, name := range names {
			if strings.HasPrefix(name, "--") {
				if head == name || len(head) > 4 && strings.HasPrefix(name, head) {
					return true
				}
			} else if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg[1:], name[1:]) {
				return true
			}
		}
	}
	return false
}

func plainWords(args []string) []string {
	out := []string{}
	for i, arg := range args {
		if arg == "--" {
			return append(out, args[i+1:]...)
		}
		if !strings.HasPrefix(arg, "-") {
			out = append(out, arg)
		}
	}
	return out
}

func anyStartsUnknown(args []string) bool {
	for _, arg := range args {
		if startsUnknown(arg) {
			return true
		}
	}
	return false
}

// skipOptions drops leading options, and the value of those that take one as the next word.
func skipOptions(argv []string, withValue string) []string {
	takes := set(withValue)
	for len(argv) > 0 && strings.HasPrefix(argv[0], "-") {
		option := argv[0]
		argv = argv[1:]
		if option == "--" {
			break
		}
		if takes[option] && len(argv) > 0 {
			argv = argv[1:]
		}
	}
	return argv
}

func (s *shellCheck) script(source string) verdict {
	if unknown(source) {
		return needs("unclear command", "Runs a command that is worked out while it runs", "", undoMaybe)
	}
	return s.scriptWith(source, nil)
}

func (s *shellCheck) scriptWith(source string, outer map[string]shellVariable) verdict {
	v, secrets, network := classifyScript(source, s.checkContext, s.depth+1, outer)
	s.secrets, s.network = s.secrets || secrets, s.network || network
	return v
}

// check decides one simple command.
func (s *shellCheck) check(argv []string) verdict {
	result := allowed()
	whole := len(argv)
	for hops := 0; ; hops++ {
		for len(argv) > 0 && assignment.MatchString(argv[0]) {
			result = stricter(result, classifyVariable(argv[0]))
			argv = argv[1:]
		}
		if len(argv) == 0 {
			return result
		}
		if hops > 20 {
			return stricter(result, unreadable("nested too deeply"))
		}
		rest, extra, wrapped := s.unwrapOne(argv)
		result = stricter(result, extra)
		if !wrapped {
			break
		}
		argv = rest
	}
	word := argv[0]
	s.plainCall = (s.depth == 0 || s.runner != "") && len(argv) == whole && !strings.Contains(word, "/")
	if slash := strings.LastIndex(word, "/"); slash > 0 && !unknown(word[slash:]) && !strings.ContainsRune(word, unknownWords) && !s.command.globName {
		// "$BUILD/bin/tests": which folder is unknown, but it is one program file.
		word = "./" + word[slash+1:]
	}
	if unknown(word) || s.command.globName || strings.HasPrefix(word, "=") {
		return stricter(result, needs("unclear command", "Runs a program whose name is worked out while it runs", "", undoMaybe))
	}
	name := programName(word)
	args := argv[1:]
	plain := append([]string{name}, args...)
	for _, rule := range s.rules {
		if rule.words != nil && matchesWords(plain, rule.words) {
			if rule.block {
				return block(rule.text, "Blocked in Relay's settings.")
			}
			result = stricter(result, needs(rule.text, "Runs "+rule.text+", which your settings ask about", "", undoMaybe))
		}
	}
	s.file = strings.Contains(word, "/") && !trustedBin.MatchString(word)
	result = stricter(result, s.program(name, args))
	result = stricter(result, startsAnother(name, args))
	result = stricter(result, s.showsLogin(name, args))
	if localPrograms[name] || set("curl wget http https xh xhs dig host nslookup ping traceroute whois rm srm shred tee")[name] || (name == "sed" || name == "gsed" || name == "yq") && hasOption(args, "-i", "--in-place") || (name == "sort" || name == "gsort") && hasOption(args, "-o", "--output") {
		result.Unsure = true
	}
	if s.file && !(set("gradlew mvnw")[name] && testsOrBuilds(name, args)) {
		// A file here may only share a name with the usual program.
		result.Unsure = true
	}
	return result
}

// startsAnother finds options of everyday tools that name a program to run.
func startsAnother(name string, args []string) verdict {
	switch name {
	case "tar", "gtar", "bsdtar":
		if hasOption(args, "--to-command", "--checkpoint-action", "--use-compress-program", "--rsh-command", "--info-script", "--new-volume-script") {
			return needs(name, "Has "+name+" start another program", placeLocal, undoMaybe)
		}
	case "make", "gmake":
		for i, arg := range args {
			value := ""
			if (arg == "-f" || arg == "--file" || arg == "--makefile") && i+1 < len(args) {
				value = args[i+1]
			} else if rest, ok := strings.CutPrefix(arg, "--file="); ok {
				value = rest
			} else if rest, ok := strings.CutPrefix(arg, "-f"); ok {
				value = rest
			}
			if value == "-" || strings.HasPrefix(value, "/dev/") || value != "" && unknown(value) {
				return needs("unclear command", "Has "+name+" run whatever another command prints", "", undoMaybe)
			}
		}
	}
	return allowed()
}

// showsLogin finds a command that prints a key or a saved login, which puts it in the conversation
// and so sends it to the agent's provider. Project .env files are left to the rule that no line
// both reads a secret and sends: reading them is ordinary work.
func (s *shellCheck) showsLogin(name string, args []string) verdict {
	if !set("cat bat head tail less more nl tac sed gsed awk gawk grep egrep fgrep rg strings base64 xxd od hexdump cut sort jq yq pbcopy")[name] {
		return allowed()
	}
	words := append([]string{}, args...)
	for _, r := range s.command.redirects {
		if !strings.HasPrefix(r.op, ">") {
			words = append(words, r.target)
		}
	}
	for _, word := range words {
		if secretPath(word) && !strings.HasPrefix(filepath.Base(word), ".env") && !strings.HasSuffix(word, ".pub") && !strings.HasSuffix(word, ".ssh/config") && !strings.HasSuffix(word, "known_hosts") {
			return needs("credentials", "Shows "+show(word)+", which can hold a key or a saved login, to the agent", placeRemote, undoNo)
		}
	}
	return allowed()
}

// unwrapOne removes one command that only runs another. The remaining words are the command it
// runs; extra is what the wrapper itself needs.
func (s *shellCheck) unwrapOne(argv []string) ([]string, verdict, bool) {
	name, args := programName(argv[0]), argv[1:]
	switch name {
	case "nohup", "setsid", "builtin", "noglob", "nocorrect", "chronic", "unbuffer", "caffeinate", "time", "exec", "command", "nice", "ionice", "stdbuf", "arch":
		if (name == "command" || name == "arch") && (len(args) == 0 || name == "command" && hasOption(args[:1], "-v", "-V")) {
			return nil, allowed(), name == "command"
		}
		return skipOptions(args, map[string]string{"nice": "-n", "ionice": "-c -n -p", "caffeinate": "-t -w", "exec": "-a", "time": "-o -f", "stdbuf": "-i -o -e", "arch": "-arch -e -d"}[name]), allowed(), true
	case "repeat":
		if len(args) > 0 {
			return args[1:], allowed(), true
		}
	case "timeout", "gtimeout":
		args = skipOptions(args, "-s --signal -k --kill-after")
		if len(args) > 0 {
			args = args[1:]
		}
		return args, allowed(), true
	case "sudo", "doas":
		return skipOptions(args, "-u -g -h -p -C -T -U -D -R"), needs("sudo", "Runs a command as another user, with more rights than this one", placeLocal, undoMaybe), true
	case "env", "genv":
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			option := args[0]
			args = args[1:]
			if value, ok := strings.CutPrefix(option, "-S"); ok || strings.HasPrefix(option, "--split-string") {
				if strings.HasPrefix(option, "--") {
					_, value, _ = strings.Cut(option, "=")
				}
				return nil, s.script(strings.Join(append([]string{value}, args...), " ")), true
			}
			if (option == "-u" || option == "-C" || option == "-P") && len(args) > 0 {
				args = args[1:]
			}
		}
		if len(args) == 0 {
			s.secrets = true
		}
		return args, allowed(), true
	case "xargs", "gxargs":
		args = skipOptions(args, "-I -J -n -P -L -d -E -s -R -S -a --replace --max-args --max-procs --max-lines --delimiter --arg-file")
		if len(args) == 0 {
			return nil, allowed(), true
		}
		// xargs adds words of its own to the end.
		return append(append([]string{}, args...), string(unknownWords)), allowed(), true
	case "watch":
		return nil, s.script(strings.Join(skipOptions(args, "-n -q --interval --equexit"), " ")), true
	}
	return argv, allowed(), false
}

func (s *shellCheck) program(name string, args []string) verdict {
	switch name {
	case "git":
		return s.git(args)
	case "gh":
		s.network = true
		return s.gh(args)
	case "curl":
		s.network = true
		return s.curl(args)
	case "wget":
		s.network = true
		return s.wget(args)
	case "http", "https", "xh", "xhs":
		s.network = true
		return s.httpie(name, args)
	case "sh", "bash", "zsh", "dash", "ksh", "fish":
		return s.shell(name, args)
	case "eval":
		return s.script(strings.Join(args, " "))
	case "trap":
		if len(args) > 1 {
			// It runs later in this same shell, which still has this line's variables.
			if unknown(args[0]) {
				return s.script(args[0])
			}
			return s.scriptWith(args[0], s.command.variables)
		}
		return allowed()
	case "source", ".":
		if len(args) == 0 || unknown(args[0]) {
			return needs("unclear command", "Runs a script whose name is worked out while it runs", "", undoMaybe)
		}
		return unsure()
	case "alias":
		if len(args) > 0 && strings.Contains(strings.Join(args, " "), "=") {
			return needs("alias", "Gives a command another name, which hides what later steps run", placeLocal, "Ends with the command")
		}
		return allowed()
	case "find", "gfind", "fd", "fdfind":
		return s.find(name, args)
	case "rm", "srm", "shred":
		return s.remove(name, args)
	case "tee":
		result := allowed()
		for _, path := range plainWords(args) {
			result = stricter(result, classifyWrite(path))
		}
		return result
	case "sed", "gsed":
		return sedScript(args)
	case "awk", "gawk", "mawk", "nawk":
		for _, arg := range args {
			if regexp.MustCompile(`system\s*\(|\|\s*getline|\|&|\|\s*"|/inet/`).MatchString(arg) {
				return needs("awk script", "Runs an awk script that starts other commands", "", undoMaybe)
			}
			if arg == "-f" || strings.HasPrefix(arg, "--file") || startsUnknown(arg) {
				return unsure()
			}
		}
		return allowed()
	case "sort", "gsort", "yq":
		if hasOption(args, "--compress-program") {
			return needs("unclear command", "Runs another program from sort", "", undoMaybe)
		}
		return allowed()
	case "sysctl", "ifconfig", "xcode-select":
		if name == "sysctl" && !hasOption(args, "-w", "-f") && !strings.Contains(strings.Join(args, " "), "=") || name == "ifconfig" && len(args) < 2 || name == "xcode-select" && hasOption(args, "-p", "--print-path") {
			return allowed()
		}
		return needs(name, "Changes a setting of this computer", placeLocal, undoMaybe)
	case "dig", "host", "nslookup", "ping", "traceroute", "whois":
		s.network = true
		return allowed()
	}
	if name == "printenv" || name == "env" || (name == "export" || name == "set" || name == "declare") && len(args) == 0 {
		s.secrets = true
	}
	if name == "export" || name == "declare" || name == "typeset" || name == "local" || name == "readonly" {
		result := allowed()
		for _, arg := range args {
			if assignment.MatchString(arg) {
				result = stricter(result, classifyVariable(arg))
			}
		}
		return result
	}
	if name == "cp" || name == "mv" || name == "ln" || name == "install" || name == "dd" || name == "touch" || name == "chmod" {
		result := allowed()
		for i, arg := range args {
			// The last word is where the file goes; dd says of=.
			if value, ok := strings.CutPrefix(arg, "of="); ok {
				result = stricter(result, classifyWrite(value))
			} else if i == len(args)-1 || name == "touch" || name == "chmod" {
				result = stricter(result, classifyWrite(arg))
			}
		}
		if name == "mv" && hasOption(args, "--target-directory", "-t") || name == "cp" && hasOption(args, "--target-directory", "-t") {
			for _, arg := range args {
				result = stricter(result, classifyWrite(arg))
			}
		}
		return result
	}
	if name == "hash" && len(args) > 0 && args[0] != "-r" {
		return needs("alias", "Gives a command another name, which hides what later steps run", placeLocal, "Ends with the command")
	}
	if name == "gradlew" || name == "mvnw" {
		return s.project(name, args)
	}
	if readPrograms[name] || shellWords[name] || localPrograms[name] {
		return allowed()
	}
	if what, ok := outwardPrograms[name]; ok {
		return s.outward(name, what, args)
	}
	if projectPrograms[name] {
		return s.project(name, args)
	}
	return s.unknownProgram(name, args)
}

func (s *shellCheck) outward(name, what string, args []string) verdict {
	s.network = true
	switch name {
	case "rsync":
		for _, arg := range args {
			if strings.Contains(arg, ":") || startsUnknown(arg) || hasOption([]string{arg}, "-e", "--rsh", "--rsync-path") {
				return needs(name, "Copies files to or from another machine", placeRemote, undoSeen)
			}
		}
		return allowed()
	case "relay-go":
		// Relay's own check runner starts the command after its options; that command decides.
		if len(args) > 0 && args[0] == "--internal-check" {
			tail := skipOptions(args[1:], "--socket --token --repository --cwd --purpose -socket -token -repository -cwd -purpose")
			if len(tail) == 0 || anyStartsUnknown(tail[:1]) {
				break
			}
			s.network = false
			inner := &shellCheck{checkContext: s.checkContext, depth: s.depth + 1, command: s.command}
			result := stricter(unsure(), inner.check(tail))
			s.network, s.secrets, s.foreign = inner.network, s.secrets || inner.secrets, s.foreign || inner.foreign
			return result
		}
	case "nc", "ncat", "netcat":
		if hasOption(args, "-z") && !hasOption(args, "-e", "-c", "--exec", "--sh-exec") {
			return allowed()
		}
		what = "Opens a connection and can send data"
		if at := plainWords(args); len(at) > 0 && !hasOption(args, "-e", "-c", "--exec", "--sh-exec") {
			host, port := at[len(at)-1], ""
			if len(at) > 1 {
				host, port = at[len(at)-2], at[len(at)-1]
			}
			if ip := net.ParseIP(host); (host == "localhost" || ip != nil && ip.IsLoopback()) && isDigits(port) {
				return needs(name, "Sends data to "+host+":"+port, placeLocal, undoMaybe).lasting("local:" + host + ":" + port)
			}
		}
	case "tmux", "screen":
		if len(args) > 0 && set("ls list-sessions list-windows list-panes capture-pane has-session display-message -V info")[args[0]] {
			return allowed()
		}
	case "crontab":
		if len(args) == 1 && args[0] == "-l" {
			return allowed()
		}
	case "launchctl":
		if len(args) > 0 && (args[0] == "list" || args[0] == "print") {
			return allowed()
		}
	}
	return needs(name, what, map[bool]string{true: placeLocal, false: placeRemote}[strings.Contains("osascript automator shortcuts crontab at launchctl tmux screen security pass op relay-go", name)], undoMaybe)
}

// shell reads what sh, bash or zsh will run: a -c body, a here-document, or a script file.
func (s *shellCheck) shell(name string, args []string) verdict {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			args = args[i+1:]
			i = -1
			if len(args) == 0 {
				break
			}
			return s.scriptFile(args[0])
		}
		if startsUnknown(arg) {
			return needs("unclear command", "Starts "+name+" with a command that is worked out while it runs", "", undoMaybe)
		}
		if !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+") {
			return s.scriptFile(arg)
		}
		if set("--version --help")[arg] {
			return allowed()
		}
		if arg == "--rcfile" || arg == "--init-file" || arg == "--init-command" || arg == "--command" || arg == "-C" && name == "fish" {
			return needs("unclear command", "Starts "+name+" with its own start-up file or command", "", undoMaybe)
		}
		if !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c") {
			// The body is the next word that is not an option.
			for i++; i < len(args) && (strings.HasPrefix(args[i], "-") || strings.HasPrefix(args[i], "+")); i++ {
				if strings.HasSuffix(args[i], "o") {
					i++
				}
			}
			if i >= len(args) {
				return allowed()
			}
			return s.script(args[i])
		}
		if (arg == "-o" || arg == "+o" || arg == "-O" || arg == "+O" || strings.HasSuffix(arg, "o")) && !strings.HasPrefix(arg, "--") {
			i++
		}
	}
	if s.command.hasData {
		return s.script(s.command.data)
	}
	return needs("unclear command", "Has "+name+" run whatever another command prints", "", undoMaybe)
}

func (s *shellCheck) scriptFile(path string) verdict {
	if unknown(filepath.Base(path)) || strings.ContainsRune(path, unknownWords) || strings.HasPrefix(path, "/dev/") {
		return needs("unclear command", "Runs a script whose name is worked out while it runs", "", undoMaybe)
	}
	if word := outwardWord(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))); word != "" {
		return s.maybeOutward(path, word)
	}
	return unsure()
}

func (s *shellCheck) find(name string, args []string) verdict {
	result := allowed()
	fd := strings.HasPrefix(name, "fd")
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case unknown(arg) && strings.ContainsRune(arg, unknownWords) && strings.Trim(arg, string(unknownWords)) == "" && !fd && i > 0 && s.command.piped:
			return needs("unclear command", "Runs find with options that are worked out while it runs", "", undoMaybe)
		case !fd && arg == "-delete":
			result = stricter(result, needs("find -delete", "Deletes every file it finds", placeLocal, undoNo))
		case !fd && set("-exec -execdir -ok -okdir")[arg], fd && set("-x -X --exec --exec-batch")[arg]:
			end := i + 1
			for end < len(args) && args[end] != ";" && args[end] != "+" {
				end++
			}
			body := []string{}
			for _, word := range args[i+1 : end] {
				body = append(body, strings.ReplaceAll(word, "{}", string(unknownText)))
			}
			if len(body) == 0 {
				return unreadable("find has no command to run")
			}
			inner := &shellCheck{checkContext: s.checkContext, depth: s.depth + 1, command: shellCommand{argv: body}}
			result = stricter(result, inner.check(body))
			s.foreign = s.foreign || inner.foreign
			s.network, s.secrets = s.network || inner.network, s.secrets || inner.secrets
			i = end
		case !fd && set("-fprint -fprint0 -fprintf -fls")[arg] && i+1 < len(args):
			i++
			result.Unsure = true
			result = stricter(result, classifyWrite(args[i]))
		}
	}
	return result
}

func (s *shellCheck) remove(name string, args []string) verdict {
	fresh := len(plainWords(args)) > 0
	for _, path := range plainWords(args) {
		fresh = fresh && (path == "" || strings.HasPrefix(path, string(freshTemp)) && !unknown(path) && !strings.Contains(path, ".."))
	}
	if fresh {
		// Only the temporary folder this same line made with mktemp.
		return allowed()
	}
	recursive := hasOption(args, "--recursive", "-r", "-R", "-d")
	paths := plainWords(args)
	result := allowed()
	exact := len(paths) > 0
	for _, path := range paths {
		result = stricter(result, classifyWrite(path))
		exact = exact && !unknown(path) && !strings.ContainsAny(path, "*?[{~")
	}
	list := show(strings.Join(paths, ", "))
	if exact && s.kept != nil {
		kept := true
		for _, path := range paths {
			kept = kept && s.kept(path)
		}
		if kept {
			return result
		}
	}
	if !recursive && !strings.ContainsRune(strings.Join(args, ""), unknownWords) {
		scratch := exact
		for _, path := range paths {
			clean := filepath.Clean(path)
			scratch = scratch && (strings.HasPrefix(clean, "/tmp/") || strings.HasPrefix(clean, "/private/tmp/") || scratchFile.MatchString(clean))
		}
		if scratch {
			return result
		}
		return stricter(result, needs(name, "Deletes "+list+", which git may not have a copy of", placeLocal, undoNo))
	}
	generated := exact
	for _, path := range paths {
		// A trailing slash would follow a link out of the folder.
		generated = generated && filepath.Clean(path) == strings.TrimPrefix(path, "./") && !filepath.IsAbs(path) && !strings.Contains(path, "..") && generatedFolders[filepath.Base(filepath.Clean(path))]
	}
	if generated {
		return stricter(result, needs("rm -r", "Deletes "+list+", which tools make again", placeLocal, "Can be made again").lasting("generated"))
	}
	return stricter(result, needs("rm -r", "Deletes "+list+" and everything in it", placeLocal, undoNo))
}

// Files tools leave behind.
var scratchFile = regexp.MustCompile(`\.(log|tmp|pid|pyc|o|out|orig|rej|bak|swp)$`)

// sed can run commands (e, s///e) and write files (w) from its script.
func sedScript(args []string) verdict {
	scripts, explicit := []string{}, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case startsUnknown(arg) && len(scripts) == 0:
			return needs("sed script", "Runs a sed script that is worked out while it runs", "", undoMaybe)
		case arg == "-f" || strings.HasPrefix(arg, "--file"):
			return unsure()
		case (arg == "-e" || arg == "--expression" || arg == "-ne" || arg == "-Ee" || arg == "-nEe") && i+1 < len(args):
			i++
			scripts, explicit = append(scripts, args[i]), true
		case strings.HasPrefix(arg, "--expression="):
			scripts, explicit = append(scripts, arg[len("--expression="):]), true
		case strings.HasPrefix(arg, "-e"):
			scripts, explicit = append(scripts, arg[2:]), true
		case !strings.HasPrefix(arg, "-") && !explicit && len(scripts) == 0 && arg != "":
			scripts = append(scripts, arg)
		}
	}
	for _, script := range scripts {
		if sedCommandRuns(script) {
			return needs("sed script", "Runs a sed script that may start other commands", "", undoMaybe)
		}
	}
	return allowed()
}

// sedCommandRuns walks a sed script far enough to see an "e" command or flag.
func sedCommandRuns(script string) bool {
	runes := []rune(script)
	for i := 0; i < len(runes); {
		r := runes[i]
		skip := func(delimiter rune) {
			for i++; i < len(runes) && runes[i] != delimiter; i++ {
				if runes[i] == '\\' {
					i++
				}
			}
		}
		switch {
		case r == '/':
			skip('/')
			i++
		case r == '\\' && i+1 < len(runes):
			i++
			skip(runes[i])
			i++
		case r == 's' || r == 'y':
			if i+1 >= len(runes) {
				return false
			}
			i++
			delimiter := runes[i]
			skip(delimiter)
			skip(delimiter)
			for i++; i < len(runes) && !strings.ContainsRune(";}\n", runes[i]); i++ {
				if runes[i] == 'e' {
					return true
				}
				if runes[i] == 'w' {
					return startupFile.MatchString(strings.TrimSpace(string(runes[i+1:])))
				}
			}
		case r == 'e':
			return true
		case strings.ContainsRune("aicrRwWbtT:#", r):
			// These take the rest of the line as text.
			for i++; i < len(runes) && (runes[i] != '\n' || runes[i-1] == '\\'); i++ {
			}
		default:
			i++
		}
	}
	return false
}

// outwardWord finds a word in a script or target name that says it sends something out.
func outwardWord(name string) string {
	name = filepath.Base(name)
	if extension := filepath.Ext(name); set(".sh .bash .zsh .py .rb .js .mjs .ts .pl .php")[extension] {
		name = strings.TrimSuffix(name, extension)
	}
	parts := nameWords(name)
	// "deploy_test" tests a deploy; "test-publish" still publishes.
	if n := len(parts); n > 0 && (set("test tests check checks verify validate lint status spec")[parts[n-1]] || set("dry preview")[parts[0]]) {
		return ""
	}
	for i, word := range parts {
		if (word == "post" || word == "close" || word == "create" || word == "remove" || word == "apply" || word == "review" || word == "delete") && len(parts) > 1 && i == 0 {
			continue
		}
		if word == "merge" && len(parts) > 1 && !namesRemote(parts) {
			continue // "merge-results" joins files; "merge-pr" does not.
		}
		if outwardWords[word] {
			return word
		}
	}
	return ""
}

func (s *shellCheck) maybeOutward(name, word string) verdict {
	s.network = true
	return needs(strings.TrimSuffix(programName(name), " "+word)+" "+word, "Runs “"+show(name)+"”, which looks like it can "+word+" something", placeRemote, undoMaybe)
}

// A script passed as text can reach out too. These words make Relay ask; a script that hides them
// is why the agent is also told to take such steps as plain commands.
var scriptSends = regexp.MustCompile(`(?i)\bgit\b[\s"',]+(?:-[^\s"',]+[\s"',]+)*push\b|\bgh\b[\s"',]+(?:pr|issue|api|release|repo|workflow)\b|\b(?:requests|httpx|session|client|axios)\.(?:post|put|patch|delete)\s*\(|method\s*[=:]\s*["'](?:POST|PUT|PATCH|DELETE)|\burlopen\([^)]*\bdata\s*=|\bsmtplib\b|Net::HTTP::(?:Post|Put|Patch|Delete)|\bcurl\b[^\n]*(?:-X|--request|-d\b|--data|--json|-F\b|--form)`)

// project runs the project's own tools: builds, tests, linters and scripts.
func (s *shellCheck) project(name string, args []string) verdict {
	plain := plainWords(args)
	first, second := "", ""
	if len(plain) > 0 {
		first = plain[0]
	}
	if len(plain) > 1 {
		second = plain[1]
	}
	// Tools that run another command given as words.
	tail := []string{}
	for i, arg := range args {
		if arg == "--" && (first == "exec" || first == "run" || name == "direnv" || name == "shadowenv") {
			tail = args[i+1:]
			break
		}
		if name == "nix" && (arg == "-c" || arg == "--command") || name == "nix-shell" && arg == "--" {
			tail = args[i+1:]
			break
		}
		if name == "nix-shell" && (arg == "--run" || arg == "--command") && i+1 < len(args) {
			return stricter(unsure(), s.script(args[i+1]))
		}
	}
	if len(tail) == 0 && (first == "exec" || first == "run" && !set("npm pnpm yarn bun")[name] || first == "x" || first == "dlx") && set("bundle poetry pdm pipenv uv hatch npm pnpm yarn bun xcrun direnv shadowenv")[name] {
		for i, arg := range args {
			if arg == first {
				tail = skipOptions(args[i+1:], "--with --from --python --package -p --filter -F -C --dir --group --extra")
				break
			}
		}
		if name == "direnv" && len(tail) > 0 {
			tail = tail[1:]
		}
	}
	if len(tail) == 0 && set("npx pnpx bunx uvx xcrun")[name] {
		tail = skipOptions(args, "-p --package --from --with --python -c --sdk --toolchain")
	}
	if len(tail) > 0 {
		inner := &shellCheck{checkContext: s.checkContext, depth: s.depth + 1, command: s.command, packaged: set("bundle poetry pdm pipenv uv hatch npm pnpm yarn bun")[name] && first != "dlx" && first != "x"}
		if s.plainCall && !s.shifted {
			for _, runner := range environmentRunners {
				if strings.HasPrefix(strings.Join(append([]string{name}, args...), " "), runner+" ") && len(args) == len(tail)+2 {
					inner.runner = runner
				}
			}
		}
		inner.shifted = true
		result := inner.check(tail)
		s.foreign = s.foreign || inner.foreign
		if testsOrBuilds(programName(tail[0]), tail[1:]) && !strings.Contains(tail[0], "/") {
			s.network, s.secrets = s.network || inner.network, s.secrets || inner.secrets
			return result
		}
		s.network, s.secrets = s.network || inner.network, s.secrets || inner.secrets
		return stricter(unsure(), result)
	}
	if name == "perl" || name == "ruby" || name == "python" || name == "python2" || name == "python3" || name == "node" || name == "bun" || name == "deno" || name == "php" || name == "tsx" || name == "lua" || name == "Rscript" {
		inline := ""
		for i, arg := range args {
			short := strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg[len(arg)-1:], "cepr")
			if (short || arg == "--eval" || arg == "--print") && i+1 < len(args) {
				inline += "\n" + args[i+1]
			}
		}
		if s.command.hasData {
			inline += "\n" + s.command.data
		}
		if scriptSends.MatchString(inline) {
			s.network = true
			return needs(name+" script", "Runs a "+name+" script that may push, post or send something", placeRemote, undoMaybe)
		}
		if inline == "" && s.command.piped && (first == "" || first == "-") {
			return needs("unclear command", "Has "+name+" run whatever another command prints", "", undoMaybe)
		}
	}
	// "npm run release" and "make deploy" are named for what they do.
	words := []string{first}
	if set("run exec script compose buildx image")[first] {
		words = []string{second}
	}
	if name == "make" || name == "gmake" || name == "just" || name == "rake" || name == "task" {
		words = plain
	}
	local := set("create remove review close apply delete merge test build")
	for _, word := range words {
		if startsUnknown(word) && word != "" {
			continue
		}
		if found := outwardWord(word); found != "" && !(local[found] && !(name == "terraform" || name == "tofu")) {
			return s.maybeOutward(name+" "+word, found)
		}
	}
	if (name == "terraform" || name == "tofu") && (first == "apply" || first == "destroy" || first == "import" || first == "state" || first == "taint") {
		return s.maybeOutward(name+" "+first, "change")
	}
	if set("npm pnpm yarn")[name] && set("adduser token owner access dist-tag deprecate star team org hook profile")[first] || name == "cargo" && first == "owner" || name == "gem" && first == "signin" {
		return s.maybeOutward(name+" "+first, "change")
	}
	for _, arg := range args {
		if (swapsTool.MatchString(arg) || name == "cargo" && strings.HasPrefix(arg, "--config")) && testsOrBuilds(name, args) {
			return needs(name+" "+first, "Has "+name+" start another program", placeLocal, undoMaybe)
		}
	}
	if testsOrBuilds(name, args) {
		result := allowed()
		for i, arg := range args {
			if (arg == "-o" || arg == "--output" || arg == "--outfile") && i+1 < len(args) {
				result = stricter(result, classifyWrite(args[i+1]))
			}
		}
		return result
	}
	return unsure()
}

func readMethod(method string) bool {
	method = strings.ToUpper(method)
	return method == "GET" || method == "HEAD" || method == "OPTIONS"
}

// ---- git ----

var gitReads = set(`status log diff show rev-parse ls-files ls-tree ls-remote blame annotate grep describe cat-file merge-base merge-tree rev-list shortlog for-each-ref show-ref show-branch name-rev whatchanged count-objects check-ignore check-attr check-ref-format check-mailmap var help version range-diff cherry diff-tree diff-index diff-files fsck verify-commit verify-tag patch-id stripspace interpret-trailers hash-object column fmt-merge-msg get-tar-commit-id diff-pairs`)

// gitLocal change only this repository, in ways the reflog or another command undoes.
var gitLocal = set(`add commit merge cherry-pick revert mv am apply init clone fetch pull notes format-patch archive bundle commit-tree mktree read-tree write-tree update-index sparse-checkout merge-file rerere maintenance pack-refs index-pack unpack-objects`)

// gitSettings are -c settings that cannot make git run another program.
var gitSettings = regexp.MustCompile(`(?i)^(color\..*|column\..*|advice\..*|user\.(name|email)|author\..*|committer\..*|core\.(quotepath|abbrev|autocrlf|longpaths|precomposeunicode|untrackedcache|preloadindex|filemode|ignorecase|optionallocks|commentchar|safecrlf|whitespace|bigfilethreshold)|protocol\.version|push\.(negotiate|default|autosetupremote)|gc\.auto|init\.defaultbranch|merge\.(conflictstyle|renames|renamelimit)|diff\.(renames|renamelimit|algorithm|context|noprefix|mnemonicprefix|colormoved|submodule)|log\..*|blame\..*|status\..*|fetch\.(parallel|prune|negotiationalgorithm)|index\..*|pack\.(threads|window.*)|feature\..*|commit\.gpgsign|tag\.gpgsign|pull\.(rebase|ff)|rebase\.(autostash|autosquash|updaterefs)|http\.(version|lowspeed.*|postbuffer)|submodule\.(fetchjobs|recurse)|checkout\..*|i18n\..*|versionsort\..*|branch\.sort|tag\.sort)=[^!]*$`)

func (s *shellCheck) git(args []string) verdict {
	result := allowed()
	// These reach a remote, which the words of the command choose.
	result.Unsure = len(args) == 0 || set("clone fetch pull ls-remote submodule lfs")[args[0]] || strings.HasPrefix(args[0], "-") && !set("-C --no-pager --no-optional-locks -P")[args[0]]
	for len(args) > 0 && (strings.HasPrefix(args[0], "-") || startsUnknown(args[0])) {
		option := args[0]
		args = args[1:]
		if startsUnknown(option) {
			return stricter(result, needs("git", "Runs git with a subcommand that is worked out while it runs", "", undoMaybe))
		}
		value := ""
		if set("-C -c --git-dir --work-tree --namespace --exec-path --config-env --super-prefix --attr-source")[option] && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		switch {
		case option == "-c":
			if value == "core.fsmonitor=false" || value == "core.fsmonitor=" || value == "diff.external=" {
				continue
			}
			if pager, ok := strings.CutPrefix(strings.ToLower(value), "core.pager="); ok && (pager == "" || plainPagers[pager]) {
				continue
			}
			if unknown(value) || !gitSettings.MatchString(value) {
				key, _, _ := strings.Cut(value, "=")
				result = stricter(result, needs("git -c", "Runs git with "+show(key)+" changed, which can start another program", placeLocal, undoMaybe))
			}
		case strings.HasPrefix(option, "--exec-path") && (value != "" || strings.Contains(option, "=")), strings.HasPrefix(option, "--config-env"):
			result = stricter(result, needs("git -c", "Changes how git runs for this command", placeLocal, undoMaybe))
		}
	}
	if len(args) == 0 {
		return result
	}
	result.Unsure = result.Unsure || set("clone fetch pull ls-remote submodule lfs")[args[0]] || hasOption(args[1:], "--output")
	return stricter(result, s.gitCommand(args[0], args[1:]))
}

func (s *shellCheck) gitCommand(sub string, rest []string) verdict {
	plain := plainWords(rest)
	has := func(names ...string) bool { return hasOption(rest, names...) }
	loses := func(rule, what string) verdict { return needs(rule, what, placeLocal, undoNo) }
	for _, arg := range rest {
		if strings.HasPrefix(arg, "--upload-pack") || strings.HasPrefix(arg, "--receive-pack") && sub != "push" || strings.HasPrefix(arg, "ext::") || strings.HasPrefix(arg, "--open-files-in-pager") || sub == "grep" && strings.HasPrefix(arg, "-O") {
			return needs("git "+sub, "Has git start another program", placeLocal, undoMaybe)
		}
	}
	switch sub {
	case "push", "send-pack", "http-push":
		return s.gitPush(sub, rest, plain)
	case "send-email", "request-pull", "imap-send":
		return needs("git "+sub, "Sends changes to other people", placeRemote, undoNo)
	case "reset":
		if has("--hard", "--merge", "--keep") || anyStartsUnknown(rest) && strings.ContainsRune(strings.Join(rest, ""), unknownWords) {
			return loses("git reset --hard", "Discards uncommitted work")
		}
		return allowed()
	case "clean":
		if has("-n", "--dry-run") && !has("-f", "--force") {
			return allowed()
		}
		return loses("git clean", "Deletes files git does not track")
	case "checkout", "switch":
		if has("--force", "--discard-changes", "-f") {
			return loses("git "+sub+" --force", "Discards uncommitted work")
		}
		if sub == "switch" || has("-b", "--orphan", "--track", "--detach") && !has("--") {
			return allowed()
		}
		if has("-B") {
			return allowed()
		}
		paths := len(plain) > 1
		for i, arg := range rest {
			paths = paths || arg == "--" && i+1 < len(rest)
		}
		for _, arg := range plain {
			paths = paths || arg == "." || strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, ":") || strings.HasSuffix(arg, "/") || strings.ContainsAny(arg, "*?") || regexp.MustCompile(`\.[A-Za-z]{1,5}$`).MatchString(arg)
		}
		if paths || strings.ContainsRune(strings.Join(rest, ""), unknownWords) || has("--pathspec-from-file", "--ours", "--theirs", "--patch", "-p") {
			return loses("git checkout -- <paths>", "Discards uncommitted changes to files")
		}
		return allowed()
	case "restore":
		if !has("--staged", "-S") || has("--worktree", "-W") {
			return loses("git restore", "Discards uncommitted changes to files")
		}
		return allowed()
	case "rm":
		if has("--cached", "-n", "--dry-run") || !has("--force", "-f") {
			return allowed()
		}
		return loses("git rm --force", "Deletes files, with any uncommitted changes in them")
	case "branch":
		if has("-D") || has("-d", "--delete") && has("-f", "--force") || has("-M", "-C") {
			return loses("git branch -D", "Deletes or replaces a branch that may hold unmerged work")
		}
		if has("-f", "--force") {
			return loses("git branch --force", "Moves a branch away from its commits")
		}
		return allowed()
	case "stash":
		if len(plain) > 0 && (plain[0] == "drop" || plain[0] == "clear") {
			return loses("git stash "+plain[0], "Deletes stashed work")
		}
		if len(plain) > 0 && startsUnknown(plain[0]) {
			return loses("git stash", "Runs a stash command that is worked out while it runs")
		}
		return allowed()
	case "tag":
		if has("-d", "--delete") {
			return loses("git tag --delete", "Deletes a tag")
		}
		if has("-f", "--force") {
			return loses("git tag --force", "Moves a tag")
		}
		return allowed()
	case "worktree":
		if len(plain) > 0 && plain[0] == "remove" {
			if has("-f", "--force") || unknown(strings.Join(rest, "")) {
				return loses("git worktree remove --force", "Deletes a checkout with any uncommitted work in it")
			}
			return needs("git worktree remove", "Deletes the checkout "+show(strings.Join(plain[1:], " "))+". Git refuses if it has uncommitted work", placeLocal, "Its branch stays, so it can be added again").lasting("worktree")
		}
		return allowed()
	case "config":
		return gitConfig(rest, plain)
	case "remote":
		if len(plain) == 0 || set("show get-url")[plain[0]] {
			return allowed()
		}
		if plain[0] == "update" || plain[0] == "prune" {
			return allowed()
		}
		return needs("git remote "+show(plain[0]), "Changes where this repository pushes to and fetches from", placeLocal, "Can be undone by hand")
	case "rebase":
		if has("--exec", "-x") {
			for i, arg := range rest {
				body := ""
				if value, ok := strings.CutPrefix(arg, "--exec="); ok {
					body = value
				} else if (arg == "--exec" || arg == "-x") && i+1 < len(rest) {
					body = rest[i+1]
				} else {
					continue
				}
				return stricter(unsure(), s.script(body))
			}
			return unreadable("git rebase runs a command")
		}
		return allowed()
	case "bisect":
		if len(plain) > 0 && plain[0] == "run" {
			for i, arg := range rest {
				if arg == "run" {
					inner := &shellCheck{checkContext: s.checkContext, depth: s.depth + 1}
					return stricter(unsure(), inner.check(rest[i+1:]))
				}
			}
		}
		return allowed()
	case "submodule":
		if len(plain) > 0 && plain[0] == "foreach" {
			for i, arg := range rest {
				if arg == "foreach" {
					return s.script(strings.Join(skipOptions(rest[i+1:], ""), " "))
				}
			}
		}
		if len(plain) == 0 || set("status update init summary sync")[plain[0]] && !has("-f", "--force") {
			return allowed()
		}
		return loses("git submodule "+show(plain[0]), "Changes this repository's submodules")
	case "lfs":
		if len(plain) > 0 && set("ls-files status env fetch pull version logs")[plain[0]] {
			return allowed()
		}
		if len(plain) > 0 && plain[0] == "push" {
			return needs("git push", "Uploads files to the remote", placeRemote, undoSeen)
		}
		return needs("git lfs", "Changes how this repository stores large files", placeLocal, undoMaybe)
	case "reflog":
		if len(plain) == 0 || plain[0] != "expire" && plain[0] != "delete" {
			return allowed()
		}
		return loses("git reflog "+plain[0], "Deletes the history that makes other steps undoable")
	case "gc", "prune", "repack":
		if sub == "gc" && !has("--prune") {
			return allowed()
		}
		return loses("git "+sub, "May delete commits nothing points to")
	case "filter-branch", "filter-repo", "replace", "update-ref", "symbolic-ref":
		if sub == "symbolic-ref" && len(plain) < 2 && !has("-d", "--delete") {
			return allowed()
		}
		return loses("git "+sub, "Rewrites history or moves branches directly")
	case "refs":
		if len(plain) > 0 && set("verify list exists")[plain[0]] {
			return allowed()
		}
	case "pull", "fetch":
		if has("--force", "-f") && sub == "fetch" || strings.Contains(strings.Join(plain, " "), "+") {
			for _, arg := range plain {
				if strings.Contains(arg, ":refs/heads/") || strings.Contains(arg, ":") && !strings.Contains(arg, ":refs/remotes/") && !strings.Contains(arg, "//") && !strings.Contains(arg, "@") {
					return loses("git fetch --force", "Overwrites a local branch")
				}
			}
		}
		return allowed()
	}
	if gitReads[sub] {
		if has("--output") || sub == "diff" && has("--ext-diff") {
			for i, arg := range rest {
				if value, ok := strings.CutPrefix(arg, "--output="); ok {
					return classifyWrite(value)
				}
				if arg == "--output" && i+1 < len(rest) {
					return classifyWrite(rest[i+1])
				}
			}
		}
		return allowed()
	}
	if gitLocal[sub] {
		return allowed()
	}
	return needs("git "+show(sub), "Runs “git "+show(sub)+"”, which may be an alias for something else", "", undoMaybe)
}

func (s *shellCheck) gitPush(sub string, rest, plain []string) verdict {
	const forced = "Force pushes are blocked in Relay chats; run one yourself if you mean it."
	if hasOption(rest, "--force", "--force-with-lease", "--force-if-includes", "--mirror", "-f") {
		return block("git push --force", forced)
	}
	// Any shorter spelling git would accept for a force option.
	for _, arg := range rest {
		if len(arg) > 3 && strings.HasPrefix("--force", arg) {
			return block("git push --force", forced)
		}
	}
	for _, arg := range rest {
		if strings.HasPrefix(arg, "+") {
			return block("git push --force", "A + refspec force pushes; force pushes are blocked in Relay chats.")
		}
	}
	if anyStartsUnknown(rest) {
		v := block("git push (unclear)", "Relay cannot see what this push sends or whether it is forced.")
		v.Fix = "Relay cannot see what this push sends, because part of it is a variable or a command's output. Run it again with the remote and the branch written out in full."
		return v
	}
	if sub != "push" {
		return needs("git "+sub, "Pushes commits to a remote", placeRemote, undoSeen)
	}
	if hasOption(rest, "--receive-pack", "--exec") {
		return needs("git push", "Pushes, and starts another program on the remote", placeRemote, undoSeen)
	}
	remote, refs := "", []string{}
	if len(plain) > 0 {
		remote, refs = plain[0], plain[1:]
	}
	deletes := hasOption(rest, "--delete", "-d", "--prune")
	for _, ref := range refs {
		deletes = deletes || strings.HasPrefix(ref, ":")
	}
	if deletes {
		return needs("git push --delete", "Deletes "+show(strings.TrimPrefix(strings.Join(refs, ", "), ":"))+" on the remote", placeRemote, undoMaybe)
	}
	what := "Pushes the current branch"
	if len(refs) > 0 {
		what = "Pushes " + show(strings.Join(refs, ", "))
	}
	if remote != "" {
		what += " to " + show(remote)
	}
	return needs("git push", what, placeRemote, undoSeen)
}

func gitConfig(rest, plain []string) verdict {
	if hasOption(rest, "--get", "--get-all", "--get-regexp", "--get-urlmatch", "--list", "-l", "--name-only") || len(plain) > 0 && (plain[0] == "get" || plain[0] == "list") {
		return allowed()
	}
	words := plain
	if len(words) > 0 && (words[0] == "set" || words[0] == "unset") {
		words = words[1:]
	}
	if len(words) == 1 && len(plain) == 1 && !hasOption(rest, "--unset", "--unset-all", "--edit", "-e", "--remove-section", "--rename-section") {
		return allowed()
	}
	if len(words) == 2 && !unknown(words[0]+words[1]) && gitSettings.MatchString(words[0]+"="+words[1]) && !hasOption(rest, "--global", "--system", "--file", "-f") {
		return allowed()
	}
	key := "a setting"
	if len(words) > 0 {
		key = show(words[0])
	}
	return needs("git config", "Changes "+key+" in git's settings, which can make later git commands run something", placeLocal, "Can be undone by hand")
}

// ---- GitHub CLI ----

// ghReads are the subcommands that only look; ghFiles also write files here.
var ghReads = map[string]map[string]bool{
	"pr": set("view list ls status diff checks"), "issue": set("view list ls status"), "release": set("view list ls verify verify-asset"),
	"repo": set("view list ls"), "workflow": set("view list ls"), "run": set("view list ls watch"), "secret": set("list ls"), "variable": set("list ls get"),
	"label": set("list ls"), "gist": set("view list ls"), "cache": set("list ls"), "ruleset": set("view list ls check"), "project": set("view list ls field-list item-list"),
	"search": set("code commits issues prs repos"), "auth": set("status"), "org": set("list ls"), "attestation": set("verify"), "alias": set("list ls"), "extension": set("list ls search browse"), "config": set("get list ls"),
	"status": nil, "version": nil, "help": nil, "completion": nil,
}
var ghFiles = map[string]map[string]bool{"pr": set("checkout co"), "repo": set("clone set-default"), "run": set("download"), "release": set("download"), "gist": set("clone"), "browse": nil}

func (s *shellCheck) gh(args []string) verdict {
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
	group, rest := args[0], args[1:]
	// A repository may come before the subcommand: gh pr -R owner/name view.
	words := skipOptions(rest, "-R --repo --hostname")
	sub := ""
	if len(words) > 0 {
		sub = words[0]
	}
	if startsUnknown(group) || startsUnknown(sub) && group != "search" {
		return needs("gh", "Runs gh with a subcommand that is worked out while it runs", placeRemote, undoMaybe)
	}
	if group == "pr" && sub == "merge" {
		return block("gh pr merge", "Merging pull requests is blocked in Relay chats; merge it yourself.")
	}
	if group == "api" {
		return classifyGHAPI(rest)
	}
	if group == "auth" && (sub == "token" || sub == "status" && hasOption(rest, "--show-token", "-t")) {
		s.secrets = true
		return needs("gh auth token", "Prints your GitHub login token", placeLocal, "Anything that sees it can act as you")
	}
	if group == "auth" && sub != "status" && sub != "" {
		return needs("gh auth "+sub, "Changes how this machine signs in to GitHub", placeLocal, undoMaybe)
	}
	if hasOption(rest, "--help") {
		return allowed()
	}
	for _, list := range []map[string]map[string]bool{ghReads, ghFiles} {
		if subs, ok := list[group]; ok && (subs == nil || subs[sub] || sub == "") {
			return allowed()
		}
	}
	rule := "gh " + group
	if sub != "" {
		rule += " " + sub
	}
	target := ""
	if len(words) > 1 && !strings.HasPrefix(words[1], "-") {
		target = " " + show(words[1])
	}
	what := "Changes something on GitHub (" + rule + target + ")"
	switch {
	case ghWrites[group] == nil:
		what = "Runs “" + rule + "”, a gh command Relay does not know"
	case group == "pr" && sub == "create":
		what = "Opens a pull request"
	case group == "pr" && sub == "ready":
		what = "Marks pull request" + target + " ready for review"
	case sub == "comment" || sub == "review":
		what = "Posts a " + sub + " on " + map[string]string{"pr": "pull request", "issue": "issue"}[group] + target
	case sub == "delete":
		return needs(rule, "Deletes "+group+target+" on GitHub", placeRemote, undoNo)
	}
	return needs(rule, what, placeRemote, undoSeen)
}

var graphWrites = regexp.MustCompile(`(?i)\b(mutation|subscription)\b`)
var mergePath = regexp.MustCompile(`(^|/)(pulls/[^/]+/merge|merges|merge-upstream)/?(\?|$)`)

// gh api reads with GET unless a method is set or fields are sent (which make it a POST).
func classifyGHAPI(args []string) verdict {
	method, endpoint, query := "", "", ""
	fields, opaque := false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() string {
			if eq := strings.IndexByte(arg, '='); eq > 0 && strings.HasPrefix(arg, "--") {
				return arg[eq+1:]
			}
			if len(arg) > 2 && !strings.HasPrefix(arg, "--") {
				return strings.TrimPrefix(arg[2:], "=")
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		long, _, _ := strings.Cut(arg, "=")
		field := func(v string) {
			fields = true
			if key, body, _ := strings.Cut(v, "="); key == "query" {
				query = body
				opaque = opaque || unknown(body) || strings.HasPrefix(body, "@")
			} else if startsUnknown(v) {
				opaque = true
			}
		}
		switch {
		case startsUnknown(arg) && (endpoint != "" || strings.ContainsRune(arg, unknownWords)):
			opaque = true
		case long == "--method" || strings.HasPrefix(arg, "-X"):
			method = strings.ToUpper(value())
		case long == "--field" || long == "--raw-field" || strings.HasPrefix(arg, "-f") || strings.HasPrefix(arg, "-F"):
			field(value())
		case long == "--input":
			fields, opaque = true, true
			value()
		case set("--header --jq --template --cache --hostname --preview")[long] || len(arg) > 1 && arg[0] == '-' && strings.ContainsRune("Hqtp", rune(arg[1])):
			value()
		case set("--paginate --slurp --silent --include --verbose -i --help")[arg]:
		case strings.HasPrefix(arg, "-"):
			opaque = true
		case endpoint == "":
			endpoint = arg
		}
	}
	if method == "" && fields {
		method = "POST"
	}
	reads := method == "" || method == "GET" || method == "HEAD"
	if graph := strings.Trim(endpoint, "/") == "graphql"; graph {
		if strings.Contains(strings.ToLower(query), "mergepullrequest") || strings.Contains(strings.ToLower(query), "automerge(") || strings.Contains(strings.ToLower(query), "mergebranch") || strings.Contains(strings.ToLower(query), "enqueuepullrequest") {
			return block("gh pr merge", "Merging is blocked in Relay chats; merge it yourself.")
		}
		if !opaque && (query == "" && reads || query != "" && !graphWrites.MatchString(query)) {
			return allowed()
		}
		return needs("gh api (write)", "Sends a GraphQL request that may change something on GitHub", placeRemote, undoSeen)
	}
	if !reads && mergePath.MatchString(endpoint) {
		return block("gh pr merge", "Merging is blocked in Relay chats; merge it yourself.")
	}
	if reads && !opaque {
		return allowed()
	}
	what := "Sends a " + show(method) + " request to GitHub"
	if reads {
		what = "Sends a request to GitHub that Relay cannot fully read"
	}
	if endpoint != "" {
		what += " (" + show(endpoint) + ")"
	}
	return needs("gh api (write)", what, placeRemote, undoSeen)
}

// ---- HTTP clients ----

// curlFlags take no value, or only change how a reply is shown or fetched.
var curlFlags = set(`--silent --show-error --fail --fail-with-body --fail-early --location --location-trusted --include --head --verbose --compressed --insecure --get --globoff --no-buffer --progress-bar --no-progress-meter --http1.0 --http1.1 --http2 --http3 --ipv4 --ipv6 --remote-name --remote-name-all --remote-header-name --create-dirs --parallel --next --tcp-nodelay --keepalive --no-keepalive --path-as-is --ssl-reqd --tlsv1.2 --tlsv1.3 --styled-output --no-styled-output --disable --version --help --raw --tr-encoding --suppress-connect-headers --retry-connrefused --retry-all-errors --continue-at --junk-session-cookies --remove-on-error --no-clobber --list-only`)
var curlValues = set(`--output --output-dir --max-time --connect-timeout --retry --retry-delay --retry-max-time --write-out --user-agent --referer --range --max-redirs --url --resolve --cacert --capath --limit-rate --max-filesize --interface --dns-servers --unix-socket --time-cond --etag-save --etag-compare --stderr --trace --trace-ascii --dump-header --parallel-max --proto --proto-default --proto-redir --speed-limit --speed-time --keepalive-time --url-query --cookie-jar --connect-to --rate --expect100-timeout`)

func (s *shellCheck) curl(args []string) verdict {
	r := httpRequest{client: "curl"}
	get := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		if startsUnknown(arg) && strings.ContainsRune(arg, unknownWords) && !strings.Contains(arg, "://") {
			r.unclear = true
			continue
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			r.urls = append(r.urls, arg)
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, value, inline := strings.Cut(arg, "=")
			if !inline && !curlFlags[name] {
				value = next()
			}
			switch {
			case name == "--request":
				r.method = value
			case strings.HasPrefix(name, "--data") || name == "--json":
				r.body(value, name == "--data-raw")
				at, equals := strings.Index(value, "@"), strings.Index(value, "=")
				r.file = r.file || name == "--data-urlencode" && at >= 0 && (equals < 0 || at < equals)
			case strings.HasPrefix(name, "--form"), name == "--upload-file":
				r.body("@"+value, false)
			case name == "--header" || name == "--proxy-header":
				r.header(value)
			case name == "--output" || name == "--cookie-jar" || name == "--dump-header" || name == "--trace" || name == "--trace-ascii" || name == "--stderr" || name == "--etag-save":
				r.writes = append(r.writes, value)
			case name == "--url":
				r.urls = append(r.urls, value)
			case set("--user --netrc --netrc-file --netrc-optional --cookie --cert --key --oauth2-bearer --aws-sigv4 --proxy-user --delegation --negotiate --ntlm --digest --basic --anyauth")[name]:
				r.secret = true
			case name == "--get":
				get = true
			case !curlFlags[name] && !curlValues[name]:
				r.unclear = true
			}
			continue
		}
		// A cluster of short options; the first that takes a value takes the rest of the word.
		for j, letter := range arg[1:] {
			rest := string([]rune(arg[1:])[len([]rune(arg[1:][:j]))+1:])
			value := func() string {
				if rest != "" {
					return rest
				}
				return next()
			}
			done := true
			switch letter {
			case 'X':
				r.method = value()
			case 'd':
				r.body(value(), false)
			case 'F', 'T':
				r.body("@"+value(), false)
			case 'H':
				r.header(value())
			case 'u', 'b', 'E', 'U':
				r.secret = true
				value()
			case 'o', 'c', 'D':
				r.writes = append(r.writes, value())
			case 'm', 'w', 'A', 'e', 'r', 'Y', 'y', 'z', 'C':
				value()
			case 'n':
				r.secret, done = true, false
			case 'G':
				get, done = true, false
			case 's', 'S', 'f', 'L', 'i', 'I', 'v', 'k', 'g', 'N', '#', 'O', 'J', 'Z', 'q', 'h', 'V', '0', '1', '2', '3', '4', '6', 'R', 'j', 'l', 'a', ':':
				done = false
			default:
				r.unclear = true
			}
			if done {
				break
			}
		}
	}
	if get && !r.file {
		r.sends = false
	}
	return r.decide()
}

type httpRequest struct {
	client, method, data string
	urls, writes         []string
	sends, secret, file  bool
	unclear              bool
}

func (r *httpRequest) body(value string, raw bool) {
	r.sends = true
	if strings.HasPrefix(value, "@") && !raw {
		r.file = true
	}
	r.data += value + "\n"
}

func (r *httpRequest) header(value string) {
	name, _, _ := strings.Cut(value, ":")
	if secretWord.MatchString(name) || strings.HasPrefix(value, "@") || startsUnknown(value) {
		r.secret = true
	}
	if strings.EqualFold(strings.TrimSpace(name), "X-HTTP-Method-Override") {
		r.unclear = true
	}
}

func (r *httpRequest) hosts() (hosts []string, local bool) {
	local = len(r.urls) > 0
	for _, address := range r.urls {
		if !strings.Contains(address, "://") {
			address = "http://" + address
		}
		// The host ends before anything that is only known at run time.
		visible := address
		if at := strings.IndexFunc(address, func(c rune) bool { return c == unknownText || c == unknownWords }); at >= 0 {
			visible = address[:at]
			if strings.Count(visible, "/") < 3 {
				return append(hosts, "an address worked out while it runs"), false
			}
		}
		parsed, err := url.Parse(visible)
		if err != nil || parsed.Host == "" {
			return append(hosts, show(address)), false
		}
		if parsed.User != nil {
			r.secret = true
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			r.unclear = r.unclear || parsed.Scheme != "file"
		}
		host := parsed.Hostname()
		ip := net.ParseIP(host)
		local = local && (host == "localhost" || ip != nil && ip.IsLoopback())
		hosts = append(hosts, parsed.Host)
	}
	return hosts, local
}

// A database's own read, sent to a server on this machine.
var queryReads = regexp.MustCompile(`(?is)^\s*(select|show|describe|desc|explain|exists|with)\b`)
var queryWrites = regexp.MustCompile(`(?i)\b(insert|update|delete|alter|drop|create|truncate|grant|outfile|dumpfile)\b|\b(url|remote|remotesecure|s3|mysql|postgresql|executable|pg_\w+|lo_\w+|dblink\w*)\s*\(`)

func (r *httpRequest) decide() verdict {
	hosts, local := r.hosts()
	host := "a server"
	if len(hosts) > 0 {
		host = show(strings.Join(hosts, ", "))
	}
	result := allowed()
	for _, path := range r.writes {
		result = stricter(result, classifyWrite(path))
	}
	where, kind := placeRemote, ""
	if local && len(hosts) == 1 && !r.unclear {
		// A server on this machine; the person may let this address be used for a while.
		where, kind = placeLocal, "local:"+hosts[0]
	} else if local {
		where = placeLocal
	}
	for _, address := range append(append([]string{}, r.urls...), r.data) {
		r.secret = r.secret || secretPath(address)
	}
	if r.secret {
		result = stricter(result, needs("credentials", "Sends a login, token or cookie to "+host, where, undoNo))
	}
	method := strings.ToUpper(r.method)
	writes := r.sends || method != "" && !readMethod(method)
	if writes && local && !r.file && !unknown(r.data) && (method == "" || method == "POST" || readMethod(method)) && queryReads.MatchString(r.data) && !queryWrites.MatchString(r.data) && !strings.Contains(strings.Trim(strings.TrimSpace(r.data), ";"), ";") {
		return result
	}
	switch {
	case writes && method != "" && !readMethod(method):
		result = stricter(result, needs(r.client+" (write)", "Sends a "+show(method)+" request to "+host, where, undoMaybe).lasting(kind))
	case writes:
		result = stricter(result, needs(r.client+" (write)", "Sends data to "+host, where, undoMaybe).lasting(kind))
	case r.unclear:
		result = stricter(result, needs(r.client+" (unclear)", "Sends a request to "+host+" that Relay cannot fully read", where, undoMaybe))
	}
	return result
}

func (s *shellCheck) wget(args []string) verdict {
	r := httpRequest{client: "wget"}
	flags := set(`--quiet --no-verbose --verbose --continue --timestamping --server-response --spider --no-check-certificate --content-disposition --recursive --no-parent --page-requisites --convert-links --mirror --help --version --no-clobber --force-directories --no-directories --show-progress --inet4-only --inet6-only`)
	values := set(`--output-document --output-file --append-output --tries --timeout --wait --directory-prefix --user-agent --level --accept --reject --domains --limit-rate --waitretry --max-redirect --progress --quota --referer`)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, inline := strings.Cut(arg, "=")
		switch {
		case startsUnknown(arg) && strings.ContainsRune(arg, unknownWords):
			r.unclear = true
		case !strings.HasPrefix(arg, "-"):
			r.urls = append(r.urls, arg)
		case !strings.HasPrefix(arg, "--"):
			if strings.ContainsAny(arg, "OoaPtTwUlADRQ") {
				if last := arg[len(arg)-1:]; strings.ContainsAny(last, "OoaPtTwUlADRQ") && i+1 < len(args) {
					i++
					if strings.ContainsAny(last, "OoaP") {
						r.writes = append(r.writes, args[i])
					}
				}
			} else if strings.ContainsAny(arg, "ei") {
				r.unclear = true
			}
		default:
			if !inline && !flags[name] && i+1 < len(args) {
				i++
				value = args[i]
			}
			switch {
			case name == "--method":
				r.method = value
			case strings.HasPrefix(name, "--post-") || strings.HasPrefix(name, "--body-"):
				r.body("@"+value, false)
			case name == "--header":
				r.header(value)
			case strings.HasPrefix(name, "--output") || name == "--directory-prefix" || name == "--append-output":
				r.writes = append(r.writes, value)
			case strings.Contains(name, "user") && name != "--user-agent" || strings.Contains(name, "password") || strings.Contains(name, "cookies") || strings.Contains(name, "certificate") && name != "--no-check-certificate" || name == "--private-key":
				r.secret = true
			case !flags[name] && !values[name]:
				r.unclear = true
			}
		}
	}
	return r.decide()
}

// httpie takes the method and the data as plain words: http POST example.org name=value.
func (s *shellCheck) httpie(name string, args []string) verdict {
	r := httpRequest{client: name}
	for i, arg := range args {
		switch {
		case startsUnknown(arg):
			r.unclear = true
		case strings.HasPrefix(arg, "-"):
			if !set("-v -h -b -p -F --follow --verbose --headers --body --print --all --json --form -j -f --check-status --ignore-stdin --pretty --offline")[arg] {
				if strings.HasPrefix(arg, "-a") || strings.HasPrefix(arg, "--auth") || strings.HasPrefix(arg, "--session") || strings.HasPrefix(arg, "--cert") {
					r.secret = true
				}
				r.unclear = true
			}
		case len(r.urls) == 0 && regexp.MustCompile(`^[A-Za-z]+$`).MatchString(arg) && i+1 < len(args) && arg != "localhost":
			r.method = arg
		case len(r.urls) == 0:
			r.urls = append(r.urls, arg)
		case strings.Contains(arg, "==") && !strings.Contains(arg, ":="):
		case strings.Contains(arg, "=") || strings.Contains(arg, "@"):
			r.body("@"+arg, false)
		case strings.Contains(arg, ":"):
			r.header(arg)
		}
	}
	if s.command.hasData || s.command.piped && !hasOption(args, "--ignore-stdin") {
		r.sends, r.file = true, true
	}
	return r.decide()
}

package assistant

import (
	"path/filepath"
	"regexp"
	"strings"
)

// What Relay can tell about a program it has no rules for, and which project commands are tests,
// builds, linters and formatters.

// ownRules are the programs shellCheck.program handles by name, besides the tables.
var ownRules = set(`git gh curl wget http https xh xhs sh bash zsh dash ksh fish eval trap source . alias find gfind fd fdfind rm srm shred tee sed gsed awk gawk mawk nawk sort gsort yq sysctl ifconfig xcode-select dig host nslookup ping traceroute whois nohup setsid builtin noglob nocorrect chronic unbuffer caffeinate time exec command nice ionice stdbuf arch repeat timeout gtimeout sudo doas env genv xargs gxargs watch coproc parallel`)

func knownProgram(name string) bool {
	_, outward := outwardPrograms[name]
	return outward || readPrograms[name] || shellWords[name] || localPrograms[name] || projectPrograms[name] || ownRules[name]
}

// remoteWrite is a word that suggests a change to something outside this machine.
// maybeRemote are words for changes that are as often local ("checkout add"). They count only
// beside something kept on a server ("reviewer add").
var maybeRemote = set(`add put insert replace update sync register`)
var remoteThings = set(`pr prs mr mrs pull pulls pull-request issue issues ticket tickets review reviewer reviewers release releases label labels comment comments workflow workflows pipeline team teams member members user users secret secrets variable webhook wiki gist repo repository remote cloud cluster service dns incident queue project projects channel message`)

func namesRemote(words []string) bool {
	for _, word := range words {
		if remoteThings[word] {
			return true
		}
	}
	return false
}

// addsRemotely judges words[i] with the words around it, taking "add-label" apart.
func addsRemotely(words []string, i int) bool {
	near := []string{}
	for _, word := range words[:min(4, len(words))] {
		near = append(near, word)
		near = append(near, nameWords(word)...)
	}
	for _, part := range nameWords(words[i]) {
		if maybeRemote[part] && i < 4 {
			return namesRemote(near)
		}
	}
	return false
}

func remoteWrite(word string) bool {
	return outwardWords[word] || unknownWrites[word] || outwardWord(word) != ""
}

// localChange is a word that suggests a change of some kind, so the command is no plain read.
var localChange = set(`add put insert replace update sync register start stop restart up down install uninstall clean init migrate seed reset open build test lint format fmt fix write save commit checkout use switch kill serve watch exec run`)

// plainReads are subcommands that by common use only look.
var plainReads = set(`status list ls view show get log logs diff info describe search find history inspect explain whoami version help checks details files summary overview comments reviews`)

// quietOptions change only how the answer is printed.
var quietOptions = set(`--json --no-color --color --verbose --quiet --no-pager -v -q`)

// subcommands are the leading words of a command that name what it does.
func subcommands(args []string) []string {
	words := []string{}
	for _, arg := range args {
		if quietOptions[arg] {
			continue
		}
		if len(words) == 3 || !trustedSubcommand.MatchString(arg) {
			break
		}
		words = append(words, arg)
	}
	return words
}

// trustEntry is what "don't ask again" would save for this command, or "" when nothing narrow
// enough names it.
func trustEntry(name string, args []string) string {
	words := subcommands(args)
	if len(words) > 2 {
		words = words[:2]
	}
	if plain := plainWords(args); len(words) == 0 && len(plain) > 0 && !strings.Contains(plain[0], "/") {
		return ""
	}
	line, err := parseTrusted(strings.Join(append([]string{name}, words...), " "))
	if err != nil {
		return ""
	}
	return line
}

func trustCovers(entries []string, name string, args []string) bool {
	line := trustEntry(name, args)
	if line == "" {
		return false
	}
	words := subcommands(args)
	return contains(entries, line) || len(words) == 3 && contains(entries, strings.Join(append([]string{name}, words...), " "))
}

// readsOnly says whether an unknown program's words are those of a plain read.
func readsOnly(args []string) bool {
	words := subcommands(args)
	for _, word := range words {
		if runsAnother[word] {
			return false // "exec x --help" runs x.
		}
	}
	if len(args) == 1 && set("--help --version -h -V")[args[0]] || len(args) == len(words)+1 && args[len(args)-1] == "--help" {
		return true
	}
	for i, word := range words {
		if plainReads[word] {
			return true
		}
		// "review list" looks at what it names; "sync list" does something first.
		if localChange[word] || remoteWrite(word) && !(i+1 < len(words) && nounBeforeRead(word, words[i+1])) {
			return false
		}
	}
	return false
}

// nounBeforeRead tells "release view", which looks at a release, from "release".
func nounBeforeRead(word, next string) bool {
	return set("review comment release deploy merge")[word] && (plainReads[next] || next == "diagnose")
}

func (s *shellCheck) unknownProgram(name string, args []string) verdict {
	if s.functions[name] {
		return unsure()
	}
	own := s.file || s.packaged
	if !own {
		// It may use the network, and what it prints or is given is its own business.
		s.network, s.foreign = true, true
	}
	if len(args) > 0 && startsUnknown(args[0]) {
		return needs(name, "Runs "+name+" with a subcommand that is worked out while it runs", "", undoMaybe)
	}
	if word := outwardWord(strings.TrimSuffix(name, filepath.Ext(name))); word != "" {
		return s.maybeOutward(name, word)
	}
	if v, found := s.reachesOut(name, args); found {
		return v
	}
	if own {
		// A script, a built binary or an installed package: the project's own code.
		return unsure()
	}
	words := subcommands(args)
	label := strings.Join(append([]string{name}, words[:min(2, len(words))]...), " ")
	unclear := false
	for _, arg := range args {
		// "$folder/file" is a path wherever the folder is; "$x" could be any option.
		path := strings.HasPrefix(arg, string(unknownText)+"/") && !strings.ContainsRune(arg, unknownWords)
		unclear = unclear || startsUnknown(arg) && !path
	}
	if unclear {
		return needs(label, "Runs “"+show(label)+"” with options that are worked out while it runs", "", undoMaybe)
	}
	if !s.strict {
		// Not knowing a program is no reason to ask unless the person chose that in Settings.
		return unsure()
	}
	real := !s.shifted && s.installed != nil && s.installed(name)
	if real && readsOnly(args) {
		return unsure()
	}
	v := needs(label, "Runs “"+show(label)+"”, a program Relay does not know", "", undoMaybe)
	_, defined := s.functions[name]
	// Through an environment runner the environment picks the program, so the person trusts the
	// whole phrase, runner included, or nothing.
	if (real || s.runner != "") && s.plainCall && !defined {
		entries := s.trusted
		if s.runner != "" {
			entries = []string{}
			for _, line := range s.trusted {
				if rest, ok := strings.CutPrefix(line, s.runner+" "); ok {
					entries = append(entries, rest)
				}
			}
		}
		if trustCovers(entries, name, args) {
			return unsure()
		}
		if entry := trustEntry(name, args); entry != "" {
			v.Steps[0].Trust = strings.TrimSpace(s.runner + " " + entry)
		}
	}
	return v
}

// reachesOut looks for words, options and values that suggest a change elsewhere or a login. No
// trusted entry covers these.
func (s *shellCheck) reachesOut(name string, args []string) (verdict, bool) {
	words, all := []string{}, plainWords(args)
	for _, arg := range all {
		if strings.ContainsAny(arg, "/.=: ") || isDigits(arg) {
			continue
		}
		words = append(words, arg)
	}
	for i, word := range words {
		if secretWord.MatchString(word) && !(i > 0 && checkWords[words[0]]) && !(i+1 < len(words) && set("status list")[words[i+1]]) {
			s.secrets = true
			return needs(name+" "+word, "Runs “"+show(name+" "+word)+"”, which handles a login", placeLocal, undoMaybe), true
		}
		if i+1 < len(words) && nounBeforeRead(word, words[i+1]) {
			continue
		}
		if outwardWords[word] || unknownWrites[word] || addsRemotely(words, i) || i < 3 && outwardWord(word) != "" {
			return s.maybeOutward(strings.Join(append([]string{name}, words[:min(i+1, 3)]...), " "), word), true
		}
	}
	for i, arg := range args {
		if !s.file && secretPath(arg) {
			return needs("credentials", "Gives a file with a login to "+name, placeRemote, undoNo), true
		}
		if scriptSends.MatchString(arg) {
			return needs(name+" script", "Has "+name+" run a command that may push, post or send something", placeRemote, undoMaybe), true
		}
		value := ""
		if v, ok := strings.CutPrefix(arg, "--method="); ok {
			value = v
		} else if (arg == "-X" || arg == "--method" || arg == "--request") && i+1 < len(args) {
			value = args[i+1]
		} else if v, ok := strings.CutPrefix(arg, "-X"); ok && v != "" {
			value = v
		}
		if value != "" && !readMethod(value) || strings.HasPrefix(arg, "--data") || arg == "--field" || arg == "--raw-field" || arg == "--input" || contains(words, "api") && (strings.HasPrefix(arg, "-f") || strings.HasPrefix(arg, "-F") || strings.HasPrefix(arg, "-d")) {
			return s.maybeOutward(name, "send"), true
		}
		if option, ok := strings.CutPrefix(arg, "--"); ok && !s.file {
			option, _, _ = strings.Cut(option, "=")
			if outwardWords[option] || unknownWrites[option] || option == "force" || option == "yes" {
				return s.maybeOutward(name, option), true
			}
			if secretWord.MatchString(option) {
				return needs("credentials", "Gives "+name+" a login", placeRemote, undoNo), true
			}
		}
		if v, ok := writtenTo(args, i); ok && s.foreign && !s.stays(v) {
			return needs("write outside the checkout", "Has "+name+" write to "+show(v)+", outside the checkout", placeLocal, undoMaybe), true
		}
		if arg == "--" && i+1 < len(args) && knownProgram(args[i+1]) {
			inner := &shellCheck{checkContext: s.checkContext, depth: s.depth + 1, command: s.command}
			if v := inner.check(args[i+1:]); v.Decision != verdictAllow {
				return v, true
			}
		}
	}
	return verdict{}, false
}

// writtenTo is the file an option at i tells a program to write.
func writtenTo(args []string, i int) (string, bool) {
	name, value, inline := strings.Cut(args[i], "=")
	if !set("-o --output --out --outfile --output-file --out-dir --output-dir --dest")[name] {
		return "", false
	}
	if !inline {
		if i+1 >= len(args) {
			return "", false
		}
		value = args[i+1]
	}
	// "-o json" names a format; a place has a slash.
	return value, strings.Contains(value, "/")
}

// stays says whether a file is in the checkout or a temporary folder.
func (c checkContext) stays(path string) bool {
	switch {
	case path == "" || path == "-" || isDigits(path) || strings.HasPrefix(path, "/dev/"):
		return true // classifyWrite checks devices.
	case unknown(path) || strings.Contains(path, ".."):
		return false
	case strings.HasPrefix(path, string(freshTemp)):
		return true
	}
	for _, dir := range []string{"/tmp", "/var/tmp", "/var/folders"} {
		// Following links, so one in a temporary folder cannot lead out of it.
		if (within(dir, path) || within("/private"+dir, path)) && insideCheckout(dir, path) {
			return true
		}
	}
	return c.inside != nil && c.inside(path)
}

// Programs whose only job is to test, build, lint or format.
var checkers = set(`gofmt goimports golangci-lint staticcheck rustfmt tsc eslint prettier biome oxlint stylelint jest vitest mocha pytest ruff black isort flake8 mypy pyright pylint tox nox rspec rubocop ktlint swiftlint ctest ninja clang-format clang-tidy phpunit pre-commit gcc g++ clang clang++ cc c++ rustc javac swiftc kotlinc`)
var checkWords = set(`test tests check checks lint build compile fmt format typecheck types tsc vet clippy style coverage bench unit integration spec`)

// testsOrBuilds says whether a project command only tests, builds, lints or formats. It runs the
// project's code, as that work does; other scripts and programs do not count.
func testsOrBuilds(name string, args []string) bool {
	if checkers[name] {
		return true
	}
	plain := plainWords(args)
	first, second := "", ""
	if len(plain) > 0 {
		first = plain[0]
	}
	if len(plain) > 1 {
		second = plain[1]
	}
	named := func(word string) bool {
		parts := nameWords(word)
		if strings.ContainsAny(word, "/.") || len(parts) == 0 {
			return false
		}
		for _, part := range parts {
			if outwardWords[part] || unknownWrites[part] {
				return false
			}
		}
		return checkWords[parts[0]]
	}
	switch name {
	case "go":
		return set("test build vet fmt")[first]
	case "cargo":
		return set("test build check clippy fmt nextest bench doc t b c")[first]
	case "npm", "pnpm", "yarn", "bun":
		return first == "t" || named(first) || first == "run" && named(second)
	case "make", "gmake", "just", "task", "rake":
		for _, target := range plain {
			if !strings.Contains(target, "=") && !named(target) && target != "all" {
				return false
			}
		}
		return !strings.Contains(strings.Join(args, " "), "SHELL=")
	case "mvn", "gradle", "gradlew", "mvnw", "dotnet", "swift", "xcodebuild", "bazel", "bazelisk", "buck2", "sbt", "mix", "zig", "deno", "turbo", "nx", "stack", "cabal", "dune", "meson", "pdm", "hatch":
		return named(strings.TrimPrefix(first, ":"))
	case "vite", "webpack", "rollup":
		return first == "" || first == "build"
	case "python", "python3":
		for i, arg := range args {
			if arg == "-m" && i+1 < len(args) {
				return set("pytest unittest mypy ruff black isort flake8 pylint compileall")[args[i+1]]
			}
			if !strings.HasPrefix(arg, "-") {
				break
			}
		}
	}
	return false
}

// swapsTool finds options that have a build tool start another program.
var swapsTool = regexp.MustCompile(`^--?(exec|toolexec|vettool|wrapper|runner|use-ld)(=|$)`)

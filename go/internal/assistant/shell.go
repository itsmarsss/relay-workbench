package assistant

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Reading a shell command without running it. The result is every simple command the line could
// run, wherever it hides: a pipeline, a subshell, a substitution, a here-document fed to a shell,
// a function body. Nothing is executed. A variable the line itself sets once to plain text is
// filled in; anything else the shell would work out at run time is kept as a marker, so a caller
// can see that part of a word is unknown rather than guess.

const (
	// unknownText stands for text only known at run time that stays inside its word ("$x").
	unknownText = '\uE000'
	// unknownWords is the same outside quotes, where it may become several words or none ($x).
	unknownWords = '\uE001'
	// freshTemp stands for the path of a file or folder this line made with mktemp.
	freshTemp = '\uE002'
)

func unknown(word string) bool {
	return strings.ContainsRune(word, unknownText) || strings.ContainsRune(word, unknownWords)
}

// startsUnknown says whether a word could turn out to be anything, an option included.
func startsUnknown(word string) bool {
	return strings.HasPrefix(word, string(unknownText)) || strings.ContainsRune(word, unknownWords)
}

type shellRedirect struct{ op, target string }

type shellCommand struct {
	argv      []string
	redirects []shellRedirect
	// data is a here-document or here-string on standard input; piped is another command's output.
	data    string
	hasData bool
	piped   bool
	// globName is a program name with a wildcard in it.
	globName bool
	// secretVariable is a word taken from a variable named like a login ($API_TOKEN).
	secretVariable bool
	variables      map[string]shellVariable
}

type piece struct {
	text, name string
	unknown    bool
	quoted     bool
	// from is the command whose output this is.
	from string
}

type rawCommand struct {
	seq       int
	words     [][]piece
	redirects []struct {
		op     string
		target []piece
	}
	data           string
	hasData, piped bool
	conditional    bool
	loop           bool
}

type heredoc struct {
	command *rawCommand
	end     string
	strip   bool
	literal bool
}

type shellParser struct {
	functions map[string]bool
	seq       int
	commands  []*rawCommand
}

const maxShellCommands = 2000

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// Two words side by side are a command, not arithmetic.
var looksLikeCommand = regexp.MustCompile(`[A-Za-z]\s+[-A-Za-z]`)
var heredocWord = regexp.MustCompile(`^(-?)[ \t]*('[^'\n]*'|"[^"\n]*"|\\?[\w.-]+)`)
var makesTemp = regexp.MustCompile(`^mktemp(\s+(-d|-t|-q|[\w./-]*X{3,}[\w.]*|[\w.-]+))*$`)
var nameToken = regexp.MustCompile(`[A-Za-z0-9_]+`)
var functionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]*$`)

// parseShell reads a command line into its simple commands.
func parseShell(source string) ([]shellCommand, error) {
	commands, _, err := readShell(source, nil)
	return commands, err
}

// readShell also returns the functions the line defines. outer holds variables already known.
func readShell(source string, outer map[string]shellVariable) ([]shellCommand, map[string]bool, error) {
	if strings.ContainsRune(source, unknownText) || strings.ContainsRune(source, unknownWords) || strings.ContainsRune(source, freshTemp) || strings.ContainsRune(source, 0) {
		return nil, nil, errors.New("it has characters Relay cannot read")
	}
	p := &shellParser{functions: map[string]bool{}}
	if err := p.parse(source, 0, false); err != nil {
		return nil, nil, err
	}
	commands, err := p.resolve(source, outer)
	return commands, p.functions, err
}

func literal(pieces []piece) (string, bool) {
	out := ""
	for _, part := range pieces {
		if part.unknown || part.name != "" {
			return "", false
		}
		out += part.text
	}
	return out, true
}

// bare is an unquoted literal word, as a keyword must be.
func bare(pieces []piece) string {
	if len(pieces) != 1 || pieces[0].quoted {
		return ""
	}
	word, _ := literal(pieces)
	return word
}

func (p *shellParser) parse(source string, depth int, conditional bool) error {
	if depth > 6 {
		return errors.New("nested too deeply")
	}
	runes := []rune(source)
	var current *rawCommand
	var word []piece
	inWord := false
	redirect := ""
	pending := []heredoc{}
	blocks := 0
	separator := ";"
	piped, pipedBlock := false, 0
	skipName := false
	open := func() {
		blocks++
		if piped && pipedBlock == 0 {
			pipedBlock = blocks
		}
	}
	shut := func() {
		blocks--
		if blocks < pipedBlock {
			pipedBlock = 0
		}
	}
	// cases holds, for each open case statement, whether a pattern comes next.
	cases := []bool{}
	started := func() *rawCommand {
		if current == nil {
			p.seq++
			current = &rawCommand{seq: p.seq, piped: piped || pipedBlock > 0, conditional: conditional || blocks > 0 || separator != ";"}
		}
		return current
	}
	add := func(text string, quoted bool) {
		inWord = true
		started()
		if n := len(word); n > 0 && word[n-1].name == "" && !word[n-1].unknown && word[n-1].quoted == quoted {
			word[n-1].text += text
			return
		}
		word = append(word, piece{text: text, quoted: quoted})
	}
	unresolved := func(name string, quoted bool) {
		inWord = true
		started()
		word = append(word, piece{name: name, unknown: name == "", quoted: quoted})
	}
	endWord := func() {
		if !inWord {
			return
		}
		done := word
		word, inWord = nil, false
		if redirect != "" {
			op := redirect
			redirect = ""
			switch {
			case strings.HasPrefix(op, "<<<"):
				started().hasData = true
				text := ""
				for _, part := range done {
					if part.unknown || part.name != "" {
						text += string(unknownWords)
					} else {
						text += part.text
					}
				}
				current.data += text
			case strings.HasPrefix(op, "<<"):
				end, quoted := "", false
				for _, part := range done {
					end += part.text
					quoted = quoted || part.quoted
				}
				pending = append(pending, heredoc{command: started(), end: end, strip: op == "<<-", literal: quoted})
			default:
				c := started()
				c.redirects = append(c.redirects, struct {
					op     string
					target []piece
				}{op, done})
			}
			return
		}
		c := started()
		if skipName {
			p.functions[bare(done)] = !conditional && blocks == 0 && separator == ";"
			skipName, current = false, nil
			return
		}
		if len(c.words) == 0 && !c.loop {
			switch bare(done) {
			case "if", "while", "until", "{":
				open()
				current = nil
				return
			case "then", "do", "else", "elif", "!", "time":
				current = nil
				return
			case "function":
				skipName, current = true, nil
				return
			case "fi", "done", "}":
				shut()
				current = nil
				return
			case "for", "select":
				open()
				c.loop = true
				return
			case "case":
				open()
				c.words = append(c.words, done)
				return
			}
		}
		c.words = append(c.words, done)
		if len(c.words) == 3 && bare(c.words[0]) == "case" && bare(done) == "in" {
			cases = append(cases, true)
			current = nil
		}
	}
	endCommand := func(next string) {
		endWord()
		redirect = ""
		if current != nil {
			if next == "|" || next == "&" {
				current.conditional = true
			}
			p.commands = append(p.commands, current)
		}
		current = nil
		piped = next == "|"
		separator = next
	}
	nested := func(body string) error { return p.parse(body, depth+1, true) }
	// closing finds the bracket that ends a $( … ) or ${ … } opened just before i.
	closing := func(i int, open, end rune) (int, error) {
		level, quote := 1, rune(0)
		documents := []heredoc{}
		for j := i; j < len(runes); j++ {
			r := runes[j]
			switch {
			case quote == 0 && r == '<' && j+2 < len(runes) && runes[j+1] == '<' && runes[j+2] != '<' && open == '(' && runes[i] != '(':
				// A here-document's text may hold any quote or bracket.
				rest := string(runes[j+2 : min(len(runes), j+202)])
				if m := heredocWord.FindStringSubmatch(rest); m != nil {
					documents = append(documents, heredoc{end: strings.Trim(m[2], `'"\`), strip: m[1] == "-"})
					j += 1 + len([]rune(m[0]))
				}
			case quote == 0 && r == '\n' && len(documents) > 0:
				for _, doc := range documents {
					for j < len(runes) {
						end := j + 1
						for end < len(runes) && runes[end] != '\n' {
							end++
						}
						line := ""
						if j+1 <= end && j+1 <= len(runes) {
							line = string(runes[j+1 : min(end, len(runes))])
						}
						j = end
						if doc.strip {
							line = strings.TrimLeft(line, "\t")
						}
						if line == doc.end {
							break
						}
					}
				}
				documents = nil
				j--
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
			case r == open:
				level++
			case r == end:
				level--
				if level == 0 {
					return j, nil
				}
			}
		}
		return 0, errors.New("an opening " + string(open) + " is never closed")
	}
	// inside reads the substitutions in text that is otherwise data: ${x:-$(cmd)}, $((…)), <<EOF.
	inside := func(body string) error {
		text := []rune(body)
		for j := 0; j < len(text); j++ {
			switch {
			case text[j] == '\\':
				j++
			case text[j] == '`', text[j] == '$' && j+1 < len(text) && text[j+1] == '(':
				// Read the rest as a double-quoted word: its substitutions are found and the
				// text around them is not taken for commands.
				rest := strings.ReplaceAll(string(text[j:]), `"`, " ")
				return nested(`: "` + rest + `"`)
			}
		}
		return nil
	}
	backtick := func(i int) (int, error) {
		body := strings.Builder{}
		for j := i; j < len(runes); j++ {
			if runes[j] == '\\' && j+1 < len(runes) {
				j++
				if !strings.ContainsRune("`$\\", runes[j]) {
					body.WriteRune('\\')
				}
				body.WriteRune(runes[j])
				continue
			}
			if runes[j] == '`' {
				return j, nested(body.String())
			}
			body.WriteRune(runes[j])
		}
		return 0, errors.New("a backtick is never closed")
	}
	// dollar reads an expansion at i ('$') and returns the index of its last character.
	dollar := func(i int, quoted bool) (int, error) {
		if i+1 >= len(runes) {
			add("$", quoted)
			return i, nil
		}
		next := runes[i+1]
		switch {
		case next == '(' && i+2 < len(runes) && runes[i+2] == '(':
			end, err := closing(i+2, '(', ')')
			if err != nil {
				return 0, err
			}
			// "$( (cmd) )" also starts like arithmetic; reading both ways misses neither.
			body := string(runes[i+2 : end])
			if strings.HasSuffix(body, ")") && !strings.ContainsAny(body, ";|\n$`") && !looksLikeCommand.MatchString(body) {
				// Arithmetic always gives a whole number.
				add("0", quoted)
				return end, nil
			}
			unresolved("", quoted)
			if strings.HasSuffix(body, ")") && !strings.ContainsAny(body, ";|\n") && !looksLikeCommand.MatchString(body) {
				return end, inside(body)
			}
			return end, nested(body)
		case next == '(':
			end, err := closing(i+2, '(', ')')
			if err != nil {
				return 0, err
			}
			unresolved("", quoted)
			word[len(word)-1].from = strings.TrimSpace(string(runes[i+2 : end]))
			return end, nested(string(runes[i+2 : end]))
		case next == '{':
			end, err := closing(i+2, '{', '}')
			if err != nil {
				return 0, err
			}
			body := string(runes[i+2 : end])
			if plainName.FindString(body) == body && body != "" {
				unresolved(body, quoted)
				return end, nil
			}
			unresolved("", quoted)
			return end, inside(body)
		case next == '\'' && !quoted:
			text, end, err := ansiQuote(runes, i+2)
			if err != nil {
				return 0, err
			}
			add(text, true)
			return end, nil
		case next == '"' && !quoted:
			return i, nil
		case strings.ContainsRune("@*#?$!-0123456789", next):
			unresolved("", quoted)
			return i + 1, nil
		}
		if name := plainName.FindString(string(runes[i+1:])); name != "" {
			unresolved(name, quoted)
			return i + len([]rune(name)), nil
		}
		add("$", quoted)
		return i, nil
	}
	for i := 0; i < len(runes); i++ {
		if len(p.commands) > maxShellCommands {
			return errors.New("it is too long")
		}
		r := runes[i]
		if n := len(cases); n > 0 && cases[n-1] && current == nil && !inWord {
			// Between "in" or ";;" and ")" is a pattern, not a command.
			if strings.ContainsRune(" \t\n(", r) {
				continue
			}
			end := i
			for end < len(runes) && !strings.ContainsRune(") \t\n", runes[end]) {
				end++
			}
			if string(runes[i:end]) == "esac" {
				cases = cases[:n-1]
				shut()
				i = end - 1
				continue
			}
			for end = i; end < len(runes) && runes[end] != ')'; end++ {
				if runes[end] == '\\' {
					end++
				}
			}
			if strings.ContainsAny(string(runes[i:min(end, len(runes))]), "$`") {
				return errors.New("a case pattern is worked out at run time")
			}
			cases[n-1] = false
			i = end
			continue
		}
		test := current != nil && len(current.words) > 0 && bare(current.words[0]) == "[[" && bare(current.words[len(current.words)-1]) != "]]" && bare(word) != "]]"
		switch {
		case r == '\\':
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' {
					add(string(runes[i]), true)
				}
			}
		case r == '\'':
			end := i + 1
			for end < len(runes) && runes[end] != '\'' {
				end++
			}
			if end >= len(runes) {
				return errors.New("a quote is never closed")
			}
			add(string(runes[i+1:end]), true)
			i = end
		case r == '"':
			add("", true)
			closed := false
			for i++; i < len(runes); i++ {
				c := runes[i]
				if c == '\\' && i+1 < len(runes) && strings.ContainsRune("\"\\$`\n", runes[i+1]) {
					i++
					if runes[i] != '\n' {
						add(string(runes[i]), true)
					}
					continue
				}
				if c == '"' {
					closed = true
					break
				}
				var err error
				switch c {
				case '$':
					i, err = dollar(i, true)
				case '`':
					unresolved("", true)
					i, err = backtick(i + 1)
				default:
					add(string(c), true)
				}
				if err != nil {
					return err
				}
			}
			if !closed {
				return errors.New("a quote is never closed")
			}
		case r == '$':
			end, err := dollar(i, false)
			if err != nil {
				return err
			}
			i = end
		case r == '`':
			unresolved("", false)
			end, err := backtick(i + 1)
			if err != nil {
				return err
			}
			i = end
		case (r == '<' || r == '>' || r == '=' && !inWord) && i+1 < len(runes) && runes[i+1] == '(':
			// Process substitution: a file whose content is another command's output.
			end, err := closing(i+2, '(', ')')
			if err != nil {
				return err
			}
			unresolved("", true)
			if err = nested(string(runes[i+2 : end])); err != nil {
				return err
			}
			i = end
		case r == '#' && !inWord:
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
		case test && strings.ContainsRune("<>&|()", r):
			add(string(r), false)
		case r == '&' && i+1 < len(runes) && runes[i+1] == '>':
			endWord()
			for i+1 < len(runes) && runes[i+1] == '>' {
				i++
			}
			started()
			redirect = ">"
		case r == '\n':
			// A line ending in "&&" or "|" continues on the next one.
			if current != nil || inWord {
				endCommand(";")
			}
			for _, doc := range pending {
				body := strings.Builder{}
				for i+1 < len(runes) {
					line := i + 1
					for line < len(runes) && runes[line] != '\n' {
						line++
					}
					text := string(runes[i+1 : line])
					i = line
					if doc.strip {
						text = strings.TrimLeft(text, "\t")
					}
					if text == doc.end {
						break
					}
					body.WriteString(text + "\n")
				}
				if !doc.literal {
					if err := inside(body.String()); err != nil {
						return err
					}
					if strings.ContainsAny(body.String(), "$`") {
						body.WriteRune(unknownWords)
					}
				}
				doc.command.data += body.String()
				doc.command.hasData = true
			}
			pending = pending[:0]
		case r == '(' && !inWord && (current == nil || current.loop && len(current.words) == 0) && i+1 < len(runes) && runes[i+1] == '(':
			end, err := closing(i+1, '(', ')')
			if err != nil {
				return err
			}
			body := string(runes[i+1 : end])
			if strings.ContainsAny(body, ";|&\n") || looksLikeCommand.MatchString(body) {
				err = nested(body)
			} else {
				err = inside(body)
			}
			if err != nil {
				return err
			}
			i = end
		case r == '(' && i+1 < len(runes) && nextIs(runes, i+1, ')') && current != nil && functionHeader(current, word):
			// name() { … }: the body is read like any other commands.
			i = indexOf(runes, i+1, ')')
			name := bare(word)
			if name == "" && current != nil && len(current.words) == 1 {
				name = bare(current.words[0])
			}
			p.functions[name] = !conditional && blocks == 0 && separator == ";"
			word, inWord, current, skipName = nil, false, nil, false
		case r == '(' && inWord:
			// An array (a=(…)) or a glob qualifier: its words are data, its substitutions are not.
			end, err := closing(i+1, '(', ')')
			if err != nil {
				return err
			}
			unresolved("", false)
			if err = inside(string(runes[i+1 : end])); err != nil {
				return err
			}
			i = end
		case r == '(':
			if current != nil || inWord {
				endCommand(";")
			}
			open()
		case r == ')':
			endCommand(";")
			shut()
		case r == ';' || r == '&' || r == '|':
			next := string(r)
			if i+1 < len(runes) && (runes[i+1] == r || r == '|' && runes[i+1] == '&' || r == ';' && (runes[i+1] == '&' || runes[i+1] == '|')) {
				i++
				if r == '|' && runes[i] == '&' {
					next = "|"
				} else if r != ';' {
					next = "&&"
				} else if n := len(cases); n > 0 {
					cases[n-1] = true
				}
			}
			endCommand(next)
			for r == ';' && i+1 < len(runes) && runes[i+1] == '&' {
				i++
			}
		case r == '<' || r == '>':
			// A redirection: neither a descriptor number before it (2>) nor its target is one of
			// the command's arguments.
			if n := len(word); n == 1 && !word[0].quoted && word[0].name == "" && !word[0].unknown && isDigits(word[0].text) {
				word, inWord = nil, false
			}
			endWord()
			started()
			op := string(r)
			for i+1 < len(runes) && strings.ContainsRune("><&|", runes[i+1]) && len(op) < 3 {
				i++
				op += string(runes[i])
			}
			if op == "<<" && i+1 < len(runes) && runes[i+1] == '-' {
				i++
				op = "<<-"
			}
			redirect = op
		case r == ' ' || r == '\t' || r == '\r':
			endWord()
		case r == '{' && !inWord && braceList(runes[i:]):
			// {git,push}: the shell writes the words itself.
			unresolved("", false)
			add("{", false)
		default:
			add(string(r), false)
		}
	}
	for _, doc := range pending {
		doc.command.hasData = true
	}
	endCommand(";")
	return nil
}

func nextIs(runes []rune, i int, want rune) bool {
	for i < len(runes) && (runes[i] == ' ' || runes[i] == '\t') {
		i++
	}
	return i < len(runes) && runes[i] == want
}
func indexOf(runes []rune, i int, want rune) int {
	for i < len(runes) && runes[i] != want {
		i++
	}
	return i
}
func functionHeader(c *rawCommand, word []piece) bool {
	name := bare(word)
	if len(word) == 0 && len(c.words) == 1 {
		return functionName.MatchString(bare(c.words[0]))
	}
	return len(c.words) == 0 && functionName.MatchString(name)
}

// braceList says whether an unquoted "{" starts a list the shell expands into words.
func braceList(runes []rune) bool {
	for i, r := range runes {
		if i > 0 && strings.ContainsRune(" \t\n;", r) {
			return false
		}
		if r == ',' || r == '.' && i+1 < len(runes) && runes[i+1] == '.' {
			return true
		}
		if r == '}' {
			return false
		}
	}
	return false
}

// ansiQuote decodes $'…' from i and returns the index of its closing quote.
func ansiQuote(runes []rune, i int) (string, int, error) {
	out := strings.Builder{}
	for ; i < len(runes); i++ {
		if runes[i] == '\'' {
			return out.String(), i, nil
		}
		if runes[i] != '\\' || i+1 >= len(runes) {
			out.WriteRune(runes[i])
			continue
		}
		i++
		if simple := strings.IndexRune(`abeEfnrtv\'"?`, runes[i]); simple >= 0 {
			out.WriteString([]string{"\a", "\b", "\x1b", "\x1b", "\f", "\n", "\r", "\t", "\v", `\`, "'", `"`, "?"}[simple])
			continue
		}
		base, limit, start := 8, 3, i
		switch runes[i] {
		case 'x':
			base, limit, start = 16, 2, i+1
		case 'u':
			base, limit, start = 16, 4, i+1
		case 'U':
			base, limit, start = 16, 8, i+1
		}
		end := start
		for end < len(runes) && end-start < limit {
			if _, err := strconv.ParseUint(string(runes[end]), base, 32); err != nil {
				break
			}
			end++
		}
		code, err := strconv.ParseUint(string(runes[start:end]), base, 32)
		if err != nil || code == 0 {
			return "", 0, errors.New("an escape is not one Relay reads")
		}
		out.WriteRune(rune(code))
		i = end - 1
	}
	return "", 0, errors.New("a quote is never closed")
}

type shellVariable struct {
	seq    int
	values []string
}

// variables finds the names this line sets exactly once to plain text. A name mentioned in any
// other way (read, unset, a second assignment, printf -v) is left unknown. When the assignment
// might not have happened, empty is one more possible value.
func (p *shellParser) variables(source string) map[string]shellVariable {
	found := map[string]shellVariable{}
	for _, c := range p.commands {
		if len(c.words) > 0 {
			if name := bare(c.words[0]); name == "source" || name == "." || name == "eval" {
				return found
			}
		}
	}
	if strings.Contains(source, "IFS") {
		return found
	}
	set := func(name string, seq int, values []string) {
		mentions, used := 0, 0
		for _, at := range nameToken.FindAllStringIndex(source, -1) {
			if source[at[0]:at[1]] != name {
				continue
			}
			mentions++
			before, after := source[:at[0]], source[at[1]:]
			if strings.HasSuffix(before, "$") || strings.HasSuffix(before, "${") && strings.HasPrefix(after, "}") {
				used++
			}
		}
		if mentions == used+1 {
			found[name] = shellVariable{seq: seq, values: values}
		}
	}
	for _, c := range p.commands {
		if c.loop {
			if len(c.words) < 3 || bare(c.words[1]) != "in" {
				continue
			}
			values := []string{""}
			for _, word := range c.words[2:] {
				value, ok := literal(word)
				if !ok || strings.ContainsAny(value, "*?[{") || len(values) > 24 {
					values = nil
					break
				}
				values = append(values, value)
			}
			if name := bare(c.words[0]); values != nil && plainName.FindString(name) == name && name != "" {
				set(name, c.seq, values)
			}
			continue
		}
		words := c.words
		if len(words) > 1 && bare(words[0]) == "export" {
			words = words[1:]
		}
		assigned := map[string]string{}
		for _, word := range words {
			if len(word) == 0 || word[0].quoted || word[0].name != "" || word[0].unknown || !assignment.MatchString(word[0].text) {
				assigned = nil
				break
			}
			value, ok := literal(word)
			if last := word[len(word)-1]; !ok && len(word) == 2 && strings.HasSuffix(word[0].text, "=") && makesTemp.MatchString(last.from) {
				value, ok = word[0].text+string(freshTemp), true
			}
			name, text, _ := strings.Cut(value, "=")
			if ok && !strings.HasPrefix(text, "~") {
				assigned[name] = text
			}
		}
		for name, value := range assigned {
			values := []string{value}
			if c.conditional {
				values = append(values, "")
			}
			set(name, c.seq, values)
		}
	}
	return found
}

// expand writes out a word, once per combination of the values its variables may hold.
func expand(word []piece, seq int, known map[string]shellVariable) [][]string {
	type form struct {
		fields []string
		open   bool
	}
	forms := []form{{}}
	quotedAny := false
	for _, part := range word {
		quotedAny = quotedAny || part.quoted
		options := []string{part.text}
		if part.unknown {
			options = nil
		}
		if part.name != "" {
			options = nil
			if v, ok := known[part.name]; ok && v.seq < seq && len(v.values)*len(forms) <= 64 {
				options = v.values
			}
		}
		if options == nil {
			mark := string(unknownWords)
			if part.quoted {
				mark = string(unknownText)
			}
			options = []string{mark}
		}
		next := []form{}
		for _, f := range forms {
			for _, option := range options {
				fields := append([]string{}, f.fields...)
				open := f.open
				split := []string{option}
				if part.name != "" && !part.quoted {
					split = strings.Fields(option)
					if strings.TrimLeft(option, " \t\n") != option {
						open = false
					}
				}
				for i, text := range split {
					if i == 0 && open {
						fields[len(fields)-1] += text
					} else {
						fields = append(fields, text)
					}
					open = true
				}
				next = append(next, form{fields, open})
			}
		}
		forms = next
	}
	out := [][]string{}
	for _, f := range forms {
		if len(f.fields) == 0 && quotedAny {
			f.fields = []string{""}
		}
		out = append(out, f.fields)
	}
	return out
}

func (p *shellParser) resolve(source string, outer map[string]shellVariable) ([]shellCommand, error) {
	known := p.variables(source)
	for name, v := range outer {
		// Set again here, or not: only an untouched outer variable still holds its value.
		if _, again := known[name]; !again && !strings.Contains(source, name+"=") {
			known[name] = shellVariable{values: v.values}
		}
	}
	out := []shellCommand{}
	for _, c := range p.commands {
		if c.loop {
			continue
		}
		forms := [][]string{{}}
		for _, word := range c.words {
			options := expand(word, c.seq, known)
			if len(forms)*len(options) > 128 {
				options = [][]string{{string(unknownWords)}}
			}
			next := [][]string{}
			for _, form := range forms {
				for _, option := range options {
					next = append(next, append(append([]string{}, form...), option...))
				}
			}
			forms = next
		}
		base := shellCommand{variables: known, data: c.data, hasData: c.hasData, piped: c.piped}
		if len(c.words) > 0 {
			for _, part := range c.words[0] {
				base.globName = base.globName || !part.quoted && strings.ContainsAny(part.text, "*?[") && part.text != "[" && part.text != "[["
			}
		}
		for _, word := range c.words {
			for _, part := range word {
				base.secretVariable = base.secretVariable || part.name != "" && secretWord.MatchString(part.name)
			}
		}
		for _, r := range c.redirects {
			target := ""
			if options := expand(r.target, c.seq, known); len(options) == 1 {
				target = strings.Join(options[0], " ")
			} else {
				target = string(unknownText)
			}
			base.redirects = append(base.redirects, shellRedirect{r.op, target})
		}
		seen := map[string]bool{}
		for _, form := range forms {
			key := strings.Join(form, "\x00")
			if seen[key] || len(form) == 0 && len(base.redirects) == 0 {
				continue
			}
			seen[key] = true
			command := base
			command.argv = form
			out = append(out, command)
			if len(out) > maxShellCommands {
				return nil, errors.New("it is too long")
			}
		}
	}
	return out, nil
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

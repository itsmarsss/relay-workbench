package assistant

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Commands the person trusts: a program Relay does not know plus its subcommand ("tool status-all").
// An entry removes one reason to ask, that the program is not recognised, and no other. It is
// stored on its own, not with the settings: agents can propose settings, and imports bring them,
// but only the person's click on an ask or their own edit in Settings reaches this list.

const (
	trustedKey = "permission:trusted"
	maxTrusted = 200
)

var trustedProgram = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,79}$`)
var trustedSubcommand = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,59}$`)

// environmentRunners start a program in the environment a repository's own files describe.
var environmentRunners = []string{"shadowenv exec --", "direnv exec ."}

// Subcommands that run whatever command follows them, so trusting one would trust anything.
var runsAnother = set(`exec run shell sh x eval with ssh sudo script`)

// parseTrusted checks an entry and returns it in its one spelling.
func parseTrusted(line string) (string, error) {
	words := strings.Fields(line)
	// An environment runner may come first; it is part of what the person trusts.
	for _, runner := range environmentRunners {
		if rest, ok := strings.CutPrefix(strings.Join(words, " "), runner+" "); ok {
			inner, err := parseTrusted(rest)
			if err != nil || strings.Contains(inner, " -- ") || strings.HasPrefix(inner, "direnv ") {
				return "", errors.New("write a program and its subcommand after “" + runner + "”")
			}
			return runner + " " + inner, nil
		}
	}
	if len(words) == 0 || len(words) > 3 || !trustedProgram.MatchString(words[0]) {
		return "", errors.New("write a program and its subcommand, such as “tool report”; paths and wildcards are not accepted")
	}
	if knownProgram(words[0]) {
		return "", errors.New("Relay already checks " + words[0] + " itself, so it cannot be trusted as a whole")
	}
	if outwardWord(words[0]) != "" {
		return "", errors.New("“" + words[0] + "” looks like it sends or deletes something, so it asks every time")
	}
	for i, word := range words[1:] {
		if addsRemotely(words[1:], i) {
			return "", errors.New("“" + strings.Join(words, " ") + "” looks like it changes something elsewhere, so it asks every time")
		}
		if !trustedSubcommand.MatchString(word) {
			return "", errors.New("“" + word + "” is not a subcommand; leave out options, paths and wildcards")
		}
		if runsAnother[word] {
			return "", errors.New("“" + word + "” runs other commands, so it asks every time")
		}
		if remoteWrite(word) || secretWord.MatchString(word) {
			return "", errors.New("“" + word + "” looks like it changes something elsewhere or uses a login, so it asks every time")
		}
	}
	return strings.Join(words, " "), nil
}

func decodeTrusted(raw string) []string {
	rows, valid := []string{}, []string{}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return valid
	}
	for _, row := range rows {
		if line, err := parseTrusted(row); err == nil && !contains(valid, line) {
			valid = append(valid, line)
		}
	}
	return valid
}

// Trusted lists the commands the person trusts.
func (s *Service) Trusted() ([]string, error) {
	raw, _, err := s.Store.GetMeta(trustedKey)
	return decodeTrusted(raw), err
}

// editTrusted removes one entry, adds one, or does both to change one in place.
func (s *Service) editTrusted(remove, add string) ([]string, error) {
	if add != "" {
		line, err := parseTrusted(add)
		if err != nil {
			return nil, err
		}
		add = line
	}
	rows := []string{}
	err := s.Store.UpdateMeta(trustedKey, func(raw string, _ bool) (string, error) {
		found, placed := remove == "", false
		for _, row := range decodeTrusted(raw) {
			if row == remove {
				found = true
				if add == "" {
					continue
				}
				row = add
			}
			if row == add && placed {
				continue
			}
			placed = placed || row == add
			rows = append(rows, row)
		}
		if !found {
			return "", errors.New("this command is no longer in the list")
		}
		if add != "" && !placed {
			rows = append(rows, add)
		}
		if len(rows) > maxTrusted {
			return "", errors.New("too many trusted commands; remove some first")
		}
		encoded, err := json.Marshal(rows)
		return string(encoded), err
	})
	if err == nil {
		s.Store.NotifyChange()
	}
	return rows, err
}

// installed finds the real program a name runs: on PATH, and outside the folder the agent works
// in, so a look-alike in the checkout is not taken for it.
func installed(searchPath, cwd string) func(string) bool {
	root := checkoutRoot(cwd)
	return func(name string) bool {
		if root == "" {
			return false
		}
		for _, dir := range filepath.SplitList(searchPath) {
			if !filepath.IsAbs(dir) {
				return false // The shell would look in the current folder.
			}
			path := filepath.Join(dir, name)
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
				continue
			}
			real, err := filepath.EvalSymlinks(path)
			return err == nil && !within(root, path) && !within(root, real) && !temporary(real)
		}
		return false
	}
}

// unfamiliarKey holds whether Relay asks about commands only because it does not know them. It is
// kept beside the trusted list, out of agents' reach, and is off unless the person turns it on.
const unfamiliarKey = "permission:unfamiliar"

func (s *Service) asksUnfamiliar() bool {
	value, _, err := s.Store.GetMeta(unfamiliarKey)
	return err != nil || value == "on"
}

func (s *Service) setUnfamiliar(on bool) error {
	err := s.Store.SetMeta(unfamiliarKey, map[bool]string{true: "on", false: "off"}[on])
	s.Store.NotifyChange()
	return err
}

// sharedTemporary are folders any program can write to, so a program found there is not trusted.
var sharedTemporary = []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}

func temporary(path string) bool {
	for _, dir := range sharedTemporary {
		if within(dir, path) {
			return true
		}
	}
	return false
}

func within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
}

func checkoutRoot(cwd string) string {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil || !filepath.IsAbs(cwd) {
		return ""
	}
	for dir := real; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
	}
	return real
}

// inside says whether a file written by a command that starts in cwd stays in its checkout.
func inside(cwd string) func(string) bool {
	root := checkoutRoot(cwd)
	return func(path string) bool {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		return root != "" && insideCheckout(root, path)
	}
}

func (s *Service) searchPath() string {
	if path := s.Environment["PATH"]; path != "" {
		return path
	}
	return os.Getenv("PATH")
}

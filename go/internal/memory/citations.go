package memory

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"relay.local/relay/internal/store"
	"relay.local/relay/internal/task"
	"relay.local/relay/internal/workspace"
)

const (
	// A memory resting on more files than this is too broad to check cheaply.
	citationLimit = 8
	// Evidence can be 8 KB of prose. Only probe this many path-like words.
	candidateLimit = 64
	// Source files are far smaller. Anything larger is not read at all.
	citedFileLimit = 1024 * 1024
	// Ceiling for one selection, so a full library cannot stall a stage.
	checkReadLimit = 32 * 1024 * 1024
	// An observation nobody confirmed for this long is no longer taken as fact.
	staleAfter = 90 * 24 * time.Hour
)

// Citation pins a repository file as it was when the memory was last confirmed.
// An empty hash means the file could not be read safely.
type Citation struct {
	RepositoryID string `json:"repositoryId"`
	Path         string `json:"path"`
	Line         int    `json:"line,omitempty"`
	Hash         string `json:"hash,omitempty"`
}

// CitedFile names a cited file that no longer supports the memory.
type CitedFile struct {
	Path    string `json:"path"`
	Problem string `json:"problem"` // changed, missing or unreadable
}

// Check is computed for each read and never stored.
type Check struct {
	State string      `json:"state"` // checked, changed or old
	Files []CitedFile `json:"files"`
	Since string      `json:"since"`
	Days  int         `json:"days"`
}

type taskFiles struct {
	repositories []string
	roots        map[string]string
}

type fileState struct {
	hash string
	err  error
}

// checker answers for one selection and remembers each file it has read.
type checker struct {
	db         *store.Store
	now        time.Time
	configured map[string]string
	tasks      map[string]taskFiles
	files      map[[2]string]fileState
	remaining  int64
}

func newChecker(db *store.Store) *checker {
	return &checker{db: db, now: time.Now(), tasks: map[string]taskFiles{}, files: map[[2]string]fileState{}, remaining: checkReadLimit}
}

func object(value any) map[string]any {
	row, _ := value.(map[string]any)
	return row
}

// The workspaces of a task hold what its agents see. A removed one is skipped.
func (c *checker) task(id string) taskFiles {
	if id == "" {
		return taskFiles{}
	}
	if known, ok := c.tasks[id]; ok {
		return known
	}
	result := taskFiles{roots: map[string]string{}}
	var value map[string]any
	if raw, err := c.db.Get(id); err == nil && json.Unmarshal(raw, &value) == nil {
		result.repositories = RepositoryIDs(value)
		entries, _ := value["repositories"].([]any)
		for _, item := range append([]any{value}, entries...) {
			entry := object(item)
			repo, _ := object(entry["repository"])["id"].(string)
			root, _ := entry["workspaceRoot"].(string)
			if info, err := os.Stat(root); repo != "" && filepath.IsAbs(root) && err == nil && info.IsDir() {
				result.roots[repo] = root
			}
		}
	}
	c.tasks[id] = result
	return result
}

func (c *checker) root(taskID, repository string) string {
	if root := c.task(taskID).roots[repository]; root != "" {
		return root
	}
	if c.configured == nil {
		c.configured = map[string]string{}
		if config, err := (task.ConfigurationService{Store: c.db}).Read(); err == nil {
			rows, _ := config.Value["repositories"].([]any)
			for _, item := range rows {
				id, _ := object(item)["id"].(string)
				folder, _ := object(item)["path"].(string)
				if id != "" && filepath.IsAbs(folder) {
					c.configured[id] = checkoutRoot(folder)
				}
			}
		}
	}
	return c.configured[repository]
}

// A repository can be configured by one of its folders. Paths start at its top.
func checkoutRoot(folder string) string {
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return ""
	}
	for current := folder; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return current
		}
		if current == filepath.Dir(current) {
			return folder
		}
	}
}

func (c *checker) hash(root, name string) fileState {
	if root == "" {
		return fileState{err: errors.New("repository is unavailable")}
	}
	key := [2]string{root, name}
	if known, ok := c.files[key]; ok {
		return known
	}
	var state fileState
	if !fs.ValidPath(name) {
		state.err = workspace.ErrUnsafePath // Only an edited or imported record holds this.
	} else if secretLike(name) {
		// Even a digest of a short secret can be guessed, so leave it unread.
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); errors.Is(err, fs.ErrNotExist) {
			state.err = err
		} else {
			state.err = errors.New("file may hold secrets")
		}
	} else if c.remaining <= 0 {
		return fileState{err: errors.New("too many files to check at once")}
	} else {
		var size int64
		state.hash, size, state.err = workspace.HashFile(root, name, min(citedFileLimit, c.remaining))
		c.remaining -= size
	}
	c.files[key] = state
	return state
}

func secretLike(name string) bool {
	name = strings.ToLower(name)
	for _, folder := range strings.Split(path.Dir(name), "/") {
		if slices.Contains([]string{".ssh", ".aws", ".gnupg"}, folder) {
			return true
		}
	}
	base := path.Base(name)
	switch path.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx":
		return true
	case ".example", ".sample", ".template":
		return false
	}
	switch base {
	case ".npmrc", ".netrc", ".pypirc", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials",
		"credentials.json", "secrets.json", "secrets.yml", "secrets.yaml", "secrets.toml":
		return true
	}
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

var citedLine = regexp.MustCompile(`(?::(\d+)(?:[-:]\d+)?|#L(\d+)(?:-L?\d+)?)$`)

// Words in free text that could be repository paths, such as web/src/App.tsx:12.
func candidates(evidence string) []Citation {
	result := []Citation{}
	seen := map[string]bool{}
	words := strings.FieldsFunc(evidence, func(r rune) bool { return strings.ContainsRune(" \t\r\n`'\"<>|,;", r) })
	for _, word := range words {
		word = strings.TrimRight(strings.TrimLeft(word, "(["), ".:!?)]")
		line := 0
		if match := citedLine.FindStringSubmatch(word); match != nil {
			line, _ = strconv.Atoi(match[1] + match[2])
			word = strings.TrimSuffix(word, match[0])
		}
		word = strings.TrimPrefix(word, "./")
		if !strings.ContainsAny(word, "/.") || strings.Contains(word, "\\") || len(word) > 400 || !fs.ValidPath(word) || word == "." || seen[word] {
			continue
		}
		if slices.Contains(strings.Split(strings.ToLower(word), "/"), ".git") {
			continue
		}
		seen[word] = true
		if result = append(result, Citation{Path: word, Line: line}); len(result) == candidateLimit {
			break
		}
	}
	return result
}

// Suggestions were written against their own task's workspace. Everything else
// is judged against the configured checkout, or the task it belongs to.
func workspaceTask(row Record) string {
	if row.Scope == "task" {
		return row.TargetID
	}
	if row.Status == "proposed" {
		id, _ := row.Source["taskId"].(string)
		return id
	}
	return ""
}

// cite records the files named in the evidence as they are now. A file cited
// before that has since gone stays cited, so confirming cannot hide the loss.
func (c *checker) cite(row Record, taskID string) []Citation {
	repositories := []string{row.TargetID}
	if row.Scope != "project" {
		source, _ := row.Source["taskId"].(string)
		if row.Scope == "task" {
			source = row.TargetID
		}
		repositories = slices.Clone(c.task(source).repositories)
		for _, prior := range row.Citations {
			if row.Scope == "global" && !slices.Contains(repositories, prior.RepositoryID) {
				repositories = append(repositories, prior.RepositoryID)
			}
		}
	}
	var result []Citation
	for _, item := range candidates(row.Evidence) {
		for _, repository := range repositories {
			item.RepositoryID = repository
			state := c.hash(c.root(taskID, repository), item.Path)
			prior := slices.IndexFunc(row.Citations, func(old Citation) bool {
				return old.RepositoryID == repository && old.Path == item.Path
			})
			if state.err != nil && prior >= 0 {
				item.Hash = row.Citations[prior].Hash
			} else if errors.Is(state.err, fs.ErrNotExist) || errors.Is(state.err, workspace.ErrNotFile) || c.root(taskID, repository) == "" {
				continue
			} else {
				item.Hash = state.hash
			}
			result = append(result, item)
			break
		}
		if len(result) == citationLimit {
			break
		}
	}
	return result
}

func (c *checker) check(row Record, taskID string) *Check {
	since := row.ConfirmedAt
	if since == "" {
		since = row.UpdatedAt // Saved before confirmations were recorded.
	}
	result := &Check{State: "checked", Files: []CitedFile{}, Since: since}
	at, err := time.Parse(time.RFC3339Nano, since)
	age := c.now.Sub(at)
	if err == nil && age > 0 {
		result.Days = int(age / (24 * time.Hour))
	}
	if row.Kind == "observation" && row.Status == "active" && (err != nil || age >= staleAfter) {
		result.State = "old"
	}
	for index, cited := range row.Citations {
		problem := ""
		if index >= citationLimit {
			problem = "unreadable"
		} else if state := c.hash(c.root(taskID, cited.RepositoryID), cited.Path); errors.Is(state.err, fs.ErrNotExist) || errors.Is(state.err, workspace.ErrNotFile) {
			problem = "missing"
		} else if state.err != nil || cited.Hash == "" {
			problem = "unreadable"
		} else if state.hash != cited.Hash {
			problem = "changed"
		}
		if problem != "" {
			result.State = "changed"
			result.Files = append(result.Files, CitedFile{cited.Path, problem})
		}
		if index >= citationLimit {
			break
		}
	}
	return result
}

// forAgent puts the warning in the text itself, so it survives every prompt,
// brief and tool that copies only some of the fields.
func forAgent(row Record) Record {
	check := row.Check
	row.Check, row.Citations, row.ConfirmedAt = nil, nil, ""
	if check == nil || check.State == "checked" {
		return row
	}
	date := "an unknown date"
	if at, err := time.Parse(time.RFC3339Nano, check.Since); err == nil {
		date = at.UTC().Format(time.DateOnly)
	}
	reasons := []string{}
	for _, file := range check.Files {
		switch file.Problem {
		case "changed":
			reasons = append(reasons, file.Path+" changed since then.")
		case "missing":
			reasons = append(reasons, file.Path+" is missing.")
		default:
			reasons = append(reasons, file.Path+" could not be checked.")
		}
	}
	row.Content = strings.Join(append([]string{"[Unverified. Last confirmed " + date + "."}, append(reasons, "Recheck before relying on this.]")...), " ") + "\n" + row.Content
	return row
}

// WithChecks adds the current state of each entry for the person reviewing the library.
func WithChecks(db *store.Store, rows []Record) []Record {
	c := newChecker(db)
	for index, row := range rows {
		if row.Status == "active" || row.Status == "proposed" {
			rows[index].Check = c.check(row, workspaceTask(row))
		}
	}
	return rows
}

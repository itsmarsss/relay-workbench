// Package skills stores the custom instructions and skills a person wrote or approved, and picks
// which of them a run or a chat turn receives. Agents can only read them and propose changes.
package skills

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

const (
	Prefix         = "skill:"
	proposalPrefix = "skill-proposal:"
	taskPrefix     = "skill-task:"
	usePrefix      = "skill-use:"
	dismissedKey   = "skill-dismissed"
)

const (
	Instruction = "instruction"
	Skill       = "skill"
	// Style is the one entry that replaces Relay's default writing style. Its ID is fixed.
	Style     = "style"
	StyleID   = "style"
	StyleName = "How agents write to you"
	// Chat is where instructions apply outside the workflow: chats and the task terminal agent.
	Chat = "chat"
)

// Limits in bytes of UTF-8. Any four required skills fit in one prompt whole.
const (
	MaxStyle       = 2 * 1024
	MaxInstruction = 4 * 1024
	MaxSkill       = 16 * 1024
	maxTitle       = 200
	maxName        = 64
	maxDescription = 1024
	MaxRequired    = 4
	maxProposals   = 50
	maxDismissed   = 200
	maxUses        = 10
)

// Places lists where an instruction can apply, in workflow order.
var Places = []string{"triage", "investigate", "plan", "implement", "verify", "review", "followup", Chat}

// A name is what a person types after a slash and what an agent passes to read_skill.
var nameFormat = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Record is one instruction, skill or writing style. Revision guards concurrent edits. Version
// changes only with the text an agent reads, so a run's receipt names exactly what it was given.
type Record struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	Revision        int      `json:"revision"`
	Version         int      `json:"version"`
	ApprovedVersion int      `json:"approvedVersion"`
	Enabled         bool     `json:"enabled"`
	Scope           string   `json:"scope"`
	TargetID        string   `json:"targetId"`
	Stages          []string `json:"stages"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Content         string   `json:"content"`
	Source          Source   `json:"source"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

// Source says who wrote the text first. A person approved it either way.
type Source struct {
	Type   string `json:"type"`
	TaskID string `json:"taskId,omitempty"`
	Stage  string `json:"stage,omitempty"`
}

// Active reports text a person approved exactly as it stands and has turned on.
func (r Record) Active() bool { return r.Enabled && r.Version > 0 && r.ApprovedVersion == r.Version }

func (r Record) applies(repositories []string) bool {
	return r.Scope == "global" || slices.Contains(repositories, r.TargetID)
}

// writing keeps names unique: the check and the write are separate store calls.
var writing sync.Mutex

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func newID() (string, error) {
	var id [16]byte
	_, err := rand.Read(id[:])
	return hex.EncodeToString(id[:]), err
}

func list(db *store.Store) ([]Record, map[string]string, error) {
	entries, err := db.ListMeta(Prefix)
	if err != nil {
		return nil, nil, err
	}
	rows, originals := make([]Record, 0, len(entries)), map[string]string{}
	for _, entry := range entries {
		var row Record
		if json.Unmarshal([]byte(entry.Value), &row) != nil || Prefix+row.ID != entry.Key {
			return nil, nil, errors.New("invalid stored skill")
		}
		rows = append(rows, row)
		originals[row.ID] = entry.Value
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].ID < rows[j].ID
	})
	return rows, originals, nil
}

func List(db *store.Store) ([]Record, error) {
	rows, _, err := list(db)
	return rows, err
}

func oneLine(value string) bool {
	return strings.TrimSpace(value) != "" && !strings.ContainsFunc(value, unicode.IsControl)
}

func validate(row Record) error {
	if row.Scope != "global" && row.Scope != "repository" || (row.Scope == "global") != (row.TargetID == "") || len(row.TargetID) > 200 {
		return errors.New("choose all work or one repository")
	}
	if !utf8.ValidString(row.Content) || strings.ContainsRune(row.Content, 0) || strings.TrimSpace(row.Content) == "" {
		return errors.New("write the text agents should read")
	}
	if row.Kind != Skill && row.Description != "" {
		return errors.New("only skills have a description")
	}
	if row.Kind != Instruction && len(row.Stages) > 0 {
		return errors.New("only instructions are limited to stages")
	}
	if (row.Kind == Style) != (row.ID == StyleID) {
		return errors.New("there is one writing style")
	}
	switch row.Kind {
	case Style:
		if row.Scope != "global" || row.Name != StyleName {
			return errors.New("the writing style applies to all work")
		}
		if len(row.Content) > MaxStyle {
			return fmt.Errorf("the writing style can be up to %d bytes; this one is %d", MaxStyle, len(row.Content))
		}
	case Instruction:
		if !oneLine(row.Name) || len(row.Name) > maxTitle {
			return fmt.Errorf("give the instruction a one-line title of up to %d bytes", maxTitle)
		}
		if len(row.Content) > MaxInstruction {
			return fmt.Errorf("an instruction can be up to %d bytes; this one is %d. Move longer how-to text into a skill", MaxInstruction, len(row.Content))
		}
		seen := map[string]bool{}
		for _, stage := range row.Stages {
			if !slices.Contains(Places, stage) || seen[stage] {
				return errors.New("choose valid stages")
			}
			seen[stage] = true
		}
	case Skill:
		if len(row.Name) > maxName || !nameFormat.MatchString(row.Name) {
			return fmt.Errorf("name the skill with lowercase letters, digits and single hyphens, up to %d characters", maxName)
		}
		if !oneLine(row.Description) || len(row.Description) > maxDescription {
			return fmt.Errorf("describe when to use the skill in one line of up to %d bytes", maxDescription)
		}
		if len(row.Content) > MaxSkill {
			return fmt.Errorf("a skill can be up to %d bytes; this one is %d", MaxSkill, len(row.Content))
		}
	default:
		return errors.New("choose an instruction or a skill")
	}
	return nil
}

// Save creates or edits an entry for the person. Sending the text approves exactly that text.
// Turning on text nobody has approved, such as an imported entry, is refused without it.
func Save(db *store.Store, id string, body map[string]any) (Record, error) {
	for key := range body {
		switch key {
		case "revision", "kind", "enabled", "scope", "targetId", "stages", "name", "description", "content", "proposalId":
		default:
			return Record{}, errors.New("unknown skill field")
		}
	}
	_, reviewed := body["content"].(string)
	proposalID, _ := body["proposalId"].(string)
	writing.Lock()
	defer writing.Unlock()
	source := Source{Type: "user"}
	if proposalID != "" {
		proposal, err := proposal(db, proposalID)
		if err != nil {
			return Record{}, err
		}
		if proposal.SkillID != id || !reviewed {
			return Record{}, errors.New("review the proposed text before approving it")
		}
		source = proposal.Source
	}
	creating := id == ""
	if creating && body["kind"] == Style {
		id = StyleID
	} else if creating {
		var err error
		if id, err = newID(); err != nil {
			return Record{}, err
		}
	}
	rows, err := List(db)
	if err != nil {
		return Record{}, err
	}
	var saved Record
	err = db.UpdateMeta(Prefix+id, func(old string, exists bool) (string, error) {
		row := Record{Scope: "global", Source: source, CreatedAt: now()}
		if exists == creating || exists && json.Unmarshal([]byte(old), &row) != nil {
			return "", store.ErrMetadataChanged
		}
		before := row
		if exists && body["revision"] != float64(row.Revision) {
			return "", store.ErrMetadataChanged
		}
		raw, err := json.Marshal(body)
		if err != nil || json.Unmarshal(raw, &row) != nil {
			return "", errors.New("invalid skill fields")
		}
		if exists && row.Kind != before.Kind {
			return "", errors.New("an entry cannot change its kind")
		}
		if row.Stages == nil {
			row.Stages = []string{}
		}
		row.ID, row.Revision, row.UpdatedAt = id, before.Revision+1, now()
		row.Version, row.ApprovedVersion = before.Version, before.ApprovedVersion
		if creating || row.Name != before.Name || row.Description != before.Description || row.Content != before.Content {
			row.Version++
		}
		if reviewed {
			row.ApprovedVersion = row.Version
		}
		if row.Enabled && row.ApprovedVersion != row.Version {
			return "", errors.New("review the exact text before turning this on")
		}
		if err := validate(row); err != nil {
			return "", err
		}
		for _, other := range rows {
			if row.Kind == Skill && other.Kind == Skill && other.ID != id && other.Name == row.Name {
				return "", fmt.Errorf("a skill named %s already exists", row.Name)
			}
		}
		saved = row
		encoded, err := json.Marshal(row)
		return string(encoded), err
	})
	if err != nil {
		return Record{}, err
	}
	if proposalID != "" {
		err = db.DeleteMeta(proposalPrefix + proposalID)
	}
	db.NotifyChange()
	return saved, err
}

func Delete(db *store.Store, id string, revision int) error {
	err := db.DeleteMetaChecked(Prefix+id, func(old string, exists bool) error {
		var row Record
		if !exists || json.Unmarshal([]byte(old), &row) != nil || row.Revision != revision {
			return store.ErrMetadataChanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = db.DeleteMeta(usePrefix + id)
	db.NotifyChange()
	return err
}

// Imported keeps an archived entry as text to review. Nothing from another instance is active.
func Imported(key, value string) (string, error) {
	var row Record
	if json.Unmarshal([]byte(value), &row) != nil || Prefix+row.ID != key || row.ID == "" || validate(row) != nil {
		return "", errors.New("invalid archived skill")
	}
	row.Enabled, row.ApprovedVersion = false, 0
	raw, err := json.Marshal(row)
	return string(raw), err
}

// Required returns the skills a person asked for on a task, by ID.
func Required(db *store.Store, taskID string) ([]string, error) {
	ids, _, err := required(db, taskID)
	return ids, err
}

func required(db *store.Store, taskID string) ([]string, store.MetaSnapshot, error) {
	raw, exists, err := db.GetMeta(taskPrefix + taskID)
	ids := []string{}
	if err == nil && exists && json.Unmarshal([]byte(raw), &ids) != nil {
		err = errors.New("invalid stored skill choice")
	}
	return ids, store.MetaSnapshot{Value: raw, Exists: exists}, err
}

// CheckRequired validates a choice before a task is created or changed. A skill already required
// may stay in the choice after it was turned off, so that the person can change the others.
func CheckRequired(db *store.Store, value any, kept []string) ([]string, error) {
	items, ok := value.([]any)
	if !ok || len(items) > MaxRequired {
		return nil, fmt.Errorf("require up to %d skills on a task", MaxRequired)
	}
	rows, err := List(db)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, item := range items {
		id, _ := item.(string)
		on := slices.ContainsFunc(rows, func(row Record) bool { return row.ID == id && row.Kind == Skill && row.Active() })
		if !on && !slices.Contains(kept, id) || slices.Contains(ids, id) {
			return nil, errors.New("choose skills that are turned on")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func Require(db *store.Store, taskID string, ids []string) error {
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		err = db.DeleteMeta(taskPrefix + taskID)
	} else {
		err = db.SetMeta(taskPrefix+taskID, string(raw))
	}
	if err == nil {
		db.NotifyChange()
	}
	return err
}

// Inherit is the write that keeps a task's required skills on its continuation.
func Inherit(db *store.Store, from, to string) map[string]string {
	if raw, exists, err := db.GetMeta(taskPrefix + from); err == nil && exists {
		return map[string]string{taskPrefix + to: raw}
	}
	return nil
}

// Use is one recent run or chat turn that received the text of an entry.
type Use struct {
	RunID   string `json:"runId,omitempty"`
	TaskID  string `json:"taskId,omitempty"`
	ChatID  string `json:"chatId,omitempty"`
	Stage   string `json:"stage"`
	Version int    `json:"version"`
	How     string `json:"how"`
	At      string `json:"at"`
}

func Uses(db *store.Store) (map[string][]Use, error) {
	entries, err := db.ListMeta(usePrefix)
	out := map[string][]Use{}
	for _, entry := range entries {
		var uses []Use
		if json.Unmarshal([]byte(entry.Value), &uses) == nil {
			out[strings.TrimPrefix(entry.Key, usePrefix)] = uses
		}
	}
	return out, err
}

// recordUse keeps the newest few. It is a convenience for the page and never fails a run.
func recordUse(db *store.Store, id string, use Use) {
	use.At = now()
	_ = db.UpdateMeta(usePrefix+id, func(old string, exists bool) (string, error) {
		uses := []Use{}
		if exists {
			_ = json.Unmarshal([]byte(old), &uses)
		}
		uses = slices.DeleteFunc(uses, func(u Use) bool { return use.RunID != "" && u.RunID == use.RunID })
		uses = append([]Use{use}, uses...)
		raw, err := json.Marshal(uses[:min(len(uses), maxUses)])
		return string(raw), err
	})
}

// Read returns the approved text of a skill that is on. Nil repositories mean any scope.
func Read(db *store.Store, name string, repositories []string, use Use) (Record, error) {
	rows, err := List(db)
	if err != nil {
		return Record{}, err
	}
	for _, row := range rows {
		if row.Kind == Skill && row.Name == name && row.Active() && (repositories == nil || row.applies(repositories)) {
			use.Version, use.How = row.Version, "read"
			recordUse(db, row.ID, use)
			return row, nil
		}
	}
	return Record{}, fmt.Errorf("no skill named %q is on for this work", name)
}

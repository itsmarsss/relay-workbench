package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"relay.local/relay/internal/store"
)

// Proposal is an agent's suggested skill. It lives apart from the library, so an approved skill
// keeps working unchanged until the person saves the proposed text themselves.
type Proposal struct {
	ID string `json:"id"`
	// SkillID and BaseVersion name the skill this would change. Both are empty for a new one.
	SkillID     string `json:"skillId,omitempty"`
	BaseVersion int    `json:"baseVersion,omitempty"`
	Scope       string `json:"scope"`
	TargetID    string `json:"targetId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Reason      string `json:"reason"`
	Source      Source `json:"source"`
	CreatedAt   string `json:"createdAt"`
}

var ErrDuplicate = errors.New("this skill text already exists, is waiting for review or was dismissed")

func Proposals(db *store.Store) ([]Proposal, error) {
	entries, err := db.ListMeta(proposalPrefix)
	if err != nil {
		return nil, err
	}
	rows := make([]Proposal, 0, len(entries))
	for _, entry := range entries {
		var row Proposal
		if json.Unmarshal([]byte(entry.Value), &row) != nil {
			return nil, errors.New("invalid stored skill proposal")
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt > rows[j].CreatedAt })
	return rows, nil
}

func proposal(db *store.Store, id string) (Proposal, error) {
	var row Proposal
	raw, exists, err := db.GetMeta(proposalPrefix + id)
	if err == nil && (!exists || json.Unmarshal([]byte(raw), &row) != nil) {
		err = store.ErrMetadataChanged
	}
	return row, err
}

func digest(name, description, content string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + description + "\x00" + strings.TrimSpace(content)))
	return hex.EncodeToString(sum[:])
}

func dismissed(db *store.Store) ([]string, error) {
	seen := []string{}
	raw, exists, err := db.GetMeta(dismissedKey)
	if err == nil && exists {
		err = json.Unmarshal([]byte(raw), &seen)
	}
	return seen, err
}

// Propose saves an agent's suggestion for review. The name of an existing skill proposes a change
// to it, which cannot move it to another scope.
func Propose(db *store.Store, row Proposal) (Proposal, error) {
	writing.Lock()
	defer writing.Unlock()
	if strings.TrimSpace(row.Reason) == "" || len(row.Reason) > 2000 || !utf8.ValidString(row.Reason) {
		return Proposal{}, errors.New("explain in reason why this skill is worth keeping, in up to 2000 bytes")
	}
	rows, err := List(db)
	if err != nil {
		return Proposal{}, err
	}
	row.SkillID, row.BaseVersion = "", 0
	text := digest(row.Name, row.Description, row.Content)
	for _, existing := range rows {
		if existing.Kind != Skill || existing.Name != row.Name {
			continue
		}
		if digest(existing.Name, existing.Description, existing.Content) == text {
			return Proposal{}, ErrDuplicate
		}
		row.SkillID, row.BaseVersion, row.Scope, row.TargetID = existing.ID, existing.Version, existing.Scope, existing.TargetID
	}
	if err := validate(Record{Kind: Skill, Scope: row.Scope, TargetID: row.TargetID, Name: row.Name, Description: row.Description, Content: row.Content}); err != nil {
		return Proposal{}, err
	}
	waiting, err := Proposals(db)
	if err != nil {
		return Proposal{}, err
	}
	if len(waiting) >= maxProposals {
		return Proposal{}, fmt.Errorf("%d skill proposals already wait for review", maxProposals)
	}
	seen, err := dismissed(db)
	if err != nil {
		return Proposal{}, err
	}
	if slices.Contains(seen, text) || slices.ContainsFunc(waiting, func(p Proposal) bool { return digest(p.Name, p.Description, p.Content) == text }) {
		return Proposal{}, ErrDuplicate
	}
	if row.ID, err = newID(); err != nil {
		return Proposal{}, err
	}
	row.Source.Type, row.CreatedAt = "agent", now()
	raw, err := json.Marshal(row)
	if err == nil {
		err = db.SetMeta(proposalPrefix+row.ID, string(raw))
	}
	if err == nil {
		db.NotifyChange()
	}
	return row, err
}

// Dismiss drops a proposal and remembers its text, so agents do not suggest it again.
func Dismiss(db *store.Store, id string) error {
	writing.Lock()
	defer writing.Unlock()
	row, err := proposal(db, id)
	if errors.Is(err, store.ErrMetadataChanged) {
		return os.ErrNotExist
	} else if err != nil {
		return err
	}
	seen, err := dismissed(db)
	if err != nil {
		return err
	}
	seen = append(seen, digest(row.Name, row.Description, row.Content))
	raw, err := json.Marshal(seen[max(0, len(seen)-maxDismissed):])
	if err == nil {
		err = db.SetMeta(dismissedKey, string(raw))
	}
	if err == nil {
		err = db.DeleteMeta(proposalPrefix + id)
	}
	db.NotifyChange()
	return err
}

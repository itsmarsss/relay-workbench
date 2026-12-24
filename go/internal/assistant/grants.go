package assistant

import (
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strings"
	"time"
)

// A remembered answer. For a step known to stay on this machine (askStep.Remember), the person can
// let the same kind run for a while: in one task, in every task of one repository, or in one
// workspace chat. Pushing, posting, publishing, merging, deleting work, sending credentials and
// Relay's own decisions have no kind, so nothing here can ever cover them. Answers end by
// themselves, are listed in Settings and can be ended there at any time.

const (
	grantsKey      = "permission:grants"
	grantLifetime  = 8 * time.Hour
	maxGrants      = 100
	scopeTask      = "task"
	scopeProject   = "repository"
	scopeChat      = "chat"
	answerLifetime = time.Hour
)

// Grant is one remembered answer.
type Grant struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Scope string `json:"scope"`
	// Target is the task, repository or chat it covers; Name is that in words.
	Target    string `json:"target"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	ExpiresAt string `json:"expiresAt"`
}

func grantLabel(kind string) string {
	if address, ok := strings.CutPrefix(kind, "local:"); ok {
		return "Send requests to " + address + " on this machine"
	}
	return map[string]string{
		"generated": "Delete folders that tools make again, such as node_modules",
		"worktree":  "Remove clean Git worktrees",
		"notebook":  "Update notebooks",
	}[kind]
}

func (g Grant) live(at time.Time) bool {
	until, err := time.Parse(time.RFC3339Nano, g.ExpiresAt)
	return err == nil && at.Before(until) && grantLabel(g.Kind) != ""
}

func decodeGrants(raw string) []Grant {
	rows, live := []Grant{}, []Grant{}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return live
	}
	for _, g := range rows {
		if g.live(time.Now()) {
			live = append(live, g)
		}
	}
	return live
}

// Grants lists the remembered answers still in force.
func (s *Service) Grants() ([]Grant, error) {
	raw, _, err := s.Store.GetMeta(grantsKey)
	return decodeGrants(raw), err
}

// Revoke ends one remembered answer at once.
func (s *Service) Revoke(id string) ([]Grant, error) {
	left, found := []Grant{}, false
	err := s.Store.UpdateMeta(grantsKey, func(raw string, _ bool) (string, error) {
		for _, g := range decodeGrants(raw) {
			if g.ID == id {
				found = true
				continue
			}
			left = append(left, g)
		}
		encoded, err := json.Marshal(left)
		return string(encoded), err
	})
	if err == nil && !found {
		err = errors.New("this permission has already ended")
	}
	s.Store.NotifyChange()
	return left, err
}

// grantTargets is what an answer in this chat may cover, by scope.
func (s *Service) grantTargets(chat Chat) map[string][2]string {
	if chat.TaskID == "" {
		return map[string][2]string{scopeChat: {chat.ID, chat.Name}}
	}
	targets := map[string][2]string{scopeTask: {chat.TaskID, "This task"}}
	if raw, err := s.Store.Get(chat.TaskID); err == nil {
		var value map[string]any
		if json.Unmarshal(raw, &value) == nil {
			if title := text(value["title"]); title != "" {
				targets[scopeTask] = [2]string{chat.TaskID, title}
			}
			// With several repositories, "this repository" would be a guess.
			if entries := taskEntries(value); len(entries) == 1 {
				repository := obj(entries[0]["repository"])
				if id := text(repository["id"]); id != "" {
					targets[scopeProject] = [2]string{id, stringOr(repository["name"], repository["id"])}
				}
			}
		}
	}
	return targets
}

// lasting reports whether every step may be covered by a remembered answer.
func lasting(steps []askStep) bool {
	for _, step := range steps {
		if grantLabel(step.Remember) == "" {
			return false
		}
	}
	return len(steps) > 0
}

// remembered finds an answer that covers every one of these steps, and says which.
func (s *Service) remembered(chat Chat, steps []askStep) (string, bool) {
	if !lasting(steps) {
		return "", false
	}
	grants, err := s.Grants()
	if err != nil {
		return "", false
	}
	targets := s.grantTargets(chat)
	note := ""
	for _, step := range steps {
		found := false
		for _, g := range grants {
			if target, ok := targets[g.Scope]; ok && g.Kind == step.Remember && g.Target == target[0] {
				found = true
				note = "Allowed earlier for this " + g.Scope
				break
			}
		}
		if !found {
			return "", false
		}
	}
	return note, true
}

// offeredTrust is the entry an ask may save: only when that is the ask's single reason.
func offeredTrust(steps []askStep) string {
	if len(steps) != 1 {
		return ""
	}
	return steps[0].Trust
}

func (s *Service) remember(chat Chat, steps []askStep, scope string) error {
	target, ok := s.grantTargets(chat)[scope]
	if !ok || !lasting(steps) {
		return errors.New("this step needs your answer every time")
	}
	at := time.Now().UTC()
	return s.Store.UpdateMeta(grantsKey, func(raw string, _ bool) (string, error) {
		kept := []Grant{}
		renewed := map[string]bool{}
		for _, step := range steps {
			renewed[step.Remember] = true
		}
		for _, g := range decodeGrants(raw) {
			if !(renewed[g.Kind] && g.Scope == scope && g.Target == target[0]) {
				kept = append(kept, g)
			}
		}
		for kind := range renewed {
			kept = append(kept, Grant{ID: uuid(), Kind: kind, Label: grantLabel(kind), Scope: scope, Target: target[0], Name: target[1], CreatedAt: at.Format(time.RFC3339Nano), ExpiresAt: at.Add(grantLifetime).Format(time.RFC3339Nano)})
		}
		if len(kept) > maxGrants {
			return "", errors.New("too many remembered permissions; end some in Settings")
		}
		encoded, err := json.Marshal(kept)
		return string(encoded), err
	})
}

// Relay's web API takes the person's decisions, so a command that names its address asks every
// time, whatever program it uses.
func (s *Service) reachesRelay(command string) verdict {
	_, port, err := net.SplitHostPort(s.Address)
	if err != nil || port == "" || !regexp.MustCompile(`:`+regexp.QuoteMeta(port)+`($|[^0-9])`).MatchString(command) {
		return allowed()
	}
	return needs("Relay's own address", "Talks to Relay itself, past its own tools", "In Relay", undoMaybe)
}

// withoutOwnAddress drops the offer to remember requests to this machine when Relay does not know
// its own address, because the address could be Relay's.
func (s *Service) withoutOwnAddress(steps []askStep) []askStep {
	out := append([]askStep{}, steps...)
	for i := range out {
		if s.Address == "" && strings.HasPrefix(out[i].Remember, "local:") {
			out[i].Remember = ""
		}
	}
	return out
}

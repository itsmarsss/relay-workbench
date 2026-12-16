package agentmail

import (
	"encoding/json"
	"sort"
	"strings"

	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

type Agent struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Status  string `json:"status,omitempty"`
	Stage   string `json:"stage,omitempty"`
}

// Directory exposes names and workflow state for discoverable peers, without
// their conversations, workspaces, memory or unrelated project details.
func Directory(db *store.Store, address string) ([]Agent, error) {
	if !available(db, address) {
		return nil, ErrAddress
	}
	result := []Agent{{Address: Relay, Name: "Relay"}}
	shared := map[string]bool{}
	all := address == Relay
	rows, err := projects.List(db)
	if err != nil {
		return nil, err
	}
	for _, p := range rows {
		if p.Archived {
			continue
		}
		own := all || address == "project:"+p.ID
		if !own {
			for _, link := range p.Tasks {
				if address == "task:"+link.TaskID {
					own = true
					break
				}
			}
		}
		if !own {
			continue
		}
		result = append(result, Agent{Address: "project:" + p.ID, Name: p.Name})
		for _, link := range p.Tasks {
			shared[link.TaskID] = true
		}
	}
	err = db.Visit(func(raw store.Task) error {
		var t struct {
			ID, Title, Status, Stage string
			Migration                struct{ ReadOnly bool }
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		if !t.Migration.ReadOnly && (all || shared[t.ID] || address == "task:"+t.ID) {
			result = append(result, Agent{Address: "task:" + t.ID, Name: t.Title, Status: t.Status, Stage: t.Stage})
		}
		return nil
	})
	sort.SliceStable(result[1:], func(i, j int) bool { return strings.ToLower(result[i+1].Name) < strings.ToLower(result[j+1].Name) })
	return result, err
}

// Search returns at most 50 entries, including when the board snapshot is full.
func Search(db *store.Store, address, query string, offset int) (map[string]any, error) {
	if offset < 0 || offset > 1000000 || len(query) > 1024 {
		return nil, ErrAddress
	}
	rows, err := Directory(db, address)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	matched := rows[:0]
	for _, row := range rows {
		if strings.Contains(strings.ToLower(row.Address+" "+row.Name+" "+row.Status+" "+row.Stage), query) {
			matched = append(matched, row)
		}
	}
	start := min(len(matched), offset)
	end := min(len(matched), start+50)
	out := map[string]any{"self": address, "agents": matched[start:end], "total": len(matched)}
	if end < len(matched) {
		out["nextOffset"] = end
	}
	return out, nil
}

package notebook

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"relay.local/relay/internal/projects"
	"relay.local/relay/internal/store"
)

var linksPattern = regexp.MustCompile("(?i)https?://[^\\s<>\"'`]+")
var sensitiveParam = regexp.MustCompile(`(?i)(token|secret|password|signature|auth|api.?key|credential)`)

func suggest(db *store.Store, address string, owner scope, page Page) []string {
	found := []string{}
	seen := map[string]bool{}
	for _, pinned := range page.Links {
		seen[pinned] = true
	}
	add := func(value string) {
		if len(found) >= 32 {
			return
		}
		for _, raw := range linksPattern.FindAllString(value, 128) {
			candidate := strings.TrimRight(raw, ".,:;!?]}")
			for extra := strings.Count(candidate, ")") - strings.Count(candidate, "("); extra > 0 && strings.HasSuffix(candidate, ")"); extra-- {
				candidate = strings.TrimSuffix(candidate, ")")
			}
			if seen[candidate] || !validURL(candidate) {
				continue
			}
			u, _ := url.Parse(candidate)
			if sensitiveParam.MatchString(u.RawQuery + "#" + u.Fragment) {
				continue
			}
			seen[candidate] = true
			found = append(found, candidate)
			if len(found) >= 32 {
				return
			}
		}
	}
	add(page.Markdown)
	if owner.project != nil {
		p, _ := projects.Decode(owner.project.Value)
		add(p.Goal)
		add(p.Notes)
	}
	if owner.task != nil {
		type source struct{ Publication, PullRequestLink struct{ URL string } }
		var t struct {
			source
			Ticket, Description string
			Messages            []struct{ Text string }
			Repositories        []source
		}
		if json.Unmarshal(owner.task, &t) == nil {
			add(t.Ticket)
			for _, repo := range append(t.Repositories, t.source) {
				add(repo.Publication.URL)
				add(repo.PullRequestLink.URL)
			}
			add(t.Description)
			for i := len(t.Messages) - 1; i >= 0 && i >= len(t.Messages)-40; i-- {
				add(t.Messages[i].Text)
			}
		}
	}
	if len(found) >= 32 {
		return found
	}
	chats, _ := db.ListMeta("assistant:chat:")
	for _, entry := range chats {
		var chat struct {
			TaskID, ProjectID string
			Messages          []struct{ Question, Answer string }
		}
		if json.Unmarshal([]byte(entry.Value), &chat) != nil {
			continue
		}
		if chat.TaskID != "" && chat.ProjectID != "" {
			continue
		}
		scope := "relay"
		if chat.TaskID != "" {
			scope = "task:" + chat.TaskID
		} else if chat.ProjectID != "" {
			scope = "project:" + chat.ProjectID
		}
		if scope != address {
			continue
		}
		for i := len(chat.Messages) - 1; i >= 0 && i >= len(chat.Messages)-20; i-- {
			add(chat.Messages[i].Question)
			add(chat.Messages[i].Answer)
		}
		if len(found) >= 32 {
			break
		}
	}
	return found
}

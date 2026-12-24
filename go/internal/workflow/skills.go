package workflow

import (
	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/skills"
	"relay.local/relay/internal/store"
)

// giveSkills puts the person's writing style, custom instructions and skills before a prompt. The
// guards make the start of the run fail if any of them changed after they were read here.
func giveSkills(db *store.Store, task map[string]any, place, prompt string, canRead bool, guards map[string]store.MetaSnapshot) (skills.Packet, string, error) {
	packet, err := skills.Select(db, skills.Request{Place: place, TaskID: text(task["id"]), Repositories: memory.RepositoryIDs(task), CanRead: canRead})
	if err != nil {
		return packet, "", err
	}
	packet.Guard(guards)
	return packet, packet.WritingStyle(skills.DefaultWritingStyle) + packet.Prompt + prompt, nil
}

package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"relay.local/relay/internal/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func save(t *testing.T, db *store.Store, fields map[string]any) Record {
	t.Helper()
	body := map[string]any{"enabled": true, "content": "Text of " + fmt.Sprint(fields["name"])}
	if fields["kind"] == Skill {
		body["description"] = "Use it when testing"
	}
	for key, value := range fields {
		body[key] = value
	}
	row, err := Save(db, "", body)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func pick(t *testing.T, db *store.Store, request Request) Packet {
	t.Helper()
	packet, err := Select(db, request)
	if err != nil {
		t.Fatal(err)
	}
	return packet
}

func names(packet Packet) string {
	out := []string{}
	for _, row := range packet.Given {
		out = append(out, row.Name+"/"+row.How)
	}
	return strings.Join(out, " ")
}

func TestScopeAndStageSelection(t *testing.T) {
	db := open(t)
	if packet := pick(t, db, Request{Place: "plan"}); !packet.Empty() || packet.Prompt != "" || packet.WritingStyle("default") != "default" {
		t.Fatal("an empty library must add nothing")
	}
	save(t, db, map[string]any{"kind": Instruction, "name": "Everywhere"})
	save(t, db, map[string]any{"kind": Instruction, "name": "Api plans", "scope": "repository", "targetId": "api", "stages": []any{"plan", "review"}})
	save(t, db, map[string]any{"kind": Instruction, "name": "Chats only", "stages": []any{"chat"}})
	save(t, db, map[string]any{"kind": Instruction, "name": "Turned off", "enabled": false})
	save(t, db, map[string]any{"kind": Skill, "name": "web-only", "scope": "repository", "targetId": "web"})
	for _, test := range []struct {
		place        string
		repositories []string
		want         string
	}{
		{"plan", []string{"api"}, "Api plans/text Everywhere/text"},
		{"implement", []string{"api"}, "Everywhere/text"},
		{"plan", []string{"web"}, "Everywhere/text web-only/listed"},
		{Chat, nil, "Chats only/text Everywhere/text"},
	} {
		packet := pick(t, db, Request{Place: test.place, Repositories: test.repositories, CanRead: true})
		if got := names(packet); got != test.want {
			t.Fatalf("%s %v: got %q, want %q", test.place, test.repositories, got, test.want)
		}
	}
}

func TestOnlyApprovedExactTextIsActive(t *testing.T) {
	db := open(t)
	row := save(t, db, map[string]any{"kind": Skill, "name": "release-notes"})
	raw, _, _ := db.GetMeta(Prefix + row.ID)
	imported, err := Imported(Prefix+row.ID, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetMeta(Prefix+row.ID, imported); err != nil {
		t.Fatal(err)
	}
	if !pick(t, db, Request{Place: "plan", CanRead: true}).Empty() {
		t.Fatal("imported skill was active")
	}
	if _, err = Read(db, row.Name, nil, Use{}); err == nil {
		t.Fatal("read a skill that is off")
	}
	if _, err = Save(db, row.ID, map[string]any{"revision": 1.0, "enabled": true}); err == nil || !strings.Contains(err.Error(), "review the exact text") {
		t.Fatalf("turned on unreviewed text: %v", err)
	}
	next, err := Save(db, row.ID, map[string]any{"revision": 1.0, "enabled": true, "content": row.Content})
	if err != nil || !next.Active() || next.Version != 1 || next.Revision != 2 {
		t.Fatalf("reviewed text stayed off: %+v %v", next, err)
	}
	// Editing the text makes a new version. Turning it off and on does not.
	next, err = Save(db, row.ID, map[string]any{"revision": 2.0, "content": "New text"})
	if err != nil || next.Version != 2 || !next.Active() {
		t.Fatalf("%+v %v", next, err)
	}
	next, err = Save(db, row.ID, map[string]any{"revision": 3.0, "enabled": false})
	if err != nil || next.Version != 2 {
		t.Fatalf("%+v %v", next, err)
	}
	// A changed description without the text is not a review of the text.
	if _, err = Save(db, row.ID, map[string]any{"revision": 4.0, "enabled": true, "description": "Other"}); err == nil {
		t.Fatal("approved a description without the text")
	}
	if _, err = Save(db, row.ID, map[string]any{"revision": 1.0, "content": "Stale"}); !errors.Is(err, store.ErrMetadataChanged) {
		t.Fatalf("accepted a stale edit: %v", err)
	}
	if _, err = Save(db, "", map[string]any{"kind": Skill, "name": row.Name, "description": "Again", "content": "x"}); err == nil {
		t.Fatal("two skills share a name")
	}
}

func TestProposalNeedsThePersonAndLeavesTheSkillAlone(t *testing.T) {
	db := open(t)
	current := save(t, db, map[string]any{"kind": Skill, "name": "fix-flaky", "scope": "repository", "targetId": "api"})
	change := Proposal{Name: current.Name, Description: "Use it for flaky tests", Content: "Better text", Reason: "It worked", Scope: "global"}
	saved, err := Propose(db, change)
	if err != nil || saved.SkillID != current.ID || saved.BaseVersion != 1 || saved.Scope != "repository" || saved.TargetID != "api" || saved.Source.Type != "agent" {
		t.Fatalf("%+v %v", saved, err)
	}
	if row, err := Read(db, current.Name, nil, Use{}); err != nil || row.Content != current.Content {
		t.Fatalf("proposal changed the skill: %+v %v", row, err)
	}
	if _, err = Propose(db, change); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate accepted: %v", err)
	}
	if _, err = Save(db, current.ID, map[string]any{"revision": 1.0, "enabled": true, "proposalId": saved.ID}); err == nil {
		t.Fatal("approved without the exact text")
	}
	if _, err = Save(db, "", map[string]any{"kind": Skill, "name": "other", "description": "x", "content": "x", "proposalId": saved.ID}); err == nil {
		t.Fatal("approved a change as a new skill")
	}
	next, err := Save(db, current.ID, map[string]any{"revision": 1.0, "enabled": true, "description": change.Description, "content": change.Content, "proposalId": saved.ID})
	if err != nil || next.Version != 2 || next.Content != "Better text" {
		t.Fatalf("%+v %v", next, err)
	}
	fresh, err := Propose(db, Proposal{Name: "brand-new", Description: "New", Content: "Steps", Reason: "Reusable", Scope: "global"})
	if err != nil {
		t.Fatal(err)
	}
	if packet := pick(t, db, Request{Place: Chat, Message: "/brand-new please", CanRead: true}); !packet.Empty() {
		t.Fatal("a proposal reached an agent")
	}
	if err = Dismiss(db, fresh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = Propose(db, Proposal{Name: "brand-new", Description: "New", Content: "Steps", Reason: "Again", Scope: "global"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("a dismissed skill came back: %v", err)
	}
	if rows, err := Proposals(db); err != nil || len(rows) != 0 {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestLimitsAreRefusedNotCut(t *testing.T) {
	db := open(t)
	for _, body := range []map[string]any{
		{"kind": Instruction, "name": "Long", "content": strings.Repeat("x", MaxInstruction+1)},
		{"kind": Instruction, "name": "Two\nlines", "content": "x"},
		{"kind": Instruction, "name": "Stage", "content": "x", "stages": []any{"deploy"}},
		{"kind": Skill, "name": "long", "description": "x", "content": strings.Repeat("x", MaxSkill+1)},
		{"kind": Skill, "name": "Bad Name", "description": "x", "content": "x"},
		{"kind": Skill, "name": "no-description", "content": "x"},
		{"kind": Style, "name": StyleName, "content": strings.Repeat("x", MaxStyle+1)},
		{"kind": Skill, "name": "target", "description": "x", "content": "x", "scope": "repository"},
		{"kind": Skill, "name": "forged", "description": "x", "content": "x", "source": map[string]any{"type": "agent"}},
	} {
		if _, err := Save(db, "", body); err == nil {
			t.Fatalf("accepted %v", body["name"])
		}
	}
	batch := map[string]string{}
	for i := range 200 {
		id := fmt.Sprint(i)
		raw, _ := json.Marshal(Record{ID: id, Kind: Instruction, Name: id})
		batch[id] = string(raw)
	}
	for id, raw := range batch {
		if err := db.SetMeta(Prefix+id, raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Save(db, "", map[string]any{"kind": Instruction, "name": "One more", "content": "x"}); !errors.Is(err, store.ErrSkillsFull) {
		t.Fatalf("no library limit: %v", err)
	}
}

func TestManySkillsStayCheapAndOmissionsAreNamed(t *testing.T) {
	db := open(t)
	for i := range 40 {
		save(t, db, map[string]any{"kind": Skill, "name": fmt.Sprintf("skill-%02d", i), "description": strings.Repeat("d", 300), "content": "BODY" + strings.Repeat("b", 8000)})
	}
	packet := pick(t, db, Request{Place: "plan", CanRead: true})
	if len(packet.Prompt) > 12*1024 || strings.Contains(packet.Prompt, "BODY") || len(packet.Omitted) == 0 || len(packet.Given)+len(packet.Omitted) != 40 {
		t.Fatalf("%d bytes, %d given, %d omitted", len(packet.Prompt), len(packet.Given), len(packet.Omitted))
	}
	if !strings.Contains(packet.Prompt, "skill "+packet.Omitted[0].Name+": no room in the 8 KiB") {
		t.Fatal("an omission was not named")
	}
	// An agent without the tool gets whole texts while they fit, and never part of one.
	packet = pick(t, db, Request{Place: "plan"})
	if strings.Count(packet.Prompt, "BODY") != 2 || len(packet.Omitted) != 38 || strings.Contains(packet.Prompt, "read_skill tool") {
		t.Fatalf("%s", names(packet))
	}
	for i := range 5 {
		save(t, db, map[string]any{"kind": Instruction, "name": fmt.Sprint("Rule ", i), "content": strings.Repeat("i", MaxInstruction-60)})
	}
	packet = pick(t, db, Request{Place: "plan", CanRead: true})
	if !slices.ContainsFunc(packet.Omitted, func(o Omitted) bool { return o.Kind == Instruction }) {
		t.Fatal("instructions had no limit")
	}
}

func TestRequiredAndNamedSkills(t *testing.T) {
	db := open(t)
	ids := []string{}
	for i := range MaxRequired {
		ids = append(ids, save(t, db, map[string]any{"kind": Skill, "name": fmt.Sprint("full-", i), "content": strings.Repeat("x", MaxSkill)}).ID)
	}
	small := save(t, db, map[string]any{"kind": Skill, "name": "small", "scope": "repository", "targetId": "web"})
	if err := Require(db, "task", ids); err != nil {
		t.Fatal(err)
	}
	packet := pick(t, db, Request{Place: "plan", TaskID: "task", CanRead: true})
	if names(packet) != "full-0/required full-1/required full-2/required full-3/required" || len(packet.Omitted) != 0 {
		t.Fatalf("%s %v", names(packet), packet.Omitted)
	}
	// Naming a skill reaches past its scope, because the person asked for it.
	for message, want := range map[string]bool{"/small fix it": true, "Use /small.": true, "see /small/file": false, "a/small": false, "/small-er": false} {
		if got := strings.Contains(names(pick(t, db, Request{Place: Chat, Message: message, CanRead: true})), "small/named"); got != want {
			t.Fatalf("%q: %v", message, got)
		}
	}
	if _, err := Save(db, small.ID, map[string]any{"revision": 1.0, "enabled": false}); err != nil {
		t.Fatal(err)
	}
	packet = pick(t, db, Request{Place: Chat, Message: "/small", CanRead: true})
	if len(packet.Omitted) != 1 || !strings.Contains(packet.Prompt, "small: named in the message, but it is turned off") {
		t.Fatalf("%v", packet.Omitted)
	}
	if err := Delete(db, ids[0], 1); err != nil {
		t.Fatal(err)
	}
	if packet = pick(t, db, Request{Place: "plan", TaskID: "task", CanRead: true}); len(packet.Omitted) != 1 {
		t.Fatalf("a deleted requirement passed silently: %v", packet.Omitted)
	}
	if _, err := CheckRequired(db, []any{small.ID}, nil); err == nil {
		t.Fatal("required a skill that is off")
	}
	if kept, err := CheckRequired(db, []any{small.ID}, []string{small.ID}); err != nil || len(kept) != 1 {
		t.Fatal("could not keep an earlier choice", err)
	}
}

func TestWritingStyleReplacesOnlyTheDefault(t *testing.T) {
	db := open(t)
	style := save(t, db, map[string]any{"kind": Style, "name": StyleName, "content": "Three bullets at most."})
	if style.ID != StyleID {
		t.Fatal("the writing style needs its fixed ID")
	}
	if _, err := Save(db, "", map[string]any{"kind": Style, "name": StyleName, "content": "Second"}); err == nil {
		t.Fatal("two writing styles")
	}
	for _, place := range Places {
		packet := pick(t, db, Request{Place: place, CanRead: true})
		text := packet.WritingStyle("BUILT-IN")
		if packet.Prompt != "" || strings.Contains(text, "BUILT-IN") || !strings.Contains(text, "Three bullets at most.") || !strings.Contains(text, "never changes approval, verification or safety") || !strings.Contains(text, "the next agent needs") || packet.Empty() {
			t.Fatalf("%s: %q %q", place, text, packet.Prompt)
		}
	}
	if _, err := Save(db, StyleID, map[string]any{"revision": 1.0, "enabled": false}); err != nil {
		t.Fatal(err)
	}
	if packet := pick(t, db, Request{Place: "plan"}); packet.WritingStyle("BUILT-IN") != "BUILT-IN" {
		t.Fatal("turning it off did not restore the default")
	}
}

func TestUsesCountOnlyTextThatWasGiven(t *testing.T) {
	db := open(t)
	rule := save(t, db, map[string]any{"kind": Instruction, "name": "Rule"})
	skill := save(t, db, map[string]any{"kind": Skill, "name": "listed"})
	pick(t, db, Request{Place: "plan", CanRead: true}).Started(db, Use{RunID: "run", Stage: "plan"})
	uses, err := Uses(db)
	if err != nil || len(uses[rule.ID]) != 1 || len(uses[skill.ID]) != 0 {
		t.Fatalf("%v %v", uses, err)
	}
	for i := range 14 {
		if _, err := Read(db, "listed", nil, Use{RunID: fmt.Sprint(i), Stage: "plan"}); err != nil {
			t.Fatal(err)
		}
	}
	uses, _ = Uses(db)
	if len(uses[skill.ID]) != maxUses || uses[skill.ID][0].RunID != "13" || uses[skill.ID][0].How != "read" {
		t.Fatalf("%v", uses[skill.ID])
	}
}

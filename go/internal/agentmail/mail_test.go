package agentmail

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"relay.local/relay/internal/store"
)

func TestConcurrentMailAndPromptBounds(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var writers sync.WaitGroup
	for i := 0; i < 80; i++ {
		writers.Add(1)
		go func(n int) {
			defer writers.Done()
			if _, err := Send(db, Relay, Relay, fmt.Sprintf("message %d", n)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	writers.Wait()
	all, err := Inbox(db, Relay)
	if err != nil || len(all) != 64 {
		t.Fatalf("inbox: %d %v", len(all), err)
	}
	seen := map[string]bool{}
	for _, message := range all {
		if seen[message.ID] {
			t.Fatal("duplicate delivery")
		}
		seen[message.ID] = true
	}
	recent, err := Context(db, Relay)
	if err != nil || len(recent) != 8 || recent[0] != all[56] || recent[7] != all[63] {
		t.Fatalf("unexpected context: %v %v", recent, err)
	}
	for _, message := range []string{"  ", "x\x00y", strings.Repeat("a", 4097)} {
		if _, err := Send(db, Relay, Relay, message); err == nil {
			t.Fatal("accepted invalid message")
		}
	}
	// HTML escaping can make one otherwise valid message larger than the normal prompt budget.
	escaped := strings.Repeat("<", 4096)
	if _, err = Send(db, Relay, Relay, escaped); err != nil {
		t.Fatal(err)
	}
	recent, err = Context(db, Relay)
	if err != nil || len(recent) != 1 || recent[0].Text != escaped {
		t.Fatalf("newest message missing: %d %v", len(recent), err)
	}
}
func TestPagedDirectory(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 56; i++ {
		if err := db.Save(json.RawMessage(fmt.Sprintf(`{"id":"550e8400-e29b-41d4-a716-%012d","title":"Task %02d","status":"draft"}`, i, i)), nil); err != nil {
			t.Fatal(err)
		}
	}
	first, err := Search(db, Relay, "DRAFT", 0)
	if err != nil || first["total"] != 56 || first["nextOffset"] != 50 {
		t.Fatalf("first page: %v %v", first, err)
	}
	last, err := Search(db, Relay, "draft", 50)
	if err != nil || last["nextOffset"] != nil || len(last["agents"].([]Agent)) != 6 || last["agents"].([]Agent)[0].Name != "Task 50" {
		t.Fatalf("last page: %v %v", last, err)
	}
}

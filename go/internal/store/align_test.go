package store

import (
	"encoding/json"
	"testing"
)

// A single-repository task's entry follows its top-level repository fields; other tasks are left
// as they are.
func TestSingleRepositoryEntryFollowsTheTask(t *testing.T) {
	single := []byte(`{"id":"t","delivery":{"status":"complete"},"publication":{"url":"https://example.test/pull/1"},"repositories":[{"repository":{"id":"r"},"delivery":{"status":"queued"},"workspaceDraft":{"root":"/x"}}]}`)
	var aligned struct {
		Repositories []map[string]json.RawMessage `json:"repositories"`
	}
	if err := json.Unmarshal(alignSingleRepository(single), &aligned); err != nil {
		t.Fatal(err)
	}
	entry := aligned.Repositories[0]
	if string(entry["delivery"]) != `{"status":"complete"}` || string(entry["publication"]) != `{"url":"https://example.test/pull/1"}` {
		t.Fatalf("entry kept stale repository fields: %s", alignSingleRepository(single))
	}
	if _, kept := entry["workspaceDraft"]; kept {
		t.Fatal("a field removed from the task stayed on its entry")
	}
	if string(entry["repository"]) != `{"id":"r"}` {
		t.Fatal("the entry lost its repository profile")
	}
	multi := []byte(`{"id":"t","delivery":{"status":"complete"},"repositories":[{"delivery":{"status":"queued"}},{"delivery":{"status":"queued"}}]}`)
	if got := alignSingleRepository(multi); string(got) != string(multi) {
		t.Fatalf("a multi-repository task changed: %s", got)
	}
	inStep := []byte(`{"id":"t","branch":"b","repositories":[{"branch":"b"}]}`)
	if got := alignSingleRepository(inStep); string(got) != string(inStep) {
		t.Fatalf("an aligned task was rewritten: %s", got)
	}
}

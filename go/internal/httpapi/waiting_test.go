package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// waitingCoordinator reports what its queued task waits for, and its load, as the workflow
// coordinator does.
type waitingCoordinator struct{ fakeCoordinator }

func (c *waitingCoordinator) Load() (int, int, int) { return 2, 5, 1 }
func (c *waitingCoordinator) WaitingFor(task string) map[string]any {
	if task != id {
		return nil
	}
	return map[string]any{"reason": "Waiting for an agent slot: 2 of 2 in use", "since": "2026-12-01T00:00:00.000Z"}
}

// Health counts agents holding a slot apart from queued jobs, and the board and the task page say
// what a queued task is waiting for.
func TestHealthAndTasksReportWhatIsQueued(t *testing.T) {
	app, db := setup(t)
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Task","status":"queued","stage":"investigate"}`), nil); err != nil {
		t.Fatal(err)
	}
	app.SetCoordinator(&waitingCoordinator{})
	health := request(app, "GET", "/api/health", "127.0.0.1:4311", "", "").Body.String()
	if !strings.Contains(health, `"running":2`) || !strings.Contains(health, `"queued":5`) || !strings.Contains(health, `"monitoring":1`) {
		t.Fatalf("health does not separate running from queued: %s", health)
	}
	for _, path := range []string{"/api/tasks", "/api/tasks/" + id} {
		body := request(app, "GET", path, "127.0.0.1:4311", "", "").Body.String()
		if !strings.Contains(body, `"waitingFor":{"reason":"Waiting for an agent slot: 2 of 2 in use"`) {
			t.Fatalf("%s does not say what the task waits for: %s", path, body)
		}
	}
}

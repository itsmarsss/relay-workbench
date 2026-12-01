package httpapi

import (
	"context"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"testing"

	"relay.local/relay/internal/workflow"
)

// confirmingCoordinator publishes only confirmed plans and serves previews, like the real one.
type confirmingCoordinator struct {
	fakeCoordinator
	confirmed *workflow.PublishPlan
	previewed string
}

func (c *confirmingCoordinator) PublishConfirmed(_ context.Context, id, revision, repository string, plan *workflow.PublishPlan) (map[string]any, error) {
	c.confirmed = plan
	return map[string]any{"id": id, "title": "Task", "status": "completed"}, nil
}
func (c *confirmingCoordinator) PublishPreview(_ context.Context, id, repository string) (map[string]any, error) {
	c.previewed = repository
	return map[string]any{"taskId": id, "plan": map[string]any{"branch": "relay/task-12345678"}}, nil
}

func TestPublishPublishesOnlyAConfirmedPlan(t *testing.T) {
	app, _ := setup(t)
	coordinator := &confirmingCoordinator{}
	app.SetCoordinator(coordinator)
	token := hex.EncodeToString(app.token[:])
	revision := `"taskRevision":"` + strings.Repeat("a", 64) + `","repositoryId":"repo"`
	plan := `{"branch":"team/fix","commitMessage":"fix: it","title":"Fix it","body":"Body","base":"main","draft":false}`
	for _, entry := range []struct {
		body   string
		status int
	}{
		{`{` + revision + `}`, 400},
		{`{` + revision + `,"confirmed":{"branch":"--force","commitMessage":"x","title":"x","body":"","base":"main","draft":true}}`, 400},
		{`{` + revision + `,"confirmed":` + plan + `,"extra":1}`, 400},
		{`{` + revision + `,"confirmed":` + plan + `}`, 202},
	} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:4311/api/tasks/"+id+"/publish", strings.NewReader(entry.body))
		req.Host = "127.0.0.1:4311"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", token)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		if out.Code != entry.status {
			t.Fatalf("%s: %d %s", entry.body, out.Code, out.Body.String())
		}
	}
	if coordinator.confirmed == nil || coordinator.confirmed.Branch != "team/fix" || coordinator.confirmed.Draft || coordinator.confirmed.Title != "Fix it" {
		t.Fatalf("plan not passed through: %#v", coordinator.confirmed)
	}
	preview := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://127.0.0.1:4311/api/tasks/"+id+"/publish-preview?repositoryId=repo", nil)
		req.Host = "127.0.0.1:4311"
		req.Header.Set("X-Relay-Token", token)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		return out
	}
	if out := preview(""); out.Code != 403 {
		t.Fatalf("preview without the session: %d", out.Code)
	}
	if out := preview(token); out.Code != 200 || coordinator.previewed != "repo" || !strings.Contains(out.Body.String(), "relay/task-12345678") {
		t.Fatalf("preview: %d %s", out.Code, out.Body.String())
	}
}

package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"relay.local/relay/internal/issue"
	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
)

type fakeCoordinator struct{ starts, resumes, pauses, approvals, accepts, resolutions, imports int }

func (c *fakeCoordinator) Start(id string) (map[string]any, error) {
	c.starts++
	return map[string]any{"id": id, "title": "Task", "status": "queued"}, nil
}
func (c *fakeCoordinator) Resume(id string) (map[string]any, error) {
	c.resumes++
	return map[string]any{"id": id, "title": "Task", "status": "queued"}, nil
}
func (c *fakeCoordinator) Approve(_ context.Context, id, option, note, attempt, revision string) (map[string]any, error) {
	c.approvals++
	return map[string]any{"id": id, "title": "Task", "status": "queued"}, nil
}
func (c *fakeCoordinator) Accept(_ context.Context, id, revision string) (map[string]any, error) {
	c.accepts++
	return map[string]any{"id": id, "title": "Task", "status": "completed"}, nil
}
func (c *fakeCoordinator) Publish(_ context.Context, id, revision, repository string) (map[string]any, error) {
	return map[string]any{"id": id, "title": "Task", "status": "completed"}, nil
}
func (c *fakeCoordinator) Diff(context.Context, string) (map[string]any, error) {
	return map[string]any{"repositories": []any{}}, nil
}
func (c *fakeCoordinator) Resolve(_ context.Context, id, revision, decision, resolution, option, note string) (map[string]any, error) {
	c.resolutions++
	return map[string]any{"id": id, "title": "Task", "status": "queued"}, nil
}
func (c *fakeCoordinator) ImportIssue(_ context.Context, repository, revision, ticket string) (issue.Result, error) {
	c.imports++
	return issue.Result{Title: "Issue", Description: "Context", Ticket: ticket, Warnings: []string{}}, nil
}
func (c *fakeCoordinator) Pause(string) error { c.pauses++; return nil }
func (c *fakeCoordinator) Running() int       { return c.starts - c.pauses }

func TestPublicationBoundary(t *testing.T) {
	app, _ := setup(t)
	app.SetCoordinator(&fakeCoordinator{})
	for _, entry := range []struct {
		token, body string
		status      int
	}{
		{"", `{}`, 403},
		{hex.EncodeToString(app.token[:]), `{}`, 400},
		{hex.EncodeToString(app.token[:]), `{"taskRevision":"` + strings.Repeat("a", 64) + `","repositoryId":"repo","command":"bad"}`, 400},
		{hex.EncodeToString(app.token[:]), `{"taskRevision":"` + strings.Repeat("a", 64) + `","repositoryId":"repo"}`, 202},
	} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:4311/api/tasks/"+id+"/publish", strings.NewReader(entry.body))
		req.Host = "127.0.0.1:4311"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", entry.token)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		if out.Code != entry.status {
			t.Fatalf("publication boundary: %d %s", out.Code, out.Body.String())
		}
	}
}

func TestWorkflowActionsRequireAuthenticationAndRejectExtraFields(t *testing.T) {
	app, db := setup(t)
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"Task","status":"queued"}`), nil); err != nil {
		t.Fatal(err)
	}
	coordinator := &fakeCoordinator{}
	app.SetCoordinator(coordinator)
	requestAction := func(path, token, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:4311"+path, bytes.NewBufferString(body))
		req.Host = "127.0.0.1:4311"
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-Relay-Token", token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		return out
	}
	path := "/api/tasks/" + id + "/start"
	token := hex.EncodeToString(app.token[:])
	for _, entry := range []struct {
		token, origin, body string
		want                int
	}{
		{"", "", `{}`, 403},
		{token, "https://other.example", `{}`, 403},
		{token, "", `{"command":"bad"}`, 400},
	} {
		result := requestAction(path, entry.token, entry.origin, entry.body)
		if result.Code != entry.want || coordinator.starts != 0 {
			t.Fatalf("unauthorized action: %d, starts %d", result.Code, coordinator.starts)
		}
	}
	if result := requestAction(path, token, "http://127.0.0.1:4311", `{}`); result.Code != 202 || coordinator.starts != 1 {
		t.Fatalf("valid start: %d %s", result.Code, result.Body.String())
	}
	if result := request(app, "GET", "/api/health", "127.0.0.1:4311", "", ""); !strings.Contains(result.Body.String(), `"running":1`) {
		t.Fatalf("health missing active workflow: %s", result.Body.String())
	}
	if result := requestAction("/api/tasks/"+id+"/pause", token, "", `{}`); result.Code != 200 || coordinator.pauses != 1 {
		t.Fatalf("valid pause: %d %s", result.Code, result.Body.String())
	}
	if result := requestAction("/api/tasks/"+id+"/resume", token, "", `{}`); result.Code != 202 || coordinator.resumes != 1 {
		t.Fatalf("valid resume: %d %s", result.Code, result.Body.String())
	}
	// No body at all, and no Content-Type, means {}.
	bare := httptest.NewRequest("POST", "http://127.0.0.1:4311/api/tasks/"+id+"/pause", nil)
	bare.Host = "127.0.0.1:4311"
	bare.Header.Set("X-Relay-Token", token)
	out := httptest.NewRecorder()
	app.ServeHTTP(out, bare)
	if out.Code != 200 || coordinator.pauses != 2 {
		t.Fatalf("bodiless pause: %d %s", out.Code, out.Body.String())
	}
	for body, want := range map[string]string{`[1]`: "must be a JSON object", `not json`: "must be a JSON object"} {
		if result := requestAction("/api/tasks/"+id+"/pause", token, "", body); result.Code != 400 || !strings.Contains(result.Body.String(), want) {
			t.Fatalf("body %q: %d %s", body, result.Code, result.Body.String())
		}
	}
	approval := "/api/tasks/" + id + "/approve-plan"
	if result := requestAction(approval, "", "", `{"optionId":"a"}`); result.Code != 403 || coordinator.approvals != 0 {
		t.Fatal("unauthenticated approval accepted")
	}
	revision := strings.Repeat("a", 64)
	if result := requestAction(approval, token, "", `{"optionId":"a","planAttemptId":"p","taskRevision":"`+revision+`","automation":true}`); result.Code != 400 || coordinator.approvals != 0 {
		t.Fatal("injected approval authority accepted")
	}
	if result := requestAction(approval, token, "", `{"optionId":"a","planAttemptId":"p","taskRevision":"`+revision+`"}`); result.Code != 202 || coordinator.approvals != 1 {
		t.Fatal("valid human approval rejected")
	}
	if result := requestAction("/api/tasks/"+id+"/accept", "", "", `{}`); result.Code != 403 || coordinator.accepts != 0 {
		t.Fatal("unauthenticated final acceptance accepted")
	}
	if result := requestAction("/api/tasks/"+id+"/accept", token, "", `{"taskRevision":"`+revision+`"}`); result.Code != 200 || coordinator.accepts != 1 {
		t.Fatal("valid final acceptance rejected")
	}
	blocker := "/api/tasks/" + id + "/resolve-blocker"
	if result := requestAction(blocker, "", "", `{"decisionId":"d","taskRevision":"`+revision+`","resolution":"retry"}`); result.Code != 403 || coordinator.resolutions != 0 {
		t.Fatal("unauthenticated blocker decision accepted")
	}
	if result := requestAction(blocker, token, "", `{"decisionId":"d","taskRevision":"`+revision+`","resolution":"retry","automation":true}`); result.Code != 400 || coordinator.resolutions != 0 {
		t.Fatal("injected blocker authority accepted")
	}
	if result := requestAction(blocker, token, "", `{"decisionId":"d","taskRevision":"`+revision+`","resolution":"retry"}`); result.Code != 202 || coordinator.resolutions != 1 {
		t.Fatal("valid blocker decision rejected")
	}
}

func TestIssueImportRequiresAuthenticatedConfiguredRequest(t *testing.T) {
	app, _ := setup(t)
	coordinator := &fakeCoordinator{}
	app.SetCoordinator(coordinator)
	requestImport := func(token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:4311/api/issues/import", bytes.NewBufferString(body))
		req.Host = "127.0.0.1:4311"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Relay-Token", token)
		out := httptest.NewRecorder()
		app.ServeHTTP(out, req)
		return out
	}
	revision := strings.Repeat("a", 64)
	body := `{"repositoryId":"repo","configRevision":"` + revision + `","ticket":"123"}`
	if result := requestImport("", body); result.Code != 403 || coordinator.imports != 0 {
		t.Fatal("unauthenticated import accepted")
	}
	token := hex.EncodeToString(app.token[:])
	if result := requestImport(token, `{"repositoryId":"repo","configRevision":"`+revision+`","ticket":"123","command":"bad"}`); result.Code != 400 || coordinator.imports != 0 {
		t.Fatal("injected import command accepted")
	}
	if result := requestImport(token, body); result.Code != 200 || coordinator.imports != 1 || !strings.Contains(result.Body.String(), "Context") {
		t.Fatalf("valid import rejected: %d %s", result.Code, result.Body.String())
	}
}

const id = "550e8400-e29b-41d4-a716-446655440000"

func setup(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	web := t.TempDir()
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<h1>preview</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	app, err := New(db, 4311, web)
	if err != nil {
		t.Fatal(err)
	}
	return app, db
}
func request(app *Server, method, path, host, origin, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:4311"+path, nil)
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if site != "" {
		req.Header.Set("Sec-Fetch-Site", site)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w
}
func TestLocalOriginAndReadOnlyBoundary(t *testing.T) {
	app, _ := setup(t)
	for _, tc := range []struct {
		method, host, origin, site string
		want                       int
	}{
		{"GET", "127.0.0.1:4311", "", "", 200}, {"GET", "example.com:4311", "", "", 403},
		{"GET", "127.0.0.1:4311", "https://example.com", "", 403}, {"GET", "127.0.0.1:4311", "", "cross-site", 403},
		{"POST", "127.0.0.1:4311", "http://127.0.0.1:4311", "same-origin", 403},
	} {
		w := request(app, tc.method, "/api/tasks", tc.host, tc.origin, tc.site)
		if w.Code != tc.want {
			t.Fatalf("%+v got %d: %s", tc, w.Code, w.Body.String())
		}
		if w.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal("missing framing protections")
		}
	}
}
func TestTasksAndEventsSanitizeAndRejectInvalidCursors(t *testing.T) {
	app, db := setup(t)
	raw := json.RawMessage(`{"id":"` + id + `","title":"Example","status":"running","repository":{"id":"r","name":"Repo","path":"private-path"},"attempts":[{"id":"run","stage":"implement","harness":"codex","status":"running","secret":"never expose","handoff":{"summary":"Working"}}]}`)
	if err := db.Save(raw, json.RawMessage(`{"type":"activity"}`)); err != nil {
		t.Fatal(err)
	}
	w := request(app, "GET", "/api/tasks", "127.0.0.1:4311", "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-path") || strings.Contains(w.Body.String(), "never expose") || !strings.Contains(w.Body.String(), "Working") {
		t.Fatalf("summary %d %s", w.Code, w.Body.String())
	}
	w = request(app, "GET", "/api/tasks/"+id+"/events?after=0", "127.0.0.1:4311", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"seq":1`) {
		t.Fatalf("events %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/tasks/" + id + "/events?after=-1", "/api/tasks/not-an-id"} {
		if w = request(app, "GET", path, "127.0.0.1:4311", "", ""); w.Code != 400 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	w = request(app, "POST", "/api/tasks/"+id+"/start", "127.0.0.1:4311", "", "")
	if w.Code != 405 {
		t.Fatal("workflow mutation accepted")
	}
}
func TestAppearanceAssetsServeWithCorrectTypes(t *testing.T) {
	app, _ := setup(t)
	for _, tc := range []struct{ name, content, contentType string }{
		{"theme.js", "document.documentElement.dataset.theme='dark';", "text/javascript; charset=utf-8"},
		{"relay.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "image/svg+xml"},
	} {
		if err := os.WriteFile(filepath.Join(app.webDir, tc.name), []byte(tc.content), 0600); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := request(app, method, "/"+tc.name, "127.0.0.1:4311", "", "")
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != tc.contentType {
				t.Fatalf("%s %s: %d %s", method, tc.name, w.Code, w.Header().Get("Content-Type"))
			}
			if method == http.MethodGet && w.Body.String() != tc.content || method == http.MethodHead && w.Body.Len() != 0 {
				t.Fatalf("%s %s: unexpected asset body", method, tc.name)
			}
		}
	}
}
func TestAssetsCannotEscapeRoot(t *testing.T) {
	app, _ := setup(t)
	target := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(target, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.js", "theme.js", "relay.svg"} {
		if err := os.Symlink(target, filepath.Join(app.webDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/main.js", "/theme.js", "/relay.svg", "/../private", "/config.json"} {
		w := request(app, "GET", path, "127.0.0.1:4311", "", "")
		if w.Code != 404 || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

type eventWriter struct {
	h      http.Header
	writes chan string
}

func (w *eventWriter) Header() http.Header         { return w.h }
func (w *eventWriter) WriteHeader(int)             {}
func (w *eventWriter) Write(b []byte) (int, error) { w.writes <- string(b); return len(b), nil }
func (w *eventWriter) Flush()                      {}

func TestOldTabsLeaveRoomForNewWorkspaceRequests(t *testing.T) {
	app, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(path string) (<-chan string, <-chan struct{}) {
		req := httptest.NewRequest("GET", "http://"+app.host+path, nil).WithContext(ctx)
		w := &eventWriter{h: make(http.Header), writes: make(chan string, 3)}
		done := make(chan struct{})
		go func() { app.ServeHTTP(w, req); close(done) }()
		return w.writes, done
	}
	var open []<-chan struct{}
	for i := 0; i < 7; i++ {
		path := "/api/events"
		if i == 6 {
			path += "?shared=1"
		}
		writes, done := start(path)
		select {
		case initial := <-writes:
			if i == 0 || i == 6 {
				if !strings.Contains(initial, ": connected") {
					t.Fatalf("missing live connection %d", i)
				}
				open = append(open, done)
			} else {
				if !strings.Contains(initial, "retry: ") || !strings.Contains(initial, "event: poll") {
					t.Fatal("missing polling fallback")
				}
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("old tab did not release the connection")
				}
			}
		case <-time.After(time.Second):
			t.Fatal("opening stream stalled")
		}
	}
	cancel()
	for _, done := range open {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("open stream did not stop")
		}
	}
	if len(app.unsharedEvents) != 0 || len(app.streams) != 0 {
		t.Fatal("stream slots were not released")
	}
}

func TestEventStreamNotifiesAndTerminates(t *testing.T) {
	app, db := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest("GET", "http://127.0.0.1:4311/api/events", nil).WithContext(ctx)
	req.Host = "127.0.0.1:4311"
	w := &eventWriter{h: make(http.Header), writes: make(chan string, 3)}
	done := make(chan struct{})
	go func() { app.ServeHTTP(w, req); close(done) }()
	select {
	case <-w.writes:
	case <-time.After(time.Second):
		t.Fatal("stream did not connect")
	}
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"T","status":"draft"}`), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-w.writes:
		if !strings.Contains(event, "data:") {
			t.Fatalf("bad event %q", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing event")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not stop")
	}
}

func requestBody(app *Server, method, path, token, revision, origin, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:4311"+path, strings.NewReader(body))
	req.Host = "127.0.0.1:4311"
	if token != "" {
		req.Header.Set("X-Relay-Token", token)
	}
	if revision != "" {
		req.Header.Set("If-Match", revision)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w
}
func TestAuthenticatedConfigAndDraftCreation(t *testing.T) {
	app, db := setup(t)
	bootstrap := request(app, "GET", "/api/bootstrap", "127.0.0.1:4311", "", "")
	if bootstrap.Code != 200 {
		t.Fatalf("bootstrap: %d %s", bootstrap.Code, bootstrap.Body.String())
	}
	var data struct {
		Token    string `json:"token"`
		Revision string `json:"configRevision"`
	}
	if err := json.Unmarshal(bootstrap.Body.Bytes(), &data); err != nil || len(data.Token) != 64 || data.Revision == "" {
		t.Fatalf("bootstrap %s %v", bootstrap.Body.String(), err)
	}
	for _, token := range []string{"", "00", strings.Repeat("0", 64)} {
		w := requestBody(app, "POST", "/api/tasks", token, "", "", "application/json", `{"title":"No","demo":true}`)
		if w.Code != 403 {
			t.Fatalf("invalid token accepted: %d", w.Code)
		}
	}
	w := requestBody(app, "POST", "/api/tasks", data.Token, "", "https://example.com", "application/json", `{"title":"No","demo":true}`)
	if w.Code != 403 {
		t.Fatal("cross-origin mutation accepted")
	}
	config := `{"repositories":[{"id":"one","name":"One","path":"/example/one"},{"id":"two","name":"Two","path":"/example/two"}]}`
	w = requestBody(app, "PUT", "/api/config", data.Token, data.Revision, "", "application/json", config)
	if w.Code != 200 {
		t.Fatalf("config %d %s", w.Code, w.Body.String())
	}
	var updated struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || updated.Revision == data.Revision {
		t.Fatalf("revision: %s %v", w.Body.String(), err)
	}
	w = requestBody(app, "PUT", "/api/config", data.Token, data.Revision, "", "application/json", config)
	if w.Code != 409 {
		t.Fatalf("stale config accepted: %d %s", w.Code, w.Body.String())
	}
	draft := `{"title":"Cross repo","repositoryId":"one","repositoryIds":["one","two"],"dependencies":[{"repositoryId":"two","dependsOn":"one"}]}`
	w = requestBody(app, "POST", "/api/tasks", data.Token, "", "", "application/json; charset=utf-8", draft)
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)
	if created["status"] != "draft" || len(created["repositories"].([]any)) != 2 {
		t.Fatalf("invalid draft: %s", w.Body.String())
	}
	events, err := db.Events(id, 0, 1000)
	if err != nil || len(events) != 1 {
		t.Fatalf("creation event: %s %v", events, err)
	}
	w = requestBody(app, "POST", "/api/tasks/"+id+"/start", data.Token, "", "", "application/json", `{}`)
	if w.Code != 405 {
		t.Fatal("unported workflow execution enabled")
	}
}
func TestMutationBodyLimitsAndSessionRotation(t *testing.T) {
	app, db := setup(t)
	token := hex.EncodeToString(app.token[:])
	for _, tc := range []struct{ contentType, body string }{{"text/plain", `{}`}, {"application/json", `[]`}, {"application/json", `{} {}`}, {"application/json", strings.Repeat("x", 1024*1024+1)}} {
		w := requestBody(app, "POST", "/api/tasks", token, "", "", tc.contentType, tc.body)
		if w.Code != 400 {
			t.Fatalf("invalid body accepted: %d", w.Code)
		}
	}
	next, err := New(db, 4311, app.webDir)
	if err != nil {
		t.Fatal(err)
	}
	if next.token == app.token {
		t.Fatal("session token reused")
	}
	w := requestBody(next, "POST", "/api/tasks", token, "", "", "application/json", `{"title":"old token","demo":true}`)
	if w.Code != 403 {
		t.Fatal("old session token accepted")
	}
}
func TestConcurrentConfigurationMutationsRejectStaleRevision(t *testing.T) {
	app, _ := setup(t)
	initial := request(app, "GET", "/api/bootstrap", "127.0.0.1:4311", "", "")
	var data struct {
		Token    string `json:"token"`
		Revision string `json:"configRevision"`
	}
	if err := json.Unmarshal(initial.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	statuses := make(chan int, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := requestBody(app, "PUT", "/api/config", data.Token, data.Revision, "", "application/json", `{}`)
			statuses <- w.Code
		}()
	}
	wg.Wait()
	close(statuses)
	success, stale := 0, 0
	for status := range statuses {
		if status == 200 {
			success++
		} else if status == 409 {
			stale++
		} else {
			t.Fatalf("unexpected status %d", status)
		}
	}
	if success != 1 || stale != 9 {
		t.Fatalf("success %d stale %d", success, stale)
	}
}

func TestStoragePressureAndAuthenticatedPolicyUpdates(t *testing.T) {
	app, _ := setup(t)
	pressure := request(app, "GET", "/api/storage/pressure", "127.0.0.1:4311", "", "")
	if pressure.Code != 200 {
		t.Fatalf("pressure %d %s", pressure.Code, pressure.Body.String())
	}
	var report struct {
		Revision  string `json:"revision"`
		Admission bool   `json:"admissionEnforced"`
		Cleanup   bool   `json:"automaticCleanup"`
		Pressure  struct {
			Space struct {
				Total uint64 `json:"totalBytes,string"`
			} `json:"space"`
		} `json:"pressure"`
	}
	if err := json.Unmarshal(pressure.Body.Bytes(), &report); err != nil || report.Revision == "" || report.Pressure.Space.Total == 0 || report.Admission || report.Cleanup {
		t.Fatalf("report %s %v", pressure.Body.String(), err)
	}
	token := hex.EncodeToString(app.token[:])
	body := `{"enabled":true,"warningPercent":12,"criticalPercent":3,"warningBytes":10737418240,"criticalBytes":2147483648,"monitoredPaths":[]}`
	if w := requestBody(app, "PUT", "/api/storage/policy", "", report.Revision, "", "application/json", body); w.Code != 403 {
		t.Fatalf("unauthenticated update: %d", w.Code)
	}
	for _, invalid := range []string{`{"enabled":true,"warningPercent":12,"criticalPercent":3,"warningBytes":10,"criticalBytes":2,"monitoredPaths":null}`, `{"enabled":null,"warningPercent":12,"criticalPercent":3,"warningBytes":10,"criticalBytes":2,"monitoredPaths":[]}`, `{"enabled":true,"warningPercent":12,"criticalPercent":3,"warningBytes":null,"criticalBytes":2,"monitoredPaths":[]}`, `{"enabled":true,"warningPercent":12.5,"criticalPercent":3,"warningBytes":10,"criticalBytes":2,"monitoredPaths":[]}`, `{"enabled":true,"warningPercent":12,"criticalPercent":3,"warningBytes":10,"criticalBytes":2,"monitoredPaths":[],"extra":1}`} {
		if w := requestBody(app, "PUT", "/api/storage/policy", token, report.Revision, "", "application/json", invalid); w.Code != 400 {
			t.Fatalf("invalid policy accepted: %d %s", w.Code, w.Body.String())
		}
	}
	updated := requestBody(app, "PUT", "/api/storage/policy", token, report.Revision, "", "application/json", body)
	if updated.Code != 200 {
		t.Fatalf("update %d %s", updated.Code, updated.Body.String())
	}
	stale := requestBody(app, "PUT", "/api/storage/policy", token, report.Revision, "", "application/json", body)
	if stale.Code != 409 {
		t.Fatalf("stale policy accepted: %d", stale.Code)
	}
}

func TestStorageScanOnlyInspectsConfiguredPath(t *testing.T) {
	app, _ := setup(t)
	token := hex.EncodeToString(app.token[:])
	pressure := request(app, "GET", "/api/storage/pressure", "127.0.0.1:4311", "", "")
	var initial struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(pressure.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cache.bin"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"enabled": true, "warningPercent": 10, "criticalPercent": 3, "warningBytes": 10 * storage.GiB, "criticalBytes": 2 * storage.GiB, "monitoredPaths": []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	updated := requestBody(app, "PUT", "/api/storage/policy", token, initial.Revision, "", "application/json", string(body))
	if updated.Code != 200 {
		t.Fatalf("policy: %d %s", updated.Code, updated.Body.String())
	}
	var policy struct {
		Revision string `json:"revision"`
	}
	if err = json.Unmarshal(updated.Body.Bytes(), &policy); err != nil {
		t.Fatal(err)
	}
	path := "/api/storage/scan?index=0&revision=" + policy.Revision
	if w := request(app, "GET", path, "127.0.0.1:4311", "", ""); w.Code != 403 {
		t.Fatal("unauthenticated scan accepted")
	}
	if w := requestBody(app, "HEAD", path, token, "", "", "", ""); w.Code != 405 {
		t.Fatal("HEAD unexpectedly ran a scan")
	}

	w := requestBody(app, "GET", path, token, "", "", "", "")
	if w.Code != 200 {
		t.Fatalf("scan %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Path string             `json:"path"`
		Scan storage.ScanResult `json:"scan"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Path != root || result.Scan.Files != 1 || result.Scan.LogicalBytes != 7 {
		t.Fatalf("scan result %s %v", w.Body.String(), err)
	}
	if w = requestBody(app, "GET", "/api/storage/scan?index=1&revision="+policy.Revision, token, "", "", "", ""); w.Code != 400 {
		t.Fatal("unconfigured path accepted")
	}
	if w = requestBody(app, "GET", "/api/storage/scan?index=0&revision="+initial.Revision, token, "", "", "", ""); w.Code != 409 {
		t.Fatal("stale path scan accepted")
	}
	if _, err = os.Stat(filepath.Join(root, "cache.bin")); err != nil {
		t.Fatal("scan modified file")
	}
}

func TestActivityPaginationStartsRecentAndKeepsBoundaries(t *testing.T) {
	app, db := setup(t)
	if err := db.Save(json.RawMessage(`{"id":"`+id+`","title":"History","status":"draft"}`), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 240; i++ {
		if _, err := db.Event(id, json.RawMessage(`{"type":"activity","summary":"entry"}`)); err != nil {
			t.Fatal(err)
		}
	}
	w := request(app, "GET", "/api/tasks/"+id+"/events?before=0", "127.0.0.1:4311", "", "")
	var newest []struct {
		Seq int64 `json:"seq"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &newest) != nil || len(newest) != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(app, "GET", "/api/tasks/"+id+"/events?before="+strconv.FormatInt(newest[0].Seq, 10), "127.0.0.1:4311", "", "")
	var earlier []struct {
		Seq int64 `json:"seq"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &earlier) != nil || len(earlier) != 40 || earlier[len(earlier)-1].Seq >= newest[0].Seq {
		t.Fatal("earlier page overlaps or omits rows")
	}
	for _, query := range []string{"before=-1", "before=bad", "before=0&after=0"} {
		if w = request(app, "GET", "/api/tasks/"+id+"/events?"+query, "127.0.0.1:4311", "", ""); w.Code != 400 {
			t.Fatal("invalid cursor accepted")
		}
	}
}

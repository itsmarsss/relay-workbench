package agentmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	idA = "0a1b2c3d-0000-4000-8000-000000000001"
	idB = "0a1b2c3d-0000-4000-8000-000000000002"
	idC = "ffee0011-0000-4000-8000-000000000003"
)

var token = strings.Repeat("ab", 32)

// fakeRelay records requests and answers them with handle.
type fakeRelay struct {
	mu       sync.Mutex
	requests []recorded
	handle   func(r *http.Request, body map[string]any) (int, any)
	tokens   int
}
type recorded struct {
	Method, Path, Token string
	Body                map[string]any
	Raw                 string
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.requests = append(f.requests, recorded{r.Method, r.URL.RequestURI(), r.Header.Get("X-Relay-Token"), body, string(raw)})
	f.mu.Unlock()
	status, value := 0, any(nil)
	if r.URL.Path == "/api/bootstrap" {
		f.mu.Lock()
		f.tokens++
		f.mu.Unlock()
		status, value = 200, map[string]any{"token": token, "configRevision": strings.Repeat("c", 64), "config": map[string]any{"repositories": []any{map[string]any{"id": "repo"}}}}
	} else if r.Header.Get("X-Relay-Token") != token {
		status, value = 403, map[string]string{"error": "Session token required"}
	} else {
		status, value = f.handle(r, body)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fakeRelay) sent(method, prefix string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []recorded{}
	for _, r := range f.requests {
		if r.Method == method && strings.HasPrefix(r.Path, prefix) {
			out = append(out, r)
		}
	}
	return out
}

func newFake(t *testing.T, handle func(r *http.Request, body map[string]any) (int, any)) (*fakeRelay, *Server) {
	t.Helper()
	fake := &fakeRelay{handle: handle}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fake, NewServer(client)
}

var summaries = []any{
	map[string]any{"id": idA, "title": "First", "status": "draft"},
	map[string]any{"id": idB, "title": "Second", "status": "draft"},
	map[string]any{"id": idC, "title": "Third", "status": "awaiting_plan"},
}

func callTool(t *testing.T, s *Server, name string, args map[string]any) (any, string, bool) {
	t.Helper()
	result := s.CallTool(context.Background(), name, args)
	content := array(result["content"])
	if len(content) == 0 {
		t.Fatalf("%s: empty content", name)
	}
	if result["isError"] == true {
		return nil, text(object(content[0])["text"]), true
	}
	var value any
	if err := json.Unmarshal([]byte(text(object(content[len(content)-1])["text"])), &value); err != nil {
		t.Fatalf("%s: result is not JSON: %v", name, err)
	}
	return value, text(object(content[0])["text"]), false
}

func TestResolveTaskPrefixes(t *testing.T) {
	fake, s := newFake(t, func(r *http.Request, _ map[string]any) (int, any) { return 200, summaries })
	ctx := context.Background()
	for ref, want := range map[string]string{idA: idA, "ffee0011": idC, "FFEE": idC, "#task/" + idC + "/overview": idC, " ffee0011 ": idC} {
		got, err := s.resolve(ctx, ref)
		if err != nil || got != want {
			t.Fatalf("resolve %q: %q %v", ref, got, err)
		}
	}
	if len(fake.sent("GET", "/api/tasks")) != 3 {
		t.Fatalf("a full id must not list tasks: %d", len(fake.sent("GET", "/api/tasks")))
	}
	for ref, message := range map[string]string{
		"0a1b2c3d": "matches 2 tasks",
		"abcdef12": "no task id starts with",
		"abc":      "is not a task id",
		"0a1b; rm": "is not a task id",
		"":         "missing argument",
	} {
		if _, err := s.resolve(ctx, ref); err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("resolve %q: %v", ref, err)
		}
	}
}

func TestRevisionRetriedOnceOnTaskChange(t *testing.T) {
	reads := 0
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/tasks/"+idA:
			reads++
			return 200, map[string]any{"id": idA, "title": "First", "status": "paused", "taskRevision": strings.Repeat(string(rune('0'+reads)), 64)}
		case r.Method == "POST" && r.URL.Path == "/api/tasks/"+idA+"/message":
			if body["taskRevision"] == strings.Repeat("1", 64) {
				return 409, map[string]string{"error": "task changed since it was inspected"}
			}
			return 200, map[string]any{"id": idA, "title": "First", "status": "paused"}
		}
		return 404, map[string]string{"error": "Endpoint not found"}
	})
	value, summary, failed := callTool(t, s, "send_direction", map[string]any{"taskId": idA, "message": "Prefer the smaller change."})
	if failed || object(value)["status"] != "paused" || !strings.Contains(summary, "Sent direction") {
		t.Fatalf("retry: %v %s", value, summary)
	}
	posts := fake.sent("POST", "/api/tasks/"+idA+"/message")
	if len(posts) != 2 || posts[1].Body["taskRevision"] != strings.Repeat("2", 64) || posts[1].Body["message"] != "Prefer the smaller change." || len(posts[1].Body) != 2 {
		t.Fatalf("retried request: %#v", posts)
	}
	// A pinned revision is the caller's: a conflict is returned, not retried.
	reads = 0
	_, message, failed := callTool(t, s, "send_direction", map[string]any{"taskId": idA, "message": "x", "taskRevision": strings.Repeat("1", 64)})
	if !failed || !strings.Contains(message, "Relay refused (409 Conflict): task changed since it was inspected") || !strings.Contains(message, "Hint:") {
		t.Fatalf("pinned: %s", message)
	}
	if len(fake.sent("POST", "/api/tasks/"+idA+"/message")) != 3 {
		t.Fatal("pinned revision was retried")
	}
}

func TestGateConflictsAreNotRetried(t *testing.T) {
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		if r.Method == "GET" {
			return 200, map[string]any{"id": idA, "title": "First", "status": "awaiting_final", "taskRevision": strings.Repeat("1", 64)}
		}
		return 409, map[string]string{"error": "Task changed; refresh before accepting"}
	})
	_, message, failed := callTool(t, s, "accept_task", map[string]any{"taskId": idA})
	if !failed || !strings.Contains(message, "Task changed; refresh before accepting") || len(fake.sent("POST", "/api/tasks/")) != 1 {
		t.Fatalf("accept conflict: %s %d", message, len(fake.sent("POST", "/api/tasks/")))
	}
}

func TestWorkflowActionsSendEmptyBodies(t *testing.T) {
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		if r.Method == "GET" {
			return 200, summaries
		}
		return 202, map[string]any{"id": idC, "title": "Third", "status": "queued", "stage": "triage"}
	})
	for _, name := range []string{"start_task", "pause_task", "resume_task"} {
		if _, summary, failed := callTool(t, s, name, map[string]any{"taskId": "ffee0011"}); failed {
			t.Fatalf("%s: %s", name, summary)
		}
	}
	posts := fake.sent("POST", "/api/tasks/"+idC)
	if len(posts) != 3 || posts[0].Path != "/api/tasks/"+idC+"/start" || posts[1].Path != "/api/tasks/"+idC+"/pause" || posts[2].Path != "/api/tasks/"+idC+"/resume" {
		t.Fatalf("paths: %#v", posts)
	}
	for _, p := range posts {
		if p.Raw != "{}" || p.Token != token {
			t.Fatalf("body %q token %q", p.Raw, p.Token)
		}
	}
}

func TestApprovePlanFillsAttemptAndRecommendedOption(t *testing.T) {
	plan := map[string]any{"id": "plan-2", "stage": "plan", "status": "complete", "handoff": map[string]any{"verdict": "complete", "recommendedOptionId": "focused", "options": []any{map[string]any{"id": "focused", "title": "Focused"}, map[string]any{"id": "broad", "title": "Broad"}}}}
	fake, s := newFake(t, func(r *http.Request, body map[string]any) (int, any) {
		if r.Method == "GET" {
			return 200, map[string]any{"id": idA, "title": "First", "status": "awaiting_plan", "taskRevision": strings.Repeat("1", 64), "attempts": []any{plan}}
		}
		return 202, map[string]any{"id": idA, "title": "First", "status": "queued", "stage": "implement"}
	})
	if _, summary, failed := callTool(t, s, "approve_plan", map[string]any{"taskId": idA}); failed || !strings.Contains(summary, `Approved "Focused"`) {
		t.Fatalf("approve: %s", summary)
	}
	post := fake.sent("POST", "/api/tasks/")[0]
	if !reflect.DeepEqual(post.Body, map[string]any{"optionId": "focused", "planAttemptId": "plan-2", "taskRevision": strings.Repeat("1", 64)}) {
		t.Fatalf("approval body: %#v", post.Body)
	}
	for args, message := range map[string]string{
		`{"optionId":"missing"}`:     "no option \"missing\"",
		`{"planAttemptId":"plan-1"}`: "was replaced by plan-2",
	} {
		input := map[string]any{"taskId": idA}
		_ = json.Unmarshal([]byte(args), &input)
		if _, text, failed := callTool(t, s, "approve_plan", input); !failed || !strings.Contains(text, message) {
			t.Fatalf("%s: %s", args, text)
		}
	}
	if len(fake.sent("POST", "/api/tasks/")) != 1 {
		t.Fatal("an invalid approval reached Relay")
	}
}

func TestArgumentValidation(t *testing.T) {
	_, s := newFake(t, func(*http.Request, map[string]any) (int, any) { return 200, summaries })
	for _, entry := range []struct {
		tool    string
		args    map[string]any
		message string
	}{
		{"get_task", map[string]any{}, "missing argument: taskId"},
		{"get_task", map[string]any{"taskId": idA, "extra": true}, "unexpected argument: extra"},
		{"get_task", map[string]any{"taskId": 12.0}, "taskId must be a string"},
		{"task_activity", map[string]any{"taskId": idA, "limit": 1.5}, "limit must be an integer"},
		{"task_activity", map[string]any{"taskId": idA, "limit": 1000.0}, "limit must be at most 200"},
		{"resolve_blocker", map[string]any{"taskId": idA, "resolution": "ignore"}, "resolution must be one of"},
		{"set_auto", map[string]any{"taskId": idA, "enabled": "yes"}, "enabled must be a boolean"},
		{"order_board_lane", map[string]any{"lane": "backlog", "taskIds": []any{1.0}}, "list of strings"},
		{"edit_task", map[string]any{"taskId": idA, "changes": []any{}}, "changes must be an object"},
		{"update_config", map[string]any{}, "give either changes"},
		{"nope", map[string]any{}, "unknown tool"},
	} {
		if _, message, failed := callTool(t, s, entry.tool, entry.args); !failed || !strings.Contains(message, entry.message) {
			t.Fatalf("%s %v: %s", entry.tool, entry.args, message)
		}
	}
}

func TestTokenRenewedAfterRelayRestart(t *testing.T) {
	fake, s := newFake(t, func(*http.Request, map[string]any) (int, any) { return 200, summaries })
	s.Client.token = strings.Repeat("0", 64)
	if _, message, failed := callTool(t, s, "board", map[string]any{}); failed {
		t.Fatal(message)
	}
	if fake.tokens != 1 {
		t.Fatalf("bootstraps: %d", fake.tokens)
	}
}

func TestRefusalsAreVerbatimWithHints(t *testing.T) {
	_, s := newFake(t, func(r *http.Request, _ map[string]any) (int, any) {
		if r.Method == "GET" {
			return 200, summaries
		}
		return 409, map[string]string{"error": "start requires a draft task"}
	})
	_, message, failed := callTool(t, s, "start_task", map[string]any{"taskId": "ffee0011"})
	if !failed || message != "Relay refused (409 Conflict): start requires a draft task\nHint: This task has already started; use resume_task." {
		t.Fatalf("refusal: %q", message)
	}
	client, _ := NewClient("http://127.0.0.1:1", nil)
	_, message, failed = callTool(t, NewServer(client), "board", map[string]any{})
	if !failed || !strings.Contains(message, "Relay is not reachable at http://127.0.0.1:1") {
		t.Fatalf("unreachable: %s", message)
	}
	for _, address := range []string{"127.0.0.1:4310", "ftp://127.0.0.1", "http://127.0.0.1:4310/api", "http://user:pw@127.0.0.1"} {
		if _, err := NewClient(address, nil); err == nil {
			t.Fatalf("accepted %q", address)
		}
	}
}

func TestBoardLanesAndPlacement(t *testing.T) {
	cases := map[string]map[string]any{
		"backlog":      {"status": "draft"},
		"approach":     {"status": "awaiting_plan"},
		"progress":     {"status": "running", "stage": "verify"},
		"review":       {"status": "running", "stage": "review"},
		"discovery":    {"status": "queued", "stage": "plan"},
		"investigated": {"status": "completed", "preset": "investigate"},
		"finished":     {"status": "paused", "pullRequests": []any{map[string]any{"state": "merged"}}},
		"attention":    {"status": "interrupted"},
		"parked":       {"status": "draft", "statusOverride": map[string]any{"value": "parked", "lane": "parked"}},
		"done":         {"status": "awaiting_plan", "statusOverride": map[string]any{"value": "completed"}},
	}
	for want, task := range cases {
		if got := taskLane(task); got != want {
			t.Fatalf("%v: %s, want %s", task, got, want)
		}
	}
	tasks := []map[string]any{
		{"id": "a", "status": "draft", "activityAt": "2026-01-03T00:00:00Z"},
		{"id": "b", "status": "draft", "activityAt": "2026-01-02T00:00:00Z", "boardRank": 1.0},
		{"id": "c", "status": "draft", "activityAt": "2026-01-01T00:00:00Z", "boardRank": 0.0},
		{"id": "d", "status": "awaiting_plan", "boardRank": 2.0},
	}
	if got := placeInLane(tasks, "backlog", []string{"b"}); !reflect.DeepEqual(got, []string{"d", "b", "a", "c"}) {
		t.Fatalf("placement: %v", got)
	}
	ids := shortIDs([]map[string]any{{"id": idA}, {"id": idB}, {"id": idC}})
	if ids[idC] != "ffee0011" || ids[idA] != idA {
		t.Fatalf("short ids: %v", ids)
	}
}

func TestMergePatch(t *testing.T) {
	target := map[string]any{"a": 1.0, "b": map[string]any{"c": 2.0, "d": 3.0}, "list": []any{1.0}}
	got := mergePatch(target, map[string]any{"b": map[string]any{"c": nil, "e": 4.0}, "list": []any{2.0}, "a": nil})
	want := map[string]any{"b": map[string]any{"d": 3.0, "e": 4.0}, "list": []any{2.0}}
	if !reflect.DeepEqual(got, want) || target["a"] != 1.0 || object(target["b"])["c"] != 2.0 {
		t.Fatalf("merge: %v (target %v)", got, target)
	}
}

// rpc drives Serve over pipes, one message per line.
func rpc(t *testing.T, s *Server, lines ...string) []map[string]any {
	t.Helper()
	var output bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &output); err != nil {
		t.Fatal(err)
	}
	responses := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		var response map[string]any
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("invalid response %q", line)
		}
		responses = append(responses, response)
	}
	return responses
}

func byID(responses []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, r := range responses {
		raw, _ := json.Marshal(r["id"])
		out[string(raw)] = r
	}
	return out
}

func TestProtocol(t *testing.T) {
	_, s := newFake(t, func(r *http.Request, _ map[string]any) (int, any) {
		if r.URL.Path == "/api/health" {
			return 200, map[string]any{"running": 0.0, "monitoring": 0.0}
		}
		return 200, summaries
	})
	responses := byID(rpc(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"board","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_task","arguments":{"taskId":"zz"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"missing"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/list"}`,
		`not json`,
		`{"jsonrpc":"2.0","id":"p","method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	))
	if len(responses) != 9 {
		t.Fatalf("responses: %v", responses)
	}
	initialized := object(responses["1"]["result"])
	if initialized["protocolVersion"] != "2025-03-26" || object(initialized["serverInfo"])["name"] != "relay" || object(object(initialized["capabilities"])["tools"]) == nil || text(initialized["instructions"]) == "" {
		t.Fatalf("initialize: %v", initialized)
	}
	if object(responses["7"]["result"])["protocolVersion"] != protocolVersions[0] {
		t.Fatalf("unknown version: %v", responses["7"])
	}
	tools := array(object(responses["2"]["result"])["tools"])
	names := map[string]bool{}
	for _, item := range tools {
		tool := object(item)
		names[text(tool["name"])] = true
		inputSchema := object(tool["inputSchema"])
		if text(tool["description"]) == "" || inputSchema["type"] != "object" || inputSchema["additionalProperties"] != false {
			t.Fatalf("tool definition: %v", tool)
		}
	}
	for _, name := range []string{"board", "get_task", "task_activity", "approve_plan", "accept_task", "resolve_blocker", "publish_pull_request", "update_config", "import_issue", "order_board_lane"} {
		if !names[name] {
			t.Fatalf("missing tool %s", name)
		}
	}
	for _, forbidden := range []string{"merge", "force"} {
		for name := range names {
			if strings.Contains(name, forbidden) {
				t.Fatalf("tool %s must not exist", name)
			}
		}
	}
	board := object(responses["3"]["result"])
	if board["isError"] == true || !strings.Contains(text(object(array(board["content"])[0])["text"]), "3 tasks; 1 need attention") {
		t.Fatalf("board: %v", board)
	}
	if failed := object(responses["4"]["result"]); failed["isError"] != true {
		t.Fatalf("tool error must be a result: %v", responses["4"])
	}
	for id, code := range map[string]float64{"5": -32602, "6": -32601, "null": -32700} {
		if object(responses[id]["error"])["code"] != code {
			t.Fatalf("%s: %v", id, responses[id])
		}
	}
	if responses["\"p\""]["result"] == nil {
		t.Fatalf("ping: %v", responses)
	}
	batch := rpc(t, s, `[{"jsonrpc":"2.0","id":8,"method":"ping"}]`, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"board","arguments":[]}}`)
	if len(batch) != 2 || object(batch[0]["error"])["code"] != -32600.0 || object(batch[1]["error"])["code"] != -32602.0 {
		t.Fatalf("batch and bad arguments: %v", batch)
	}
}

func TestCancelledCallGetsNoResponse(t *testing.T) {
	release := make(chan struct{})
	_, s := newFake(t, func(r *http.Request, _ map[string]any) (int, any) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return 200, summaries
	})
	input, writer := io.Pipe()
	var output safeBuffer
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), input, &output) }()
	io.WriteString(writer, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"board","arguments":{}}}`+"\n")
	io.WriteString(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":9}}`+"\n")
	io.WriteString(writer, `{"jsonrpc":"2.0","id":10,"method":"ping"}`+"\n")
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), `"id":10`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	writer.Close()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), `"id":9`) || !strings.Contains(output.String(), `"id":10`) {
		t.Fatalf("output: %s", output.String())
	}
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *safeBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func TestArchivedCardsAskForNothing(t *testing.T) {
	merged := []any{map[string]any{"state": "merged"}}
	for _, task := range []map[string]any{
		{"status": "awaiting_plan", "statusOverride": map[string]any{"value": "finished", "lane": "finished"}},
		{"status": "blocked", "statusOverride": map[string]any{"value": "cancelled", "lane": "cancelled"}},
		{"status": "paused", "pullRequests": merged},
	} {
		if !archived(task) {
			t.Errorf("still asks: %v", task)
		}
	}
	if archived(map[string]any{"status": "blocked", "statusOverride": map[string]any{"value": "parked", "lane": "parked"}}) {
		t.Error("a parked card is not archived")
	}
}

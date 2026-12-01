package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentConnectionCommand(t *testing.T) {
	app, _ := setup(t)
	w := request(app, "GET", "/api/agent-connection", "127.0.0.1:4311", "", "")
	var body struct {
		Command []string `json:"command"`
		Claude  string   `json:"claude"`
		Codex   string   `json:"codex"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	if len(body.Command) != 4 || body.Command[1] != "mcp" || body.Command[3] != "http://127.0.0.1:4311" || !strings.HasPrefix(body.Claude, "claude mcp add relay -- ") || !strings.HasSuffix(body.Codex, " mcp --url http://127.0.0.1:4311") {
		t.Fatalf("connection: %+v", body)
	}
	if w = request(app, "POST", "/api/agent-connection", "127.0.0.1:4311", "", ""); w.Code != 405 {
		t.Fatalf("POST: %d", w.Code)
	}
	if w = request(app, "GET", "/api/agent-connection", "127.0.0.1:4311", "https://example.com", ""); w.Code != 403 {
		t.Fatalf("cross-origin: %d", w.Code)
	}
	for word, want := range map[string]string{"/opt/relay/bin/relay-go": "/opt/relay/bin/relay-go", "/Apps/My Relay/relay-go": "'/Apps/My Relay/relay-go'", "it's": `'it'\''s'`, "": "''"} {
		if got := shellQuote(word); got != want {
			t.Fatalf("quote %q: %s", word, got)
		}
	}
}

package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// agentRoute: GET the command that connects an outside agent (Claude Code, Codex) to this Relay
// over MCP, with the binary this server runs from.
func (s *Server) agentRoute(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/agent-connection" {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		respond(w, 405, map[string]string{"error": "Use GET to read the agent connection"})
		return true
	}
	binary, err := os.Executable()
	if err != nil {
		respond(w, 500, map[string]string{"error": "Could not locate the Relay binary"})
		return true
	}
	if resolved, err := filepath.EvalSymlinks(binary); err == nil {
		binary = resolved
	}
	command := []string{binary, "mcp", "--url", "http://" + s.host}
	quoted := []string{}
	for _, part := range command {
		quoted = append(quoted, shellQuote(part))
	}
	line := strings.Join(quoted, " ")
	respond(w, 200, map[string]any{"command": command, "claude": "claude mcp add relay -- " + line, "codex": "codex mcp add relay -- " + line})
	return true
}

// shellQuote quotes a word for a POSIX shell when it needs it.
func shellQuote(word string) string {
	if word != "" && strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@+,") == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

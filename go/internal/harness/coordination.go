package harness

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
)

// Only the local coordinator can supply the MCP endpoint and executable.
// Task text, project names and notes never become command arguments here.
func withCoordination(invocation Invocation, request RunRequest) (Invocation, error) {
	if request.AgentURL == "" || request.Provider == "pi" {
		return invocation, nil
	}
	u, err := url.Parse(request.AgentURL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(request.WorkerExecutable) {
		return Invocation{}, errors.New("invalid coordination endpoint")
	}
	args := []string{"mcp", "--url", request.AgentURL, "--agent", "task:" + request.TaskID}
	switch request.Provider {
	case "claude":
		config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"relay_task": map[string]any{"command": request.WorkerExecutable, "args": args}}})
		if err != nil {
			return Invocation{}, err
		}
		invocation.Args = append(invocation.Args, "--mcp-config", string(config))
	case "codex":
		// Insert configuration before the stdin marker. Quote TOML values separately
		// so paths containing whitespace and quotes remain a single value.
		encoded, _ := json.Marshal(args)
		flags := []string{"--config", "mcp_servers.relay_task.command=" + strconv.Quote(request.WorkerExecutable), "--config", "mcp_servers.relay_task.args=" + string(encoded)}
		invocation.Args = append(append(invocation.Args[:len(invocation.Args)-1], flags...), "-")
	}
	return invocation, nil
}

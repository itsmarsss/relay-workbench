package harness

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCoordinationInvocation(t *testing.T) {
	r := RunRequest{AgentURL: "http://127.0.0.1:4310", WorkerExecutable: "/tmp/example \"worker\"", TaskID: "task-id", Provider: "codex"}
	input := Invocation{Args: []string{"exec", "-"}}
	got, err := withCoordination(input, r)
	if err != nil || !reflect.DeepEqual(got.Args, []string{"exec", "--config", `mcp_servers.relay_task.command="/tmp/example \"worker\""`, "--config", `mcp_servers.relay_task.args=["mcp","--url","http://127.0.0.1:4310","--agent","task:task-id"]`, "-"}) {
		t.Fatalf("%v %v", got, err)
	}
	r.Provider = "claude"
	got, err = withCoordination(Invocation{}, r)
	var config struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		}
	}
	if err != nil || len(got.Args) != 2 || got.Args[0] != "--mcp-config" || json.Unmarshal([]byte(got.Args[1]), &config) != nil {
		t.Fatalf("%v %v", got, err)
	}
	server := config.MCPServers["relay_task"]
	if server.Command != r.WorkerExecutable || !reflect.DeepEqual(server.Args, []string{"mcp", "--url", r.AgentURL, "--agent", "task:task-id"}) {
		t.Fatal(server)
	}
	r.AgentURL = "https://example.invalid"
	if _, err := withCoordination(input, r); err == nil {
		t.Fatal("accepted remote endpoint")
	}
	r.AgentURL = ""
	if got, err := withCoordination(input, r); err != nil || !reflect.DeepEqual(got, input) {
		t.Fatal("changed unconfigured invocation")
	}
}

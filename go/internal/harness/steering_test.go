//go:build darwin || linux

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/steering"
	"relay.local/relay/internal/terminal"
)

// The test binary stands in for relay-go's hidden subcommands and for an agent CLI that honours
// the hooks it is given, so these tests run the exact command Relay configures.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case steering.HookFlag:
			os.Exit(steering.HookClient(os.Args[2:], os.Stdin, os.Stdout))
		case "--internal-terminal-worker":
			os.Exit(terminal.Worker(os.Args[2:]))
		case "--internal-terminal-pane":
			os.Exit(terminal.Pane(os.Args[2:]))
		case "--fake-agent":
			os.Exit(fakeAgent(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

// configuredHook finds the command an invocation runs for an event, as the CLI would.
func configuredHook(args []string, event string) string {
	for i, arg := range args {
		if arg == "--settings" {
			var settings struct {
				Hooks map[string][]struct{ Hooks []struct{ Command string } }
			}
			if json.Unmarshal([]byte(args[i+1]), &settings) == nil && len(settings.Hooks[event]) == 1 {
				return settings.Hooks[event][0].Hooks[0].Command
			}
		}
		if rest, ok := strings.CutPrefix(arg, "hooks."+event+"="); ok {
			var command string
			_, value, _ := strings.Cut(rest, "command=")
			if json.NewDecoder(strings.NewReader(value)).Decode(&command) == nil {
				return command
			}
		}
	}
	return ""
}

// fakeAgent announces a tool call, waits for the test, runs its hooks and reports what they said.
func fakeAgent(args []string) int {
	prompt, _ := io.ReadAll(os.Stdin)
	heard := []string{}
	run := func(event string) {
		command := configuredHook(args, event)
		if command == "" {
			return
		}
		hook := exec.Command("/bin/sh", "-c", command)
		hook.Stdin = strings.NewReader(`{"hook_event_name":"` + event + `","tool_name":"Bash"}`)
		output, err := hook.Output()
		if err != nil {
			heard = append(heard, "hook failed: "+err.Error())
		}
		var reply struct {
			Reason   string
			Specific struct{ AdditionalContext string } `json:"hookSpecificOutput"`
		}
		_ = json.Unmarshal(output, &reply)
		if text := reply.Reason + reply.Specific.AdditionalContext; text != "" {
			heard = append(heard, event+": "+text)
		}
	}
	directory := os.Getenv("RELAY_FAKE_AGENT")
	step := func(name string) {
		_ = os.WriteFile(filepath.Join(directory, name+".ready"), nil, 0600)
		for range 1000 {
			if _, err := os.Stat(filepath.Join(directory, name+".go")); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	step("tool")
	run("PostToolUse")
	run("PostToolUse")
	step("stop")
	run("Stop")
	var handoff map[string]any
	var event struct{ Item struct{ Text string } }
	_ = json.Unmarshal([]byte(validFinal()), &event)
	_ = json.Unmarshal([]byte(event.Item.Text), &handoff)
	handoff["summary"], handoff["details"] = "Heard: "+strings.Join(heard, " | "), string(prompt)
	raw, _ := json.Marshal(handoff)
	var line []byte
	if slices.Contains(args, "--settings") {
		line, _ = json.Marshal(map[string]any{"type": "result", "subtype": "success", "structured_output": json.RawMessage(raw)})
	} else {
		line, _ = json.Marshal(map[string]any{"type": "item.completed", "item": map[string]any{"type": "agent_message", "text": string(raw)}})
	}
	fmt.Println(string(line))
	return 0
}

// steered prepares a run of the fake agent whose own path needs quoting everywhere it is used.
func steered(t *testing.T, provider, stage string) (RunRequest, func(string, string)) {
	t.Helper()
	request, db := fixture(t, stage, "")
	raw, _ := db.Get(taskID)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["routing"] = map[string]any{stage: provider}
	raw, _ = json.Marshal(task)
	if err := db.Save(raw, nil); err != nil {
		t.Fatal(err)
	}
	awkward := filepath.Join(t.TempDir(), `it's "my" $(relay)`)
	if err := os.Mkdir(awkward, 0700); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(awkward, "relay go")
	if err := os.Symlink(request.WorkerExecutable, worker); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(awkward, "agent")
	script := "#!/bin/sh\nexec \"$(dirname \"$0\")/relay go\" --fake-agent \"$@\"\n"
	if err := os.WriteFile(agent, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	request.Provider, request.Steer, request.WorkerExecutable, request.Config.Command = provider, true, worker, agent
	request.Timeout = 30 * time.Second
	request.Environment["RELAY_FAKE_AGENT"] = directory
	wait := func(name string) {
		t.Helper()
		for range 1000 {
			if _, err := os.Stat(filepath.Join(directory, name+".ready")); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("the agent never reached %s", name)
	}
	send := func(step, text string) {
		t.Helper()
		wait(step)
		if text != "" {
			raw, _ := db.Get(taskID)
			var task map[string]any
			_ = json.Unmarshal(raw, &task)
			if err := direction.Append(task, step, text, direction.Now, false, time.Now()); err != nil {
				t.Error(err)
			}
			next, _ := json.Marshal(task)
			if _, err := db.CompareAndSwap(taskID, raw, next, nil); err != nil {
				t.Error(err)
			}
		}
		_ = os.WriteFile(filepath.Join(directory, step+".go"), nil, 0600)
	}
	return request, send
}

func runSteered(t *testing.T, request RunRequest, send func(string, string), first, last string) (map[string]any, []direction.Entry) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		send("tool", first)
		send("stop", last)
	}()
	result, err := Execute(context.Background(), request)
	<-done
	if err != nil {
		t.Fatalf("%v\n%s", err, result.Process.Stderr)
	}
	var handoff, task map[string]any
	_ = json.Unmarshal(result.Handoff, &handoff)
	raw, _ := request.Store.Get(taskID)
	_ = json.Unmarshal(raw, &task)
	return handoff, direction.List(task)
}

func TestADirectionChangesWhatARunningAgentReturns(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		for _, terminals := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s terminal=%v", provider, terminals), func(t *testing.T) {
				if terminals && !terminal.Available() {
					t.Skip("tmux is not installed")
				}
				request, send := steered(t, provider, "plan")
				request.Terminals = terminals
				handoff, rows := runSteered(t, request, send, "Use MANGO", "Then PAPAYA")
				summary, _ := handoff["summary"].(string)
				if strings.Count(summary, "Use MANGO") != 1 || strings.Count(summary, "Then PAPAYA") != 1 || !strings.Contains(summary, "Stop: ") || strings.Contains(summary, "hook failed") {
					t.Fatalf("the agent heard: %s", summary)
				}
				// The prompt gives the agent the code its directions open with.
				prompt, _ := handoff["details"].(string)
				_, code, _ := strings.Cut(prompt, "[Relay direction ")
				code, _, _ = strings.Cut(code, "]")
				if code == "" || !strings.Contains(summary, "[Relay direction "+code+"]") {
					t.Fatalf("directions are not marked as the prompt says: %q", code)
				}
				for _, row := range rows {
					if row.State != direction.Shown || !row.Live || row.AttemptID != attemptID {
						t.Fatalf("receipt: %#v", row)
					}
				}
			})
		}
	}
}

func TestUnsteeredRunsLeaveDirectionsQueued(t *testing.T) {
	for name, change := range map[string]func(*RunRequest){
		"not asked for": func(r *RunRequest) { r.Steer = false },
		"no room for a socket": func(r *RunRequest) {
			// A private directory that cannot be created must not stop the run.
			t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
		},
	} {
		request, send := steered(t, "codex", "plan")
		change(&request)
		handoff, rows := runSteered(t, request, send, "Wait", "")
		if handoff["summary"] != "Heard: " || rows[0].State != direction.Queued {
			t.Fatalf("%s: %v %#v", name, handoff["summary"], rows)
		}
	}
	for name, change := range map[string]func(*RunRequest){
		"verify":    func(r *RunRequest) { r.Stage = "verify" },
		"auxiliary": func(r *RunRequest) { r.Auxiliary = true },
		"pi":        func(r *RunRequest) { r.Provider = "pi" },
	} {
		request, _ := steered(t, "codex", "plan")
		change(&request)
		if bridge := startSteering(context.Background(), request); bridge != nil {
			bridge.Close()
			t.Fatalf("%s runs must not be steered", name)
		}
	}
}

func TestSteeringInvocation(t *testing.T) {
	command := `'/tmp/it'\''s "here"/relay' --internal-steering-hook '/tmp/s p/steer.sock' 'key'`
	got, err := withSteering(Invocation{Command: "codex", Args: []string{"exec", "--json", "-"}}, "codex", command)
	quoted := `"'/tmp/it'\\''s \"here\"/relay' --internal-steering-hook '/tmp/s p/steer.sock' 'key'"`
	hook := `hooks=[{type="command",command=` + quoted + `,timeout=10}]`
	want := []string{"exec", "--json", "--config", `hooks.PostToolUse=[{matcher="*",` + hook + `}]`, "--config", `hooks.Stop=[{` + hook + `}]`, "--dangerously-bypass-hook-trust", "-"}
	if err != nil || !reflect.DeepEqual(got.Args, want) {
		t.Fatalf("codex: %q %v", got.Args, err)
	}

	got, err = withSteering(Invocation{Args: []string{"--print", "--settings", `{"sandbox":{"enabled":false}}`, "--model", "m"}}, "claude", command)
	claudeHook := `"hooks":[{"type":"command","command":` + quoted + `,"timeout":10}]`
	settings := `{"hooks":{"PostToolUse":[{"matcher":"*",` + claudeHook + `}],"PreToolUse":[{"matcher":"StructuredOutput",` + claudeHook + `}],"SessionStart":[{"matcher":"compact",` + claudeHook + `}],"Stop":[{` + claudeHook + `}]},"sandbox":{"enabled":false}}`
	if err != nil || !reflect.DeepEqual(got.Args, []string{"--print", "--settings", settings, "--model", "m"}) {
		t.Fatalf("claude: %q %v", got.Args, err)
	}
}

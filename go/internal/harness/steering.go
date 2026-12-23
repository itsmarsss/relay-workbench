package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"relay.local/relay/internal/steering"
)

// startSteering opens the bridge that hands directions to this run, or returns nil when the run is
// not steered. Verification stays independent of what a person says to the agent whose work it
// checks, triage only picks agents, and pi has no hooks; their directions wait for the next run.
func startSteering(ctx context.Context, request RunRequest) *steering.Bridge {
	if !request.Steer || request.Auxiliary || request.Stage == "verify" || request.Stage == "triage" || request.Provider != "claude" && request.Provider != "codex" || !filepath.IsAbs(request.WorkerExecutable) {
		return nil
	}
	bridge, err := steering.Start(request.Store, request.TaskID, request.AttemptID)
	if err != nil {
		// The run matters more than steering it: directions stay queued, and the activity says why.
		_ = request.OnEvent(ctx, map[string]any{"type": "health", "source": "relay", "summary": "Directions cannot reach this run while it works; they wait for the next one (" + err.Error() + ")."})
		return nil
	}
	return bridge
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

// withSteering adds the hook to one invocation.
func withSteering(invocation Invocation, provider, command string) (Invocation, error) {
	hooks := []hookCommand{{"command", command, steering.HookTimeoutSeconds}}
	args := append([]string(nil), invocation.Args...)
	switch provider {
	case "claude":
		for i := 0; i+1 < len(args); i++ {
			if args[i] != "--settings" {
				continue
			}
			settings := map[string]any{}
			if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
				return Invocation{}, err
			}
			settings["hooks"] = map[string]any{
				// Nothing reaches Claude after its structured result, so that one call is asked first.
				"PreToolUse":   []hookGroup{{steering.FinalTool, hooks}},
				"PostToolUse":  []hookGroup{{"*", hooks}},
				"SessionStart": []hookGroup{{"compact", hooks}},
				"Stop":         []hookGroup{{"", hooks}},
			}
			encoded, err := json.Marshal(settings)
			if err != nil {
				return Invocation{}, err
			}
			args[i+1] = string(encoded)
			invocation.Args = args
			return invocation, nil
		}
		return Invocation{}, errors.New("Claude settings are missing from the invocation")
	case "codex":
		if len(args) == 0 || args[len(args)-1] != "-" {
			return Invocation{}, errors.New("Codex must read its prompt from standard input")
		}
		quoted, err := tomlString(command)
		if err != nil {
			return Invocation{}, err
		}
		hook := `hooks=[{type="command",command=` + quoted + `,timeout=` + strconv.Itoa(steering.HookTimeoutSeconds) + `}]`
		// Codex silently skips hooks it was not asked to trust interactively.
		invocation.Args = append(args[:len(args)-1], "--config", `hooks.PostToolUse=[{matcher="*",`+hook+`}]`, "--config", `hooks.Stop=[{`+hook+`}]`, "--dangerously-bypass-hook-trust", "-")
		return invocation, nil
	}
	return invocation, nil
}

// tomlString quotes a value for TOML, whose basic strings share JSON's escapes.
func tomlString(value string) (string, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

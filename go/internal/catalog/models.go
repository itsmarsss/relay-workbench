// Package catalog discovers model metadata without sending an agent prompt.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"relay.local/relay/internal/process"
	"sync"
	"time"
)

type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Efforts []string `json:"efforts"`
}
type Result struct {
	Models    []Model `json:"models"`
	Status    string  `json:"status"`
	Error     string  `json:"error,omitempty"`
	CheckedAt string  `json:"checkedAt"`
}
type Catalog struct {
	Worker      string
	Args        []string
	Environment map[string]string
	mu          sync.Mutex
	cache       map[string]Result
	pending     map[string]*probeCall
	// run replaces the provider probe in tests.
	run func(ctx context.Context, provider, command string) Result
}

// probeCall is one probe in flight; everyone asking for the same provider shares it.
type probeCall struct {
	done   chan struct{}
	result Result
}

// probeTimeout bounds one probe. It runs apart from the request that asked, so a closed
// tab or a short client timeout never turns into a cached "unavailable".
const probeTimeout = 25 * time.Second

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func text(v any) string        { s, _ := v.(string); return s }

// cacheFor says how long a probe result stays good: answers for five minutes, failures
// briefly so a login or install shows up soon, and interrupted probes not at all.
func cacheFor(result Result) time.Duration {
	switch result.Status {
	case "ready", "empty", "missing":
		return 5 * time.Minute
	case "unchecked":
		return 0
	}
	return 30 * time.Second
}

func (c *Catalog) Provider(ctx context.Context, provider, command string, force bool) Result {
	key := provider + ":" + command
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]Result{}
		c.pending = map[string]*probeCall{}
	}
	if result, exists := c.cache[key]; exists && !force {
		at, _ := time.Parse(time.RFC3339Nano, result.CheckedAt)
		if time.Since(at) < cacheFor(result) {
			c.mu.Unlock()
			return result
		}
	}
	call := c.pending[key]
	if call == nil {
		call = &probeCall{done: make(chan struct{})}
		c.pending[key] = call
		probe := c.run
		if probe == nil {
			probe = c.probe
		}
		// Detached from the caller: the answer is worth keeping even if this request goes away.
		parent, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		go func() {
			defer cancel()
			result := probe(parent, provider, command)
			c.mu.Lock()
			if cacheFor(result) > 0 {
				c.cache[key] = result
			} else {
				delete(c.cache, key)
			}
			call.result = result
			delete(c.pending, key)
			close(call.done)
			c.mu.Unlock()
		}()
	}
	c.mu.Unlock()
	select {
	case <-call.done:
		return call.result
	case <-ctx.Done():
		return Result{Models: []Model{}, Status: "unchecked", Error: "The check was interrupted; retry.", CheckedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	}
}

// installed reports whether command resolves to an executable on the agents' PATH, so a
// missing CLI reads "Not installed" and a CLI that did not answer reads "Couldn't check".
func (c *Catalog) installed(command string) bool {
	path := c.Environment["PATH"]
	if path == "" || strings.Contains(command, "/") {
		_, err := exec.LookPath(command)
		return err == nil
	}
	for _, dir := range filepath.SplitList(path) {
		if info, err := os.Stat(filepath.Join(dir, command)); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

func (c *Catalog) probe(parent context.Context, provider, command string) Result {
	result := Result{Models: []Model{}, Status: "unavailable", CheckedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if command == "" {
		command = provider
	}
	if !c.installed(command) {
		result.Status, result.Error = "missing", command+" is not installed or not on PATH."
		return result
	}
	directory, err := os.MkdirTemp("", "relay-models-")
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer os.RemoveAll(directory)
	input, writer, err := os.Pipe()
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer input.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	send := func(value any) { raw, _ := json.Marshal(value); raw = append(raw, '\n'); _, _ = writer.Write(raw) }
	args := []string{}
	switch provider {
	case "codex":
		args = []string{"app-server", "--listen", "stdio://"}
		send(map[string]any{"id": "initialize", "method": "initialize", "params": map[string]any{"clientInfo": map[string]any{"name": "relay-model-picker", "version": "0.1.0"}}})
	case "claude":
		args = []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--setting-sources", "user"}
		send(map[string]any{"type": "control_request", "request_id": "models", "request": map[string]any{"subtype": "initialize"}})
	case "pi":
		args = []string{"--mode", "rpc", "--no-session"}
		send(map[string]any{"id": "models", "type": "get_available_models"})
	default:
		result.Error = "Unsupported provider"
		return result
	}
	var models []any
	seen := map[string]bool{}
	complete := false
	pages := 0
	_, err = process.Run(ctx, process.Options{WorkerExecutable: c.Worker, WorkerArgs: c.Args, Environment: c.Environment, Command: command, Args: args, Directory: directory, InputFile: input, Timeout: 18 * time.Second, MaxOutputBytes: 2 * 1024 * 1024, OnLine: func(_ context.Context, line, stream string) error {
		if stream != "stdout" {
			return nil
		}
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil {
			return nil
		}
		if provider == "codex" {
			if event["error"] != nil {
				cancel()
				return errors.New("provider could not list models")
			}
			if event["id"] == "initialize" {
				send(map[string]any{"method": "initialized"})
				send(map[string]any{"id": "models", "method": "model/list", "params": map[string]any{"limit": 100, "includeHidden": false}})
			}
			if event["id"] == "models" {
				body := obj(event["result"])
				items, ok := body["data"].([]any)
				if !ok {
					return errors.New("invalid model catalog")
				}
				models = append(models, items...)
				cursor := text(body["nextCursor"])
				pages++
				if cursor != "" && !seen[cursor] && pages < 20 {
					seen[cursor] = true
					send(map[string]any{"id": "models", "method": "model/list", "params": map[string]any{"limit": 100, "includeHidden": false, "cursor": cursor}})
				} else {
					complete = true
					cancel()
				}
			}
		} else if provider == "claude" && event["type"] == "control_response" {
			response := obj(event["response"])
			if response["request_id"] == "models" {
				models, _ = obj(response["response"])["models"].([]any)
				complete = response["subtype"] != "error"
				cancel()
			}
		}
		if provider == "pi" && event["type"] == "response" && event["id"] == "models" {
			models, _ = obj(event["data"])["models"].([]any)
			complete = event["success"] != false
			cancel()
		}
		return nil
	}})
	if errors.Is(parent.Err(), context.DeadlineExceeded) {
		result.Error = "The provider did not answer in time."
		return result
	}
	if parent.Err() != nil {
		result.Status, result.Error = "unchecked", parent.Err().Error()
		return result
	}
	if !complete {
		result.Error = "Could not discover models; enter a custom model or retry."
		if err != nil {
			result.Error = err.Error()
		}
		return result
	}
	unique := map[string]bool{}
	for _, item := range models {
		row := obj(item)
		if row["hidden"] == true {
			continue
		}
		id := text(row["model"])
		if id == "" {
			id = text(row["value"])
		}
		if id == "" {
			id = text(row["id"])
		}
		if provider == "pi" && text(row["provider"]) != "" {
			id = text(row["provider"]) + "/" + id
		}
		if id == "" || len(id) > 200 || unique[id] {
			continue
		}
		name := ""
		for _, key := range []string{"displayName", "display_name", "name"} {
			if name == "" {
				name = text(row[key])
			}
		}
		if name == "" {
			name = id
		}
		efforts := []string{}
		if values, ok := row["supportedEffortLevels"].([]any); ok {
			for _, item := range values {
				if v := text(item); v != "" {
					efforts = append(efforts, v)
				}
			}
		}
		result.Models = append(result.Models, Model{ID: id, Name: name, Efforts: efforts})
		unique[id] = true
		if len(result.Models) >= 2000 {
			break
		}
	}
	result.Status = "ready"
	if len(result.Models) == 0 {
		result.Status = "empty"
	}
	return result
}

// Package agentmcp lets an outside agent (Claude Code, Codex and others) manage a running Relay
// over the Model Context Protocol. It is a client of Relay's HTTP API and nothing else: every
// action goes through the same validation, revision checks and workflow gates as the web app,
// and it never opens Relay's state directly.
package agentmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const maxResponseBytes = 32 * 1024 * 1024

// APIError is a refusal from Relay. Message is Relay's own error text, unchanged.
type APIError struct {
	Status  int
	Method  string
	Path    string
	Message string
}

func (e *APIError) Error() string { return e.Message }

// Client calls one Relay instance with its session token.
type Client struct {
	base  string
	http  *http.Client
	mu    sync.Mutex
	token string
}

// NewClient accepts the address Relay serves on, such as http://127.0.0.1:4310. Relay checks the
// Host header, so the address must be the one it listens on, not an alias like localhost.
func NewClient(address string, client *http.Client) (*Client, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(address), "/"))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("--url must be Relay's address, such as http://127.0.0.1:4310")
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	return &Client{base: parsed.Scheme + "://" + parsed.Host, http: client}, nil
}

// Bootstrap reads the session token, configuration and its revision.
func (c *Client) Bootstrap(ctx context.Context) (map[string]any, error) {
	value, err := c.send(ctx, http.MethodGet, "/api/bootstrap", nil, nil, "")
	if err != nil {
		return nil, err
	}
	data := object(value)
	token := text(data["token"])
	if len(token) != 64 {
		return nil, errors.New("Relay did not return a session token")
	}
	c.mu.Lock()
	c.token = token
	c.mu.Unlock()
	return data, nil
}

// Call sends one request. A JSON body is encoded as is; a nil body sends none. When Relay was
// restarted the session token is stale, so a refused token is renewed once.
func (c *Client) Call(ctx context.Context, method, path string, body any, header map[string]string) (any, error) {
	c.mu.Lock()
	token := c.token
	c.mu.Unlock()
	if token == "" {
		if _, err := c.Bootstrap(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		token = c.token
		c.mu.Unlock()
	}
	value, err := c.send(ctx, method, path, body, header, token)
	var refused *APIError
	if errors.As(err, &refused) && refused.Status == http.StatusForbidden && refused.Message == "Session token required" {
		if _, err = c.Bootstrap(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		token = c.token
		c.mu.Unlock()
		value, err = c.send(ctx, method, path, body, header, token)
	}
	return value, err
}

func (c *Client) send(ctx context.Context, method, path string, body any, header map[string]string, token string) (any, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Accept", "application/json")
	if token != "" {
		request.Header.Set("X-Relay-Token", token)
	}
	for key, value := range header {
		request.Header.Set(key, value)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("request was cancelled")
		}
		return nil, fmt.Errorf("Relay is not reachable at %s (%v). Start Relay, or pass --url with the address it serves on", c.base, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("could not read Relay's response: %v", err)
	}
	if len(raw) > maxResponseBytes {
		return nil, errors.New("Relay's response exceeds the size limit")
	}
	var value any
	decodeErr := json.Unmarshal(raw, &value)
	if response.StatusCode >= 400 {
		message := text(object(value)["error"])
		if message == "" {
			message = strings.TrimSpace(string(raw))
			if decodeErr == nil || message == "" || len(message) > 500 {
				message = http.StatusText(response.StatusCode)
			}
		}
		return nil, &APIError{Status: response.StatusCode, Method: method, Path: path, Message: message}
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("Relay returned invalid JSON from %s %s", method, path)
	}
	return value, nil
}

func object(value any) map[string]any { m, _ := value.(map[string]any); return m }
func array(value any) []any           { a, _ := value.([]any); return a }
func text(value any) string           { s, _ := value.(string); return s }

package steering

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"
)

// hookPatience bounds the whole hook, so a stuck Relay costs a tool call seconds, not the CLI's
// own timeout.
var hookPatience = 4 * time.Second

// Tool results are part of the hook's input and can be large.
const maxHookInput = 32 * 1024 * 1024

// HookClient is the hook: it reads the CLI's event, asks Relay and prints the answer. It always
// exits 0, and prints nothing when anything at all goes wrong.
func HookClient(args []string, input io.Reader, output io.Writer) int {
	if len(args) != 2 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookPatience)
	defer cancel()
	// Reading standard input cannot be interrupted, so it is left behind if time runs out.
	reply := make(chan []byte, 1)
	go func() { reply <- ask(ctx, args[0], args[1], input) }()
	select {
	case raw := <-reply:
		if raw != nil {
			_, _ = output.Write(append(raw, '\n'))
		}
	case <-ctx.Done():
	}
	return 0
}

func ask(ctx context.Context, socket, capability string, input io.Reader) []byte {
	data, err := io.ReadAll(io.LimitReader(input, maxHookInput))
	var e event
	if err != nil || json.Unmarshal(data, &e) != nil || e.Name == "" {
		return nil
	}
	body, _ := json.Marshal(e)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://relay/steer", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	request.Header.Set("Authorization", "Bearer "+capability)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024))
	if err != nil || response.StatusCode != http.StatusOK || !json.Valid(reply) {
		return nil
	}
	return reply
}

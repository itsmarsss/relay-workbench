// Command relay-desktop owns the window and an optional bundled Relay server.
// A compatible server already listening on loopback belongs to its caller.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type app struct {
	window, backend, web, data string
	port                       int
	smoke                      bool
}

func bundle(executable string) app {
	macOS := filepath.Dir(executable)
	resources := filepath.Join(filepath.Dir(macOS), "Resources")
	return app{window: filepath.Join(macOS, "RelayWindow"), backend: filepath.Join(resources, "relay-go"), web: filepath.Join(resources, "web"), port: 4310}
}

func dataDirectory() (string, error) {
	if value := os.Getenv("RELAY_DATA_DIR"); value != "" {
		return filepath.Abs(value)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("Relay could not find your application support directory. Set RELAY_DATA_DIR to a writable folder")
	}
	return filepath.Join(config, "Relay"), nil
}

// Finder may launch the app with only the operating system's utilities on
// PATH. Keep explicit paths first without executing a user's shell startup files.
func cliPath(inherited, home string) string {
	candidates := filepath.SplitList(inherited)
	if filepath.IsAbs(home) {
		for _, dir := range []string{".local/bin", "bin", ".bun/bin", ".cargo/bin", ".volta/bin", ".npm-global/bin"} {
			candidates = append(candidates, filepath.Join(home, dir))
		}
	}
	candidates = append(candidates, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	seen := map[string]bool{}
	paths := []string{}
	for _, dir := range candidates {
		if filepath.IsAbs(dir) && !seen[dir] {
			paths = append(paths, dir)
			seen[dir] = true
		}
	}
	return strings.Join(paths, string(os.PathListSeparator))
}

var localClient = &http.Client{
	Timeout:       800 * time.Millisecond,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Only a refused connection is an invitation to start a server. Never open a
// web view on an unrelated service or follow its redirects.
func healthy(ctx context.Context, origin string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/health", nil)
	if err != nil {
		return false, err
	}
	res, err := localClient.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var status struct {
		OK      bool
		Version string
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(raw) > 4096 || res.StatusCode != 200 || json.Unmarshal(raw, &status) != nil || !status.OK || status.Version != "experimental-go" {
		return false, errors.New("the local port is in use by another service or an incompatible Relay version")
	}
	return true, nil
}

type child struct {
	process *os.Process
	done    chan struct{}
	err     error // published by closing done
}

func start(cmd *exec.Cmd) (*child, error) {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &child{process: cmd.Process, done: make(chan struct{})}
	go func() { c.err = cmd.Wait(); close(c.done) }()
	return c, nil
}

func (c *child) stop(grace time.Duration) {
	select {
	case <-c.done:
		return
	default:
	}
	_ = c.process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-c.done:
	case <-timer.C:
		_ = c.process.Kill()
		<-c.done
	}
}

func (a app) launch(ctx context.Context) error {
	origin := "http://127.0.0.1:" + strconv.Itoa(a.port)
	var backendDone <-chan struct{}
	ready := false
	if !a.smoke {
		active, err := healthy(ctx, origin)
		if err != nil {
			return fmt.Errorf("Relay could not connect on port %d. Check that only Relay is using that port, then try again. %w", a.port, err)
		}
		ready = active
	}
	if !ready {
		if a.data == "" {
			dir, err := dataDirectory()
			if err != nil {
				return err
			}
			a.data = dir
		}
		home, _ := os.UserHomeDir()
		cmd := exec.Command(a.backend, "--data-dir", a.data, "--web-dir", a.web, "--port", strconv.Itoa(a.port))
		cmd.Env = append(os.Environ(), "PATH="+cliPath(os.Getenv("PATH"), home))
		server, err := start(cmd)
		if err != nil {
			return errors.New("Relay could not launch the bundled server. Reinstall the application and try again")
		}
		defer server.stop(20 * time.Second)
		backendDone = server.done
		deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for !ready {
			select {
			case <-deadline.Done():
				return errors.New("Relay did not start in time. Check that its data directory is writable and try again")
			case <-server.done:
				// Another launch can have won the bind between our probe and start.
				if !a.smoke {
					if active, _ := healthy(ctx, origin); active {
						backendDone = nil
						ready = true
						continue
					}
				}
				return errors.New("Relay could not open its local workspace. Check that the data folder is writable and no other instance is using it")
			case <-tick.C:
				ready, _ = healthy(deadline, origin)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	args := []string{origin}
	if a.smoke {
		args = []string{"--smoke-test", origin}
	}
	window, err := start(exec.Command(a.window, args...))
	if err != nil {
		return errors.New("Relay could not open its window. Reinstall the desktop application")
	}
	defer window.stop(3 * time.Second)
	select {
	case <-window.done:
		if window.err != nil {
			return fmt.Errorf("the Relay window closed unexpectedly: %w", window.err)
		}
		return nil
	case <-backendDone:
		return errors.New("Relay's local server stopped unexpectedly. Reopen the application to reconnect")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a app) smokeTest(ctx context.Context) error {
	// Neither the configured data directory nor a running server participates.
	dir, err := os.MkdirTemp("", "relay-desktop-smoke-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	a.smoke, a.port, a.data = true, listener.Addr().(*net.TCPAddr).Port, dir
	if err = listener.Close(); err != nil {
		return err
	}
	testCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return a.launch(testCtx)
}

func main() {
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	a := bundle(executable)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	switch {
	case len(os.Args) == 2 && os.Args[1] == "--smoke-test":
		err = a.smokeTest(ctx)
	case len(os.Args) == 1:
		err = a.launch(ctx)
	default:
		err = errors.New("usage: relay-desktop [--smoke-test]")
	}
	interrupted := ctx.Err() != nil
	stop()
	if err != nil && !interrupted {
		fmt.Fprintln(os.Stderr, err)
		if len(os.Args) == 1 {
			_ = exec.Command(a.window, "--error", err.Error()).Run()
		}
		os.Exit(1)
	}
}

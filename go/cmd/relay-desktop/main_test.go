package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const healthResponse = `{"ok":true,"version":"experimental-go","running":0}`

// The test executable plays both packaged children. Nothing touches a live
// state directory, a provider, the user's window server or the default port.
func TestMain(m *testing.M) {
	dir := os.Getenv("RELAY_DESKTOP_TEST_LOG")
	if dir == "" {
		os.Exit(m.Run())
	}
	mark := func(name, value string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			panic(err)
		}
	}
	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGTERM)
	args := os.Args[1:]
	if len(args) == 6 && args[0] == "--data-dir" && args[2] == "--web-dir" && args[4] == "--port" {
		mark("backend", args[1])
		mark("path", os.Getenv("PATH"))
		listener, err := net.Listen("tcp4", "127.0.0.1:"+args[5])
		if err != nil {
			panic(err)
		}
		server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/health" {
				w.WriteHeader(404)
				return
			}
			fmt.Fprint(w, healthResponse)
		})}
		go server.Serve(listener)
		<-done
		server.Close()
		mark("stopped", "yes")
		return
	}
	mark("window", strings.Join(args, " "))
	if os.Getenv("RELAY_DESKTOP_TEST_WAIT") == "1" {
		<-done
		mark("window-stopped", "yes")
	}
}

func desktopFixture(t *testing.T) (app, func(string) string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("RELAY_DESKTOP_TEST_LOG", dir)
	t.Setenv("RELAY_DESKTOP_TEST_WAIT", "")
	t.Setenv("RELAY_DATA_DIR", filepath.Join(t.TempDir(), "not created"))
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	return app{backend: binary, window: binary, web: t.TempDir()}, func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
}

func TestDesktopIsolatedSmokeAndCleanup(t *testing.T) {
	a, read := desktopFixture(t)
	if err := a.smokeTest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(read("window"), "--smoke-test http://127.0.0.1:") || read("stopped") != "yes" {
		t.Fatal("missing smoke window or clean stop")
	}
	dir := read("backend")
	if dir == "" || dir == os.Getenv("RELAY_DATA_DIR") {
		t.Fatal("smoke run shared a state directory")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temporary state retained")
	}
	for _, bin := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(os.Getenv("HOME"), ".local/bin")} {
		if !strings.Contains(read("path"), bin) {
			t.Fatalf("missing CLI directory %s", bin)
		}
	}
}

func TestDesktopReusesOnlyRelay(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		ok             bool
	}{
		{"relay", healthResponse, true}, {"unrelated", `{"ok":true}`, false}, {"offline", `{"ok":false,"version":"experimental-go"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, read := desktopFixture(t)
			external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.response) }))
			defer external.Close()
			a.port = external.Listener.Addr().(*net.TCPAddr).Port
			err := a.launch(context.Background())
			if (err == nil) != tc.ok || read("backend") != "" || read("stopped") != "" {
				t.Fatalf("unexpected launch: %v", err)
			}
			if tc.ok && read("window") != external.URL || !tc.ok && read("window") != "" {
				t.Fatal("incorrect external service selection")
			}
			if ok, _ := healthy(context.Background(), external.URL); ok != tc.ok {
				t.Fatal("external service interrupted")
			}
		})
	}
}

func TestDesktopStopsOwnedChildrenOnCancellation(t *testing.T) {
	a, read := desktopFixture(t)
	t.Setenv("RELAY_DESKTOP_TEST_WAIT", "1")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a.port = listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- a.launch(ctx) }()
	for read("window") == "" && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if read("stopped") != "yes" || read("window-stopped") != "yes" || read("backend") != os.Getenv("RELAY_DATA_DIR") {
		t.Fatal("wrong data directory or owned children were left running")
	}
}

func TestDesktopLocations(t *testing.T) {
	a := bundle("/Applications/Relay.app/Contents/MacOS/relay-desktop")
	if a.window != "/Applications/Relay.app/Contents/MacOS/RelayWindow" || a.web != "/Applications/Relay.app/Contents/Resources/web" || a.backend != "/Applications/Relay.app/Contents/Resources/relay-go" || a.port != 4310 {
		t.Fatalf("unexpected app bundle: %+v", a)
	}
	t.Setenv("RELAY_DATA_DIR", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := dataDirectory(); err != nil || dir != filepath.Join(config, "Relay") {
		t.Fatalf("default state location: %s %v", dir, err)
	}
}

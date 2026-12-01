//go:build darwin || linux

package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// lockedBuffer collects a child's output while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestSignalNames(t *testing.T) {
	if signalName(syscall.SIGTERM) != "SIGTERM" || signalName(os.Interrupt) != "SIGINT" {
		t.Fatal("shutdown signals are not named the way an operator sends them")
	}
}

// Relay says why it is stopping instead of exiting silently.
func TestBuiltBinaryLogsTheShutdownSignal(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts the server")
	}
	binary := filepath.Join(t.TempDir(), "relay-go")
	builder := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, ".")
	if output, err := builder.CombinedOutput(); err != nil {
		t.Fatalf("build: %s: %v", output, err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	output := &lockedBuffer{}
	server := exec.Command(binary, "--data-dir", filepath.Join(t.TempDir(), "state"), "--web-dir", t.TempDir(), "--port", fmt.Sprint(port))
	server.Stdout, server.Stderr = output, output
	server.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(output.String(), "Relay preview at") {
		if time.Now().After(deadline) {
			_ = server.Process.Kill()
			t.Fatalf("server did not start: %s", output.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err = server.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err = server.Wait(); err != nil {
		t.Fatalf("server did not stop cleanly: %v: %s", err, output.String())
	}
	if !strings.Contains(output.String(), "Received SIGTERM, shutting down") || !strings.Contains(output.String(), "Shutdown complete") {
		t.Fatalf("shutdown was silent: %s", output.String())
	}
}

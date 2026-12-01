package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A setup program that cannot be found is named, with what to do about it.
func TestSetupFailureNamesAMissingCommand(t *testing.T) {
	err := setupFailure("world", "/nix/store/gone-nodejs/bin/node", 127)
	if !strings.Contains(err.Error(), "/nix/store/gone-nodejs/bin/node") || !strings.Contains(err.Error(), "command not found") {
		t.Fatal(err)
	}
	if err := setupFailure("world", "node", 2); err.Error() != "setup for world exited 2" {
		t.Fatal(err)
	}
}

// A task created before a toolchain update still runs its setup program from PATH.
func TestMovedSetupCommandRunsFromPath(t *testing.T) {
	bin := t.TempDir()
	program := filepath.Join(bin, "relay-moved-tool")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, found := movedCommand("/nix/store/gone-tool/bin/relay-moved-tool"); !found || got != program {
		t.Fatalf("moved command resolved to %q, %v", got, found)
	}
	if got, found := movedCommand(program); !found || got != program {
		t.Fatalf("existing command changed to %q, %v", got, found)
	}
	if got, found := movedCommand("/nix/store/gone-tool/bin/relay-missing-tool"); found || got != "/nix/store/gone-tool/bin/relay-missing-tool" {
		t.Fatalf("missing command resolved to %q, %v", got, found)
	}
	if got, found := movedCommand("relay-missing-tool"); !found || got != "relay-missing-tool" {
		t.Fatalf("bare name changed to %q, %v", got, found)
	}
}

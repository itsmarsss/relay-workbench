package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A setup program that cannot be found is named, with what to do about it.
func TestSetupFailureNamesAMissingCommand(t *testing.T) {
	err := setupFailure("world", "/nix/store/gone-nodejs/bin/node", nil, 127, "")
	if !strings.Contains(err.Error(), "/nix/store/gone-nodejs/bin/node") || !strings.Contains(err.Error(), "command not found") {
		t.Fatal(err)
	}
	if err := setupFailure("world", "node", []string{"install.js"}, 2, ""); err.Error() != "Setup for world failed: `node install.js` exited 2" {
		t.Fatal(err)
	}
}

// A failed setup names the repository and command, and keeps the end of its output for the card.
func TestSetupFailureKeepsTheEndOfItsOutput(t *testing.T) {
	lines := []string{}
	for i := 1; i <= 30; i++ {
		lines = append(lines, "line "+strings.Repeat("x", i%3))
	}
	lines = append(lines, "npm ERR! code E401", "", "")
	output := lastLines(strings.Join(lines, "\n"), 20, 4000)
	if kept := strings.Split(output, "\n"); len(kept) != 20 || kept[19] != "npm ERR! code E401" {
		t.Fatalf("kept %q", output)
	}
	failure := setupFailure("widget", "npm", []string{"ci"}, 1, output).(*setupError)
	if failure.details["repository"] != "widget" || failure.details["command"] != "npm ci" || failure.details["output"] != output || !strings.Contains(failure.Error(), "widget") {
		t.Fatalf("setup failure lost its details: %#v", failure.details)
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

package verification

import (
	"errors"
	"testing"
)

// A configured command that was not run names itself and the closest passing command, so a person
// can decide; the gate itself still refuses.
func TestMissingConfiguredCommandNamesTheClosestCommandRun(t *testing.T) {
	c := copyCase(base())
	obj(obj(c.Entries[0])["repository"])["verificationMode"] = "commands"
	obj(obj(c.Entries[0])["repository"])["checks"] = []any{map[string]any{"command": "test", "args": []any{"unit", "--all"}}}
	err := Validate(c.Handoff, c.Entries, c.ToolEvidence, c.Context)
	var failure *ValidationError
	if !errors.As(err, &failure) || failure.Message != "Configured commands remain mandatory in mixed verification workspaces" {
		t.Fatalf("missing configured command passed: %v", err)
	}
	if CommandLine(failure.Missing) != "test unit --all" || CommandLine(failure.Closest) != "test unit" || failure.RepositoryID != "repo" {
		t.Fatalf("details: %#v %#v", failure.Missing, failure.Closest)
	}
	// A different program is never offered as equivalent.
	obj(obj(c.Entries[0])["repository"])["checks"] = []any{map[string]any{"command": "make", "args": []any{"unit"}}}
	if err = Validate(c.Handoff, c.Entries, c.ToolEvidence, c.Context); !errors.As(err, &failure) || failure.Closest != nil {
		t.Fatalf("another program offered: %#v", failure)
	}
}

func TestClosestCheckPrefersTheSameProgramAndArguments(t *testing.T) {
	checks := []any{
		map[string]any{"repositoryId": "r", "command": "python3", "args": []any{"-c", "print(1)"}, "code": float64(0)},
		map[string]any{"repositoryId": "r", "command": "/usr/bin/python3", "args": []any{"-B", "test_calc.py"}, "code": float64(0)},
		map[string]any{"repositoryId": "r", "command": "python3", "args": []any{"test_calc.py"}, "code": float64(1)},
		map[string]any{"repositoryId": "other", "command": "python3", "args": []any{"test_calc.py"}, "code": float64(0)},
	}
	closest := closestCheck(map[string]any{"command": "python3", "args": []any{"test_calc.py"}}, "r", checks)
	if CommandLine(closest) != "/usr/bin/python3 -B test_calc.py" {
		t.Fatalf("closest: %#v", closest)
	}
	if line := CommandLine(map[string]any{"command": "sh", "args": []any{"-c", "echo it's"}}); line != `sh -c 'echo it'\''s'` {
		t.Fatalf("quoting: %s", line)
	}
}

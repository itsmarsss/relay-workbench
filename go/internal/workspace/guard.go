package workspace

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

var ErrReadOnlyChanged = errors.New("read-only stage modified a workspace")
var ErrOtherWorkspaceChanged = errors.New("stage modified a different repository")
var ErrInspectionIncomplete = errors.New("workspace inspection was incomplete")
var ErrFingerprintChanged = errors.New("workspace changed before the operation started")

type GuardMode string

const (
	ReadOnly GuardMode = "read-only"
	WriteOne GuardMode = "write-one"
)

type Admission interface {
	Check(context.Context, []string) error
}
type Inspector interface {
	Snapshot(context.Context, []Workspace) (FingerprintSnapshot, error)
}
type GuardResult struct{ Before, After FingerprintSnapshot }

func nilDependency(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func validSnapshot(snapshot FingerprintSnapshot, entries []Workspace) bool {
	if snapshot.Combined == "" || len(snapshot.Repositories) != len(entries) {
		return false
	}
	for _, entry := range entries {
		if snapshot.Repositories[entry.RepositoryID] == "" {
			return false
		}
	}
	return true
}

// readOnlyChanged names the first paths a read-only stage changed, so a person can see whether
// it was the work or a stray file (an unignored cache, a log) that stopped it.
func readOnlyChanged(before, after FingerprintSnapshot) error {
	names, more := ChangedPaths(before, after, 8)
	if len(names) == 0 {
		return ErrReadOnlyChanged
	}
	list := strings.Join(names, ", ")
	if more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Errorf("%w: changed %s. If these are build or cache files, add them to the repository's build and cache patterns", ErrReadOnlyChanged, list)
}

// GuardedRun verifies before and after an operation under the same lease. It
// detects unauthorized writes; it does not sandbox processes or authorize them.
// Cross-process workspace ownership must be provided by the future scheduler.
func GuardedRun(ctx context.Context, lease *Lease, owner string, entries []Workspace, mode GuardMode, activeID string, admission Admission, inspector Inspector, run func(context.Context) error) (GuardResult, error) {
	return GuardedRunExpected(ctx, lease, owner, entries, mode, activeID, admission, inspector, "", run)
}

// GuardedRunExpected verifies an already reviewed snapshot before allowing
// any side effect. An empty expected fingerprint skips this additional gate.
func GuardedRunExpected(ctx context.Context, lease *Lease, owner string, entries []Workspace, mode GuardMode, activeID string, admission Admission, inspector Inspector, expected string, run func(context.Context) error) (GuardResult, error) {
	if nilDependency(ctx) || nilDependency(admission) || nilDependency(inspector) || run == nil || owner == "" || len(entries) == 0 {
		return GuardResult{}, errors.New("incomplete guarded run")
	}
	if mode != ReadOnly && mode != WriteOne {
		return GuardResult{}, errors.New("invalid guard mode")
	}
	ids := map[string]bool{}
	roots := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.RepositoryID == "" || entry.Root == "" || ids[entry.RepositoryID] {
			return GuardResult{}, errors.New("invalid guarded workspaces")
		}
		ids[entry.RepositoryID] = true
		roots = append(roots, entry.Root)
	}
	if mode == WriteOne && !ids[activeID] {
		return GuardResult{}, errors.New("active repository is not selected")
	}
	result := GuardResult{}
	err := lease.Protect(owner, roots, func(revalidate func() error) error {
		if err := admission.Check(ctx, roots); err != nil {
			return err
		}
		before, err := inspector.Snapshot(ctx, entries)
		if err != nil {
			return err
		}
		if !validSnapshot(before, entries) {
			return ErrInspectionIncomplete
		}
		result.Before = before
		if expected != "" && before.Combined != expected {
			return ErrFingerprintChanged
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = admission.Check(ctx, roots); err != nil {
			return err
		}
		runErr := run(ctx)
		// A cancelled run is never considered successful; preserve its work and
		// require a fresh inspection before any later progression.
		if err = ctx.Err(); err != nil {
			return errors.Join(runErr, err)
		}
		after, err := inspector.Snapshot(ctx, entries)
		if err != nil {
			return errors.Join(runErr, err)
		}
		if !validSnapshot(after, entries) {
			return errors.Join(runErr, ErrInspectionIncomplete)
		}
		result.After = after
		if err = revalidate(); err != nil {
			return errors.Join(runErr, err)
		}
		if mode == ReadOnly && before.Combined != after.Combined {
			return errors.Join(runErr, readOnlyChanged(before, after))
		}
		if mode == WriteOne {
			for _, entry := range entries {
				if entry.RepositoryID != activeID && before.Repositories[entry.RepositoryID] != after.Repositories[entry.RepositoryID] {
					return errors.Join(runErr, fmt.Errorf("%w: %s", ErrOtherWorkspaceChanged, entry.RepositoryID))
				}
			}
		}
		return runErr
	})
	return result, err
}

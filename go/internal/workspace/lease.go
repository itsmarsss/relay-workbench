package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

var ErrWorkspaceBusy = errors.New("workspace is already reserved")
var ErrInvalidLease = errors.New("workspace lease is no longer valid")

// HeldError is a reservation someone else holds: Owner is the task holding it (when known) and PID
// the process, which is not this one when the lock was found on disk.
type HeldError struct {
	Owner string
	PID   int
}

func (e *HeldError) Error() string {
	if e.PID != 0 && e.PID != os.Getpid() {
		return fmt.Sprintf("workspace is already reserved by another Relay process (pid %d)", e.PID)
	}
	return ErrWorkspaceBusy.Error()
}
func (e *HeldError) Is(target error) bool { return target == ErrWorkspaceBusy }

type Registry struct {
	mu     sync.Mutex
	owners map[string]string
	// holders names the owner of each token, so a refused caller can say who holds the root.
	holders map[string]string
	durable bool
}
type Lease struct {
	mu           sync.RWMutex
	registry     *Registry
	token, owner string
	roots        []string
	identities   []os.FileInfo
	released     bool
	locks        []*os.File
}

func NewRegistry() *Registry { return &Registry{owners: map[string]string{}} }

// NewWriterRegistry also holds an OS lock file inside each reserved root, so the reservation holds
// across processes too. Relay reserves shared Git directories this way, for the short operations
// that change state every linked worktree shares.
func NewWriterRegistry() *Registry { return &Registry{owners: map[string]string{}, durable: true} }

// CheckoutLockFile is where the cross-process lock for one checkout lives: in its repository's
// shared Git directory, outside the checkout (a file there would show up as a change) and outside
// the worktree's own Git directory (removing the worktree removes that).
func CheckoutLockFile(commonDir, root string) (string, error) {
	if !filepath.IsAbs(commonDir) || !filepath.IsAbs(root) {
		return "", errors.New("lock paths must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	common, err := filepath.EvalSymlinks(commonDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(resolved))
	return filepath.Join(common, "relay-checkouts", hex.EncodeToString(sum[:16])+".lock"), nil
}
func normalizeRoots(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("workspace roots are required")
	}
	roots := make([]string, 0, len(paths))
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, errors.New("workspace root must be absolute")
		}
		root, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("workspace root must be a directory")
		}
		roots = append(roots, root)
	}
	sort.Strings(roots)
	for i := range roots {
		for j := 0; j < i; j++ {
			overlap, err := overlaps(roots[i], roots[j])
			if err != nil {
				return nil, err
			}
			if overlap {
				return nil, errors.New("workspace roots overlap")
			}
		}
	}
	return roots, nil
}

// Compare physical ancestors as well as paths, so case or symlink aliases do
// not allow concurrent writers on the same checkout.
func overlaps(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if os.SameFile(infoA, infoB) {
		return true, nil
	}
	ancestor := func(path string, target os.FileInfo) (bool, error) {
		for {
			parent := filepath.Dir(path)
			if parent == path {
				return false, nil
			}
			info, err := os.Stat(parent)
			if err != nil {
				return false, err
			}
			if os.SameFile(info, target) {
				return true, nil
			}
			path = parent
		}
	}
	first, err := ancestor(a, infoB)
	if err != nil || first {
		return first, err
	}
	return ancestor(b, infoA)
}

// Acquire reserves all roots atomically. Existing leases always win, even if
// the requested owner is the same task; a caller must reuse its existing lease.
func (r *Registry) Acquire(owner string, paths []string) (*Lease, error) {
	return r.acquire(owner, paths, nil)
}

// AcquireLocked reserves roots in this process and also takes the OS lock files given, for roots
// whose lock cannot live inside them (a checkout). Each file is locked exclusively and
// non-blockingly; one another process holds is reported as a HeldError.
func (r *Registry) AcquireLocked(owner string, paths, lockFiles []string) (*Lease, error) {
	if len(lockFiles) == 0 {
		return nil, errors.New("lock files are required")
	}
	for _, file := range lockFiles {
		if !filepath.IsAbs(file) {
			return nil, errors.New("lock files must be absolute")
		}
	}
	return r.acquire(owner, paths, lockFiles)
}

func (r *Registry) acquire(owner string, paths, lockFiles []string) (*Lease, error) {
	if r == nil || owner == "" {
		return nil, errors.New("workspace owner is required")
	}
	roots, err := normalizeRoots(paths)
	if err != nil {
		return nil, err
	}
	bytes := make([]byte, 32)
	if _, err = rand.Read(bytes); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(bytes)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owners == nil {
		r.owners = map[string]string{}
	}
	for _, root := range roots {
		for held := range r.owners {
			overlap, err := overlaps(root, held)
			if err != nil {
				return nil, err
			}
			if overlap {
				return nil, &HeldError{Owner: r.holders[r.owners[held]], PID: os.Getpid()}
			}
		}
	}
	identities := make([]os.FileInfo, len(roots))
	for i, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		identities[i] = info
	}
	locks := []*os.File{}
	files := lockFiles
	if files == nil && r.durable {
		for _, root := range roots {
			files = append(files, filepath.Join(root, "relay-writer.lock"))
		}
	}
	if len(files) > 0 {
		for _, file := range files {
			lock, err := lockWriter(file, owner)
			if err != nil {
				for _, file := range locks {
					file.Close()
				}
				return nil, err
			}
			locks = append(locks, lock)
		}
	}
	for _, root := range roots {
		r.owners[root] = token
	}
	if r.holders == nil {
		r.holders = map[string]string{}
	}
	r.holders[token] = owner
	return &Lease{registry: r, token: token, owner: owner, roots: roots, identities: identities, locks: locks}, nil
}

// Protect prevents release until fn completes. Revalidate must be called after
// inspection and immediately before committing a decision.
func (l *Lease) Protect(owner string, paths []string, fn func(revalidate func() error) error) error {
	if l == nil || fn == nil {
		return ErrInvalidLease
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.released || l.owner != owner {
		return ErrInvalidLease
	}
	verify := func() error {
		roots, err := normalizeRoots(paths)
		if err != nil {
			return err
		}
		if len(roots) != len(l.roots) {
			return ErrInvalidLease
		}
		matched := make([]bool, len(l.identities))
		for _, root := range roots {
			current, err := os.Stat(root)
			if err != nil {
				return err
			}
			found := false
			for i, identity := range l.identities {
				if !matched[i] && os.SameFile(current, identity) {
					matched[i] = true
					found = true
					break
				}
			}
			if !found {
				return ErrInvalidLease
			}
		}
		l.registry.mu.Lock()
		defer l.registry.mu.Unlock()
		for _, root := range l.roots {
			if l.registry.owners[root] != l.token {
				return ErrInvalidLease
			}
		}
		for _, file := range l.locks {
			if err := verifyWriter(file); err != nil {
				return err
			}
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	return fn(verify)
}

// Check reports whether the lease still holds its reservations and lock files, without
// re-resolving its roots (one may have been removed on purpose, as cleanup does).
func (l *Lease) Check() error {
	if l == nil {
		return ErrInvalidLease
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.released {
		return ErrInvalidLease
	}
	l.registry.mu.Lock()
	defer l.registry.mu.Unlock()
	for _, root := range l.roots {
		if l.registry.owners[root] != l.token {
			return ErrInvalidLease
		}
	}
	for _, file := range l.locks {
		if err := verifyWriter(file); err != nil {
			return err
		}
	}
	return nil
}

// WithHeld holds a validated lease for an operation that does not commit a decision.
func (l *Lease) WithHeld(owner string, paths []string, fn func() error) error {
	if fn == nil {
		return ErrInvalidLease
	}
	return l.Protect(owner, paths, func(_ func() error) error { return fn() })
}
func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return
	}
	l.registry.mu.Lock()
	for _, root := range l.roots {
		if l.registry.owners[root] == l.token {
			delete(l.registry.owners, root)
		}
	}
	delete(l.registry.holders, l.token)
	l.registry.mu.Unlock()
	for _, file := range l.locks {
		file.Close()
	}
	l.released = true
}

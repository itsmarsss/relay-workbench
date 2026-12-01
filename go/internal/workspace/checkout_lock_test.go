//go:build darwin || linux

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A checkout's lock file lives outside it; a second holder (here a separate registry, as another
// process would be) is refused with who holds it, and Check keeps working after the checkout is
// removed on purpose.
func TestCheckoutLocksLiveOutsideTheCheckout(t *testing.T) {
	common, root := t.TempDir(), t.TempDir()
	file, err := CheckoutLockFile(common, root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(common)
	if filepath.Dir(filepath.Dir(file)) != resolved {
		t.Fatalf("lock file %s is not in the shared directory", file)
	}
	lease, err := NewRegistry().AcquireLocked("task-one", []string{root}, []string{file})
	if err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatal("the checkout lock wrote into the checkout")
	}
	_, err = NewRegistry().AcquireLocked("task-two", []string{root}, []string{file})
	var held *HeldError
	if !errors.As(err, &held) || !errors.Is(err, ErrWorkspaceBusy) || held.Owner != "task-one" {
		t.Fatalf("second holder: %v", err)
	}
	same := NewRegistry()
	first, err := same.Acquire("task-three", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = same.Acquire("task-four", first.roots); !errors.As(err, &held) || held.Owner != "task-three" {
		t.Fatalf("in-process holder not named: %v", err)
	}
	first.Release()
	if err = os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err = lease.Check(); err != nil {
		t.Fatalf("check failed after the checkout was removed: %v", err)
	}
	lease.Release()
	if err = lease.Check(); !errors.Is(err, ErrInvalidLease) {
		t.Fatal("a released lease checked as valid")
	}
	if _, err = NewRegistry().AcquireLocked("task", []string{t.TempDir()}, nil); err == nil {
		t.Fatal("a locked reservation without lock files was accepted")
	}
}

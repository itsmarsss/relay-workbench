//go:build darwin || linux

package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestHashFileStaysInsideTheRepository(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "repo"), filepath.Join(base, "outside")
	for _, folder := range []string{filepath.Join(root, "docs"), outside} {
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		filepath.Join(root, "docs", "a.md"): "hello", filepath.Join(outside, "secret"): "private",
		filepath.Join(root, "exact"): strings.Repeat("x", 100), filepath.Join(root, "huge"): strings.Repeat("x", 101),
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"file-link": filepath.Join(outside, "secret"), "folder-link": outside, "inner-link": "docs/a.md", "dangling": "gone",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	const hello = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if hash, size, err := HashFile(root, "docs/a.md", 100); hash != hello || size != 5 || err != nil {
		t.Fatalf("%q %d %v", hash, size, err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if hash, _, err := HashFile(alias, "docs/a.md", 100); hash != hello || err != nil {
		t.Fatalf("a linked checkout was refused: %v", err)
	}
	if _, _, err := HashFile(root, "exact", 100); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]error{
		"../outside/secret": ErrUnsafePath, "docs/../../outside/secret": ErrUnsafePath, "docs/../docs/a.md": ErrUnsafePath,
		filepath.Join(outside, "secret"): ErrUnsafePath, "": ErrUnsafePath, ".": ErrUnsafePath, "docs\\a.md": ErrUnsafePath, "docs/a.md\x00": ErrUnsafePath,
		"file-link": ErrUnsafePath, "folder-link/secret": ErrUnsafePath, "inner-link": ErrUnsafePath, "dangling": ErrUnsafePath,
		"missing": fs.ErrNotExist, "gone/a.md": fs.ErrNotExist, "docs/a.md/b": fs.ErrNotExist,
		"docs": ErrNotFile, "huge": nil, "pipe": nil,
	} {
		hash, _, err := HashFile(root, name, 100)
		if err == nil || hash != "" || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%q: %q %v", name, hash, err)
		}
	}
}

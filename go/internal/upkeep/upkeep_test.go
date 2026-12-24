package upkeep

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/store"
)

func TestOlderOutputIsCompressedWithoutLoss(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Truncate(time.Second)
	content := []byte(strings.Repeat("{\"type\":\"message\"}\n", 2000))
	write := func(attempt, name string, data []byte, age time.Duration) string {
		path := filepath.Join(root, "artifacts", "task", attempt, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old := write("old", "stdout.jsonl", content, 48*time.Hour)
	kept := map[string][]byte{
		write("recent", "stdout.jsonl", content, time.Hour):        content,
		write("small", "stdout.jsonl", []byte("{}"), 48*time.Hour): []byte("{}"),
		write("old", "prompt.txt", content, 48*time.Hour):          content,
	}
	link := filepath.Join(root, "artifacts", "task", "linked", "stdout.jsonl")
	if err = os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err = os.WriteFile(outside, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(outside, now.Add(-48*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	kept[link] = content
	// A copy left by an interrupted run is replaced, never trusted.
	write("old", "stdout.jsonl.gz", []byte("partial"), 48*time.Hour)

	for range 2 {
		if err = (&Upkeep{Store: db}).Run(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = os.Lstat(old); !os.IsNotExist(err) {
		t.Fatalf("original remains: %v", err)
	}
	file, err := os.Open(old + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	r, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(r); err != nil || !bytes.Equal(data, content) {
		t.Fatalf("compressed output differs: %v", err)
	}
	info, err := file.Stat()
	if err != nil || info.Mode().Perm() != 0600 || !info.ModTime().Equal(now.Add(-48*time.Hour)) {
		t.Fatalf("compressed file: %v %v", info, err)
	}
	for path, want := range kept {
		if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("%s changed: %v", path, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(old))
	if err != nil || len(entries) != 2 {
		t.Fatalf("leftover files: %v %v", entries, err)
	}
}

func TestUnusedSpaceIsReturnedOnlyWhenIdle(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.SetMeta("large", strings.Repeat("x", 80<<20)); err != nil {
		t.Fatal(err)
	}
	if err = db.DeleteMeta("large"); err != nil {
		t.Fatal(err)
	}
	size := func() int64 {
		info, err := os.Stat(filepath.Join(root, "relay.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	before, busy := size(), true
	keeper := &Upkeep{Store: db, Busy: func() bool { return busy }}
	if err = keeper.Run(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if size() < before {
		t.Fatal("the database was rewritten while work was running")
	}
	busy = false
	if err = keeper.Run(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if after := size(); after > 1<<20 {
		t.Fatalf("%d bytes remain after returning space", after)
	}
}

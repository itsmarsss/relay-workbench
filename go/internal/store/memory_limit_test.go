package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestConcurrentMemoryLimitAndEdits(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 499; i++ {
		if err := db.SetMeta(fmt.Sprintf("memory:%d", i), "initial"); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 12)
	for i := 0; i < cap(done); i++ {
		go func(i int) { done <- db.SetMeta(fmt.Sprintf("memory:attempt%d", i), "new") }(i)
	}
	writes := 0
	for i := 0; i < cap(done); i++ {
		if err := <-done; err == nil {
			writes++
		} else if !errors.Is(err, ErrMemoryFull) {
			t.Fatal(err)
		}
	}
	if writes != 1 {
		t.Fatalf("accepted %d writes into one slot", writes)
	}
	if err = db.SetMeta("memory:0", "updated"); err != nil {
		t.Fatal(err)
	}
	if err = db.SetMeta("unrelated", "allowed"); err != nil {
		t.Fatal(err)
	}
}

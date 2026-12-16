package store

import (
	"context"
	"strings"
	"testing"
)

func TestProjectCacheAcrossRestartImportAndDeletion(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		t.Helper()
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	check := func(previous string, count int) string {
		t.Helper()
		entries, version, err := db.ProjectEntries(previous)
		if err != nil || version == "" || version == previous || entries == nil || len(entries) != count {
			t.Fatalf("project version unchanged or data missing: %v", err)
		}
		if entries, same, err := db.ProjectEntries(version); err != nil || same != version || entries != nil {
			t.Fatalf("cache miss: %v", err)
		}
		return version
	}
	before := check("", 0)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	defer db.Close()
	current := check(before, 0)
	if err := db.ImportRecords(context.Background(), strings.NewReader(`{"kind":"meta","id":"project:fixture","value":"{}"}`), nil); err != nil {
		t.Fatal(err)
	}
	imported := check(current, 1)
	if err := db.SetMeta("memory:fixture", "{}"); err != nil {
		t.Fatal(err)
	}
	if entries, same, err := db.ProjectEntries(imported); err != nil || entries != nil || same != imported {
		t.Fatalf("unrelated edit invalidated cache: %v", err)
	}
	if err := db.DeleteMeta("project:fixture"); err != nil {
		t.Fatal(err)
	}
	check(imported, 0)
}

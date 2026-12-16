package store

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestMemoryReviewCountTracksExpiryWritesAndRollback(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2030, 6, 15, 12, 0, 0, 0, time.UTC)
	check := func(at time.Time, want int) {
		t.Helper()
		got, err := db.MemoryReviewCount(at)
		if err != nil || got != want {
			t.Fatalf("review count %d, want %d: %v", got, want, err)
		}
	}
	set := func(key, value string) {
		t.Helper()
		if err := db.SetMeta(key, value); err != nil {
			t.Fatal(err)
		}
	}
	const proposed = `{"status":"proposed"}`
	const approved = `{"status":"active","approvedRevision":2,"revision":2}`
	set("memory:permanent", proposed)
	set("memory:temp", `{"status":"proposed","expiresAt":"2030-06-15T13:00:00.000000001+01:00"}`)
	set("memory:deleted", `{"status":"proposed","source":{"deleted":true}}`)
	set("memory:disabled", `{"status":"disabled","revision":2,"approvedRevision":1}`)
	set("memory:invalid", `{"status":"proposed","expiresAt":"invalid"}`)
	set("memory:stale", `{"status":"active","revision":2,"approvedRevision":1}`)
	set("Memory:case", proposed)
	set("memory-suggestion-generation", proposed)
	check(now, 3)
	check(now.Add(time.Nanosecond), 2)
	check(now, 3)
	set("memory:permanent", approved)
	check(now, 2)
	if err := db.DeleteMeta("memory:temp"); err != nil {
		t.Fatal(err)
	}
	check(now, 1)
	if err := db.UpdateMeta("memory:stale", func(_ string, _ bool) (string, error) { return approved, nil }); err != nil {
		t.Fatal(err)
	}
	check(now, 0)
	if err := db.exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if err := db.setMeta("memory:rollback", proposed); err != nil {
		t.Fatal(err)
	}
	if err := db.exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	check(now, 0)
	if err := db.Save(json.RawMessage(`{"id":"test"}`), nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Get("test")
	if _, err = db.CompareAndSwapMetadata("test", raw, raw, nil, nil, map[string]string{"memory:cas": proposed}); err != nil {
		t.Fatal(err)
	}
	check(now, 1)
	// Simulate a long stretch without an inbox subscriber. Each distinct
	// changed key must not live in the index indefinitely.
	for i := range memoryLimit + 1 {
		db.memoryChanged("memory:retired-" + strconv.Itoa(i))
	}
	if db.memoryReviews != nil {
		t.Fatal("unbounded change tracking")
	}
	check(now, 1)
}

func TestMemoryReviewCountAfterImport(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := db.MemoryReviewCount(time.Now()); err != nil || n != 0 {
		t.Fatalf("fresh store: %d %v", n, err)
	}
	record := TransferRecord{Kind: "meta", ID: "memory:imported", Value: `{"status":"proposed"}`}
	data, _ := json.Marshal(record)
	if err = db.ImportRecords(context.Background(), bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	if n, err := db.MemoryReviewCount(time.Now()); err != nil || n != 1 {
		t.Fatalf("after import: %d %v", n, err)
	}
}

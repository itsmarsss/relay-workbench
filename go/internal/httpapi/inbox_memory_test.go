package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"relay.local/relay/internal/memory"
	"relay.local/relay/internal/store"
)

// Realistic upper bound: 500 entries with 8 KB each of text and evidence,
// eight running workers and 100 suggestions awaiting a decision.
func seedInboxLibrary(t testing.TB, db *store.Store) {
	t.Helper()
	for i := range 8 {
		data, _ := json.Marshal(map[string]any{"id": strconv.Itoa(i), "status": "running", "stage": "investigate"})
		if err := db.Save(data, nil); err != nil {
			t.Fatal(err)
		}
	}
	payload := strings.Repeat("x", 8000)
	seed := make(map[string]string, 500)
	for i := range 500 {
		key := strconv.Itoa(i)
		row := memory.Record{ID: key, Revision: 1, ApprovedRevision: 1, Scope: "global", Kind: "observation", Title: "Build convention", Content: payload, Evidence: payload, UpdatedAt: time.Unix(int64(i), 0).UTC().Format(time.RFC3339Nano), Status: "active"}
		if i%5 == 0 {
			row.Status = "proposed"
			row.ApprovedRevision = 0
		}
		body, _ := json.Marshal(row)
		seed["memory:"+key] = string(body)
	}
	raw, err := db.Get("0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CompareAndSwapMetadata("0", raw, raw, nil, nil, seed); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkInboxFullLibrary(b *testing.B) {
	db, err := store.Open(filepath.Join(b.TempDir(), "state"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	seedInboxLibrary(b, db)
	app := &Server{store: db}
	refresh := func() {
		w := httptest.NewRecorder()
		app.inboxRoute(w, httptest.NewRequest("GET", "/api/inbox", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"memoryReview":100`) {
			b.Error(w.Body.String())
		}
	}
	refresh()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			refresh()
		}
	})
}

func TestInboxFullLibraryConcurrentRefresh(t *testing.T) {
	app, db := setup(t)
	seedInboxLibrary(t, db)
	var group sync.WaitGroup
	for i := range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			task := strconv.Itoa(i)
			for round := range 3 {
				// Move one suggestion between each pair of rows. Concurrent
				// reads may see either revision but never half an update.
				first, second := strconv.Itoa(i*5), strconv.Itoa(i*5+1)
				if round%2 == 1 {
					first, second = second, first
				}
				changes := map[string]string{}
				for _, key := range []string{first, second} {
					row := memory.Record{ID: key, Revision: round + 2, ApprovedRevision: round + 2, Status: "active", Scope: "global", Kind: "observation", Title: "Task", Content: "Keep context"}
					if key == second {
						row.Status = "proposed"
						row.ApprovedRevision = 0
					}
					data, _ := json.Marshal(row)
					changes["memory:"+key] = string(data)
				}
				raw, err := db.Get(task)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err = db.CompareAndSwapMetadata(task, raw, raw, nil, nil, changes); err != nil {
					t.Error(err)
					return
				}
				if _, err := db.Event(task, json.RawMessage(`{"type":"progress","summary":"Working"}`)); err != nil {
					t.Error(err)
					return
				}
				w := request(app, "GET", "/api/inbox", "127.0.0.1:4311", "", "")
				var inbox struct{ Count, MemoryReview int }
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &inbox) != nil || inbox.Count != 0 || inbox.MemoryReview != 100 {
					t.Error(w.Body.String())
					return
				}
			}
		}()
	}
	group.Wait()
}

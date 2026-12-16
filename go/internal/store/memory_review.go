package store

/*
#include <sqlite3.h>
*/
import "C"

import (
	"encoding/json"
	"strings"
	"time"
)

// The inbox refreshes on every burst of worker events. Keep only reviewable
// keys and expirations under Store.mu. No memory text is retained here.
type memoryReviewIndex struct {
	pending map[string]*time.Time
	dirty   map[string]bool
}

// A metadata write might still roll back. Reread the committed row on the
// next inbox request instead of updating the index inside a transaction.
func (s *Store) memoryChanged(key string) {
	index := s.memoryReviews
	if index != nil && strings.HasPrefix(key, "memory:") {
		index.dirty[key] = true
		// A disconnected UI may miss a long sequence of creates and deletes.
		// Rebuild on demand rather than retaining unbounded obsolete keys.
		if len(index.dirty) > memoryLimit {
			s.memoryReviews = nil
		}
	}
}

func (index *memoryReviewIndex) update(key string, data []byte) {
	delete(index.pending, key)
	var row struct {
		Status                     string
		Revision, ApprovedRevision int
		ExpiresAt                  *string
		Source                     struct{ Deleted bool }
	}
	if json.Unmarshal(data, &row) != nil || row.Source.Deleted {
		return
	}
	// As in the library, an active record lacking approval for its current
	// revision must be reviewed again before any agent can use it.
	if row.Status != "proposed" && !(row.Status == "active" && row.Revision != row.ApprovedRevision) {
		return
	}
	if row.ExpiresAt == nil {
		index.pending[key] = nil
	} else if expiry, err := time.Parse(time.RFC3339Nano, *row.ExpiresAt); err == nil {
		index.pending[key] = &expiry
	}
}

// MemoryReviewCount is advisory only. Agent prompts still select and check
// exact memory revisions separately. Time passing needs no metadata change.
func (s *Store) MemoryReviewCount(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return 0, err
	}
	index := s.memoryReviews
	if index == nil {
		index = &memoryReviewIndex{pending: map[string]*time.Time{}, dirty: map[string]bool{}}
		stmt, err := s.prepare("SELECT key,value FROM meta WHERE key GLOB 'memory:*'")
		if err != nil {
			return 0, err
		}
		defer C.sqlite3_finalize(stmt)
		for {
			code := C.sqlite3_step(stmt)
			if code == C.SQLITE_DONE {
				break
			}
			if code != C.SQLITE_ROW {
				return 0, s.err()
			}
			index.update(textColumn(stmt, 0), bytesColumn(stmt, 1))
		}
		s.memoryReviews = index
	}
	for key := range index.dirty {
		value, exists, err := s.getMeta(key)
		if err != nil {
			return 0, err
		}
		if exists {
			index.update(key, []byte(value))
		} else {
			delete(index.pending, key)
		}
		delete(index.dirty, key)
	}
	count := 0
	for _, expiry := range index.pending {
		if expiry == nil || expiry.After(now) {
			count++
		}
	}
	return count, nil
}

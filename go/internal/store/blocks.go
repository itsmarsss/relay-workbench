package store

/*
#include <sqlite3.h>
#include <stdlib.h>
static int relay_bind_blob(sqlite3_stmt *stmt, int idx, const void *value, int len) {
  return sqlite3_bind_blob(stmt, idx, value, len, SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
	"unsafe"
)

// Agent transcripts are nearly all of the database and compress well together, so a task's older
// events move from one row each into compressed blocks. Every block of a task ends before its
// first remaining row, and nothing is dropped: a reader sees the same events either way. A build
// from before blocks opens the same file, but sees only the events still kept as rows.
const eventBlocks = `
CREATE TABLE IF NOT EXISTS event_blocks (last_seq INTEGER PRIMARY KEY, first_seq INTEGER NOT NULL, task_id TEXT NOT NULL, data BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS event_blocks_task ON event_blocks(task_id, last_seq);`

const (
	// recentEvents stay as rows, so live views never open a block. LastActivity reads 200 of them.
	recentEvents   = 256
	blockEvents    = 128
	blockBytes     = 256 * 1024
	blockFormat    = 1
	reclaimMinimum = 64 * 1024 * 1024
)

type storedEvent struct {
	seq  int64
	body []byte
}

func packEvents(events []storedEvent) ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte(blockFormat)
	// zlib carries a checksum of the content.
	w := zlib.NewWriter(&out)
	head := make([]byte, 0, 2*binary.MaxVarintLen64)
	previous := int64(0)
	for _, event := range events {
		head = binary.AppendUvarint(head[:0], uint64(event.seq-previous))
		head = binary.AppendUvarint(head, uint64(len(event.body)))
		previous = event.seq
		if _, err := w.Write(head); err != nil {
			return nil, err
		}
		if _, err := w.Write(event.body); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func unpackEvents(data []byte) ([]storedEvent, error) {
	invalid := errors.New("invalid stored event block")
	if len(data) == 0 || data[0] != blockFormat {
		return nil, invalid
	}
	r, err := zlib.NewReader(bytes.NewReader(data[1:]))
	if err != nil {
		return nil, invalid
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, invalid
	}
	events, seq := []storedEvent{}, int64(0)
	for len(raw) > 0 {
		delta, n := binary.Uvarint(raw)
		if n <= 0 {
			return nil, invalid
		}
		raw = raw[n:]
		size, n := binary.Uvarint(raw)
		if n <= 0 || size > uint64(len(raw)-n) {
			return nil, invalid
		}
		seq += int64(delta)
		events = append(events, storedEvent{seq, raw[n : n+int(size)]})
		raw = raw[n+int(size):]
	}
	return events, nil
}

// visitRows steps through a prepared query with s.mu held.
func (s *Store) visitRows(query string, bind func(*C.sqlite3_stmt) error, visit func(*C.sqlite3_stmt) (bool, error)) error {
	stmt, err := s.prepare(query)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)
	if bind != nil {
		if err = bind(stmt); err != nil {
			return err
		}
	}
	for {
		code := C.sqlite3_step(stmt)
		if code == C.SQLITE_DONE {
			return nil
		}
		if code != C.SQLITE_ROW {
			return s.err()
		}
		if more, err := visit(stmt); err != nil || !more {
			return err
		}
	}
}

func (s *Store) bindInt(stmt *C.sqlite3_stmt, index int, value int64) error {
	if C.sqlite3_bind_int64(stmt, C.int(index), C.sqlite3_int64(value)) != C.SQLITE_OK {
		return s.err()
	}
	return nil
}

func (s *Store) bindBlob(stmt *C.sqlite3_stmt, index int, value []byte) error {
	if len(value) == 0 || C.relay_bind_blob(stmt, C.int(index), unsafe.Pointer(&value[0]), C.int(len(value))) != C.SQLITE_OK {
		return errors.Join(errors.New("could not store event block"), s.err())
	}
	return nil
}

// visitEvents reads a task's events past an exclusive cursor until visit returns false, requiring
// s.mu. Bodies may share a buffer: a visitor that keeps only a few should copy them.
func (s *Store) visitEvents(id string, cursor int64, backwards bool, visit func(int64, []byte) (bool, error)) error {
	more := true
	bind := func(stmt *C.sqlite3_stmt) error {
		if err := s.bind(stmt, 1, id); err != nil {
			return err
		}
		return s.bindInt(stmt, 2, cursor)
	}
	rows := func(query string) error {
		return s.visitRows(query, bind, func(stmt *C.sqlite3_stmt) (bool, error) {
			var err error
			more, err = visit(int64(C.sqlite3_column_int64(stmt, 0)), bytesColumn(stmt, 1))
			return more, err
		})
	}
	blocks := func(query string) error {
		return s.visitRows(query, bind, func(stmt *C.sqlite3_stmt) (bool, error) {
			events, err := unpackEvents(bytesColumn(stmt, 0))
			if err != nil {
				return false, err
			}
			for i := range events {
				event := events[i]
				if backwards {
					event = events[len(events)-1-i]
				}
				if backwards && event.seq >= cursor || !backwards && event.seq <= cursor {
					continue
				}
				if more, err = visit(event.seq, event.body); err != nil || !more {
					return false, err
				}
			}
			return true, nil
		})
	}
	if backwards {
		if err := rows("SELECT seq,body FROM events WHERE task_id=? AND seq<? ORDER BY seq DESC"); err != nil || !more {
			return err
		}
		return blocks("SELECT data FROM event_blocks WHERE task_id=? AND first_seq<? ORDER BY last_seq DESC")
	}
	if err := blocks("SELECT data FROM event_blocks WHERE task_id=? AND last_seq>? ORDER BY last_seq"); err != nil || !more {
		return err
	}
	return rows("SELECT seq,body FROM events WHERE task_id=? AND seq>? ORDER BY seq")
}

// CompactEvents packs older events into blocks and returns how many it moved. It takes the
// database a few milliseconds at a time and rests between blocks, so it can run beside live work
// and stop at any point.
func (s *Store) CompactEvents(ctx context.Context) (int, error) {
	pending := map[string]int{}
	s.mu.Lock()
	err := s.ready()
	if err == nil {
		// A build from before blocks can delete a task but not its blocks.
		err = s.exec("DELETE FROM event_blocks WHERE task_id NOT IN (SELECT id FROM tasks)")
	}
	if err == nil {
		err = s.visitRows("SELECT task_id,count(*) FROM events WHERE task_id IN (SELECT id FROM tasks) GROUP BY task_id", nil, func(stmt *C.sqlite3_stmt) (bool, error) {
			if spare := int(C.sqlite3_column_int(stmt, 1)) - recentEvents; spare >= blockEvents {
				pending[textColumn(stmt, 0)] = spare
			}
			return true, nil
		})
	}
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	moved := 0
	for id, spare := range pending {
		for spare >= blockEvents {
			started := time.Now()
			count, err := s.compactBlock(id)
			if err != nil {
				return moved, err
			}
			if count == 0 {
				break // The task was deleted meanwhile.
			}
			moved, spare = moved+count, spare-count
			select {
			case <-ctx.Done():
				return moved, ctx.Err()
			case <-time.After(time.Since(started)):
			}
		}
	}
	return moved, nil
}

// compactBlock packs a task's oldest event rows. The caller knows at least blockEvents may move.
func (s *Store) compactBlock(id string) (int, error) {
	events, size := []storedEvent{}, 0
	s.mu.Lock()
	err := s.ready()
	if err == nil {
		err = s.visitRows("SELECT seq,body FROM events WHERE task_id=? ORDER BY seq", func(stmt *C.sqlite3_stmt) error {
			return s.bind(stmt, 1, id)
		}, func(stmt *C.sqlite3_stmt) (bool, error) {
			event := storedEvent{int64(C.sqlite3_column_int64(stmt, 0)), bytesColumn(stmt, 1)}
			events, size = append(events, event), size+len(event.body)
			return len(events) < blockEvents && size < blockBytes, nil
		})
	}
	s.mu.Unlock()
	if err != nil || len(events) == 0 {
		return 0, err
	}
	data, err := packEvents(events)
	if err != nil {
		return 0, err
	}
	// Rows are only removed once their block is known to read back exactly.
	check, err := unpackEvents(data)
	if err != nil {
		return 0, err
	}
	same := len(check) == len(events)
	for i := 0; same && i < len(events); i++ {
		same = check[i].seq == events[i].seq && bytes.Equal(check[i].body, events[i].body)
	}
	if !same {
		return 0, errors.New("event block does not match its events")
	}
	first, last := events[0].seq, events[len(events)-1].seq
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ready(); err != nil {
		return 0, err
	}
	if err = s.exec("BEGIN IMMEDIATE"); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.exec("ROLLBACK")
		}
	}()
	done := func(*C.sqlite3_stmt) (bool, error) { return true, nil }
	if err = s.visitRows("DELETE FROM events WHERE task_id=? AND seq<=?", func(stmt *C.sqlite3_stmt) error {
		return errors.Join(s.bind(stmt, 1, id), s.bindInt(stmt, 2, last))
	}, done); err != nil {
		return 0, err
	}
	// Event rows never change, so the only other outcome is that the task was deleted.
	if int(C.sqlite3_changes(s.db)) != len(events) {
		return 0, nil
	}
	if err = s.visitRows("INSERT INTO event_blocks(last_seq,first_seq,task_id,data) VALUES (?,?,?,?)", func(stmt *C.sqlite3_stmt) error {
		return errors.Join(s.bindInt(stmt, 1, last), s.bindInt(stmt, 2, first), s.bind(stmt, 3, id), s.bindBlob(stmt, 4, data))
	}, done); err != nil {
		return 0, err
	}
	if err = s.exec("COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return len(events), nil
}

// number reads a query's single integer.
func (s *Store) number(query string) (int64, error) {
	value := int64(0)
	err := s.visitRows(query, nil, func(stmt *C.sqlite3_stmt) (bool, error) {
		value = int64(C.sqlite3_column_int64(stmt, 0))
		return true, nil
	})
	return value, err
}

// Reclaimable reports the database's bytes in use, and its unused bytes once there are enough of
// them to be worth returning to the disk.
func (s *Store) Reclaimable() (used, unused int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ready(); err != nil {
		return 0, 0, err
	}
	size, sizeErr := s.number("PRAGMA page_size")
	pages, pagesErr := s.number("PRAGMA page_count")
	free, freeErr := s.number("PRAGMA freelist_count")
	if err = errors.Join(sizeErr, pagesErr, freeErr); err != nil {
		return 0, 0, err
	}
	used, unused = (pages-free)*size, free*size
	if unused < reclaimMinimum || unused < used/3 {
		unused = 0
	}
	return used, unused, nil
}

// Reclaim rewrites the database without its unused space. Everything else waits meanwhile, a few
// seconds for a large database, and it needs about twice the bytes in use free on the disk.
func (s *Store) Reclaim() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.exec("VACUUM"); err != nil {
		return err
	}
	return s.exec("PRAGMA wal_checkpoint(TRUNCATE)")
}

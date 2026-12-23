package store

/*
#include <sqlite3.h>
*/
import "C"

// SeenPrefix keys hold when the person last looked at a task, as a fixed-width UTC timestamp
// optionally followed by a space and what they saw.
const SeenPrefix = "seen:"

const seenStampWidth = 24

// MarkSeen stores a marker per task in one transaction. A marker only moves forward, and a task
// deleted meanwhile does not get one. It returns how many moved.
func (s *Store) MarkSeen(markers map[string]string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return 0, err
	}
	if err := s.exec("BEGIN IMMEDIATE"); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.exec("ROLLBACK")
		}
	}()
	stmt, err := s.prepare(`INSERT INTO meta(key,value) SELECT '` + SeenPrefix + `'||?1, ?2 WHERE EXISTS(SELECT 1 FROM tasks WHERE id=?1)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value WHERE substr(excluded.value,1,24)>substr(meta.value,1,24)`)
	if err != nil {
		return 0, err
	}
	defer C.sqlite3_finalize(stmt)
	moved := 0
	for id, marker := range markers {
		if len(marker) < seenStampWidth {
			continue
		}
		if err = s.bind(stmt, 1, id); err == nil {
			err = s.bind(stmt, 2, marker)
		}
		if err == nil && C.sqlite3_step(stmt) != C.SQLITE_DONE {
			err = s.err()
		}
		if err != nil {
			return 0, err
		}
		moved += int(C.sqlite3_changes(s.db))
		C.sqlite3_reset(stmt)
	}
	if err = s.exec("COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return moved, nil
}

// LastActivity is when an agent run last did something other than stream output. It reads a fixed
// number of the task's newest events through their index. When none of those is activity, the oldest
// of them is returned: the run was busy at least until then.
func (s *Store) LastActivity(id, attemptID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return "", err
	}
	stmt, err := s.prepare(`SELECT coalesce(json_extract(body,'$.at'),''), json_extract(body,'$.type') IN ('activity','check_evidence') AND json_extract(body,'$.attemptId')=?2
 FROM (SELECT seq, body FROM events WHERE task_id=?1 ORDER BY seq DESC LIMIT 200) ORDER BY seq DESC`)
	if err != nil {
		return "", err
	}
	defer C.sqlite3_finalize(stmt)
	if err = s.bind(stmt, 1, id); err == nil {
		err = s.bind(stmt, 2, attemptID)
	}
	if err != nil {
		return "", err
	}
	oldest, rows := "", 0
	for {
		code := C.sqlite3_step(stmt)
		if code == C.SQLITE_DONE {
			break
		}
		if code != C.SQLITE_ROW {
			return "", s.err()
		}
		rows++
		oldest = textColumn(stmt, 0)
		if C.sqlite3_column_int(stmt, 1) == 1 {
			return oldest, nil
		}
	}
	if rows < 200 {
		return "", nil
	}
	return oldest, nil
}

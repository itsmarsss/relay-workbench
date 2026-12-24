package store

/*
#include <sqlite3.h>
*/
import "C"
import (
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// An agent can print many lines a second, and every open page reads again after a notice.
const eventNoticeInterval = time.Second

func (s *Store) notify() {
	s.notifiedAt = time.Now()
	if s.notifyLater != nil {
		s.notifyLater.Stop()
		s.notifyLater = nil
	}
	for ch := range s.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// notifyEvent wakes subscribers for a new event alone. The first is immediate and those close
// behind share one notice, while a change to a task always goes out at once.
func (s *Store) notifyEvent() {
	wait := eventNoticeInterval - time.Since(s.notifiedAt)
	if wait <= 0 {
		s.notify()
		return
	}
	if s.notifyLater != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A notice sent meanwhile already covered this event.
		if s.notifyLater == timer {
			s.notify()
		}
	})
	s.notifyLater = timer
}

// NotifyChange wakes subscribers after non-task state changes.
func (s *Store) NotifyChange() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		s.notify()
	}
}
func (s *Store) Event(id string, raw json.RawMessage) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, errors.New("invalid event")
	}
	if _, exists := object["taskId"]; !exists {
		object["taskId"], _ = json.Marshal(id)
	}
	if _, exists := object["at"]; !exists {
		object["at"], _ = json.Marshal(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	body, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ready(); err != nil {
		return nil, err
	}
	stmt, err := s.prepare("INSERT INTO events(task_id,body) VALUES (?,?)")
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err = s.bind(stmt, 1, id); err != nil {
		return nil, err
	}
	if err = s.bind(stmt, 2, string(body)); err != nil {
		return nil, err
	}
	if C.sqlite3_step(stmt) != C.SQLITE_DONE {
		return nil, s.err()
	}
	object["seq"] = json.RawMessage(strconv.FormatInt(int64(C.sqlite3_last_insert_rowid(s.db)), 10))
	result, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	s.notifyEvent()
	return result, nil
}
func (s *Store) DeleteTask(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = s.exec("ROLLBACK")
		}
	}()
	for _, query := range []string{
		"DELETE FROM events WHERE task_id=?",
		"DELETE FROM event_blocks WHERE task_id=?",
		"DELETE FROM tasks WHERE id=?",
		`DELETE FROM meta WHERE key IN ('notebook:task:'||?1, 'agentmail:task:'||?1, 'terminal:'||?1, 'brief:'||?1, 'skill-task:'||?1, '` + SeenPrefix + `'||?1)
 OR instr(key,'task-agent:'||?1||':')=1`,
	} {
		stmt, err := s.prepare(query)
		if err != nil {
			return err
		}
		if err = s.bind(stmt, 1, id); err == nil && C.sqlite3_step(stmt) != C.SQLITE_DONE {
			err = s.err()
		}
		C.sqlite3_finalize(stmt)
		if err != nil {
			return err
		}
	}
	if err := s.exec("COMMIT"); err != nil {
		return err
	}
	committed = true
	delete(s.activity, id)
	s.notify()
	return nil
}

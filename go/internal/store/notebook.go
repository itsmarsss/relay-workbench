package store

/*
#include <sqlite3.h>
*/
import "C"

import (
	"os"
	"strings"
)

// SaveNotebook checks the owner's continued existence and current project
// archive state under the same lock as the page compare-and-swap.
func (s *Store) SaveNotebook(key string, expected MetaSnapshot, next string, project *MetaEntry, taskID string) error {
	if !strings.HasPrefix(key, "notebook:") {
		return ErrMetadataChanged
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.checkOwners(project, []string{taskID}); err != nil {
		return err
	}
	value, exists, err := s.getMeta(key)
	if err != nil {
		return err
	}
	if value != expected.Value || exists != expected.Exists {
		return ErrMetadataChanged
	}
	if err = s.setMeta(key, next); err != nil {
		return err
	}
	s.notify()
	return nil
}

// Call with the store locked. Project membership and both ends of a handoff
// must still exist when the inbox is updated.
func (s *Store) checkOwners(project *MetaEntry, tasks []string) error {
	if project != nil {
		value, exists, err := s.getMeta(project.Key)
		if err != nil {
			return err
		}
		if !exists || value != project.Value {
			return ErrMetadataChanged
		}
	}
	for _, taskID := range tasks {
		if taskID == "" {
			continue
		}
		stmt, err := s.prepare("SELECT 1 FROM tasks WHERE id=?")
		if err != nil {
			return err
		}
		defer C.sqlite3_finalize(stmt)
		if err = s.bind(stmt, 1, taskID); err != nil {
			return err
		}
		switch C.sqlite3_step(stmt) {
		case C.SQLITE_DONE:
			return os.ErrNotExist
		case C.SQLITE_ROW:
		default:
			return s.err()
		}
	}

	return nil
}

func (s *Store) UpdateAgentMail(address string, project *MetaEntry, tasks []string, appendMessage func(string, bool) (string, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.checkOwners(project, tasks); err != nil {
		return err
	}
	key := "agentmail:" + address
	old, exists, err := s.getMeta(key)
	if err != nil {
		return err
	}
	next, err := appendMessage(old, exists)
	if err != nil {
		return err
	}
	if err = s.setMeta(key, next); err != nil {
		return err
	}
	s.notify()
	return nil
}

package store

/*
#include <sqlite3.h>
*/
import "C"

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
)

const ProjectLimit = 500
const ProjectBytes = 24 * 1024 * 1024

// ProjectEntries returns nil rows for an unchanged snapshot. A fresh random
// version per snapshot prevents cache hits across restarts or state directories.
func (s *Store) ProjectEntries(previous string) ([]MetaEntry, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return nil, "", err
	}
	if s.projectsVersion == "" {
		var version [16]byte
		if _, err := rand.Read(version[:]); err != nil {
			return nil, "", err
		}
		s.projectsVersion = hex.EncodeToString(version[:])
	}
	if previous == s.projectsVersion {
		return nil, previous, nil
	}
	rows, err := s.queryMeta("SELECT key,value FROM meta WHERE key GLOB ? ORDER BY key", "project:*")
	return rows, s.projectsVersion, err
}

// ProjectCandidates avoids decoding unrelated projects on every agent turn.
// Both writes and imports serialize UUIDs literally. A mention in notes can
// also match here, so the caller must check membership after decoding.
func (s *Store) ProjectCandidates(taskID string) ([]MetaEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return nil, err
	}
	return s.queryMeta("SELECT key,value FROM meta WHERE key GLOB 'project:*' AND instr(value,?)>0 ORDER BY key", taskID)
}

// Keep the complete collection below the local client's response limit.
// Run this check under the write lock, including draft creation transactions.
func (s *Store) checkProjectSize(key string, size int) error {
	stmt, err := s.prepare("SELECT count(*), coalesce(sum(length(CAST(value AS BLOB))),0) FROM meta WHERE key GLOB 'project:*' AND key<>?")
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)
	if err = s.bind(stmt, 1, key); err != nil {
		return err
	}
	if C.sqlite3_step(stmt) != C.SQLITE_ROW {
		return s.err()
	}
	if C.sqlite3_column_int(stmt, 0) >= ProjectLimit || int64(C.sqlite3_column_int64(stmt, 1))+int64(size) > ProjectBytes {
		return errors.New("project storage limit reached (500 projects or 24 MiB)")
	}
	return nil
}

var ErrMissingProjectTask = errors.New("one of the selected tasks no longer exists")

// SaveProject checks new assignments under the same lock as DeleteTask.
// Unchanged historical links may remain until the person removes them.
func (s *Store) SaveProject(key string, expected MetaSnapshot, value string, checkTasks []string) error {
	if !strings.HasPrefix(key, "project:") {
		return errors.New("invalid project key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	prior, exists, err := s.getMeta(key)
	if err != nil {
		return err
	}
	if exists != expected.Exists || prior != expected.Value {
		return ErrMetadataChanged
	}
	if len(checkTasks) > 0 {
		stmt, err := s.prepare("SELECT 1 FROM tasks WHERE id=?")
		if err != nil {
			return err
		}
		defer C.sqlite3_finalize(stmt)
		for _, id := range checkTasks {
			if err = s.bind(stmt, 1, id); err != nil {
				return err
			}
			code := C.sqlite3_step(stmt)
			if code == C.SQLITE_DONE {
				return ErrMissingProjectTask
			}
			if code != C.SQLITE_ROW || C.sqlite3_reset(stmt) != C.SQLITE_OK {
				return s.err()
			}
		}
	}
	if err := s.setMeta(key, value); err != nil {
		return err
	}
	s.notify()
	return nil
}

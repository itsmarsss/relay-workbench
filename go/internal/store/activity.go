package store

import (
	"bytes"
	"encoding/json"
	"slices"
)

const (
	activityRows  = 200
	activityTasks = 8
)

// activityLog is a task's recent activity up to an event, so the next read only covers what
// happened since. Reading a long run again for every line it prints would grow with its history.
type activityLog struct {
	last      int64
	signature string
	rows      []json.RawMessage
}

// activitySignature identifies what an event says apart from when. Other events return "".
func activitySignature(body []byte) string {
	if !bytes.Contains(body, []byte(`"activity"`)) && !bytes.Contains(body, []byte(`"check_evidence"`)) {
		return ""
	}
	var event struct {
		Type                                                    string
		AttemptID, Kind, Summary, Details, RepositoryID, Checks json.RawMessage
	}
	if json.Unmarshal(body, &event) != nil || event.Type != "activity" && event.Type != "check_evidence" {
		return ""
	}
	signature := []byte(event.Type)
	for _, field := range []json.RawMessage{event.AttemptID, event.Kind, event.Summary, event.Details, event.RepositoryID, event.Checks} {
		if field == nil {
			field = json.RawMessage("null")
		}
		signature = append(append(signature, 0), field...)
	}
	return string(signature)
}

// RecentActivity reads meaningful evidence without allowing transcript volume
// to hide the last operation. Results are chronological and bounded. Of repeats
// in a row only the first is kept, so a heartbeat does not move the clock.
func (s *Store) RecentActivity(id string) ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.verifyOwnership(); err != nil {
		return nil, err
	}
	log := s.activity[id]
	var err error
	if log == nil {
		log, err = s.readActivity(id)
	} else {
		err = s.visitEvents(id, log.last, false, func(seq int64, body []byte) (bool, error) {
			log.last = seq
			if signature := activitySignature(body); signature != "" && signature != log.signature {
				log.signature = signature
				log.rows = append(log.rows, bytes.Clone(body))
			}
			return true, nil
		})
	}
	if err != nil {
		delete(s.activity, id)
		return nil, err
	}
	if extra := len(log.rows) - activityRows; extra > 0 {
		log.rows = slices.Delete(log.rows, 0, extra)
	}
	if s.activity == nil {
		s.activity = map[string]*activityLog{}
	}
	if s.activity[id] == nil && len(s.activity) >= activityTasks {
		clear(s.activity)
	}
	s.activity[id] = log
	return slices.Clone(log.rows), nil
}

func (s *Store) readActivity(id string) (*activityLog, error) {
	log := &activityLog{rows: []json.RawMessage{}}
	previous := ""
	err := s.visitEvents(id, 1<<63-1, true, func(seq int64, body []byte) (bool, error) {
		if log.last == 0 {
			log.last = seq
		}
		signature := activitySignature(body)
		if signature == "" {
			return true, nil
		}
		if len(log.rows) > 0 && signature == previous {
			// Preserve the first occurrence's clock while reading backwards.
			log.rows[len(log.rows)-1] = bytes.Clone(body)
			return true, nil
		}
		if len(log.rows) == activityRows {
			return false, nil
		}
		if len(log.rows) == 0 {
			log.signature = signature
		}
		previous = signature
		log.rows = append(log.rows, bytes.Clone(body))
		return true, nil
	})
	slices.Reverse(log.rows)
	return log, err
}

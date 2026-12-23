package httpapi

import (
	"net/http"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/catchup"
)

// catchUpRoute serves what happened since the person last looked, and records that they looked.
func (s *Server) catchUpRoute(w http.ResponseWriter, r *http.Request) bool {
	var method string
	var handle func(http.ResponseWriter, *http.Request)
	switch r.URL.Path {
	case "/api/catch-up":
		method, handle = http.MethodGet, s.catchUp
	case "/api/catch-up/seen":
		method, handle = http.MethodPost, s.markSeen
	default:
		return false
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		respond(w, 405, map[string]string{"error": "Use " + method + " here"})
		return true
	}
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return true
	}
	handle(w, r)
	return true
}

func (s *Server) catchUpRecords() ([]catchup.Record, map[string]string, error) {
	// Markers are read first: one written while tasks are read must not hide a change.
	seen, err := catchup.Seen(s.store)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.taskProjections()
	if err != nil {
		return nil, nil, err
	}
	records := make([]catchup.Record, 0, len(rows))
	for _, row := range rows {
		records = append(records, row.catchup)
	}
	return records, seen, nil
}

func (s *Server) catchUp(w http.ResponseWriter, _ *http.Request) {
	// Taken before anything is read, so a change that lands meanwhile stays unseen.
	now := time.Now()
	records, seen, err := s.catchUpRecords()
	if err != nil {
		respond(w, 500, map[string]string{"error": "Could not read tasks"})
		return
	}
	baseline, ok, err := s.store.GetMeta(catchup.BaselineKey)
	if err != nil || !ok {
		baseline = catchup.Stamp(now.Add(-catchup.FirstLook))
	}
	respond(w, 200, catchup.Build(records, catchup.Live{
		Now: now, Baseline: baseline, Seen: seen, WaitingFor: s.waitingFor,
		Briefs: func(id string) brief.Record {
			// A brief that cannot be read leaves the record to speak for the task.
			row, _, _ := brief.Read(s.store, id)
			return row
		},
		LastActivity: func(id, attempt string) string {
			at, _ := s.store.LastActivity(id, attempt)
			return at
		},
		Settled: func(record catchup.Record, kind, repositoryID string) bool {
			return kind == "publish" && len(record.Repositories) > 1 && unchanged(s.inboxDiffs.ready(record.ID, record.Revision, repositoryID))
		},
	}))
}

func (s *Server) markSeen(w http.ResponseWriter, r *http.Request) {
	body, err := requestObject(w, r)
	if err != nil {
		respond(w, 400, map[string]string{"error": err.Error()})
		return
	}
	for key := range body {
		if key != "at" && key != "taskIds" {
			respond(w, 400, map[string]string{"error": "Only at and taskIds are accepted"})
			return
		}
	}
	at, moment, ok := catchup.ParseStamp(text(body["at"]))
	if !ok || moment.After(time.Now().Add(time.Second)) {
		respond(w, 400, map[string]string{"error": "Send the time of the view that was looked at"})
		return
	}
	var ids []string
	if value, given := body["taskIds"]; given {
		rows, valid := value.([]any)
		if !valid || len(rows) > boardOrderLimit {
			respond(w, 400, map[string]string{"error": "Invalid task IDs"})
			return
		}
		ids = []string{}
		for _, row := range rows {
			if !taskID.MatchString(text(row)) {
				respond(w, 400, map[string]string{"error": "Invalid task IDs"})
				return
			}
			ids = append(ids, text(row))
		}
	}
	records, seen, err := s.catchUpRecords()
	moved := 0
	if err == nil {
		moved, err = s.store.MarkSeen(catchup.Markers(records, seen, ids, at))
	}
	if err != nil {
		respond(w, 500, map[string]string{"error": "Could not save what you have seen"})
		return
	}
	respond(w, 200, map[string]any{"at": at, "seen": moved})
}

// ready is a finished change summary, without asking for one.
func (c *inboxDiffCache) ready(id, revision, repositoryID string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if job := c.jobs[inboxDiffKey{id, revision}]; job != nil {
		return job.summaries[repositoryID]
	}
	return nil
}

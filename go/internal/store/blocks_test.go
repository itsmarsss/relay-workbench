package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func addEvents(t *testing.T, s *Store, id string, count int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.exec("BEGIN"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		kind := "transcript"
		if i%5 == 0 {
			kind = "activity"
		}
		// Every activity repeats once, and the text has what JSON and SQL could each mangle.
		body := fmt.Sprintf(`{"type":"%s", "taskId":"%s","at":"%d","summary":"step %d <&> \u0000 é 'q'","text":"%s"}`, kind, id, i, i/10, strings.Repeat("line ", i%90))
		if err := s.exec("INSERT INTO events(task_id,body) VALUES ('" + id + "','" + strings.ReplaceAll(body, "'", "''") + "')"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.exec("COMMIT"); err != nil {
		t.Fatal(err)
	}
}

type reading struct {
	forward, backward, activity []json.RawMessage
	export                      map[int64]string
	last                        string
}

func readAll(t *testing.T, s *Store, id string) reading {
	t.Helper()
	var out reading
	position := func(raw json.RawMessage) int64 {
		var event struct{ Seq int64 }
		if err := json.Unmarshal(raw, &event); err != nil || event.Seq < 1 {
			t.Fatalf("event position: %s %v", raw, err)
		}
		return event.Seq
	}
	for after := int64(0); ; {
		rows, err := s.Events(id, after, 170)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		out.forward = append(out.forward, rows...)
		after = position(rows[len(rows)-1])
	}
	for before := int64(0); ; {
		rows, err := s.EventsBefore(id, before, 130)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		out.backward = append(append([]json.RawMessage{}, rows...), out.backward...)
		before = position(rows[0])
	}
	s.mu.Lock()
	s.activity = nil
	s.mu.Unlock()
	var err error
	if out.activity, err = s.RecentActivity(id); err != nil {
		t.Fatal(err)
	}
	if out.last, err = s.LastActivity(id, "none"); err != nil {
		t.Fatal(err)
	}
	var export bytes.Buffer
	if err = s.ExportRecords(context.Background(), &export); err != nil {
		t.Fatal(err)
	}
	out.export = map[int64]string{}
	decoder := json.NewDecoder(&export)
	for decoder.More() {
		var record TransferRecord
		if err = decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Kind == "event" {
			out.export[record.Seq] = record.ID + string(record.Body)
		}
	}
	return out
}

func sameReading(t *testing.T, want, got reading) {
	t.Helper()
	for name, pair := range map[string][2]any{
		"forward": {want.forward, got.forward}, "backward": {want.backward, got.backward},
		"activity": {want.activity, got.activity}, "export": {want.export, got.export}, "last": {want.last, got.last},
	} {
		if a, b := fmt.Sprintf("%s", pair[0]), fmt.Sprintf("%s", pair[1]); a != b {
			t.Errorf("%s reads differ after compacting: %d and %d bytes", name, len(a), len(b))
		}
	}
	if len(got.forward) == 0 || fmt.Sprintf("%s", got.forward) != fmt.Sprintf("%s", got.backward) {
		t.Error("paging forwards and backwards disagree")
	}
}

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.number("SELECT count(*) FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	return int(rows)
}

// The database is written with the tables of a build from before blocks, then upgraded.
func TestEventsReadTheSameOnceCompacted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err = s.Save(task(id, id), nil); err != nil {
			t.Fatal(err)
		}
	}
	// Interleaved tasks give blocks whose ranges overlap.
	for range 4 {
		addEvents(t, s, "a", 700)
		addEvents(t, s, "b", 90)
	}
	addEvents(t, s, "not-a-task", 600)
	if err = s.exec("DROP TABLE event_blocks"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	a, b := readAll(t, s, "a"), readAll(t, s, "b")
	moved, err := s.CompactEvents(context.Background())
	if err != nil || moved == 0 {
		t.Fatalf("compacted %d: %v", moved, err)
	}
	if rows := count(t, s, "events"); rows != 2800+360+600-moved || rows > 600+2*(recentEvents+blockEvents) {
		t.Fatalf("%d rows left after moving %d", rows, moved)
	}
	sameReading(t, a, readAll(t, s, "a"))
	sameReading(t, b, readAll(t, s, "b"))
	if again, err := s.CompactEvents(context.Background()); err != nil || again != 0 {
		t.Fatalf("second pass moved %d: %v", again, err)
	}
	if err = s.Reclaim(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	sameReading(t, a, readAll(t, s, "a"))
	// New events continue the numbering, and deleting a task leaves none of its history.
	raw, err := s.Event("a", json.RawMessage(`{"type":"activity"}`))
	if err != nil || !strings.Contains(string(raw), `"seq":3761`) {
		t.Fatalf("next event: %s %v", raw, err)
	}
	for _, id := range []string{"a", "b"} {
		if err = s.DeleteTask(id); err != nil {
			t.Fatal(err)
		}
	}
	if blocks, rows := count(t, s, "event_blocks"), count(t, s, "events"); blocks != 0 || rows != 600 {
		t.Fatalf("deleted tasks left %d blocks and %d rows", blocks, rows)
	}
}

// A build from before blocks can still open, extend and delete from an upgraded database.
func TestOlderBuildCanUseACompactedDatabase(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node required to stand in for an older build")
	}
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"kept", "removed"} {
		if err = s.Save(task(id, id), nil); err != nil {
			t.Fatal(err)
		}
		addEvents(t, s, id, 600)
	}
	before := readAll(t, s, "kept")
	if _, err = s.CompactEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	source := `import { DatabaseSync } from 'node:sqlite'; const db=new DatabaseSync(process.argv[1]); db.exec("CREATE TABLE IF NOT EXISTS events (seq INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, body TEXT NOT NULL); DELETE FROM events WHERE task_id='removed'; DELETE FROM tasks WHERE id='removed';"); const recent=db.prepare("SELECT body FROM events WHERE task_id='kept' ORDER BY seq DESC LIMIT 200").all().map(r=>JSON.parse(r.body)); if(recent.length!==200 || recent[0].at!=='599') process.exitCode=1; db.prepare('INSERT INTO events(task_id,body) VALUES(?,?)').run('kept','{"type":"later"}'); db.close();`
	if out, err := exec.Command(node, "--input-type=module", "-e", source, filepath.Join(dir, "relay.sqlite")).CombinedOutput(); err != nil {
		t.Fatalf("older build: %s %v", out, err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	after := readAll(t, s, "kept")
	if len(after.forward) != 601 || !strings.Contains(string(after.forward[600]), "later") {
		t.Fatalf("%d events after the older build", len(after.forward))
	}
	after.forward = after.forward[:600]
	if fmt.Sprintf("%s", after.forward) != fmt.Sprintf("%s", before.forward) {
		t.Fatal("older build disturbed packed events")
	}
	if _, err = s.CompactEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Events("removed", 0, 1000); err != nil || len(rows) != 0 {
		t.Fatalf("a deleted task kept %d events: %v", len(rows), err)
	}
}

func TestDamagedBlockIsReported(t *testing.T) {
	data, err := packEvents([]storedEvent{{5, []byte(`{"a":1}`)}, {9, []byte(`{"b":2}`)}})
	if err != nil {
		t.Fatal(err)
	}
	events, err := unpackEvents(data)
	if err != nil || len(events) != 2 || events[1].seq != 9 || string(events[1].body) != `{"b":2}` {
		t.Fatalf("round trip: %v %v", events, err)
	}
	for i := range data {
		damaged := bytes.Clone(data)
		damaged[i] ^= 0x10
		if _, err = unpackEvents(damaged); err == nil {
			t.Fatalf("accepted damage at byte %d", i)
		}
	}
	if _, err = unpackEvents(data[:len(data)-1]); err == nil {
		t.Fatal("accepted a truncated block")
	}
}

func TestRecentActivityContinuesFromTheLastRead(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	addEvents(t, s, "a", 995)
	for range 60 {
		// Ends inside a repeat, so the next read has to recognize it.
		addEvents(t, s, "a", 6)
		continued, err := s.RecentActivity("a")
		if err != nil {
			t.Fatal(err)
		}
		if whole := readAll(t, s, "a").activity; fmt.Sprintf("%s", whole) != fmt.Sprintf("%s", continued) {
			t.Fatalf("continued read has %d rows, a whole one %d", len(continued), len(whole))
		}
		if _, err = s.RecentActivity("a"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStreamedEventsShareNotices(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	changes, stop := s.Subscribe()
	defer stop()
	notice := func(within time.Duration) bool {
		select {
		case <-changes:
			return true
		case <-time.After(within):
			return false
		}
	}
	line := json.RawMessage(`{"type":"transcript"}`)
	for range 5 {
		if _, err = s.Event("a", line); err != nil {
			t.Fatal(err)
		}
	}
	if !notice(100*time.Millisecond) || notice(100*time.Millisecond) {
		t.Fatal("the first event is announced at once and the rest wait")
	}
	if err = s.Save(task("a", "changed"), nil); err != nil {
		t.Fatal(err)
	}
	if !notice(100 * time.Millisecond) {
		t.Fatal("a task change waited")
	}
	if _, err = s.Event("a", line); err != nil {
		t.Fatal(err)
	}
	if !notice(2 * eventNoticeInterval) {
		t.Fatal("the last event was never announced")
	}
}

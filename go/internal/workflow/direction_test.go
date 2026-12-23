//go:build darwin || linux

package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay.local/relay/internal/direction"
	"relay.local/relay/internal/store"
)

// Direction sent while an agent runs waits for the next turn; pausing and resuming the stage
// (the page's "Interrupt and restart this stage with this direction") hands it to the new run.
func TestDirectionSentMidRunReachesTheRestartedStage(t *testing.T) {
	dir := t.TempDir()
	marker, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	c, db, id, _ := coordinatorFixture(t, "touch \"$RELAY_MARKER\"\nwhile [ ! -f \"$RELAY_RELEASE\" ]; do sleep 0.05; done\ncat >/dev/null\nprintf '%s\\n' '"+stageFinal()+"'")
	c.env["RELAY_MARKER"], c.env["RELAY_RELEASE"] = marker, release
	if _, err := c.Start(id); err != nil {
		t.Fatal(err)
	}
	waitFile(t, marker)
	raw, _ := db.Get(id)
	if _, err := c.Control(context.Background(), id, "message", map[string]any{"taskRevision": store.TaskRevision(raw), "message": "Look at the parser first."}); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	messages := array(value["messages"])
	if len(messages) != 1 || object(messages[0])["delivery"] != "pending" {
		t.Fatalf("direction was not queued: %#v", messages)
	}
	messageID := text(object(messages[0])["id"])
	running := object(array(value["attempts"])[len(array(value["attempts"]))-1])
	for _, included := range array(running["messageIds"]) {
		if included == messageID {
			t.Fatal("the running agent claims direction sent after it started")
		}
	}
	stage := value["stage"]
	if err := c.Pause(id); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resume(id); err != nil {
		t.Fatal(err)
	}
	waitFile(t, marker)
	value = coordinatorTask(t, db, id)
	restarted := object(array(value["attempts"])[len(array(value["attempts"]))-1])
	if value["stage"] != stage || len(array(restarted["messageIds"])) != 1 || array(restarted["messageIds"])[0] != messageID {
		t.Fatalf("restarted %v run did not receive the direction: %#v", value["stage"], restarted["messageIds"])
	}
	if err := os.WriteFile(release, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	waitCoordinator(t, c, id)
	if delivery := object(array(coordinatorTask(t, db, id)["messages"])[0])["delivery"]; delivery != "delivered" {
		t.Fatalf("direction delivery = %v", delivery)
	}
}

func TestDirectionScopeAndEnd(t *testing.T) {
	c, db, id, _ := coordinatorFixture(t, "cat >/dev/null")
	control := func(operation string, body map[string]any) error {
		raw, err := db.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		body["taskRevision"] = store.TaskRevision(raw)
		_, err = c.Control(context.Background(), id, operation, body)
		return err
	}
	if control("message", map[string]any{"message": "Now", "when": "soon"}) == nil {
		t.Fatal("unknown timing accepted")
	}
	if err := control("message", map[string]any{"message": "Keep the API", "when": "now", "standing": true}); err != nil {
		t.Fatal(err)
	}
	rows := direction.Binding(coordinatorTask(t, db, id))
	if len(rows) != 1 || rows[0].When != direction.Now || !rows[0].Standing || rows[0].State != direction.Queued {
		t.Fatalf("direction: %+v", rows)
	}
	// Steering needs no inspected revision, but one that is given must still match.
	if _, err := c.Control(context.Background(), id, "message", map[string]any{"message": "Later"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Control(context.Background(), id, "message", map[string]any{"message": "Stale", "taskRevision": strings.Repeat("0", 64)}); err == nil {
		t.Fatal("stale revision accepted")
	}
	if control("end-direction", map[string]any{"directionId": "missing"}) == nil {
		t.Fatal("ended an unknown direction")
	}
	if err := control("end-direction", map[string]any{"directionId": rows[0].ID}); err != nil {
		t.Fatal(err)
	}
	value := coordinatorTask(t, db, id)
	if rows = direction.Binding(value); len(rows) != 1 || rows[0].Text != "Later" {
		t.Fatal("an ended direction still binds")
	}
	if control("end-direction", map[string]any{"directionId": text(object(array(value["messages"])[0])["id"])}) == nil {
		t.Fatal("ended twice")
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", filepath.Base(path))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

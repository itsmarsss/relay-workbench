package catchup

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"relay.local/relay/internal/brief"
	"relay.local/relay/internal/store"
)

const (
	// BaselineKey holds when this Relay first kept track of what the person has seen. Anything
	// older on a task they never opened is history, not news.
	BaselineKey = "catch-up:since"
	// FirstLook is how far back the first ever visit reaches.
	FirstLook = 48 * time.Hour
	// QuietAfter matches the workflow health shown on the task page.
	QuietAfter = 10 * time.Minute

	maxChanges = 4
	maxMore    = 12
	clock      = "2006-01-02T15:04:05.000Z"
)

func Stamp(at time.Time) string { return at.UTC().Format(clock) }

// ParseStamp reads a time and returns it in the one form markers use, so they compare as text.
func ParseStamp(value string) (string, time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", time.Time{}, false
	}
	return Stamp(at), at, true
}

// Group ids, in the order the person reads them.
const (
	NeedsYou = "needsYou"
	Changed  = "changed"
	Working  = "working"
	Quiet    = "quiet"
)

type Ask struct {
	Kind         string `json:"kind"`
	RepositoryID string `json:"repositoryId,omitempty"`
	Question     string `json:"question"`
	Detail       string `json:"detail,omitempty"`
	IfNothing    string `json:"ifNothing"`
	Since        string `json:"since"`
}

type Change struct {
	Kind string `json:"kind"` // stage, decision, direction, question or pull
	Text string `json:"text"`
	At   string `json:"at"`
}

type Directions struct {
	Waiting    int   `json:"waiting,omitempty"`    // no agent has seen these yet
	Unanswered []int `json:"unanswered,omitempty"` // seen by a run that ended without an answer
}

type Item struct {
	TaskID       string   `json:"taskId"`
	Title        string   `json:"title"`
	Repositories []string `json:"repositories"`
	Status       string   `json:"status"`
	Stage        string   `json:"stage,omitempty"`
	UpdatedAt    string   `json:"updatedAt,omitempty"`
	TaskRevision string   `json:"taskRevision,omitempty"`
	New          bool     `json:"new,omitempty"` // never looked at
	SeenAt       string   `json:"seenAt,omitempty"`
	// State is one sentence of where the task stands. StateFrom says who said so: "brief", "result"
	// (the last finished run) or "" when Relay derived it from the record.
	State     string `json:"state"`
	StateFrom string `json:"stateFrom,omitempty"`
	Next      string `json:"next,omitempty"`
	// Since is the age that matters in this group: waiting since, last change, or running since.
	Since       string         `json:"since,omitempty"`
	Asks        []Ask          `json:"asks,omitempty"`
	Changes     []Change       `json:"changes"`
	MoreChanges []Change       `json:"moreChanges,omitempty"`
	Reasons     []string       `json:"reasons,omitempty"` // why it looks stuck
	Run         *Run           `json:"run,omitempty"`
	Round       int            `json:"round,omitempty"`
	WaitingFor  map[string]any `json:"waitingFor,omitempty"`
	Directions  *Directions    `json:"directions,omitempty"`
}

type Group struct {
	ID    string `json:"id"`
	Items []Item `json:"items"`
}

type View struct {
	// At is when this was read. Marking as seen sends it back, so nothing newer is ever marked.
	At string `json:"at"`
	// LastSeenAt is the most recent time the person looked at any task; empty on a first visit.
	LastSeenAt string  `json:"lastSeenAt,omitempty"`
	Groups     []Group `json:"groups"`
}

// Live is what the task record does not hold.
type Live struct {
	Now      time.Time
	Baseline string
	Seen     map[string]string // task id to marker
	Briefs   func(taskID string) brief.Record
	// WaitingFor says what a queued task waits for, when known.
	WaitingFor func(taskID string) map[string]any
	// LastActivity is when the run last did something.
	LastActivity func(taskID, attemptID string) string
	// Settled reports a waiting decision that turned out to need nothing, such as publishing a
	// repository the task never changed.
	Settled func(r Record, kind, repositoryID string) bool
}

// Marker is the value kept under seen:<taskId>: when the person last looked, then what they saw of
// the task's pull requests. previous is the marker being replaced.
func (r Record) Marker(at, previous string) string {
	pulls := r.signature()
	if r.UpdatedAt > at {
		// The task moved on after the snapshot the person saw, so its pull requests may have too.
		_, pulls = splitMarker(previous)
	}
	return strings.TrimSpace(at + " " + pulls)
}

func splitMarker(marker string) (at, pulls string) {
	at, pulls, _ = strings.Cut(marker, " ")
	return at, pulls
}

// Build sorts every task into the one group where it matters most.
func Build(records []Record, live Live) View {
	groups := map[string][]Item{NeedsYou: {}, Changed: {}, Working: {}, Quiet: {}}
	out := View{At: Stamp(live.Now)}
	for _, record := range records {
		if at, _ := splitMarker(live.Seen[record.ID]); at > out.LastSeenAt {
			out.LastSeenAt = at
		}
		if id, item := place(record, live); id != "" {
			groups[id] = append(groups[id], item)
		}
	}
	sort.SliceStable(groups[NeedsYou], func(i, j int) bool {
		a, b := groups[NeedsYou][i], groups[NeedsYou][j]
		if x, y := urgency(a), urgency(b); x != y {
			return x < y
		}
		return a.Since < b.Since
	})
	for _, id := range []string{Changed, Working, Quiet} {
		rows := groups[id]
		sort.SliceStable(rows, func(i, j int) bool {
			if id == Changed {
				return rows[i].Since > rows[j].Since
			}
			return rows[i].Since < rows[j].Since
		})
	}
	for _, id := range []string{NeedsYou, Changed, Working, Quiet} {
		out.Groups = append(out.Groups, Group{id, groups[id]})
	}
	return out
}

// urgency puts decisions that hold up work first, then finished work waiting to go out, then what
// the person stopped themselves. The longest wait leads within each.
func urgency(item Item) int {
	switch item.Asks[0].Kind {
	case "blocker", "plan", "final":
		return 0
	case "stopped":
		if item.Status == "paused" || item.Status == "manual" {
			return 2
		}
		return 0
	}
	return 1
}

func place(r Record, live Live) (string, Item) {
	if r.Status == "imported" || r.Status == "cancelled" || r.Lane == "cancelled" || r.Status == "draft" && !r.active {
		return "", Item{}
	}
	seen, pulls := splitMarker(live.Seen[r.ID])
	since := max(seen, live.Baseline)
	item := Item{TaskID: r.ID, Title: r.Title, Repositories: r.Repositories, Status: r.Status, Stage: r.Stage, UpdatedAt: r.UpdatedAt, TaskRevision: r.Revision, New: seen == "" || seen < r.CreatedAt, SeenAt: seen, State: Sentence(r.state, 240), StateFrom: r.stateFrom}
	for _, a := range r.asks {
		if live.Settled == nil || !live.Settled(r, a.Kind, a.RepositoryID) {
			item.Asks = append(item.Asks, Ask{a.Kind, a.RepositoryID, a.question, a.detail, a.ifNothing, a.At})
		}
	}

	events := append(r.eventsSince(since, len(item.Asks) > 0), r.pullEvents(since, pulls)...)
	// Briefs are only read for tasks that could show one.
	if live.Briefs != nil && (r.active || len(item.Asks) > 0 || len(events) > 0) {
		row := live.Briefs(r.ID)
		if row.State != "" {
			item.State, item.StateFrom = Sentence(row.State, 240), "brief"
		}
		item.Next = Sentence(row.Next, 200)
		for _, note := range row.Decisions {
			if note.At > since {
				events = append(events, event{at: note.At, kind: "decision", key: note.ID, text: "The agent decided: " + Sentence(note.Text, 160), weight: 3})
			}
		}
		for _, note := range row.Questions {
			if note.At > since {
				events = append(events, event{at: note.At, kind: "question", key: note.ID, text: "The agent asks: " + Sentence(note.Text, 160), weight: 3})
			}
		}
	}
	changed := item.setChanges(events)
	if r.waiting > 0 || len(r.unanswered) > 0 {
		item.Directions = &Directions{r.waiting, r.unanswered}
	}
	if item.State == "" {
		item.State = plainState(r)
	}

	if len(item.Asks) > 0 {
		item.Since = item.Asks[0].Since
		return NeedsYou, item
	}
	if r.active {
		item.Since, item.Round = r.UpdatedAt, max(0, r.round-1)
		if live.WaitingFor != nil {
			item.WaitingFor = live.WaitingFor(r.ID)
		}
		if since := text(item.WaitingFor["since"]); since != "" {
			item.Since = since
		}
		if r.run != nil {
			run := *r.run
			run.LastActivityAt = run.StartedAt
			if live.LastActivity != nil {
				run.LastActivityAt = max(run.StartedAt, live.LastActivity(r.ID, run.ID))
			}
			item.Run, item.Since = &run, run.StartedAt
		}
		if item.Reasons = r.stuck(item, live.Now); len(item.Reasons) > 0 {
			return Quiet, item
		}
	}
	if changed {
		item.Since = item.Changes[0].At
		return Changed, item
	}
	if r.active {
		return Working, item
	}
	return "", Item{}
}

// eventsSince merges repeats of a stage into its latest outcome.
func (r Record) eventsSince(since string, asking bool) []event {
	out := []event{}
	index, count := map[string]int{}, map[string]int{}
	for _, e := range r.events {
		// The decision already says why the last run stopped.
		if e.at <= since || asking && e.last && e.weight == 4 {
			continue
		}
		count[e.key]++
		if i, repeated := index[e.key]; repeated {
			out[i] = e
			continue
		}
		index[e.key] = len(out)
		out = append(out, e)
	}
	for key, i := range index {
		if n := count[key]; n > 1 && strings.HasPrefix(key, "stage:") && out[i].weight > 0 {
			if name, why, found := strings.Cut(out[i].text, ": "); found {
				out[i].text = fmt.Sprintf("%s after %d runs: %s", name, n, why)
			} else {
				out[i].text += fmt.Sprintf(" after %d runs", n)
			}
		}
	}
	for i, d := range r.decisions {
		if d.At <= since {
			continue
		}
		e := event{at: d.At, kind: "decision", key: fmt.Sprintf("decision:%d", i)}
		who := "You"
		if d.By == "relay" {
			who, e.weight = "Relay", 3
		}
		if title, found := strings.CutPrefix(d.Text, "Approach: "); found {
			e.text = who + " approved the approach “" + title + "”"
		} else {
			e.text = who + " " + strings.ToLower(d.Text[:1]) + d.Text[1:]
		}
		out = append(out, e)
	}
	return out
}

// setChanges keeps the few facts worth reading first, newest first. It reports whether any of them
// is news rather than something the person did themselves.
func (item *Item) setChanges(events []event) bool {
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].weight != events[j].weight {
			return events[i].weight > events[j].weight
		}
		return events[i].at > events[j].at
	})
	changed := len(events) > 0 && events[0].weight > 0
	pick := func(rows []event) []Change {
		out := []Change{}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].at > rows[j].at })
		for _, e := range rows {
			out = append(out, Change{e.kind, e.text, e.at})
		}
		return out
	}
	top := min(len(events), maxChanges)
	item.Changes = pick(events[:top])
	if rest := events[top:min(len(events), maxChanges+maxMore)]; len(rest) > 0 {
		item.MoreChanges = pick(rest)
	}
	return changed
}

func (r Record) stuck(item Item, now time.Time) []string {
	out := []string{}
	if item.Run != nil && item.WaitingFor == nil {
		if _, at, ok := ParseStamp(item.Run.LastActivityAt); ok && now.Sub(at) >= QuietAfter {
			out = append(out, "The agent has shown no activity for "+span(now.Sub(at))+".")
		}
	}
	if r.failures >= 2 {
		out = append(out, fmt.Sprintf("%s has not succeeded in %d tries.", stageName(r.failing), r.failures))
	}
	if n := len(r.unanswered); n == 1 {
		out = append(out, fmt.Sprintf("The agent saw direction %d but has not answered it.", r.unanswered[0]))
	} else if n > 1 {
		out = append(out, fmt.Sprintf("The agent saw %d directions but has not answered them.", n))
	}
	return out
}

func span(d time.Duration) string {
	switch {
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute", "minutes")
	case d < 48*time.Hour:
		return plural(int(d.Hours()), "hour", "hours")
	}
	return plural(int(d.Hours()/24), "day", "days")
}

func plainState(r Record) string {
	switch {
	case r.run != nil:
		return stageName(r.run.Stage) + " is running."
	case r.active:
		return "Waiting to run."
	case r.Status == "awaiting_plan":
		return "The plan is ready."
	case r.Status == "awaiting_final":
		return "The work is done and waits for your review."
	case r.Status == "completed" || r.Status == "finished":
		return "The work is accepted."
	}
	return "Stopped during " + strings.ToLower(stageName(r.Stage)) + "."
}

// Markers returns what to store so that these tasks count as seen up to at. No ids means all.
func Markers(records []Record, seen map[string]string, ids []string, at string) map[string]string {
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	out := map[string]string{}
	for _, r := range records {
		if ids == nil || wanted[r.ID] {
			out[r.ID] = r.Marker(at, seen[r.ID])
		}
	}
	return out
}

// Seen reads every marker by task id.
func Seen(db *store.Store) (map[string]string, error) {
	rows, err := db.ListMeta(store.SeenPrefix)
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[strings.TrimPrefix(row.Key, store.SeenPrefix)] = row.Value
	}
	return out, err
}

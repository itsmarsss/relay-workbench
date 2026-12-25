package agentmcp

import (
	"sort"
	"strings"
	"time"
)

// The board's columns and card placement mirror web/src/board.ts, so an agent sees the same
// board as the person.

type column struct{ ID, Name, Status, Hint string }

var columns = []column{
	{"attention", "Needs attention", "blocked", "Blocked, paused, or in your hands"},
	{"backlog", "Backlog", "draft", "Ready when you are"},
	{"parked", "Parked", "parked", "Set aside for later"},
	{"discovery", "Investigation & design", "running", "Evidence and possible approaches"},
	{"approach", "Approach approval", "awaiting_plan", "Your decision before coding"},
	{"progress", "In progress", "running", "Implementation and verification"},
	{"review", "In review", "review", "Independent agent review"},
	{"final", "Final approval", "awaiting_final", "Your final look"},
	{"investigated", "Investigated", "completed", "Findings ready, no code changed"},
	{"done", "Accepted", "completed", "Accepted · publish or merge next"},
	{"finished", "Shipped", "finished", "Merged or closed out"},
	{"cancelled", "Cancelled", "cancelled", "Retained for reference"},
}

func laneIDs() []string {
	ids := []string{}
	for _, c := range columns {
		ids = append(ids, c.ID)
	}
	return ids
}

func laneColumn(id string) (column, bool) {
	for _, c := range columns {
		if c.ID == id {
			return c, true
		}
	}
	return column{}, false
}

// taskLane is the column a task summary (GET /api/tasks) shows in.
func taskLane(task map[string]any) string {
	if override := object(task["statusOverride"]); override != nil {
		lane, value := text(override["lane"]), text(override["value"])
		for _, c := range columns {
			if (lane != "" && c.ID == lane) || (lane == "" && c.Status == value && c.ID != "investigated") {
				return c.ID
			}
		}
	}
	status, stage := text(task["status"]), text(task["stage"])
	known := map[string]string{"draft": "backlog", "imported": "done", "awaiting_plan": "approach", "awaiting_final": "final", "completed": "done", "finished": "finished", "cancelled": "cancelled", "blocked": "attention", "paused": "attention", "manual": "attention", "interrupted": "attention"}
	if status == "completed" && task["preset"] == "investigate" {
		return "investigated"
	}
	pulls := array(task["pullRequests"])
	if status != "running" && status != "queued" && status != "manual" && status != "draft" && len(pulls) > 0 {
		merged := true
		for _, pr := range pulls {
			if text(object(pr)["state"]) != "merged" {
				merged = false
			}
		}
		if merged {
			return "finished"
		}
	}
	if lane := known[status]; lane != "" {
		return lane
	}
	if stage == "review" {
		return "review"
	}
	if stage == "implement" || stage == "verify" {
		return "progress"
	}
	return "discovery"
}

func laneRank(lane string) int {
	switch lane {
	case "approach", "final", "attention":
		return 0
	case "discovery", "progress", "review":
		return 1
	case "backlog":
		return 2
	}
	return 3
}

// sortBoard orders cards as the board does with saved placement: cards never placed lead, placed
// cards keep their saved rank, the rest go by priority then most recent activity.
func sortBoard(tasks []map[string]any) {
	updated := func(t map[string]any) int64 {
		at, err := time.Parse(time.RFC3339Nano, text(t["activityAt"]))
		if err != nil {
			return 0
		}
		return at.UnixNano()
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		ra, aPlaced := a["boardRank"].(float64)
		rb, bPlaced := b["boardRank"].(float64)
		if aPlaced || bPlaced {
			if !aPlaced || !bPlaced {
				return !aPlaced
			}
			return ra < rb
		}
		if pa, pb := laneRank(taskLane(a)), laneRank(taskLane(b)); pa != pb {
			return pa < pb
		}
		if ua, ub := updated(a), updated(b); ua != ub {
			return ua > ub
		}
		return text(a["id"]) < text(b["id"])
	})
}

// placeInLane is the board order to save after putting ids first in lane, in the given order.
// Other cards in the lane keep their relative order after them, and placed cards elsewhere keep
// theirs, as dragging a card does in the web app.
func placeInLane(tasks []map[string]any, lane string, ids []string) []string {
	shown := append([]map[string]any{}, tasks...)
	sortBoard(shown)
	first := map[string]bool{}
	for _, id := range ids {
		first[id] = true
	}
	stage := append([]string{}, ids...)
	for _, t := range shown {
		if id := text(t["id"]); taskLane(t) == lane && !first[id] {
			stage = append(stage, id)
		}
	}
	inStage := map[string]bool{}
	for _, id := range stage {
		inStage[id] = true
	}
	order := []string{}
	for _, t := range shown {
		if _, placed := t["boardRank"].(float64); placed && !inStage[text(t["id"])] {
			order = append(order, text(t["id"]))
		}
	}
	return append(order, stage...)
}

// shortIDs gives each task the shortest prefix of at least 8 characters no other task shares.
func shortIDs(tasks []map[string]any) map[string]string {
	result := map[string]string{}
	for _, t := range tasks {
		id := text(t["id"])
		size := 8
		for size < len(id) {
			unique := true
			for _, other := range tasks {
				if o := text(other["id"]); o != id && strings.HasPrefix(o, id[:size]) {
					unique = false
					break
				}
			}
			if unique {
				break
			}
			size++
		}
		result[id] = id[:min(size, len(id))]
	}
	return result
}

// waitingOn says what a card in an attention lane needs, and which tool does it.
// archived cards were shipped or cancelled, so nothing in them waits for the person.
func archived(task map[string]any) bool {
	lane := taskLane(task)
	return lane == "finished" || lane == "cancelled"
}

func waitingOn(task map[string]any) string {
	if text(task["directTerminal"]) != "" {
		return "A person has a direct terminal. Wait for it to close before starting work."
	}
	switch text(task["status"]) {
	case "awaiting_plan":
		return "Choose an approach: approve_plan, or replan_task for different options."
	case "awaiting_final":
		return "Final review: read task_changes, then accept_task or request_changes."
	case "blocked":
		return "Blocked: read get_task for the blocker, then resolve_blocker."
	case "paused", "interrupted":
		return "Stopped: resume_task to continue."
	case "manual":
		return "Under manual control in a terminal."
	}
	return ""
}

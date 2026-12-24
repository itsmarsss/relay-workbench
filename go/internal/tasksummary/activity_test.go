package tasksummary

import "testing"

func TestActivityIgnoresPullRequestChecks(t *testing.T) {
	type row = map[string]any
	at := func(day string) string { return "2026-01-" + day + "T00:00:00.000Z" }
	accepted := func() row {
		return row{
			"id": "task", "status": "completed", "createdAt": at("01"), "updatedAt": at("28"),
			"attempts":     []any{row{"id": "a", "stage": "review", "startedAt": at("02"), "finishedAt": at("03")}},
			"approvals":    []any{row{"type": "final", "at": at("04")}},
			"deliveryRuns": []any{row{"id": "m", "stage": "monitor", "startedAt": at("28"), "finishedAt": at("28")}},
			"publication":  row{"url": "https://example.test/pull/7", "checkedAt": at("28")},
			"publicationMonitor": row{
				"id": "m", "startedAt": at("28"), "finishedAt": at("28"), "nextCheckAt": at("29"),
			},
		}
	}
	for _, test := range []struct {
		name string
		with row
		want string
	}{
		{"checks", row{}, at("04")},
		{"published", row{"delivery": row{"finishedAt": at("05")}}, at("05")},
		{"published in one of several repositories", row{"repositories": []any{row{"pushUpdate": row{"finishedAt": at("06")}}, row{}}}, at("06")},
		{"message", row{"messages": []any{row{"at": "2026-01-07T01:00:00+01:00"}}}, at("07")},
		{"edit", row{"touchedAt": at("08")}, at("08")},
		{"moved on the board", row{"statusOverride": row{"at": at("09")}}, at("09")},
		{"working", row{"status": "queued"}, at("28")},
		{"nothing dated", row{"createdAt": nil, "attempts": nil, "approvals": nil, "deliveryRuns": nil}, at("28")},
	} {
		task := accepted()
		for key, value := range test.with {
			task[key] = value
		}
		if got := ActivityAt(task); got != test.want {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
	}
	summary, err := FromTask(accepted())
	if err != nil || summary["activityAt"] != at("04") || summary["updatedAt"] != at("28") {
		t.Fatalf("summary: %v %v", summary, err)
	}
}

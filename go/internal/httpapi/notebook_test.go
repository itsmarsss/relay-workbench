package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"relay.local/relay/internal/notebook"
)

func TestNotebookHTTP(t *testing.T) {
	app, _ := setup(t)
	token := hex.EncodeToString(app.token[:])
	const path = "/api/notebook?address=relay"
	const valid = `{"revision":0,"markdown":"## Plan","links":["https://example.org"]}`
	for _, tc := range []struct {
		method, route, key, request string
		status                      int
	}{
		{"GET", path, "", "", 403}, {"PUT", path, "", valid, 403},
		{"GET", "/api/notebook?address=invalid", token, "", 400},
		{"POST", path, token, valid, 405},
		{"PUT", path, token, `{"revision":0,"markdown":"partial"}`, 400},
		{"PUT", path, token, `{"revision":0,"markdown":"","links":["file:///path"]}`, 400},
		{"PUT", path, token, valid, 200},
		{"PUT", path, token, valid, 409},
		{"GET", path, token, "", 200},
	} {
		w := requestBody(app, tc.method, tc.route, tc.key, "", "", "application/json", tc.request)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.route, w.Code, w.Body.String())
		}
		if w.Code == 200 {
			var p notebook.Page
			if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Markdown != "## Plan" || p.Revision != 1 || len(p.Links) != 1 || p.SuggestedLinks == nil {
				t.Fatalf("invalid page: %s", w.Body.String())
			}
		}
	}
}

func TestNotebookHTTPImportedReview(t *testing.T) {
	app, db := setup(t)
	token := hex.EncodeToString(app.token[:])
	const path = "/api/notebook?address=relay"
	const page = `{"revision":1,"markdown":"Review this","links":[]}`
	raw, err := notebook.Import("relay", page)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetMeta(notebook.Prefix+"relay", raw); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, suffix string
		want           int
	}{
		{"GET", "&agent=1", 409}, {"PUT", "&agent=1", 409}, {"GET", "", 200}, {"PUT", "", 200}, {"GET", "&agent=1", 200},
	} {
		w := requestBody(app, tc.method, path+tc.suffix, token, "", "", "application/json", page)
		if w.Code != tc.want {
			t.Fatalf("review: %s %s %d %s", tc.method, tc.suffix, w.Code, w.Body.String())
		}
	}
}

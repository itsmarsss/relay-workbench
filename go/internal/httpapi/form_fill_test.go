package httpapi

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeFormAssistant struct {
	fakeAssistant
	fill func(context.Context, string, string, func(string, string) error) error
}

func (a *fakeFormAssistant) FillForm(ctx context.Context, kind, source string, emit func(string, string) error) error {
	return a.fill(ctx, kind, source, emit)
}

func TestFormFillHTTPBoundary(t *testing.T) {
	app, _ := setup(t)
	token := hex.EncodeToString(app.token[:])
	const valid = `{"kind":"task","source":"private input"}`
	post := func(body string) *httptest.ResponseRecorder {
		return requestBody(app, "POST", "/api/form-fill", token, "", "", "application/json", body)
	}
	app.SetAssistant(&fakeAssistant{})
	if w := post(valid); w.Code != 503 {
		t.Fatalf("chat-only assistant: %d", w.Code)
	}
	app.SetAssistant(&fakeFormAssistant{fill: func(context.Context, string, string, func(string, string) error) error {
		t.Fatal("invalid request launched an assistant")
		return nil
	}})
	for _, tc := range []struct {
		method, key, origin, media string
		code                       int
	}{
		{"POST", "", "", "application/json", 403},
		{"POST", token, "https://example.invalid", "application/json", 403},
		{"GET", token, "", "application/json", 405},
		{"POST", token, "", "text/plain", 400},
	} {
		w := requestBody(app, tc.method, "/api/form-fill", tc.key, "", tc.origin, tc.media, valid)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "private input") {
			t.Fatalf("unexpected rejection: %d %s", w.Code, w.Body.String())
		}
	}
	for i, body := range []string{
		valid + " {}", `{}`, `{"kind":"chat","source":"private input"}`,
		`{"kind":"task","source":1}`, `{"kind":"memory","source":"   "}`,
		`{"kind":"task","source":"private input\u0000"}`,
		`{"kind":"task","source":"private input","instructions":"extra"}`,
		`{"kind":"task","source":"` + string([]byte{0xff}) + `"}`,
		`{"kind":"project","source":"` + strings.Repeat("é", maxFormSourceBytes/2) + `x"}`,
		strings.Repeat(" ", 7*maxFormSourceBytes) + valid,
	} {
		if w := post(body); w.Code != 400 || strings.Contains(w.Body.String(), "private input") {
			t.Fatalf("bad request %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if len(app.formFills) != 0 {
		t.Fatal("validation leaked an assistant slot")
	}
	for i := 0; i < cap(app.formFills); i++ {
		app.formFills <- struct{}{}
	}
	if w := post(valid); w.Code != 429 {
		t.Fatalf("expected backpressure, got %d", w.Code)
	}
}

func TestFormFillEventsAndPrivateErrors(t *testing.T) {
	app, _ := setup(t)
	token := hex.EncodeToString(app.token[:])
	for _, kind := range []string{"task", "project", "memory"} {
		source := strings.Repeat("é", maxFormSourceBytes/2)
		if kind == "task" {
			// encoding/json escapes these bytes to six times their input size.
			source = strings.Repeat("<", maxFormSourceBytes)
		}
		app.SetAssistant(&fakeFormAssistant{fill: func(ctx context.Context, gotKind, gotSource string, emit func(string, string) error) error {
			if gotKind != kind || gotSource != source {
				t.Fatal("form input changed")
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Minute {
				t.Fatal("unbounded fill")
			}
			if err := emit("title", "One\nTwo"); err != nil {
				return err
			}
			switch kind {
			case "project":
				return errors.New("provider echoed private input: " + source)
			case "memory":
				return context.DeadlineExceeded
			default:
				return emit("description", "Follow-up")
			}
		}})
		body, _ := json.Marshal(map[string]string{"kind": kind, "source": source})
		w := requestBody(app, "POST", "/api/form-fill", token, "", "", "application/json; charset=utf-8", string(body))
		if w.Code != 200 || !w.Flushed || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/x-ndjson") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("stream headers: %d %v", w.Code, w.Header())
		}
		lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
		if lines[0] != `{"field":"title","value":"One\nTwo"}` || !strings.HasSuffix(w.Body.String(), "\n") {
			t.Fatal("fields did not arrive as complete NDJSON lines")
		}
		if kind == "task" {
			if len(lines) != 3 || lines[1] != `{"field":"description","value":"Follow-up"}` || lines[2] != `{"done":true}` {
				t.Fatal("incomplete success stream")
			}
		} else {
			var end map[string]string
			if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &end) != nil || end["error"] == "" || strings.Contains(end["error"], "private input") || strings.Contains(end["error"], source) {
				t.Fatal("expected exactly one sanitized error after the partial field")
			}
			if kind == "memory" && !strings.Contains(end["error"], "timed out") {
				t.Fatal("timeout needs a recovery message")
			}
		}
	}
}

func TestFormFillFlushesBeforeCompletionAndStopsOnDisconnect(t *testing.T) {
	app, _ := setup(t)
	stopped := make(chan error, 1)
	app.SetAssistant(&fakeFormAssistant{fill: func(ctx context.Context, kind, source string, emit func(string, string) error) error {
		if err := emit("name", "First field"); err != nil {
			return err
		}
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}})
	server := httptest.NewServer(app)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/form-fill", strings.NewReader(`{"kind":"project","source":"Draft"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = app.host
	req.Header.Set("X-Relay-Token", hex.EncodeToString(app.token[:]))
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "{\"field\":\"name\",\"value\":\"First field\"}\n" {
		t.Fatalf("first field unavailable while assistant was running: %q %v", line, err)
	}
	cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("assistant did not observe cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not cancel form fill")
	}
}

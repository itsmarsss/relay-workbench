package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const maxFormSourceBytes = 256 * 1024

type formFiller interface {
	FillForm(ctx context.Context, kind, source string, emit func(field, value string) error) error
}

func (s *Server) fillForm(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		respond(w, 403, map[string]string{"error": "Session token required"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		respond(w, 405, map[string]string{"error": "Use POST to fill a form"})
		return
	}
	filler, ok := s.assistant.(formFiller)
	if !ok {
		respond(w, 503, map[string]string{"error": "Form assistant unavailable"})
		return
	}
	select {
	case s.formFills <- struct{}{}:
		defer func() { <-s.formFills }()
	default:
		respond(w, 429, map[string]string{"error": "Two forms are already being filled. Try again shortly."})
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		respond(w, 400, map[string]string{"error": "Content-Type must be application/json"})
		return
	}
	// JSON escapes can expand one source byte to six. Check the original
	// bytes first because encoding/json replaces malformed UTF-8 silently.
	body := http.MaxBytesReader(w, r.Body, 6*maxFormSourceBytes+1024)
	defer body.Close()
	raw, err := io.ReadAll(body)
	var fields map[string]string
	if err != nil || !utf8.Valid(raw) || json.Unmarshal(raw, &fields) != nil || len(fields) != 2 {
		respond(w, 400, map[string]string{"error": "Provide a form kind and source text"})
		return
	}
	kind, source := fields["kind"], fields["source"]
	if kind != "task" && kind != "project" && kind != "memory" {
		respond(w, 400, map[string]string{"error": "Choose a task, project or memory form"})
		return
	}
	if len(source) > maxFormSourceBytes || strings.TrimSpace(source) == "" || strings.ContainsRune(source, 0) {
		respond(w, 400, map[string]string{"error": "Provide non-empty text up to 256 KiB"})
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		respond(w, 500, map[string]string{"error": "Streaming unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	write := func(value any) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		if value != nil {
			if err := encoder.Encode(value); err != nil {
				return err
			}
		}
		return controller.Flush()
	}
	if ctx.Err() != nil || write(nil) != nil {
		return
	}
	err = filler.FillForm(ctx, kind, source, func(field, value string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := write(map[string]string{"field": field, "value": value}); err != nil {
			cancel()
			return err
		}
		return nil
	})
	// Provider errors can contain quoted user input. Only send fixed messages.
	switch {
	case ctx.Err() == context.Canceled:
		return
	case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
		_ = write(map[string]string{"error": "Form fill timed out. Try a shorter excerpt."})
	case err != nil:
		_ = write(map[string]string{"error": "Could not finish filling the form. Check your coding agent and try again."})
	default:
		_ = write(map[string]bool{"done": true})
	}
}

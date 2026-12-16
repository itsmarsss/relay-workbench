package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A line may now contain a wrapped log entry. Bound the whole decoded snapshot
// as well as each individual line, including any saved primary screen.
const maxCaptureBytes = 8 << 20

var screenFields = []string{
	"pane_width", "pane_height", "cursor_x", "cursor_y", "pane_id", "history_size",
	"alternate_on", "alternate_saved_x", "alternate_saved_y", "cursor_flag", "keypad_cursor_flag",
	"keypad_flag", "bracket_paste_flag", "mouse_standard_flag", "mouse_button_flag", "mouse_all_flag",
	"mouse_sgr_flag", "scroll_region_upper", "scroll_region_lower", "origin_flag", "insert_flag", "wrap_flag",
}

var screenFormat = "#{" + strings.Join(screenFields, "},#{") + "}"

type screenCapture struct {
	cols, rows     int
	pane           string
	fields         map[string]int
	history, saved []string
}

func (s *screenCapture) readMetadata(line string) error {
	values := strings.Split(line, ",")
	if len(values) != len(screenFields) {
		return errors.New("invalid terminal metadata")
	}
	s.fields = make(map[string]int, len(values))
	for i, key := range screenFields {
		if key == "pane_id" {
			s.pane = values[i]
			continue
		}
		// Older tmux versions supply empty strings for unknown format variables.
		n, err := strconv.Atoi(values[i])
		if err == nil {
			s.fields[key] = n
		}
	}
	s.cols, s.rows = s.value("pane_width"), s.value("pane_height")
	if s.cols < 2 || s.cols > 1000 || s.rows < 2 || s.rows > 500 || s.pane == "" {
		return errors.New("invalid terminal dimensions")
	}
	return nil
}
func (s *screenCapture) value(key string) int { return s.fields[key] }

func (s *screenCapture) render(visible []string) []byte {
	var out bytes.Buffer
	// A tab can be showing a different program with different terminal modes.
	// Clear its keyboard, paste and mouse modes before replaying this pane.
	out.WriteString("\x1bc")
	if len(s.history) > 0 {
		out.WriteString(strings.Join(s.history, "\r\n"))
		out.WriteString("\x1b[0m\r\n")
	}
	if len(s.saved) > 0 {
		out.WriteString(strings.Join(s.saved, "\r\n"))
		x, y := s.value("alternate_saved_x"), s.value("alternate_saved_y")
		fmt.Fprintf(&out, "\x1b[0m\x1b[%d;%dH\x1b[?1049h\x1b[H", min(y+1, s.rows), min(x+1, s.cols))
	}
	out.WriteString(strings.Join(visible, "\r\n"))
	out.WriteString("\x1b[0m")
	top, bottom := s.value("scroll_region_upper"), s.value("scroll_region_lower")
	y := s.value("cursor_y")
	if bottom > top && bottom < s.rows {
		fmt.Fprintf(&out, "\x1b[%d;%dr", top+1, bottom+1)
		if s.value("origin_flag") == 1 {
			out.WriteString("\x1b[?6h")
			y -= top
		}
	}
	fmt.Fprintf(&out, "\x1b[%d;%dH", max(1, y+1), s.value("cursor_x")+1)
	if enabled, ok := s.fields["cursor_flag"]; ok && enabled == 0 {
		out.WriteString("\x1b[?25l")
	}
	if enabled, ok := s.fields["wrap_flag"]; ok && enabled == 0 {
		out.WriteString("\x1b[?7l")
	}
	for _, m := range []struct{ key, code string }{
		{"keypad_cursor_flag", "[?1h"}, {"keypad_flag", "="}, {"bracket_paste_flag", "[?2004h"},
		{"mouse_standard_flag", "[?1000h"}, {"mouse_button_flag", "[?1002h"}, {"mouse_all_flag", "[?1003h"},
		{"mouse_sgr_flag", "[?1006h"}, {"insert_flag", "[4h"},
	} {
		if s.value(m.key) == 1 {
			out.WriteString("\x1b" + m.code)
		}
	}
	return out.Bytes()
}

package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type stream struct {
	answer      string
	final       string
	calls       []ToolCall
	parts       []Part
	sawDelta    bool
	last        time.Time
	save        func(string, []ToolCall, []Part) error
	failure     string
	piCompleted bool
	sessionID   string
	// unchecked, when set, reports a tool call that ran without passing Relay's check.
	unchecked func(id string) bool
}

const maxToolOutput = 6000

func newStream(save func(string, []ToolCall, []Part) error) *stream {
	return &stream{save: save, calls: []ToolCall{}}
}
func (s *stream) flush(force bool) error {
	if len(s.answer) > 1024*1024 || len(s.calls) > 500 {
		return errors.New("assistant response exceeded limits")
	}
	if force || time.Since(s.last) > 150*time.Millisecond {
		s.last = time.Now()
		return s.save(s.answer, s.calls, s.parts)
	}
	return nil
}

// text adds streamed text to the answer and to the current text step.
func (s *stream) text(delta string) {
	s.answer += delta
	if n := len(s.parts); n > 0 && s.parts[n-1].Type == "text" {
		s.parts[n-1].Text += delta
	} else if delta != "" {
		s.parts = append(s.parts, Part{Type: "text", Text: delta})
	}
}

// tool records a call (once) and, for the main agent's calls, its place among the steps.
func (s *stream) tool(id, name string, input any, parent string) {
	for i := range s.calls {
		if s.calls[i].ID == id {
			if input != nil {
				s.calls[i].Input = input
			}
			return
		}
	}
	s.calls = append(s.calls, ToolCall{ID: id, Name: name, Input: input, Status: "running", Parent: parent})
	if parent == "" {
		s.parts = append(s.parts, Part{Type: "tool", ToolID: id})
	}
}

// settle makes the steps end with the final answer: Claude's result repeats the last text, which
// the streamed steps usually already hold.
func (s *stream) settle(final string) {
	if strings.TrimSpace(final) == "" {
		return
	}
	if n := len(s.parts); n > 0 && s.parts[n-1].Type == "text" {
		if strings.TrimSpace(s.parts[n-1].Text) != strings.TrimSpace(final) {
			s.parts[n-1].Text = final
		}
		return
	}
	s.parts = append(s.parts, Part{Type: "text", Text: final})
}

func toolOutput(content any) string {
	if value, ok := content.(string); ok {
		return trim(value, maxToolOutput)
	}
	out := []string{}
	for _, raw := range array(content) {
		block := obj(raw)
		switch block["type"] {
		case "text":
			out = append(out, text(block["text"]))
		case "image":
			out = append(out, "[image]")
		}
	}
	return trim(strings.Join(out, "\n"), maxToolOutput)
}

func stringList(v any) []string {
	out := []string{}
	for _, item := range array(v) {
		if value := text(item); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func (s *stream) consumePi(line string) error {
	var event map[string]any
	if json.Unmarshal([]byte(line), &event) != nil {
		return nil
	}
	switch event["type"] {
	case "message_update":
		e := obj(event["assistantMessageEvent"])
		if e["type"] == "text_delta" {
			s.answer += text(e["delta"])
		}
	case "tool_execution_start":
		s.calls = append(s.calls, ToolCall{ID: text(event["toolCallId"]), Name: text(event["toolName"]), Input: event["args"], Status: "running"})
	case "tool_execution_end":
		for i := range s.calls {
			if s.calls[i].ID == text(event["toolCallId"]) {
				s.calls[i].Status = "complete"
				if event["isError"] == true {
					s.calls[i].Status = "failed"
				}
			}
		}
	case "message_end":
		m := obj(event["message"])
		if m["role"] == "assistant" {
			if m["stopReason"] == "error" || m["stopReason"] == "aborted" {
				s.failure = text(m["errorMessage"])
				if s.failure == "" {
					s.failure = "Pi response did not complete"
				}
			}
			answer := ""
			for _, raw := range array(m["content"]) {
				b := obj(raw)
				if b["type"] == "text" {
					answer += text(b["text"])
				}
			}
			if answer != "" {
				s.answer = answer
				s.final = answer
			}
		}
	case "agent_end":
		s.piCompleted = true
		return s.flush(true)
	}
	return s.flush(event["type"] == "tool_execution_start" || event["type"] == "tool_execution_end")
}
func (s *stream) consume(line string) error {
	var event map[string]any
	if json.Unmarshal([]byte(line), &event) != nil {
		return nil
	}
	if id := text(event["session_id"]); id != "" && (event["type"] == "system" || event["type"] == "result") {
		s.sessionID = id
	}
	parent := text(event["parent_tool_use_id"])
	force := false
	switch event["type"] {
	case "stream_event":
		e := obj(event["event"])
		if parent != "" {
			break
		}
		switch e["type"] {
		case "content_block_delta":
			delta := obj(e["delta"])
			if delta["type"] == "text_delta" {
				s.sawDelta = true
				s.text(text(delta["text"]))
			}
		case "content_block_start":
			if block := obj(e["content_block"]); block["type"] == "tool_use" {
				s.tool(text(block["id"]), text(block["name"]), nil, "")
				force = true
			}
		}
	case "assistant":
		for _, raw := range array(obj(event["message"])["content"]) {
			block := obj(raw)
			switch block["type"] {
			case "tool_use":
				s.tool(text(block["id"]), text(block["name"]), block["input"], parent)
				force = true
			case "text":
				// Without partial messages the text arrives whole.
				if !s.sawDelta && parent == "" {
					s.text(text(block["text"]))
				}
			}
		}
	case "user":
		for _, raw := range array(obj(event["message"])["content"]) {
			block := obj(raw)
			if block["type"] != "tool_result" {
				continue
			}
			id := text(block["tool_use_id"])
			for i := range s.calls {
				if s.calls[i].ID != id {
					continue
				}
				s.calls[i].Status = "complete"
				if block["is_error"] == true {
					s.calls[i].Status = "failed"
				}
				s.calls[i].Output = toolOutput(block["content"])
				if s.unchecked != nil && block["is_error"] != true && s.calls[i].Parent == "" && s.unchecked(id) {
					_ = s.save(s.answer, s.calls, s.parts)
					return errors.New("a tool ran without passing Relay's confirmation check, so Relay stopped the turn. Make sure hooks are not disabled for the Claude CLI (disableAllHooks or managed hook policy)")
				}
			}
			force = true
		}
	case "result":
		if event["is_error"] == true {
			s.failure = text(event["result"])
			if s.failure == "" {
				s.failure = strings.Join(stringList(event["errors"]), "; ")
			}
			if s.failure == "" {
				s.failure = "Claude stopped: " + text(event["subtype"])
			}
		}
		s.final = text(event["result"])
		if s.final != "" {
			s.answer = s.final
			if s.failure == "" {
				s.settle(s.final)
			}
		}
	}
	if len(s.answer) > 1024*1024 || len(s.calls) > 500 {
		return errors.New("assistant response exceeded limits")
	}
	if force || time.Since(s.last) > 150*time.Millisecond || event["type"] == "result" {
		s.last = time.Now()
		return s.save(s.answer, s.calls, s.parts)
	}
	return nil
}
func (s *stream) finish() error {
	if s.failure != "" {
		return errors.New(s.failure)
	}
	if strings.TrimSpace(s.final) == "" {
		return errors.New("assistant returned no completed answer")
	}
	return s.save(s.final, s.calls, s.parts)
}

func (s *stream) finishPi() error {
	if !s.piCompleted {
		return errors.New("Pi returned no completed agent turn")
	}
	return s.finish()
}

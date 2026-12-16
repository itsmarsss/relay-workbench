package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Inline confirmation. The operator's Claude CLI runs a PreToolUse hook (HookClient below) before
// every tool call. The hook asks Relay over the turn's private socket; Relay classifies the call
// (confirm.go). A call that only reads or edits locally runs at once. One that needs the person
// is recorded on the message as a pending approval, shown in the chat with exactly what will run,
// and the turn waits until the person allows it, allows it for the rest of the chat, or denies it
// (with an optional reason the agent is given). Stopping the turn, Relay restarting, or no answer
// within permissionTimeout denies it.

// Approval is one step that needed the person: pending, allowed, denied, blocked (never allowed),
// expired (no answer) or cancelled (the turn stopped).
type Approval struct {
	ID       string `json:"id"`
	ToolID   string `json:"toolId,omitempty"`
	Tool     string `json:"tool"`
	Rule     string `json:"rule"`
	Reason   string `json:"reason"`
	Command  string `json:"command,omitempty"`
	Input    any    `json:"input,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	Status   string `json:"status"`
	Note     string `json:"note,omitempty"`
	Remember bool   `json:"remember,omitempty"`
	// Preview is the artefact a gated Relay decision acts on (operator_gates.go): one item per task.
	Preview   map[string]any `json:"preview,omitempty"`
	CreatedAt string         `json:"createdAt"`
	DecidedAt string         `json:"decidedAt,omitempty"`
}

type decision struct {
	allow bool
	note  string
}

// permissionTimeout bounds how long a turn waits for the person; the hook's own timeout is longer.
var permissionTimeout = 15 * time.Minute

const hookTimeoutSeconds = 1800

func (s *Service) confirmRules() []confirmRule {
	config, err := s.configuration()
	if err != nil {
		return nil
	}
	lines := []string{}
	for _, item := range array(obj(config["workspaceAgent"])["confirmCommands"]) {
		if line := text(item); line != "" {
			lines = append(lines, line)
		}
	}
	return parseRules(lines)
}

func (s *Service) runningMessage(chatID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turns[chatID]
}

// markChecked records that a tool call passed Relay's check during this turn.
func (s *Service) markChecked(chatID, toolID string) {
	if toolID == "" {
		return
	}
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.checked[chatID] == nil {
		s.checked[chatID] = map[string]bool{}
	}
	s.checked[chatID][toolID] = true
}

func (s *Service) wasChecked(chatID, toolID string) bool {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return s.checked[chatID][toolID]
}

func (s *Service) forgetChecks(chatID string) {
	s.pmu.Lock()
	delete(s.checked, chatID)
	s.pmu.Unlock()
}

func (s *Service) updateMessage(chatID, messageID string, fn func(*Chat, *Message)) error {
	_, err := s.update(chatID, func(c *Chat) error {
		for i := range c.Messages {
			if c.Messages[i].ID == messageID {
				fn(c, &c.Messages[i])
				return nil
			}
		}
		return errors.New("message not found")
	})
	return err
}

func setApproval(m *Message, id string, fn func(*Approval)) {
	for i := range m.Approvals {
		if m.Approvals[i].ID == id {
			fn(&m.Approvals[i])
		}
	}
}

// permission answers the hook for one tool call: {"decision":"allow"} or
// {"decision":"deny","reason":…}.
func (s *Service) permission(ctx context.Context, chat Chat, params map[string]any) (any, error) {
	deny := func(reason string) (any, error) { return map[string]any{"decision": "deny", "reason": reason}, nil }
	messageID := s.runningMessage(chat.ID)
	if messageID == "" {
		return deny("This Relay conversation has no running turn.")
	}
	tool := text(params["tool_name"])
	input := obj(params["tool_input"])
	toolID := text(params["tool_use_id"])
	checkScope := func() error {
		if chat.ProjectID == "" {
			return nil
		}
		name, ok := strings.CutPrefix(tool, "mcp__relay__")
		if !ok {
			return errors.New("project orchestrators use scoped Relay tools only")
		}
		_, err := s.toolScope(chat, name, input)
		return err
	}
	if err := checkScope(); err != nil {
		return deny(err.Error())
	}
	v := classify(tool, input, s.confirmRules())
	// A step allowed to run that could change the task's checkout first reserves it.
	allow := func() (any, error) {
		if err := s.claimFor(ctx, chat, tool, input); err != nil {
			return deny("This step could change the task's checkout, and it did not run: " + strings.TrimRight(err.Error(), ". ") + ". Read-only steps still work: answer from what you can read, or tell the person what you would change.")
		}
		s.markChecked(chat.ID, toolID)
		return map[string]any{"decision": "allow"}, nil
	}
	if v.Decision == verdictAllow {
		return allow()
	}
	current, err := s.Get(chat.ID)
	if err != nil {
		return deny("Relay could not read this conversation.")
	}
	approval := Approval{ID: uuid(), ToolID: toolID, Tool: tool, Rule: v.Rule, Reason: v.Reason, Command: text(input["command"]), Cwd: text(params["cwd"]), CreatedAt: now()}
	if approval.Command == "" {
		approval.Input = input
	}
	if raw, _ := json.Marshal(input); len(raw) > 20000 {
		approval.Input = trim(string(raw), 20000)
	}
	var step *gatedStep
	if tool == "mcp__relay__run_task_action" && gatedOperations[text(input["action"])] != "" && v.Decision == verdictConfirm {
		items, err := s.previewGated(ctx, chat, input)
		if err != nil {
			return deny("Relay did not ask the person, because this decision cannot be taken now: " + err.Error())
		}
		step = &gatedStep{input: canonical(input), approvalID: approval.ID, items: items}
		approval.Preview = map[string]any{"operation": gatedOperations[text(input["action"])], "items": items}
		s.recordGated(chat.ID, step)
	}
	if v.Decision == verdictBlock {
		approval.Status, approval.DecidedAt = "blocked", now()
		_ = s.updateMessage(chat.ID, messageID, func(_ *Chat, m *Message) { m.Approvals = append(m.Approvals, approval) })
		return deny("Relay blocks this step in chats: " + v.Reason + " Do not try another way to do it; tell the person what you would have run.")
	}
	// The person's own decisions (approve, accept, publish, resolve, delete) always ask: final
	// acceptance stays with them, so "allow for this chat" never covers one.
	for _, rule := range current.Allowed {
		if step == nil && rule == v.Rule {
			approval.Status, approval.Note, approval.DecidedAt = "allowed", "Allowed for this chat", now()
			if step != nil {
				s.allowGated(chat.ID, approval.ID, nil)
			}
			_ = s.updateMessage(chat.ID, messageID, func(_ *Chat, m *Message) { m.Approvals = append(m.Approvals, approval) })
			return allow()
		}
	}
	approval.Status = "pending"
	answer := make(chan decision, 1)
	s.pmu.Lock()
	s.waiting[approval.ID] = waiter{chatID: chat.ID, messageID: messageID, answer: answer}
	s.pmu.Unlock()
	if err = s.updateMessage(chat.ID, messageID, func(_ *Chat, m *Message) { m.Approvals = append(m.Approvals, approval) }); err != nil {
		s.pmu.Lock()
		delete(s.waiting, approval.ID)
		s.pmu.Unlock()
		return deny("Relay could not record this step for confirmation.")
	}
	timer := time.NewTimer(permissionTimeout)
	defer timer.Stop()
	finish := func(status, note string) {
		s.pmu.Lock()
		_, still := s.waiting[approval.ID]
		delete(s.waiting, approval.ID)
		s.pmu.Unlock()
		if still {
			_ = s.updateMessage(chat.ID, messageID, func(_ *Chat, m *Message) {
				setApproval(m, approval.ID, func(a *Approval) { a.Status, a.Note, a.DecidedAt = status, note, now() })
			})
		}
	}
	select {
	case d := <-answer:
		if d.allow {
			if err := checkScope(); err != nil {
				return deny(err.Error())
			}
			return allow()
		}
		reason := "The person declined this step."
		if d.note != "" {
			reason += " Their reason: " + strings.TrimRight(d.note, ".!? ") + "."
		}
		return deny(reason + " Do not retry it or do it another way; continue without it or ask what they want.")
	case <-timer.C:
		finish("expired", "No answer in time")
		return deny("The person did not answer the confirmation in time, so the step did not run. Say what is waiting and stop.")
	case <-ctx.Done():
		finish("cancelled", "The turn stopped")
		return deny("The turn was stopped.")
	}
}

type waiter struct {
	chatID, messageID string
	answer            chan decision
}

// DecidePermission is the person's answer to a pending step: allow, always (allow this rule for
// the rest of the chat) or deny, with an optional reason.
func (s *Service) DecidePermission(id string, body map[string]any) (ChatView, error) {
	if err := checkFields(body, "approvalId", "decision", "reason", "selected"); err != nil {
		return ChatView{}, err
	}
	approvalID, choice := text(body["approvalId"]), text(body["decision"])
	note := strings.TrimSpace(text(body["reason"]))
	if choice != "allow" && choice != "always" && choice != "deny" {
		return ChatView{}, errors.New("choose allow, always or deny")
	}
	if len(note) > 2000 {
		return ChatView{}, errors.New("keep the reason under 2000 characters")
	}
	// selected narrows a confirmation for several tasks to the ones the person kept checked.
	var selected []string
	if raw, given := body["selected"]; given {
		items, ok := raw.([]any)
		if !ok || len(items) > 50 {
			return ChatView{}, errors.New("selected lists task ids")
		}
		selected = []string{}
		for _, item := range items {
			selected = append(selected, text(item))
		}
		if len(selected) == 0 && choice != "deny" {
			return ChatView{}, errors.New("select at least one task, or deny")
		}
	}
	s.pmu.Lock()
	w, ok := s.waiting[approvalID]
	if ok && w.chatID == id {
		delete(s.waiting, approvalID)
	}
	s.pmu.Unlock()
	if !ok || w.chatID != id {
		return ChatView{}, errors.New("this step is no longer waiting for an answer")
	}
	if choice == "always" && s.isGated(id, approvalID) {
		choice = "allow"
	}
	status := map[string]string{"allow": "allowed", "always": "allowed", "deny": "denied"}[choice]
	if choice != "deny" {
		s.allowGated(id, approvalID, selected)
	}
	err := s.updateMessage(id, w.messageID, func(c *Chat, m *Message) {
		setApproval(m, approvalID, func(a *Approval) {
			a.Status, a.Note, a.DecidedAt, a.Remember = status, note, now(), choice == "always"
			if selected != nil && a.Preview != nil {
				for _, item := range array(a.Preview["items"]) {
					row := obj(item)
					row["selected"] = contains(selected, text(row["taskId"]))
				}
			}
			if choice == "always" {
				known := false
				for _, rule := range c.Allowed {
					known = known || rule == a.Rule
				}
				if !known && a.Rule != "" {
					c.Allowed = append(c.Allowed, a.Rule)
				}
			}
		})
	})
	w.answer <- decision{allow: choice != "deny", note: note}
	if err != nil {
		return ChatView{}, err
	}
	return s.view(id)
}

// hookSettings installs the PreToolUse hook the operator's Claude CLI runs, as one shell command line
// with every argument quoted.
func (s *Service) hookSettings(socket, capability string) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	command := quote(s.Worker) + " --internal-assistant-hook " + quote(socket) + " " + quote(capability)
	raw, _ := json.Marshal(map[string]any{
		"disableAllHooks": false,
		"hooks":           map[string]any{"PreToolUse": []any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": command, "timeout": hookTimeoutSeconds}}}}},
	})
	return string(raw)
}

// HookClient is the hook: it reads the CLI's PreToolUse event, asks Relay and prints the
// decision. Anything unexpected denies the step, so a broken bridge never lets a step through.
func HookClient(args []string, input io.Reader, output, diagnostic io.Writer) int {
	deny := func(reason string) int {
		raw, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}})
		fmt.Fprintln(output, string(raw))
		return 0
	}
	if len(args) != 2 {
		return deny("Relay's confirmation hook is misconfigured; the step did not run.")
	}
	socket, capability := args[0], args[1]
	data, err := io.ReadAll(io.LimitReader(input, 4*1024*1024))
	var event map[string]any
	if err != nil || json.Unmarshal(data, &event) != nil {
		return deny("Relay could not read this step; it did not run.")
	}
	request, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "relay/permission", "params": map[string]any{"tool_name": event["tool_name"], "tool_input": event["tool_input"], "tool_use_id": event["tool_use_id"], "cwd": event["cwd"]}})
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Duration(hookTimeoutSeconds-30) * time.Second}
	r, _ := http.NewRequest("POST", "http://relay/permission", bytes.NewReader(request))
	r.Header.Set("Authorization", "Bearer "+capability)
	r.Header.Set("Content-Type", "application/json")
	response, err := client.Do(r)
	if err != nil {
		fmt.Fprintln(diagnostic, "Relay confirmation unavailable")
		return deny("Relay could not check this step, so it did not run.")
	}
	defer response.Body.Close()
	var reply struct {
		Result struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		} `json:"result"`
	}
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1024*1024))
	if response.StatusCode != 200 || json.Unmarshal(body, &reply) != nil {
		return deny("Relay could not check this step, so it did not run.")
	}
	if reply.Result.Decision == "allow" {
		return 0
	}
	reason := reply.Result.Reason
	if reason == "" {
		reason = "Relay did not allow this step."
	}
	return deny(reason)
}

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
// is recorded on the message as a pending approval and shown with exactly what will run. Relay
// waits a moment for the answer; after that the agent is told to go on with other work, and the
// ask stays open. It survives the turn ending and Relay restarting. An answer given later is used
// once, for exactly that call, and only while what it acts on is unchanged (askstate.go); if the
// turn is over, allowing the step continues the chat. Stopping the turn withdraws its asks.

// Approval is one step that needed the person: pending, allowed, denied, blocked (never allowed)
// or cancelled (withdrawn before an answer).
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
	// Steps say what will happen, where and whether it can be undone. Scopes are how widely the
	// person may let steps like these run for a while; empty means only this once.
	Steps  []askStep `json:"steps,omitempty"`
	Scopes []string  `json:"scopes,omitempty"`
	// Trust is the command the person may stop being asked about, exactly as it would be saved.
	Trust string `json:"trust,omitempty"`
	// Pin identifies the call and State what it acts on. Undelivered is an answer the agent has
	// not used yet; Continued says the chat was already continued for it.
	Pin         string `json:"pin,omitempty"`
	State       string `json:"state,omitempty"`
	Undelivered bool   `json:"undelivered,omitempty"`
	Continued   bool   `json:"continued,omitempty"`
	// Preview is the artefact a gated Relay decision acts on (operator_gates.go): one item per task.
	Preview   map[string]any `json:"preview,omitempty"`
	CreatedAt string         `json:"createdAt"`
	DecidedAt string         `json:"decidedAt,omitempty"`
}

type decision struct {
	allow bool
	note  string
}

// permissionPatience is how long a step waits before the agent goes on with other work.
// permissionTimeout is how long it waits when the agent comes back to it with nothing else to do;
// the hook's own timeout is longer.
var (
	permissionPatience = 45 * time.Second
	permissionTimeout  = 15 * time.Minute
)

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
	cwd := text(params["cwd"])
	trusted, _ := s.Trusted()
	v := classifyIn(tool, input, checkContext{rules: s.confirmRules(), kept: kept(ctx, cwd), strict: s.asksUnfamiliar(), trusted: trusted, installed: installed(s.searchPath(), cwd), inside: inside(cwd)})
	// A step allowed to run that could change the task's checkout first reserves it.
	allow := func() (any, error) {
		if err := s.claimFor(ctx, chat, tool, input); err != nil {
			return deny("This step could change the task's checkout, and it did not run: " + strings.TrimRight(err.Error(), ". ") + ". Read-only steps still work: answer from what you can read, or tell the person what you would change.")
		}
		s.markChecked(chat.ID, toolID)
		return map[string]any{"decision": "allow"}, nil
	}
	v = stricter(v, s.reachesRelay(text(input["command"])))
	if v.Decision == verdictAllow {
		return allow()
	}
	steps := s.withoutOwnAddress(v.Steps)
	approval := Approval{ID: uuid(), ToolID: toolID, Tool: tool, Rule: v.Rule, Reason: v.Reason, Steps: steps, Command: text(input["command"]), Cwd: cwd, Pin: digest(approvalPin(tool, input) + "\x00" + cwd), CreatedAt: now()}
	if approval.Command == "" {
		approval.Input = input
	}
	if raw, _ := json.Marshal(input); len(raw) > 20000 {
		approval.Input = trim(string(raw), 20000)
	}
	record := func() error {
		return s.updateMessage(chat.ID, messageID, func(_ *Chat, m *Message) { m.Approvals = append(m.Approvals, approval) })
	}
	if v.Decision == verdictBlock {
		approval.Status, approval.DecidedAt = "blocked", now()
		_ = record()
		if v.Fix != "" {
			return deny(v.Fix)
		}
		return deny("Relay blocks this step in chats: " + v.Reason + " Do not try another way to do it; tell the person what you would have run.")
	}
	var step *gatedStep
	if tool == "mcp__relay__run_task_action" && gatedOperations[text(input["action"])] != "" {
		items, err := s.previewGated(ctx, chat, input)
		if err != nil {
			return deny("Relay did not ask the person, because this decision cannot be taken now: " + err.Error())
		}
		step = &gatedStep{input: canonical(input), approvalID: approval.ID, items: items}
		approval.Preview = map[string]any{"operation": gatedOperations[text(input["action"])], "items": items}
		approval.State = gatedState(items)
	} else {
		// The person's own decisions always ask; only steps that stay here can be remembered.
		if note, ok := s.remembered(chat, steps); ok {
			approval.Status, approval.Note, approval.DecidedAt = "allowed", note, now()
			_ = record()
			return allow()
		}
		approval.State = askState(ctx, cwd, tool, input, steps)
		approval.Trust = offeredTrust(steps)
		if lasting(steps) {
			targets := s.grantTargets(chat)
			for _, scope := range []string{scopeTask, scopeProject, scopeChat} {
				if _, ok := targets[scope]; ok {
					approval.Scopes = append(approval.Scopes, scope)
				}
			}
		}
	}
	refused := func(note string) (any, error) {
		reason := "The person declined this step."
		if note != "" {
			reason += " Their reason: " + strings.TrimRight(note, ".!? ") + "."
		}
		return deny(reason + " Do not retry it or do it another way; continue without it or ask what they want.")
	}
	// The same call may already have been asked about: use its answer, or keep waiting for it.
	earlier, open := s.takeEarlier(chat.ID, approval)
	if step != nil {
		if earlier != nil {
			step.approvalID = earlier.ID
		}
		s.recordGated(chat.ID, step)
	}
	if earlier != nil && !open {
		if earlier.Status == "denied" {
			return refused(earlier.Note)
		}
		if step != nil {
			s.allowGated(chat.ID, earlier.ID, selectedTasks(*earlier))
		}
		if err := checkScope(); err != nil {
			return deny(err.Error())
		}
		return allow()
	}
	patience := permissionPatience
	answer := make(chan decision, 1)
	if earlier != nil {
		approval, patience = *earlier, permissionTimeout
	} else {
		approval.Status = "pending"
	}
	s.pmu.Lock()
	s.waiting[approval.ID] = waiter{chatID: chat.ID, answer: answer}
	s.pmu.Unlock()
	// stopWaiting reports whether the ask was still open.
	stopWaiting := func() bool {
		s.pmu.Lock()
		defer s.pmu.Unlock()
		_, still := s.waiting[approval.ID]
		delete(s.waiting, approval.ID)
		return still
	}
	if earlier == nil {
		if err := record(); err != nil {
			stopWaiting()
			return deny("Relay could not record this step for confirmation.")
		}
	} else if current, ok := s.approval(chat.ID, approval.ID); ok && current.Status != "pending" && stopWaiting() {
		// Answered between looking it up and starting to wait: take that answer.
		return s.permission(ctx, chat, params)
	}
	timer := time.NewTimer(patience)
	defer timer.Stop()
	answered := func(d decision) (any, error) {
		if !d.allow {
			return refused(d.note)
		}
		if err := checkScope(); err != nil {
			return deny(err.Error())
		}
		return allow()
	}
	select {
	case d := <-answer:
		return answered(d)
	case <-timer.C:
		if !stopWaiting() {
			return answered(<-answer)
		}
		if earlier != nil {
			return deny("The person has still not answered, so the step did not run. Finish your turn now and say what is waiting. The request stays open, and Relay continues this chat when they allow it.")
		}
		return deny("The person has not answered yet, so the step did not run. The request stays open; do not ask about it again. Go on with everything that does not depend on it. When nothing else is left, make exactly the same call once more: if they have allowed it by then, it runs.")
	case <-ctx.Done():
		if stopWaiting() && !s.closing() {
			s.setApprovals(chat.ID, func(a *Approval) bool { return a.ID == approval.ID }, func(a *Approval) {
				a.Status, a.Note, a.DecidedAt = "cancelled", "The turn stopped", now()
			})
		}
		return deny("The turn was stopped.")
	}
}

func (s *Service) closing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// setApprovals changes every matching ask of a chat, in whichever message it was made.
func (s *Service) setApprovals(chatID string, match func(*Approval) bool, change func(*Approval)) {
	_, _ = s.update(chatID, func(c *Chat) error {
		found := false
		for i := range c.Messages {
			for j := range c.Messages[i].Approvals {
				if a := &c.Messages[i].Approvals[j]; match(a) {
					change(a)
					found = true
				}
			}
		}
		if !found {
			return errNothingChanged
		}
		return nil
	})
}

var errNothingChanged = errors.New("nothing to change")

func (s *Service) approval(chatID, id string) (Approval, bool) {
	chat, err := s.Get(chatID)
	if err != nil {
		return Approval{}, false
	}
	for _, m := range chat.Messages {
		for _, a := range m.Approvals {
			if a.ID == id {
				return a, true
			}
		}
	}
	return Approval{}, false
}

// takeEarlier finds an earlier ask for exactly this call. open means it still waits for an
// answer; otherwise its answer is taken here, once. An ask about something that has changed since
// is withdrawn, so the person is asked about what is there now.
func (s *Service) takeEarlier(chatID string, call Approval) (earlier *Approval, open bool) {
	s.pmu.Lock()
	live := map[string]bool{}
	for id := range s.waiting {
		live[id] = true
	}
	s.pmu.Unlock()
	s.setApprovals(chatID, func(a *Approval) bool {
		return a.Pin == call.Pin && !live[a.ID] && (a.Status == "pending" || a.Undelivered)
	}, func(a *Approval) {
		decided, _ := time.Parse(time.RFC3339Nano, a.DecidedAt)
		switch {
		case a.Status == "denied" && earlier == nil:
			a.Undelivered = false
			copied := *a
			earlier, open = &copied, false
		case a.State == "" || a.State != call.State || a.Status != "pending" && time.Since(decided) > answerLifetime:
			if a.Status == "pending" {
				a.Status, a.Note, a.DecidedAt = "cancelled", "What it acts on changed; asked again", now()
			}
			a.Undelivered = false
		case earlier == nil:
			open = a.Status == "pending"
			a.Undelivered = false
			copied := *a
			earlier = &copied
		}
	})
	return earlier, open
}

func selectedTasks(a Approval) []string {
	items := array(a.Preview["items"])
	ids := []string{}
	for _, item := range items {
		if row := obj(item); row["selected"] == true {
			ids = append(ids, text(row["taskId"]))
		}
	}
	return ids
}

type waiter struct {
	chatID string
	answer chan decision
}

// DecidePermission is the person's answer to one waiting step, or to several shown together:
// allow, remember (allow, and let steps like it run for a while within scope), trust (allow, and
// stop asking only because this command is not recognised) or deny, with an
// optional reason.
func (s *Service) DecidePermission(id string, body map[string]any) (ChatView, error) {
	if err := checkFields(body, "approvalId", "approvalIds", "decision", "scope", "trust", "reason", "selected"); err != nil {
		return ChatView{}, err
	}
	choice, scope := text(body["decision"]), text(body["scope"])
	note := strings.TrimSpace(text(body["reason"]))
	if choice != "allow" && choice != "remember" && choice != "trust" && choice != "deny" {
		return ChatView{}, errors.New("choose allow, remember, trust or deny")
	}
	if (scope != "") != (choice == "remember") {
		return ChatView{}, errors.New("choose what a remembered answer covers")
	}
	if len(note) > 2000 {
		return ChatView{}, errors.New("keep the reason under 2000 characters")
	}
	ids := []string{}
	if rows, ok := body["approvalIds"].([]any); ok && body["approvalId"] == nil && len(rows) > 0 && len(rows) <= 50 {
		for _, row := range rows {
			if contains(ids, text(row)) {
				return ChatView{}, errors.New("a step is listed twice")
			}
			ids = append(ids, text(row))
		}
	} else if body["approvalIds"] == nil && text(body["approvalId"]) != "" {
		ids = append(ids, text(body["approvalId"]))
	} else {
		return ChatView{}, errors.New("choose the steps to answer")
	}
	// selected narrows a confirmation for several tasks to the ones the person kept checked.
	var selected []string
	if raw, given := body["selected"]; given {
		items, ok := raw.([]any)
		if !ok || len(items) > 50 || len(ids) != 1 {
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
	chat, err := s.Get(id)
	if err != nil {
		return ChatView{}, err
	}
	steps := []askStep{}
	trust := text(body["trust"])
	if (trust != "") != (choice == "trust") || choice == "trust" && len(ids) != 1 {
		return ChatView{}, errors.New("choose one command to trust")
	}
	for _, approvalID := range ids {
		a, ok := s.approval(id, approvalID)
		if !ok || a.Status != "pending" {
			return ChatView{}, errors.New("this step is no longer waiting for an answer")
		}
		if a.Preview != nil && len(ids) > 1 {
			return ChatView{}, errors.New("answer each Relay decision on its own")
		}
		if choice == "remember" && (!contains(a.Scopes, scope) || a.Preview != nil || !lasting(a.Steps)) {
			return ChatView{}, errors.New("this step needs your answer every time")
		}
		if choice == "trust" && (a.Preview != nil || trust != a.Trust || trust != offeredTrust(a.Steps)) {
			return ChatView{}, errors.New("this command needs your answer every time")
		}
		steps = append(steps, a.Steps...)
	}
	if choice == "trust" {
		if _, err := s.editTrusted("", trust); err != nil {
			return ChatView{}, err
		}
	}
	if choice == "remember" {
		if err := s.remember(chat, steps, scope); err != nil {
			return ChatView{}, err
		}
	}
	status := map[string]string{"allow": "allowed", "remember": "allowed", "trust": "allowed", "deny": "denied"}[choice]
	taken := map[string]chan decision{}
	s.pmu.Lock()
	for _, approvalID := range ids {
		if w, ok := s.waiting[approvalID]; ok && w.chatID == id {
			taken[approvalID] = w.answer
			delete(s.waiting, approvalID)
		}
	}
	s.pmu.Unlock()
	_, err = s.update(id, func(c *Chat) error {
		found := 0
		for i := range c.Messages {
			for j := range c.Messages[i].Approvals {
				a := &c.Messages[i].Approvals[j]
				if !contains(ids, a.ID) {
					continue
				}
				if a.Status != "pending" {
					return errors.New("this step is no longer waiting for an answer")
				}
				found++
				a.Status, a.Note, a.DecidedAt, a.Remember = status, note, now(), choice == "remember"
				a.Undelivered = taken[a.ID] == nil
				if selected != nil && a.Preview != nil {
					for _, item := range array(a.Preview["items"]) {
						row := obj(item)
						row["selected"] = contains(selected, text(row["taskId"]))
					}
				}
			}
		}
		if found != len(ids) {
			return errors.New("this step is no longer waiting for an answer")
		}
		return nil
	})
	for approvalID, answer := range taken {
		if err == nil && choice != "deny" {
			s.allowGated(id, approvalID, selected)
		}
		answer <- decision{allow: choice != "deny" && err == nil, note: note}
	}
	if err != nil {
		return ChatView{}, err
	}
	if choice != "deny" {
		s.mu.Lock()
		s.continueLocked(id)
		s.mu.Unlock()
	}
	return s.view(id)
}

// continueLocked starts a turn for steps the person allowed after the agent had stopped waiting.
// While the chat is still answering, the agent finds the answer itself; this runs again when that
// turn ends. Each answer continues the chat at most once. The caller holds s.mu.
func (s *Service) continueLocked(id string) {
	if s.closed || s.jobs[id] != nil || s.turns[id] != "" {
		return
	}
	var message *Message
	_, _ = s.update(id, func(c *Chat) error {
		lines := []string{}
		last := Message{}
		for i := range c.Messages {
			if c.Messages[i].Status == "queued" {
				return errNothingChanged
			}
			last = c.Messages[i]
			for j := range c.Messages[i].Approvals {
				a := &c.Messages[i].Approvals[j]
				if a.Status != "allowed" || !a.Undelivered || a.Continued {
					continue
				}
				a.Continued = true
				line := "- " + a.Reason
				if a.Command != "" {
					line += ": `" + clip(a.Command, 500) + "`"
				}
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 || len(c.Messages) >= 200 {
			return errNothingChanged
		}
		message = &Message{ID: uuid(), Question: "I allowed what was waiting:\n\n" + strings.Join(lines, "\n") + "\n\nMake exactly the same call again now, then carry on from there.", Status: "running", Provider: "claude", Model: last.Model, Effort: last.Effort, CreatedAt: now(), Mentions: []string{}, ToolCalls: []ToolCall{}}
		c.Messages = append(c.Messages, *message)
		return nil
	})
	if message != nil {
		s.launchLocked(id, *message)
	}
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

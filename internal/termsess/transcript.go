// Package termsess is what Alcove needs of a terminal session (ADR 0014)
// apart from drawing it: reading the agent's own transcript into the
// conversation's entries, the hooks' local socket, how the program is
// started, and the records kept for the session repository (ADR 0013).
//
// It knows nothing of the UI toolkit nor of the pseudo-terminal, so it is
// tested on transcripts and hook payloads alone.
package termsess

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Programs a terminal session runs.
const (
	Claude = "claude"
	Codex  = "codex"
	Agy    = "agy"
	Shell  = "shell"
)

// Title is what the window calls a program.
func Title(program string) string {
	switch program {
	case Claude:
		return "Claude Code"
	case Codex:
		return "Codex"
	case Agy:
		return "Antigravity CLI"
	case Shell, "":
		return "终端"
	}
	titlesMu.RLock()
	t, ok := titles[program]
	titlesMu.RUnlock()
	if ok {
		return t
	}
	return program
}

var (
	titlesMu sync.RWMutex
	titles   = map[string]string{}
)

// RegisterTitle names another agent a terminal session may run (the agent
// page's catalog).
func RegisterTitle(program, title string) {
	titlesMu.Lock()
	titles[program] = title
	titlesMu.Unlock()
}

// Rich reports whether Alcove reads program's transcript and so draws its
// conversation view: Claude Code, Codex and Antigravity CLI. Any other
// agent runs in the terminal view alone, as the login shell does.
func Rich(program string) bool { return program == Claude || program == Codex || program == Agy }

// Conversation is a transcript folded into the conversation's entries. Feed
// it the transcript's lines in order; it is not safe for concurrent use.
type Conversation struct {
	Program string
	// Entries in the order the conversation shows them.
	Entries []*events.Entry
	// Title is the session's title as the transcript names it ("" until it
	// does).
	Title string
	// SessionID is the agent's session id as the transcript gives it.
	SessionID string
	// Cwd is the working directory the transcript names (codex's
	// session_meta).
	Cwd string
	// Running is set while a turn is under way, as far as the transcript
	// tells (codex's task_started and task_complete); claude's transcript
	// does not, and its hooks do.
	Running bool
	// Lines counts the lines fed; Typed those that are JSON objects with a
	// type, the shape of either program's lines; Known those of a type this
	// version reads or knowingly skips.
	Lines, Typed, Known int

	codexMessages map[string]*events.Entry
	codexExec     map[string]bool          // wrapper call IDs, never the source of command details
	tools         map[string]*events.Entry // by call id
	toolOutcomes  map[string]string        // structured non-execution outcomes by call id
	children      map[string]*Conversation // Claude sidechains keyed by parent tool use
	agyPending    []*events.Entry          // agy tool calls awaiting their GENERIC result steps
	n             int
	uidCounts     map[string]int
}

// NewConversation returns an empty conversation of program's transcript.
func NewConversation(program string) *Conversation {
	return &Conversation{Program: program, tools: map[string]*events.Entry{}, toolOutcomes: map[string]string{}}
}

// Unreadable reports whether the transcript is not one this version reads:
// several lines, none of them in its shape (ADR 0014 决定 3). Line types
// it does not know are not enough: each version adds some (claude 2.1
// starts its transcripts with mode, permission-mode, session-owner…).
func (c *Conversation) Unreadable() bool { return c.Lines >= 3 && c.Typed == 0 }

// Call is the tool call with id, or nil.
func (c *Conversation) Call(id string) *events.Entry { return c.tools[id] }

// PermissionOutcome reports the outcome of a delegated approval once the
// transcript identifies its result. A command that ran can still fail.
func (c *Conversation) PermissionOutcome(id string) string {
	call := c.Call(id)
	if call == nil {
		return ""
	}
	if outcome := c.toolOutcomes[id]; outcome != "" {
		return outcome
	}
	if !call.Done {
		return ""
	}
	if call.IsError && call.Result == InterruptedResult {
		return "unknown"
	}
	return "allow"
}

func (c *Conversation) add(e *events.Entry) *events.Entry {
	c.n++
	e.Key = fmt.Sprintf("t%d", c.n)
	if e.UID == "" {
		// Derive identity from the parsed record, not its position, so
		// re-reading a rotated or extended transcript keeps source keys.
		h := sha256.Sum256([]byte(c.Program + "\x00" + string(e.Kind) + "\x00" + e.CallID + "\x00" + e.ToolName + "\x00" + e.Args + "\x00" + e.Text))
		base := hex.EncodeToString(h[:8])
		if c.uidCounts == nil {
			c.uidCounts = map[string]int{}
		}
		idx := c.uidCounts[base]
		c.uidCounts[base] = idx + 1
		e.UID = "term:" + base + ":" + strconv.Itoa(idx)
	}
	c.Entries = append(c.Entries, e)
	return e
}

// Feed folds one line of the transcript in; it reports whether the
// conversation changed.
func (c *Conversation) Feed(line []byte) bool {
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		return false
	}
	c.Lines++
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &head) != nil || head.Type == "" {
		return false
	}
	c.Typed++
	switch c.Program {
	case Claude:
		return c.claude(head.Type, line)
	case Codex:
		return c.codex(head.Type, line)
	case Agy:
		return c.agy(head.Type, line)
	}
	return false
}

// claudeTypes are the line types Claude Code writes that the conversation
// either shows or knowingly skips.
var claudeTypes = map[string]bool{"user": true, "assistant": true, "summary": true, "custom-title": true, "system": true,
	"attachment": true, "file-history-snapshot": true, "queue-operation": true, "last-prompt": true, "agent-name": true}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
	// Source is an image's: base64 data of a media type.
	Source struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"source"`
}

func (c *Conversation) claude(typ string, line []byte) bool {
	if claudeTypes[typ] {
		c.Known++
	}
	var l struct {
		SessionID        string `json:"sessionId"`
		ToolDenialKind   string `json:"toolDenialKind"`
		IsSidechain      bool   `json:"isSidechain"`
		ParentTool       string `json:"parentToolUseID"`
		ParentID         string `json:"parent_tool_use_id"`
		IsMeta           bool   `json:"isMeta"`
		IsCompactSummary bool   `json:"isCompactSummary"`
		CustomTitle      string `json:"customTitle"`
		Summary          string `json:"summary"`
		Message          struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	if l.SessionID != "" && c.SessionID == "" {
		c.SessionID = l.SessionID
	}
	switch typ {
	case "custom-title":
		if l.CustomTitle != "" && l.CustomTitle != c.Title {
			c.Title = l.CustomTitle
			return true
		}
		return false
	case "summary":
		if c.Title == "" && l.Summary != "" {
			c.Title = l.Summary
			return true
		}
		return false
	case "user", "assistant":
	default:
		return false
	}
	var text string
	var blocks []claudeBlock
	if json.Unmarshal(l.Message.Content, &text) != nil {
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return false
		}
	} else {
		blocks = []claudeBlock{{Type: "text", Text: text}}
	}
	if l.IsSidechain {
		id := l.ParentTool
		if id == "" {
			id = l.ParentID
		}
		return c.sidechain(id, typ, blocks, l.IsMeta)
	}
	if l.IsCompactSummary {
		c.add(&events.Entry{Kind: events.Compaction, Text: textOfClaude(blocks), Done: true})
		return true
	}
	changed := false
	if typ == "user" {
		var said []string
		var images [][]byte
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if !l.IsMeta && strings.HasPrefix(strings.TrimSpace(b.Text), "[Request interrupted by user") && c.interrupted() {
					changed = true
				}
				if t := userText(b.Text, l.IsMeta); t != "" {
					said = append(said, t)
				}
			case "image":
				if img := decodeImage(b.Source.Type, b.Source.Data); img != nil {
					images = append(images, img)
				} else {
					said = append(said, "［图片］")
				}
			case "tool_result":
				if t := c.tools[b.ToolUseID]; t != nil {
					t.Result, t.IsError, t.Done = claudeResult(b.Content), b.IsError, true
					if b.IsError && l.ToolDenialKind != "" {
						if l.ToolDenialKind == "user-rejected" {
							c.toolOutcomes[b.ToolUseID] = "deny"
						} else {
							c.toolOutcomes[b.ToolUseID] = "unknown"
						}
					}
					if t.Agent != "" {
						t.AgentStatus, t.AgentResult = "ok", t.Result
						if b.IsError {
							t.AgentStatus = "error"
						}
						delete(c.children, t.Agent)
					}
					changed = true
				}
			}
		}
		if len(said) > 0 || len(images) > 0 {
			c.add(&events.Entry{Kind: events.User, Text: strings.Join(said, "\n"), Images: images})
			changed = true
		}
		return changed
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			c.add(&events.Entry{Kind: events.Assistant, Text: b.Text})
			changed = true
		case "thinking":
			// Thinking kept only as a signature has no text to show.
			if strings.TrimSpace(b.Thinking) == "" {
				continue
			}
			c.add(&events.Entry{Kind: events.Reasoning, Text: b.Thinking, Done: true})
			changed = true
		case "tool_use":
			t := c.add(&events.Entry{Kind: events.Tool, ToolName: b.Name, Args: string(b.Input)})
			if b.ID != "" {
				c.tools[b.ID] = t
			}
			if b.Name == "Task" || b.Name == "Agent" {
				t.Agent, t.AgentStatus = b.ID, "running"
				if c.children == nil {
					c.children = map[string]*Conversation{}
				}
				c.children[b.ID] = NewConversation(c.Program)
			}
			changed = true
		}
	}
	return changed
}

// InterruptedResult is the result of a call its turn was stopped in.
const InterruptedResult = "没有结果（这一轮已中断）"

// interrupted ends the calls of a turn the user stopped: those without a
// result never get one, though the program keeps running. It reports
// whether any was open.
func (c *Conversation) interrupted() bool {
	open := false
	for _, t := range c.tools {
		if t.Done {
			continue
		}
		t.Done, t.IsError = true, true
		if t.Result == "" {
			t.Result = InterruptedResult
		}
		if t.Agent != "" && t.AgentStatus == "running" {
			t.AgentStatus = "stopped"
		}
		delete(c.children, t.Agent)
		open = true
	}
	return open
}

// sidechain keeps tool IDs local to their child. Without a parent ID,
// associate a line only when there is a single possible owner.
func (c *Conversation) sidechain(id, typ string, blocks []claudeBlock, meta bool) bool {
	if id == "" && len(c.children) == 1 {
		for key := range c.children {
			id = key
		}
	}
	child, a := c.children[id], c.tools[id]
	if child == nil || a == nil {
		return false
	}
	changed := false
	for _, b := range blocks {
		switch b.Type {
		case "text":
			kind := events.Assistant
			text := b.Text
			if typ == "user" {
				kind, text = events.User, userText(text, meta)
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			child.add(&events.Entry{Kind: kind, Text: text})
		case "tool_use":
			if b.ID != "" && child.tools[b.ID] != nil {
				continue
			}
			child.tools[b.ID] = child.add(&events.Entry{Kind: events.Tool, CallID: b.ID, ToolName: b.Name, Args: string(b.Input)})
			a.AgentSteps++
			a.AgentTool, a.AgentArgs = b.Name, string(b.Input)
		case "tool_result":
			t := child.tools[b.ToolUseID]
			if t == nil {
				continue
			}
			t.Result, t.IsError, t.Done = claudeResult(b.Content), b.IsError, true
		default:
			continue
		}
		changed = true
	}
	a.AgentEntries = child.Entries
	return changed
}

// userText is what a user line says, as the user said it: Claude Code
// writes the slash commands typed in its TUI as tags, and its own notes
// (meta lines, command output, reminders) as user lines too.
func userText(text string, meta bool) string {
	t := strings.TrimSpace(text)
	if meta || t == "" {
		return ""
	}
	if name, ok := between(t, "<command-name>", "</command-name>"); ok {
		args, _ := between(t, "<command-args>", "</command-args>")
		return strings.TrimSpace(name + " " + args)
	}
	for _, p := range []string{"<local-command-stdout>", "<local-command-stderr>", "<system-reminder>", "<command-message>", "Caveat: "} {
		if strings.HasPrefix(t, p) {
			return ""
		}
	}
	if strings.HasPrefix(t, "[Request interrupted by user") {
		return ""
	}
	return t
}

func between(s, open, close string) (string, bool) {
	_, rest, ok := strings.Cut(s, open)
	if !ok {
		return "", false
	}
	in, _, ok := strings.Cut(rest, close)
	return in, ok
}

func textOfClaude(blocks []claudeBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// claudeResult is a tool_result's content as text: a string, or text
// blocks.
func claudeResult(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			switch b.Type {
			case "text":
				parts = append(parts, b.Text)
			case "image":
				parts = append(parts, "［图片］")
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}

// codexTypes are the line types Codex writes.
var codexTypes = map[string]bool{"session_meta": true, "response_item": true, "event_msg": true, "turn_context": true,
	"compacted": true, "world_state": true, "token_usage_record": true}

func (c *Conversation) codex(typ string, line []byte) bool {
	if codexTypes[typ] {
		c.Known++
	}
	var l struct {
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	var p struct {
		Type      string          `json:"type"`
		Item      json.RawMessage `json:"item"`
		ID        string          `json:"id"`
		Cwd       string          `json:"cwd"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Summary   json.RawMessage `json:"summary"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		CallID    string          `json:"call_id"`
		Status    string          `json:"status"`
		Output    json.RawMessage `json:"output"`
		Message   string          `json:"message"`
		Reason    string          `json:"reason"`
		Phase     string          `json:"phase"`
		Meta      struct {
			Kinds []string `json:"content_item_kinds"`
		} `json:"internal_chat_message_metadata_passthrough"`
	}
	json.Unmarshal(l.Payload, &p)
	switch typ {
	case "session_meta":
		if p.ID != "" {
			c.SessionID = p.ID
		}
		c.Cwd = p.Cwd
		return false
	case "compacted":
		c.add(&events.Entry{Kind: events.Compaction, Text: p.Message, Done: true})
		return true
	case "event_msg":
		switch p.Type {
		case "item_completed":
			return c.codexCompleted(p.Item)
		case "user_message":
			return c.codexUser(p.Message)
		case "exec_command_end", "patch_apply_end":
			if p.CallID != "" && p.Status == "declined" {
				c.toolOutcomes[p.CallID] = "deny"
				return true
			}
		case "task_started":
			c.Running = true
			return true
		case "task_complete":
			c.Running = false
			return true
		case "turn_aborted":
			c.Running = false
			c.interrupted()
			why := "这一轮已中断"
			if p.Reason != "" && p.Reason != "interrupted" {
				why += "：" + p.Reason
			}
			c.add(&events.Entry{Kind: events.Notice, Text: why, Done: true})
			return true
		}
		return false
	case "response_item":
	default:
		return false
	}
	switch p.Type {
	case "message":
		text := codexText(p.Content)
		switch p.Role {
		case "user":
			// The instructions and context Codex puts in user messages
			// are not the user's words.
			for _, k := range p.Meta.Kinds {
				if strings.Contains(k, "instructions") || strings.Contains(k, "context") {
					return false
				}
			}
			return c.codexUser(text, codexImages(p.Content))
		case "assistant":
			if strings.TrimSpace(text) == "" {
				return false
			}
			return c.codexAssistant(p.ID, text)
		}
	case "reasoning":
		var sum []struct {
			Text string `json:"text"`
		}
		json.Unmarshal(p.Summary, &sum)
		var parts []string
		for _, s := range sum {
			if strings.TrimSpace(s.Text) != "" {
				parts = append(parts, s.Text)
			}
		}
		if len(parts) == 0 {
			return false
		}
		c.add(&events.Entry{Kind: events.Reasoning, Text: strings.Join(parts, "\n\n"), Done: true})
		return true
	case "function_call", "custom_tool_call", "local_shell_call":
		args := p.Arguments
		if p.Type == "custom_tool_call" && p.Name == "exec" && p.CallID != "" {
			if c.codexExec == nil {
				c.codexExec = make(map[string]bool)
			}
			c.codexExec[p.CallID] = false
			return false
		}
		if p.Type == "custom_tool_call" {
			key := "input"
			if p.Name == "apply_patch" {
				key = "patch"
			}
			b, _ := json.Marshal(map[string]string{key: p.Input})
			args = string(b)
		}
		t := c.add(&events.Entry{Kind: events.Tool, ToolName: p.Name, Args: codexArgs(p.Name, args)})
		if p.CallID != "" {
			c.tools[p.CallID] = t
		}
		return true
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
		if covered, ok := c.codexExec[p.CallID]; ok {
			delete(c.codexExec, p.CallID)
			if covered {
				return false
			}
			c.tools[p.CallID] = c.add(&events.Entry{Kind: events.Tool, ToolName: "exec", CallID: p.CallID})
		}
		t := c.tools[p.CallID]
		if t == nil {
			return false
		}
		t.Result, t.IsError = codexOutput(p.Output)
		t.Done = true
		return true
	case "compaction":
		c.add(&events.Entry{Kind: events.Compaction, Done: true})
		return true
	}
	return false
}

// codexUser adds what the user said, once: Codex writes it both as a
// response item and as an event.
func (c *Conversation) codexUser(text string, images ...[][]byte) bool {
	text = strings.TrimSpace(text)
	var imgs [][]byte
	if len(images) > 0 {
		imgs = images[0]
	}
	if text == "" || strings.HasPrefix(text, "<environment_context>") || strings.HasPrefix(text, "<user_instructions>") || strings.HasPrefix(text, "# AGENTS.md") {
		return false
	}
	for i := len(c.Entries) - 1; i >= 0; i-- {
		e := c.Entries[i]
		if e.Kind == events.User {
			if e.Text == text {
				return false
			}
			break
		}
		if e.Kind == events.Assistant || e.Kind == events.Tool {
			break
		}
	}
	c.add(&events.Entry{Kind: events.User, Text: text, Images: imgs})
	return true
}

// codexImages are the pictures of a Codex user message (input_image with
// a data URL).
func codexImages(raw json.RawMessage) [][]byte {
	var blocks []struct {
		Type     string `json:"type"`
		ImageURL string `json:"image_url"`
	}
	json.Unmarshal(raw, &blocks)
	var out [][]byte
	for _, b := range blocks {
		if b.Type != "input_image" {
			continue
		}
		if _, data, ok := strings.Cut(b.ImageURL, ";base64,"); ok && strings.HasPrefix(b.ImageURL, "data:") {
			if img := decodeImage("base64", data); img != nil {
				out = append(out, img)
			}
		}
	}
	return out
}

// decodeImage is an image block's bytes, or nil (a URL, bad data, or one
// too large to keep for a thumbnail).
func decodeImage(typ, data string) []byte {
	if typ != "base64" || data == "" || len(data) > 16<<20 {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil
	}
	return b
}

func codexText(raw json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		var s string
		json.Unmarshal(raw, &s)
		return s
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "input_text", "output_text", "text", "Text":
			parts = append(parts, b.Text)
		case "input_image":
			parts = append(parts, "［图片］")
		}
	}
	return strings.Join(parts, "\n")
}

// codexArgs gives a command call its command as one string (Codex's shell
// tool takes an argv), so the step shows it as a command.
func codexArgs(name, args string) string {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return args
	}
	argv, ok := m["command"].([]any)
	if !ok {
		return args
	}
	var parts []string
	for _, a := range argv {
		s, _ := a.(string)
		parts = append(parts, s)
	}
	// bash -lc "<script>" is the script.
	if len(parts) == 3 && (parts[1] == "-lc" || parts[1] == "-c") {
		m["command"] = parts[2]
	} else {
		m["command"] = strings.Join(parts, " ")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return string(b)
}

// codexOutput is a call's output as text and whether it failed: a string,
// a JSON string holding {"output", "metadata": {"exit_code"}}, or content
// items.
func codexOutput(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		if t := codexText(raw); t != "" {
			return t, false
		}
		var o struct {
			Content string `json:"content"`
			Success *bool  `json:"success"`
		}
		if json.Unmarshal(raw, &o) == nil && o.Content != "" {
			return o.Content, o.Success != nil && !*o.Success
		}
		return string(raw), false
	}
	var o struct {
		Output   string `json:"output"`
		Metadata struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if strings.HasPrefix(strings.TrimSpace(s), "{") && json.Unmarshal([]byte(s), &o) == nil && (o.Output != "" || o.Metadata.ExitCode != nil) {
		return o.Output, o.Metadata.ExitCode != nil && *o.Metadata.ExitCode != 0
	}
	return s, false
}

// agyTypes are the step types Antigravity CLI writes to transcript.jsonl.
var agyTypes = map[string]bool{
	"USER_INPUT":       true,
	"PLANNER_RESPONSE": true,
	"GENERIC":          true,
	"SYSTEM_MESSAGE":   true,
}

func (c *Conversation) agy(typ string, line []byte) bool {
	if agyTypes[typ] {
		c.Known++
	}
	var l struct {
		Source    string `json:"source"`
		Status    string `json:"status"`
		Content   string `json:"content"`
		Thinking  string `json:"thinking"`
		ToolCalls []struct {
			Name string                     `json:"name"`
			Args map[string]json.RawMessage `json:"args"`
		} `json:"tool_calls"`
		Media []struct {
			MimeType string `json:"mime_type"`
			URI      string `json:"uri"`
		} `json:"media"`
	}
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	switch typ {
	case "USER_INPUT":
		if l.Source != "" && l.Source != "USER_EXPLICIT" {
			return false
		}
		text := agyUserText(l.Content)
		var images [][]byte
		for _, m := range l.Media {
			if strings.HasPrefix(m.MimeType, "image/") && m.URI != "" {
				if img := readLocalImage(m.URI); img != nil {
					images = append(images, img)
				} else if text == "" {
					text = "［图片］"
				}
			}
		}
		if text == "" && len(images) == 0 {
			return false
		}
		c.Running = true
		c.add(&events.Entry{Kind: events.User, Text: text, Images: images})
		return true
	case "PLANNER_RESPONSE":
		changed := false
		if strings.TrimSpace(l.Thinking) != "" {
			c.add(&events.Entry{Kind: events.Reasoning, Text: l.Thinking, Done: true})
			changed = true
		}
		for _, tc := range l.ToolCalls {
			t := c.add(&events.Entry{Kind: events.Tool, ToolName: tc.Name, Args: agyArgs(tc.Args)})
			c.agyPending = append(c.agyPending, t)
			c.Running = true
			changed = true
		}
		if strings.TrimSpace(l.Content) != "" {
			c.add(&events.Entry{Kind: events.Assistant, Text: l.Content})
			changed = true
		}
		if len(l.ToolCalls) == 0 && l.Status == "DONE" {
			if c.Running {
				c.Running = false
				changed = true
			}
		}
		return changed
	case "GENERIC":
		if l.Status == "CANCELED" {
			c.Running = false
		}
		if len(c.agyPending) == 0 {
			return false
		}
		t := c.agyPending[0]
		if l.Status != "RUNNING" {
			c.agyPending = c.agyPending[1:]
		}
		t.Result = agyGenericResult(l.Content)
		t.IsError = l.Status == "ERROR" || l.Status == "CANCELED"
		if l.Status == "CANCELED" && t.Result == "" {
			t.Result = InterruptedResult
		}
		t.Done = l.Status != "RUNNING"
		if l.Status == "CANCELED" {
			for _, rem := range c.agyPending {
				rem.Done, rem.IsError = true, true
				if rem.Result == "" {
					rem.Result = InterruptedResult
				}
			}
			c.agyPending = nil
		}
		return true
	case "SYSTEM_MESSAGE":
		return false
	}
	return false
}

// agyUserText extracts the user's own message from an Antigravity USER_INPUT
// step, which wraps the prompt in <USER_REQUEST>...</USER_REQUEST>.
func agyUserText(content string) string {
	if inner, ok := between(content, "<USER_REQUEST>", "</USER_REQUEST>"); ok {
		return strings.TrimSpace(inner)
	}
	return strings.TrimSpace(content)
}

// agyGenericResult strips the leading Created At / Completed At timestamp
// lines Antigravity prepends to tool results in transcript.jsonl.
func agyGenericResult(content string) string {
	s := content
	for i := 0; i < 2; i++ {
		if strings.HasPrefix(s, "Created At: ") || strings.HasPrefix(s, "Completed At: ") {
			if _, rest, ok := strings.Cut(s, "\n"); ok {
				s = rest
				continue
			}
		}
		break
	}
	return strings.TrimSpace(s)
}

// agyArgs normalizes Antigravity tool call arguments: each value in
// transcript.jsonl is a JSON-encoded string (e.g. `"\"ls -la\""`), and
// well-known PascalCase keys are mapped to the lowercase names the
// conversation view recognizes for commands, files and diffs.
func agyArgs(raw map[string]json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		var val any
		var s string
		if json.Unmarshal(v, &s) == nil {
			var inner any
			if json.Unmarshal([]byte(s), &inner) == nil {
				val = inner
			} else {
				val = s
			}
		} else if json.Unmarshal(v, &val) != nil {
			val = string(v)
		}
		out[k] = val
		switch k {
		case "CommandLine":
			out["command"] = val
		case "Path":
			out["file_path"] = val
		case "Target":
			out["old_string"] = val
		case "Replacement":
			out["new_string"] = val
		case "Content":
			out["content"] = val
		case "toolSummary":
			out["description"] = val
		case "Query":
			out["query"] = val
		case "Pattern":
			out["pattern"] = val
		case "Url":
			out["url"] = val
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(b)
}

func readLocalImage(path string) []byte {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > 16<<20 {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

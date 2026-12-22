package aivault

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

func obj(x any) object { o, _ := x.(object); return o }
func list(x any) []any { a, _ := x.([]any); return a }
func str(o object, keys ...string) string {
	for _, k := range keys {
		if v, ok := o[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}
func first(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}

func timestamp(x any) time.Time {
	var n float64
	switch v := x.(type) {
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05-07:00"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
		n, _ = strconv.ParseFloat(v, 64)
	case float64:
		n = v
	case int64:
		n = float64(v)
	}
	if n <= 0 {
		return time.Time{}
	}
	if n < 1e11 {
		n *= 1000
	}
	return time.UnixMilli(int64(n))
}
func (s *Session) touch(values ...any) {
	for _, v := range values {
		if t := timestamp(v); t.After(s.Updated) {
			s.Updated = t
		}
	}
}

func localDir(s string) string {
	if strings.HasPrefix(s, "file:") {
		u, err := url.Parse(s)
		if err != nil || u.Host != "" && u.Host != "localhost" {
			return ""
		}
		s = u.Path
		if runtime.GOOS == "windows" {
			s = strings.TrimPrefix(s, "/")
		}
	}
	if !filepath.IsAbs(s) || strings.HasPrefix(filepath.ToSlash(s), "//") {
		return ""
	}
	return filepath.Clean(s)
}

// Ignore tool arguments/results, reasoning, images and injected attachments.
func content(v any) string {
	if text, ok := v.(string); ok {
		return text
	}
	if o := obj(v); o != nil {
		switch str(o, "type") {
		case "", "text", "input_text", "output_text", "Text":
			return str(o, "text", "Text")
		}
		return ""
	}
	var parts []string
	for _, p := range list(v) {
		if t := content(p); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}
func unwrap(text, tag string) string {
	if _, after, ok := strings.Cut(text, "<"+tag+">"); ok {
		body, _, _ := strings.Cut(after, "</"+tag+">")
		return body
	}
	return text
}
func (s *Session) add(role, text string) {
	text = strings.TrimSpace(text)
	if text == "" || role != "user" && role != "assistant" && role != "gemini" && role != "model" {
		return
	}
	s.Messages = append(s.Messages, Message{User: role == "user", Text: text})
}

type transcript struct {
	Session
	skip       bool
	pending    []string
	lastSource string
	lastReply  string
	sawMeta    bool
}

func (p *transcript) flush() {
	if len(p.pending) > 0 {
		p.add("assistant", strings.Join(p.pending, ""))
		p.pending = nil
	}
}
func (p *transcript) consume(r object) {
	if p.skip {
		return
	}
	typ := str(r, "type")
	p.touch(r["timestamp"], r["created_at"], r["updatedAt"], r["lastUpdated"], r["startTime"])
	cwd := str(r, "cwd", "workingDirectory", "working_dir", "workingDirectoryPath", "workDir")
	if p.Agent == "claude" {
		// A Claude log can name another folder later (added directories
		// and the like); its session belongs to the first one it names.
		if p.Dir == "" {
			p.Dir = cwd
		}
	} else {
		p.Dir = first(cwd, p.Dir)
	}
	p.ID = first(str(r, "sessionId", "session_id"), p.ID)
	m := obj(r["message"])
	role := first(str(r, "role"), str(m, "role"))
	switch p.Agent {
	case "codex":
		p.codex(typ, obj(r["payload"]))
		return
	case "claude":
		if r["isSidechain"] == true {
			p.skip = true
			return
		}
		if typ == "custom-title" {
			p.Title = str(r, "customTitle")
			return
		}
		if typ == "ai-title" {
			p.Title = first(p.Title, str(r, "aiTitle"))
			return
		}
		if r["isMeta"] == true || str(m, "model") == "<synthetic>" || typ != "user" && typ != "assistant" {
			return
		}
		role = typ
	case "copilot":
		d := obj(r["data"])
		switch typ {
		case "session.start":
			p.ID = first(str(d, "sessionId"), p.ID)
			p.Dir = first(str(obj(d["context"]), "cwd", "gitRoot"), p.Dir)
			p.touch(d["startTime"])
		case "session.info":
			if tail, ok := strings.CutPrefix(str(d, "message"), "Folder "); ok {
				if folder, ok := strings.CutSuffix(tail, " has been added to trusted folders."); ok {
					p.Dir = first(p.Dir, folder)
				}
			}
		case "user.message", "assistant.message":
			if typ == "user.message" && strings.HasPrefix(str(d, "source"), "agent-") {
				return
			}
			text := str(d, "content")
			if str(d, "source") == "" {
				text = first(text, str(d, "transformedContent"))
			}
			if str(d, "source") != "agent" {
				p.add(strings.TrimSuffix(typ, ".message"), text)
			}
		}
		return
	case "agy":
		source := str(r, "source")
		if (source == "USER_EXPLICIT" || source == "USER") && (typ == "USER_INPUT" || typ == "REQUEST") {
			p.add("user", unwrap(str(r, "content"), "USER_REQUEST"))
		}
		if source == "MODEL" && typ == "PLANNER_RESPONSE" {
			p.add("assistant", str(r, "content"))
		}
		return
	case "droid":
		if typ == "session_start" {
			p.ID = first(str(r, "sessionId", "id"), p.ID)
			p.Title = str(r, "title")
			return
		}
		if v := str(m, "visibility"); typ != "message" || v == "user_only" || v == "llm_only" {
			return
		}
	case "kimi":
		if typ == "context.append_loop_event" {
			event := obj(r["event"])
			part := obj(event["part"])
			if str(event, "type") == "content.part" && str(part, "type") == "text" {
				p.pending = append(p.pending, str(part, "text"))
			}
			if str(event, "type") == "step.end" {
				p.flush()
			}
			return
		}
		if typ == "context.append_message" {
			p.flush()
			if role != "user" || str(obj(m["origin"]), "kind") != "user" {
				return
			}
		}
	case "gemini", "qwen", "amp", "goose":
		if msgs := list(r["messages"]); msgs != nil {
			p.ID = first(str(r, "sessionId", "id"), p.ID)
			p.Title = str(r, "title", "summary", "description")
			initial := obj(r["env"])["initial"]
			for _, w := range append(list(initial), list(obj(initial)["trees"])...) {
				p.Dir = first(p.Dir, str(obj(w), "uri", "path"))
			}
			for _, v := range msgs {
				p.consume(obj(v))
			}
			return
		}
		if p.Agent == "goose" && role == "" {
			p.ID = first(str(r, "sessionId", "id"), p.ID)
			p.Title = first(str(r, "description", "name"), p.Title)
		}
		role = first(role, typ)
	}
	text := first(content(m["content"]), content(r["content"]), str(r, "text"))
	if p.Agent == "qwen" {
		text = first(text, content(m["parts"]), content(r["parts"]), str(r, "message"))
		if role == "message" {
			role = str(m, "role")
		}
	}
	if p.Agent == "gemini" && role == "gemini" && text != "" {
		id := str(r, "id")
		if id != "" && id == p.lastReply && len(p.Messages) > 0 && !p.Messages[len(p.Messages)-1].User {
			n := len(p.Messages) - 1
			p.Messages = p.Messages[:n:n]
		}
		p.lastReply = id
	}
	if role == "user" && strings.HasPrefix(text, "<session_context>") {
		if _, tail, ok := strings.Cut(text, "**Workspace Directories:**"); ok {
			line, _, _ := strings.Cut(strings.TrimSpace(tail), "\n")
			p.Dir = first(p.Dir, strings.TrimSpace(strings.TrimPrefix(line, "-")))
		}
		return
	}
	if p.Agent == "cursor-agent" && role == "user" {
		text = strings.TrimSpace(unwrap(text, "user_query"))
		if strings.HasPrefix(text, "<timestamp>") {
			if _, tail, ok := strings.Cut(text, "</timestamp>"); ok {
				text = tail
			}
		}
	}
	p.add(role, text)
}

func (p *transcript) codex(source string, d object) {
	var role, text string
	switch source {
	case "session_meta":
		// A fork copies its parent's metadata in after its own: only the
		// first says which thread this file is.
		if p.sawMeta || d == nil {
			return
		}
		p.sawMeta = true
		p.Dir = str(d, "cwd")
		p.ID = first(str(d, "id"), p.ID)
		origin := str(d, "source")
		thread := str(d, "thread_source", "threadSource")
		if thread != "user" && (origin == "subagent" || origin == "internal" || obj(d["source"])["subagent"] != nil || obj(d["source"])["internal"] != nil || thread == "subagent" || thread == "guardian_review" || thread == "memory_consolidation") {
			p.skip = true
		}
		return
	case "turn_context":
		p.Dir = first(str(d, "cwd"), p.Dir)
		return
	case "event_msg":
		switch str(d, "type") {
		case "user_message":
			role = "user"
			text = str(d, "message")
		case "agent_message":
			role = "assistant"
			text = str(d, "message")
		case "item_completed":
			item := obj(d["item"])
			source = "item"
			switch str(item, "type") {
			case "UserMessage":
				role = "user"
			case "AgentMessage":
				role = "assistant"
			}
			text = content(item["content"])
		}
	case "response_item":
		if str(d, "type") != "message" {
			return
		}
		role = str(d, "role")
		text = content(d["content"])
	}
	text = strings.TrimSpace(text)
	if role != "user" && role != "assistant" || text == "" {
		return
	}
	if role == "user" && (strings.HasPrefix(text, "<environment_context>") || strings.HasPrefix(text, "# AGENTS.md instructions") || strings.HasPrefix(text, "<permissions instructions>")) {
		return
	}
	// Different Codex streams mirror one turn. Repeated prompts in one stream
	// are distinct, including when the same question is sent twice.
	if n := len(p.Messages); n > 0 && p.Messages[n-1] == (Message{User: role == "user", Text: text}) && p.lastSource != source {
		return
	}
	p.lastSource = source
	p.add(role, text)
}
func decode(b []byte) object {
	var r object
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return r
}

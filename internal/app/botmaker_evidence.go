package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// Each example has its own trigger. Only retain names, never skill bodies,
// tool output, local paths or conversation history in the review request.
type trialSkillReads struct {
	trigger, runtime, session string
	pending                   map[string]string
	read                      []string
}

func (a *App) trialSkillEvent(runtime, session, kind string, data json.RawMessage) {
	bot := a.liveBot(runtime)
	if !strings.HasPrefix(bot, bots.TrialPrefix) {
		return
	}
	a.maker.mu.Lock()
	t := a.maker.trials[bot]
	a.maker.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.skills.observe(t.info.Dir, runtime, session, kind, data)
}

func (s *trialSkillReads) observe(dir, runtime, session, kind string, data json.RawMessage) {
	if s.trigger == "" {
		return
	}
	if kind == "user/message" {
		var d struct{ Content []struct{ Type, Text string } }
		if s.session == session && s.runtime == runtime {
			s.pending = nil
		}
		if json.Unmarshal(data, &d) != nil || len(d.Content) == 0 || d.Content[0].Type != "text" {
			return
		}
		header, _, _ := strings.Cut(d.Content[0].Text, "\n")
		if s.session == "" && strings.HasPrefix(header, "[Alcove · ") && strings.HasSuffix(header, " · trigger_id "+s.trigger+"]") {
			s.runtime, s.session, s.pending = runtime, session, make(map[string]string)
		}
		return
	}
	if s.pending == nil || s.runtime != runtime || s.session != session {
		return
	}
	switch kind {
	case "tool/call":
		var call struct{ CallID, Name, Arguments string }
		var args struct{ Name string }
		if json.Unmarshal(data, &call) != nil || call.CallID == "" {
			return
		}
		delete(s.pending, call.CallID)
		if call.Name == "skill" && json.Unmarshal([]byte(call.Arguments), &args) == nil && skillNameRe.MatchString(args.Name) {
			s.pending[call.CallID] = args.Name
		}
	case "tool/result":
		var d struct {
			Message struct {
				ToolCallID, ToolName string
				IsError              bool
				Content              []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(data, &d) != nil {
			return
		}
		m := d.Message
		name, ok := s.pending[m.ToolCallID]
		delete(s.pending, m.ToolCallID)
		if !ok || m.ToolName != "skill" || m.IsError || len(m.Content) != 1 || m.Content[0].Type != "text" {
			return
		}
		var result struct{ Dir, Content string }
		if json.Unmarshal([]byte(m.Content[0].Text), &result) != nil || strings.TrimSpace(result.Content) == "" ||
			filepath.Clean(result.Dir) != filepath.Join(dir, "skills", name) {
			return
		}
		if !slices.Contains(s.read, name) {
			s.read = append(s.read, name)
		}
	}
}

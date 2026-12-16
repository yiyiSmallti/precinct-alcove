package termsess

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// New Codex versions mirror messages into both item_completed and response_item.
// Only an identical ID in this session denotes a replay.
func (c *Conversation) codexAssistant(id, text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if id != "" {
		if prior := c.codexMessages[id]; prior != nil {
			if prior.Text == text {
				return false
			}
			prior.Text = text
			return true
		}
	}
	e := c.add(&events.Entry{Kind: events.Assistant, Text: text})
	if id != "" {
		if c.codexMessages == nil {
			c.codexMessages = make(map[string]*events.Entry)
		}
		c.codexMessages[id] = e
	}
	return true
}

func (c *Conversation) codexCompleted(raw json.RawMessage) bool {
	var i struct {
		Type, ID, Status, Tool, Server, Path string
		Content, Arguments, Result           json.RawMessage
		Command                              []string
		Output                               string `json:"aggregated_output"`
		Exit                                 int    `json:"exit_code"`
	}
	if json.Unmarshal(raw, &i) != nil || i.ID == "" {
		return false
	}
	switch i.Type {
	case "AgentMessage":
		return c.codexAssistant(i.ID, codexText(i.Content))
	case "UserMessage":
		return c.codexUser(codexText(i.Content))
	}
	name, args, result := "", "", i.Output
	switch i.Type {
	case "CommandExecution":
		if len(i.Command) == 0 {
			return false
		}
		name = "exec_command"
		b, _ := json.Marshal(map[string][]string{"command": i.Command})
		args = codexArgs(name, string(b))
	case "McpToolCall":
		name = i.Tool
		if i.Server != "" {
			name = i.Server + "." + i.Tool
		}
		args = string(i.Arguments)
		result = string(i.Result)
	case "ImageView":
		name = "view_image"
		b, _ := json.Marshal(map[string]string{"path": i.Path})
		args = string(b)
	default:
		return false
	}
	if len(c.codexExec) == 1 {
		for key := range c.codexExec {
			c.codexExec[key] = true
		}
	}
	e := c.tools[i.ID]
	if e == nil {
		e = c.add(&events.Entry{Kind: events.Tool, CallID: i.ID})
		c.tools[i.ID] = e
	} else if e.Done {
		return false
	}
	e.ToolName, e.Args, e.Result, e.Done = name, args, result, true
	e.IsError = i.Exit != 0 || i.Status == "failed" || i.Status == "declined" || i.Status == "cancelled"
	if i.Status == "declined" {
		c.toolOutcomes[i.ID] = "deny"
	}
	return true
}

// Without hook identity require a single recent top-level rollout AND a
// substantial line of its own assistant output visible in this terminal.
// Never select a session on the working directory or title alone.
func MatchCodexScreen(dir string, started time.Time, screen string) (string, string) {
	if len(screen) < 32 {
		return "", ""
	}
	path, id := FindCodexTranscript(dir, started)
	if path == "" {
		return "", ""
	}
	_, _, created := codexMeta(path)
	if created.After(started.Add(30 * time.Second)) {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", ""
	}
	if _, err = f.Seek(max(0, end-(4<<20)), io.SeekStart); err != nil {
		return "", ""
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var row struct {
			Type    string
			Payload struct {
				Type, Role string
				Content    json.RawMessage
			}
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil || row.Type != "response_item" || row.Payload.Type != "message" || row.Payload.Role != "assistant" {
			continue
		}
		text := strings.TrimSpace(codexText(row.Payload.Content))
		for _, line := range strings.Split(screen, "\n") {
			line, bullet := strings.CutPrefix(strings.TrimSpace(line), "• ")
			if !bullet {
				continue
			}
			line = strings.TrimSpace(line)
			if len([]rune(line)) >= 24 && strings.Contains(text, line) {
				return path, id
			}
		}
	}
	return "", ""
}

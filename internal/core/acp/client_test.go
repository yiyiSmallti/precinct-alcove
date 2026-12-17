package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Re-exec the test binary as a real stdio peer. A permission request is
// deliberately sent before the response to the long-lived prompt call.
func TestPeer(t *testing.T) {
	if os.Getenv("TEST_ACP_CHILD") != "yes" {
		return
	}
	send := func(m object) { m["jsonrpc"] = "2.0"; b, _ := json.Marshal(m); fmt.Println(string(b)) }
	update := func(u object) {
		send(object{"method": "session/update", "params": object{"sessionId": "native", "update": u}})
	}
	var promptID any
	authenticated := false
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var frame struct {
			ID     any
			Method string
			Params object
			Result struct {
				Outcome struct{ Outcome, OptionID string }
			}
		}
		if json.Unmarshal(sc.Bytes(), &frame) != nil {
			os.Exit(4)
		}
		p := frame.Params
		result := object{}
		switch frame.Method {
		case "initialize":
			if p["protocolVersion"] != float64(1) {
				os.Exit(6)
			}
			result = object{"protocolVersion": 1, "authMethods": []object{{"id": "browser"}, {"id": "cached_token"}}, "agentCapabilities": object{"loadSession": true, "promptCapabilities": object{"image": true}}}
		case "authenticate":
			if p["methodId"] != "cached_token" {
				os.Exit(13)
			}
			authenticated = true
		case "session/new", "session/load":
			if !authenticated {
				os.Exit(14)
			}
			if frame.Method == "session/load" {
				if p["sessionId"] != "native" {
					os.Exit(7)
				}
				update(object{"sessionUpdate": "user_message_chunk", "content": object{"type": "text", "text": "历史"}})
			} else {
				result["sessionId"] = "native"
			}
			result["modes"] = object{"currentModeId": "ask", "availableModes": []object{{"id": "ask"}, {"id": "plan"}}}
			result["configOptions"] = []object{{"category": "model", "id": "m", "currentValue": "mini", "options": []object{{"group": "g", "options": []object{{"value": "mini"}, {"value": "max"}}}}}}
		case "session/set_mode":
			if p["modeId"] != "plan" {
				os.Exit(8)
			}
		case "session/set_config_option":
			if p["configId"] != "m" || p["value"] != "max" {
				os.Exit(9)
			}
			result["configOptions"] = []object{{"id": "m", "currentValue": "max"}}
		case "session/prompt":
			promptID = frame.ID
			if p["sessionId"] != "native" {
				os.Exit(10)
			}
			update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "开始"}})
			update(object{"sessionUpdate": "plan", "entries": []object{{"status": "pending", "content": "测试"}}})
			update(object{"sessionUpdate": "tool_call", "toolCallId": "one", "title": "read"})
			send(object{"method": "session/request_permission", "id": "perm", "params": object{"sessionId": "native", "toolCall": object{"toolCallId": "one"}, "options": []object{{"optionId": "yes", "kind": "allow_once"}}}})
			continue
		case "":
			if frame.Result.Outcome.Outcome == "cancelled" {
				continue
			}
			if frame.Result.Outcome.OptionID != "yes" {
				os.Exit(11)
			}
			update(object{"sessionUpdate": "tool_call_update", "toolCallId": "one", "status": "completed"})
			frame.ID = promptID
			result["stopReason"] = "end_turn"
		case "session/cancel":
			frame.ID = promptID
			result["stopReason"] = "cancelled"
		default:
			os.Exit(12)
		}
		send(object{"id": frame.ID, "result": result})
		if frame.Method == "session/load" && os.Getenv("TEST_ACP_LATE") != "" {
			update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "迟到的历史"}})
			update(object{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
		}
	}
	os.Exit(0)
}

func TestStdioSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exe, _ := os.Executable()
	var seen []string
	cfg := Config{Command: exe, AuthMethods: []string{"xai.api_key", "cached_token"}, Dir: t.TempDir(), Args: []string{"-test.run=^TestPeer$"}, Env: append(os.Environ(), "TEST_ACP_CHILD=yes"), Update: func(u Update) { seen = append(seen, u.SessionUpdate) }, Permission: func(ctx context.Context, p Permission) string { return p.Options[0].OptionID }}
	c, s, e := Start(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if s.SessionID != "native" || !s.Prompt.Image {
		t.Fatal(s)
	}
	opts := s.Selectors()
	if len(opts) != 2 || opts[1].Choices[1].Key() != "max" {
		t.Fatal(opts)
	}
	u, e := c.Select(ctx, opts[0], "plan")
	if e != nil || u.CurrentModeID != "plan" {
		t.Fatal(e, u)
	}
	u, e = c.Select(ctx, opts[1], "max")
	if e != nil || u.ConfigOptions[0].CurrentValue != "max" {
		t.Fatal(e, u)
	}
	reason, e := c.Prompt(ctx, []Block{{Type: "text", Text: "hello"}})
	if e != nil || reason != "end_turn" || !reflect.DeepEqual(seen, []string{"agent_message_chunk", "plan", "tool_call", "tool_call_update"}) {
		t.Fatal(e, reason, seen)
	}
	c.Close()
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("child leaked")
	}
	cfg.Resume = s.SessionID
	turn, stop := context.WithCancel(ctx)
	defer stop()
	cfg.Permission = func(pctx context.Context, p Permission) string { stop(); <-pctx.Done(); return "yes" }
	c, s, e = Start(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if len(s.History) != 1 || s.History[0].Text() != "历史" {
		t.Fatal(s)
	}
	reason, e = c.Prompt(turn, []Block{{Type: "text", Text: "stop"}})
	if e != context.Canceled || reason != "cancelled" {
		t.Fatal(reason, e)
	}
	if _, e = c.Select(ctx, opts[0], "plan"); e != nil {
		t.Fatal("cancel did not leave session usable", e)
	}
}

func TestAttachments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data file.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (PromptCapabilities{}).Blocks("", []string{path}); err == nil {
		t.Fatal("unsupported attachment accepted")
	}
	b, e := (PromptCapabilities{EmbeddedContext: true}).Blocks("prompt", []string{path})
	if e != nil || len(b) != 2 || b[1].Resource["text"] != "hello" {
		t.Fatal(e, b)
	}
}

// The session is put in the mode that asks before it is used; an agent
// without that mode is not used. What an older agent still replays after a
// load is no new message.
func TestAskMode(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe, _ := os.Executable()
	seen := make(chan Update, 8)
	start := func(mode, config, resume string) (*Client, Session, error) {
		return Start(ctx, Config{Command: exe, AuthMethods: []string{"cached_token"}, Dir: t.TempDir(), Args: []string{"-test.run=^TestPeer$"},
			Env: append(os.Environ(), "TEST_ACP_CHILD=yes", "TEST_ACP_LATE=yes"), Resume: resume, AskMode: mode, AskConfig: config,
			Update: func(u Update) { seen <- u }, Permission: func(context.Context, Permission) string { return "yes" }})
	}
	for _, c := range []struct {
		mode, config, want string
		fails              bool
	}{
		{"ask", "", "ask", false}, {"plan", "", "plan", false}, {"approve", "", "", true},
		{"max", "m", "max", false}, {"off", "allow_all", "ask", false}, {"off", "m", "", true},
	} {
		cl, s, err := start(c.mode, c.config, "")
		if (err != nil) != c.fails {
			t.Fatal(c, err)
		}
		if err != nil {
			continue
		}
		sel, _ := s.selector("")
		if c.config == "m" {
			sel, _ = s.selector("m")
		}
		if sel.Current != c.want {
			t.Error(c, sel.Current)
		}
		cl.Close()
	}
	cl, _, err := start("", "", "native")
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if _, err := cl.Prompt(ctx, []Block{{Type: "text", Text: "hello"}}); err != nil {
		t.Fatal(err)
	}
	// The mode may come in with the loaded session or after it.
	u := <-seen
	if u.SessionUpdate == "current_mode_update" {
		u = <-seen
	}
	if u.Text() != "开始" {
		t.Fatal("把迟到的历史当成新消息", u.Text())
	}
}

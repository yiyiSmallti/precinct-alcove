// Package fakemodel is a local stand-in for a model endpoint in e2e runs.
// It speaks the Anthropic Messages API used by the deepseek-official route
// (POST <base>/v1/messages, SSE). While the conversation holds fewer than
// ToolCalls tool results it answers with one tool call (a `write` of
// hello.txt first, then shell commands), then with plain text.
package fakemodel

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Server is a running fake model.
type Server struct {
	URL       string
	ToolCalls int
	// InputTokens is the usage reported to the runtime (zero selects 10).
	InputTokens int
	// ShellCommand overrides the shell tool's command.
	ShellCommand string
	// Script, when set, replaces the default turn: call i answers with
	// Script[i] while i < len(Script), then plain text.
	Script []ToolCall
	// Respond, when set, decides each answer from the raw request body:
	// a tool call when it returns one, else the returned text.
	Respond func(body []byte) (*ToolCall, string)
	// Preamble, when set, gives the text to stream before a tool-call
	// answer of Respond ("" for none): a model narrating the step it is
	// about to take.
	Preamble func(body []byte) string
	// Fail, when set, answers a request with this HTTP status and body
	// instead of a stream (status 0 streams as usual): the endpoint
	// rejecting the call, as a model service's error looks.
	Fail func(body []byte) (int, string)
	// Reply, when set, writes the closing text after done tool calls in
	// place of "done after N tool calls".
	Reply func(done int) string
	// Think, when set, gives reasoning to stream before an answer ("" for
	// none).
	Think func(body []byte) string
	// Pace, when set, sends each block's content in pieces this far apart,
	// as a real model streams it.
	Pace time.Duration

	mu       sync.Mutex
	requests []string // request paths, in order
	keys     map[string]bool
	srv      *http.Server
}

// Start listens on 127.0.0.1 on a free port.
func Start(toolCalls int) (*Server, error) { return StartOn("127.0.0.1:0", "", toolCalls) }

// StartOn listens on addr. url is what clients are told to call when they
// reach the server some other way than its own address (a relay in front
// of it); "" is the listening address.
func StartOn(addr, url string, toolCalls int) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if url == "" {
		url = "http://" + ln.Addr().String()
	}
	s := &Server{URL: url, ToolCalls: toolCalls}
	s.srv = &http.Server{Handler: s}
	go s.srv.Serve(ln)
	return s, nil
}

// Close stops the server.
func (s *Server) Close() { s.srv.Close() }

// Requests returns the paths requested so far.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// SawKey reports whether a request carried key as x-api-key or bearer token.
func (s *Server) SawKey(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[key]
}

// ToolCall is one scripted tool call.
type ToolCall struct {
	Name  string
	Input map[string]any
}

type block struct {
	Type string `json:"type"`
}

type request struct {
	Model    string `json:"model"`
	Messages []struct {
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	if s.keys == nil {
		s.keys = map[string]bool{}
	}
	for _, h := range []string{"X-Api-Key", "Authorization"} {
		if v := strings.TrimPrefix(r.Header.Get(h), "Bearer "); v != "" {
			s.keys[v] = true
		}
	}
	s.mu.Unlock()
	if !strings.HasSuffix(r.URL.Path, "/messages") {
		w.Header().Set("content-type", "application/json")
		w.Write([]byte(`{"data":[]}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req request
	json.Unmarshal(body, &req)
	done := 0
	for _, m := range req.Messages {
		var blocks []block
		if json.Unmarshal(m.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "tool_result" {
					done++
				}
			}
		}
	}
	var shell, write string
	for _, t := range req.Tools {
		switch {
		case t.Name == "write":
			write = t.Name
		case shell == "" && (strings.Contains(t.Name, "bash") || strings.Contains(t.Name, "pwsh") || strings.Contains(t.Name, "shell")):
			shell = t.Name
		}
	}

	s.mu.Lock()
	pace, think, fail := s.Pace, s.Think, s.Fail
	s.mu.Unlock()
	if fail != nil {
		if code, payload := fail(body); code != 0 {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(code)
			io.WriteString(w, payload)
			return
		}
	}
	w.Header().Set("content-type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	ev := func(name string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		if pace > 0 && flusher != nil {
			flusher.Flush()
		}
	}
	// deltas sends text as one delta, or paced in pieces.
	deltas := func(index int, kind, field, text string) {
		parts := []string{text}
		if pace > 0 {
			parts = pieces(text, 8)
		}
		for i, p := range parts {
			if i > 0 {
				time.Sleep(pace)
			}
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]any{"type": kind, field: p}})
		}
	}
	inputTokens := s.InputTokens
	if inputTokens == 0 {
		inputTokens = 10
	}
	ev("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": fmt.Sprintf("msg_%d", time.Now().UnixNano()), "type": "message", "role": "assistant", "model": req.Model,
		"content": []any{}, "stop_reason": nil, "usage": map[string]int{"input_tokens": inputTokens, "output_tokens": 0},
	}})
	index := 0
	if think != nil {
		if r := think(body); r != "" {
			ev("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": ""}})
			deltas(0, "thinking_delta", "thinking", r)
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "signature_delta", "signature": "fake-signature"}})
			ev("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
			index = 1
		}
	}
	stop := "end_turn"
	s.mu.Lock()
	script := s.Script
	s.mu.Unlock()
	var name string
	var input map[string]any
	var preamble string
	text := fmt.Sprintf("done after %d tool calls", done)
	if s.Reply != nil {
		text = s.Reply(done)
	}
	respond := s.Respond
	switch {
	case respond != nil:
		call, t := respond(body)
		if call != nil {
			name, input = call.Name, call.Input
			if s.Preamble != nil {
				preamble = s.Preamble(body)
			}
		} else {
			text = t
		}
	case script != nil && done < len(script):
		name, input = script[done].Name, script[done].Input
	case script == nil && done < s.ToolCalls && (shell != "" || write != ""):
		name, input = shell, map[string]any{"command": s.shellCommand(done), "description": fmt.Sprintf("step %d", done)}
		if done == 0 && write != "" {
			name, input = write, map[string]any{"file_path": "hello.txt", "content": "hello from fake model\n"}
		}
	}
	if preamble != "" && name != "" {
		ev("content_block_start", map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "text", "text": ""}})
		deltas(index, "text_delta", "text", preamble)
		ev("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
		index++
	}
	if name != "" {
		inputJSON, _ := json.Marshal(input)
		ev("content_block_start", map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", done, time.Now().UnixNano()), "name": name, "input": map[string]any{}}})
		deltas(index, "input_json_delta", "partial_json", string(inputJSON))
		stop = "tool_use"
	} else {
		ev("content_block_start", map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "text", "text": ""}})
		deltas(index, "text_delta", "text", text)
	}
	ev("content_block_stop", map[string]any{"type": "content_block_stop", "index": index})
	ev("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 5}})
	ev("message_stop", map[string]any{"type": "message_stop"})
}

// pieces splits text into about n parts on rune boundaries.
func pieces(text string, n int) []string {
	r := []rune(text)
	size := (len(r) + n - 1) / n
	if size == 0 {
		return []string{text}
	}
	var out []string
	for i := 0; i < len(r); i += size {
		out = append(out, string(r[i:min(i+size, len(r))]))
	}
	return out
}

// SetScript replaces the script for later requests.
func (s *Server) SetScript(calls []ToolCall) {
	s.mu.Lock()
	s.Script = calls
	s.mu.Unlock()
}

func (s *Server) shellCommand(step int) string {
	if s.ShellCommand != "" {
		return s.ShellCommand
	}
	return fmt.Sprintf("echo step %d", step)
}

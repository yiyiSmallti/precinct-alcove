package events

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// replay applies a recorded stream: one "method params" line per
// notification, as the runtime sent them (testdata/turn.txt is a real dsh
// rc.5 turn against the e2e fake model: a write and a bash call, then a
// text reply).
func replay(t *testing.T, s *Session, file string) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		method, params, _ := strings.Cut(sc.Text(), " ")
		s.Apply(method, json.RawMessage(params))
	}
}

func kinds(s *Session) string {
	var out []string
	for _, e := range s.Entries {
		out = append(out, string(e.Kind))
	}
	return strings.Join(out, ",")
}

func TestRecordedTurn(t *testing.T) {
	s := NewSession("s1")
	replay(t, s, "testdata/turn.txt")
	if got := kinds(s); got != "user,tool,tool,assistant" {
		t.Fatalf("entries %s", got)
	}
	if s.Entries[0].Text != "do it" {
		t.Errorf("user text %q", s.Entries[0].Text)
	}
	w, b := s.Entries[1], s.Entries[2]
	if w.ToolName != "write" || !w.Done || w.IsError {
		t.Errorf("write %+v", w)
	}
	if b.ToolName != "bash" || b.Result != "step 1\n" || !strings.Contains(b.Args, "echo step 1") {
		t.Errorf("bash %+v", b)
	}
	if s.Entries[3].Text != "done after 2 tool calls" || s.Entries[3].Streaming {
		t.Errorf("reply %+v", s.Entries[3])
	}
	if s.Context != 15 { // the last reply's input and output tokens
		t.Errorf("context %d", s.Context)
	}
	if s.Title != "do it" || s.Status != "idle" || s.Running() {
		t.Errorf("title %q status %q", s.Title, s.Status)
	}
	// Replaying the same stream (a reconnect) changes nothing.
	n := len(s.Entries)
	replay(t, s, "testdata/turn.txt")
	if len(s.Entries) != n {
		t.Errorf("replay added entries: %s", kinds(s))
	}
}

func ev(session, typ string, seq float64, data string) (string, json.RawMessage) {
	return "session.event", json.RawMessage(fmt.Sprintf(`{"sessionId":%q,"event":{"type":%q,"seq":%v,"data":%s}}`, session, typ, seq, data))
}

func TestStreamingThenFinal(t *testing.T) {
	s := NewSession("x")
	apply := func(m string, p json.RawMessage) { s.Apply(m, p) }
	apply(ev("x", "assistant/live-chunk", 0.5, `{"turn":1,"step":1,"chunk":{"type":"reasoning-delta","index":0,"text":"think"}}`))
	apply(ev("x", "assistant/live-chunk", 0.6, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"Hel"}}`))
	apply(ev("x", "assistant/live-chunk", 0.7, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"lo"}}`))
	if kinds(s) != "reasoning,assistant" || s.Entries[1].Text != "Hello" || !s.Entries[1].Streaming {
		t.Fatalf("streaming: %s %+v", kinds(s), s.Entries)
	}
	key := s.Entries[1].Key
	apply(ev("x", "assistant/message", 1, `{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"text","text":"Hello, world"},{"type":"tool-call","id":"c1","name":"bash","arguments":"{}"}]}}`))
	if kinds(s) != "reasoning,assistant,tool" {
		t.Fatalf("final: %s", kinds(s))
	}
	if a := s.Entries[1]; a.Text != "Hello, world" || a.Streaming || a.Key != key {
		t.Errorf("final reply %+v (key %s)", a, key)
	}
	// Another session's events are ignored.
	if s.Apply(ev("y", "user/message", 2, `{"role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"hi"}]}`)) {
		t.Error("applied another session's event")
	}
	apply(ev("x", "turn/end", 3, `{"turn":1,"reason":{"kind":"error","message":"model unavailable"}}`))
	if last := s.Entries[len(s.Entries)-1]; last.Kind != Notice || !strings.Contains(last.Text, "model unavailable") {
		t.Errorf("turn end notice %+v", last)
	}
}

func TestFinalKeepsBlockOrder(t *testing.T) {
	s := NewSession("x")
	apply := func(m string, p json.RawMessage) { s.Apply(m, p) }
	apply(ev("x", "assistant/live-chunk", 0.5, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"before"}}`))
	apply(ev("x", "assistant/live-chunk", 0.6, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":2,"text":"after"}}`))
	apply(ev("x", "assistant/message", 1, `{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"text","text":"before"},{"type":"tool-call","id":"c1","name":"bash","arguments":"{}"},{"type":"text","text":"after"}]}}`))
	if kinds(s) != "assistant,tool,assistant" || s.Entries[0].Text != "before" || s.Entries[2].Text != "after" {
		t.Fatalf("order: %s", kinds(s))
	}
	// A tool call first, before streamed text.
	s = NewSession("x")
	apply(ev("x", "assistant/live-chunk", 0.5, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"done"}}`))
	apply(ev("x", "assistant/message", 1, `{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"tool-call","id":"c1","name":"bash","arguments":"{}"},{"type":"text","text":"done"}]}}`))
	if kinds(s) != "tool,assistant" {
		t.Fatalf("tool first: %s", kinds(s))
	}
}

func TestSnapshotRestore(t *testing.T) {
	s := NewSession("s1")
	s.add(&Entry{Kind: User, Text: "hi"})
	s.add(&Entry{Kind: Tool, ToolName: "bash", Args: "{}"})
	s.add(&Entry{Kind: Assistant, Text: "part", Streaming: true})
	s.seq, s.Title = 7, "t"
	r := NewSession("s1")
	r.Restore(s.Snapshot())
	if len(r.Entries) != 2 || r.Title != "t" || r.seq != 7 {
		t.Fatalf("restored %+v", r)
	}
	if e := r.Entries[1]; !e.Done || !e.IsError || e.Key == "" {
		t.Errorf("unfinished tool %+v", e)
	}
	// Durable events up to the snapshot's seq are not applied again.
	if r.applyEvent(event{Type: "user/message", Seq: 7, Data: []byte(`{"role":"user","content":[{"type":"text","text":"hi"}],"source":{"kind":"user"}}`)}) {
		t.Error("old event applied")
	}
}

func TestProcessScopedEvents(t *testing.T) {
	s := NewSession("x")
	s.BindProcess("old")
	s.Apply(ev("x", "assistant/message", 301, `{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"before"}]}}`))
	saved := s.Snapshot()
	restored := NewSession("x")
	restored.Restore(saved)
	restored.BindProcess("old")
	if restored.Apply(ev("x", "user/message", 1, `{"source":{"kind":"user"}}`)) {
		t.Fatal("reopening the same process lost its cursor")
	}
	for _, sess := range []*Session{s, restored} {
		sess.BindProcess("new")
		sess.Apply(ev("x", "user/message", 1, `{"source":{"kind":"user"}}`))
		sess.BindProcess("new")
		if !sess.Apply(ev("x", "assistant/live-chunk", 1.5, `{"turn":1,"step":1,"chunk":{"type":"text-delta","text":"after"}}`)) {
			t.Fatal("the previous process's completed step suppressed new output")
		}
		sess.Apply(ev("x", "assistant/message", 2, `{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"after"}}}`))
		if kinds(sess) != "assistant,user,assistant" || sess.Entries[0].Text != "before" || sess.Entries[2].Text != "after" || sess.Entries[2].Key == sess.Entries[0].Key {
			t.Fatalf("resumed entries: %+v", sess.Snapshot())
		}
	}
}

// A turn that ends other than completed says, in the user's words, what
// happened, as Index and dsh each report it; the service's text stays as
// the why.
func TestTurnEndNotice(t *testing.T) {
	for _, c := range []struct{ reason, want string }{
		{`{"kind":"error","message":"529 {\"type\":\"overloaded_error\"}"}`, "模型服务繁忙，稍后再试（529 {\"type\":\"overloaded_error\"}）"},
		{`{"kind":"error","error":{"message":"529 overloaded: the model provider is busy, retried 3 times","code":"OVERLOADED"}}`, "模型服务繁忙，稍后再试（529 overloaded: the model provider is busy, retried 3 times）"},
		{`{"kind":"error","message":"429 Too Many Requests"}`, "模型服务限流了，稍后再试（429 Too Many Requests）"},
		{`{"kind":"error","message":"401 invalid_api_key"}`, "模型服务不认这个 key，请到设置里检查（401 invalid_api_key）"},
		{`{"kind":"error","message":"403 Forbidden"}`, "模型服务拒绝访问，请检查权限或换模型（403 Forbidden）"},
		{`{"kind":"error","error":{"status":403,"message":"Access forbidden"}}`, "模型服务拒绝访问，请检查权限或换模型（403 Access forbidden）"},
		{`{"kind":"error","message":"403 invalid_api_key"}`, "模型服务不认这个 key，请到设置里检查（403 invalid_api_key）"},
		{`{"kind":"error","message":"403: model opencode-go/deepseek-v4.1-flash is not one of the models ticked for OpenCode Go in magpie"}`, "请在 Magpie 中勾选 opencode-go/deepseek-v4.1-flash，或换用已启用的模型（403: model opencode-go/deepseek-v4.1-flash is not one of the models ticked for OpenCode Go in magpie）"},
		{`{"kind":"error","message":"prompt is too long: 210000 tokens > 200000 maximum"}`, "对话超出了模型的上下文上限（prompt is too long: 210000 tokens > 200000 maximum）"},
		{`{"kind":"error","message":"fetch failed"}`, "连不上模型服务，检查网络或接口地址（fetch failed）"},
		{`{"kind":"error","message":"model unavailable"}`, "这一轮出错了（model unavailable）"},
		{`{"kind":"aborted","by":"user"}`, "你停下了这一轮"},
		{`{"kind":"aborted","reason":{"kind":"user"}}`, "你停下了这一轮"},
		{`{"kind":"aborted"}`, "这一轮中途停了"},
	} {
		s := NewSession("x")
		s.Apply(ev("x", "turn/end", 1, `{"turn":1,"reason":`+c.reason+`}`))
		if n := len(s.Entries); n == 0 || s.Entries[n-1].Text != c.want {
			t.Errorf("%s: got %+v, want %q", c.reason, s.Entries, c.want)
		}
	}
}

func TestCommandExitCodeSnapshot(t *testing.T) {
	s := NewSession("x")
	s.Apply(ev("x", "tool/call", 1, `{"callId":"a","name":"bash","arguments":"{}"}`))
	s.Apply(ev("x", "tool/result", 2, `{"message":{"toolCallId":"a","isError":true,"exitCode":128,"content":[{"type":"text","text":"fatal: Needed a single revision"}]}}`))
	data, err := json.Marshal(s.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	if err = json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	restored := NewSession("x")
	restored.Restore(snap)
	if len(restored.Entries) != 1 {
		t.Fatal(kinds(restored))
	}
	e := restored.Entries[0]
	if !e.IsError || e.ExitCode == nil || *e.ExitCode != 128 || e.Result != "fatal: Needed a single revision" {
		t.Fatalf("lost result: %+v", e)
	}
}

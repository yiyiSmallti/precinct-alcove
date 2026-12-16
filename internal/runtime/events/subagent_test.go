package events

import (
	"encoding/json"
	"testing"
)

func TestSubagentConversationSurvivesSnapshot(t *testing.T) {
	s := NewSession("parent")
	s.Apply(ev("parent", "tool/call", 1, `{"callId":"a","name":"subagent","arguments":"{}"}`))
	if !s.Apply("subagent.started", json.RawMessage(`{"parentSessionId":"parent","childSessionId":"first"}`)) || s.Call("a").Agent != "first" {
		t.Fatal("still waiting for the launch result")
	}
	s.Apply(ev("first", "assistant/live-chunk", 0.1, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"partial"}}`))
	if es := s.Call("a").AgentEntries; len(es) != 1 || !es[0].Streaming || es[0].Text != "partial" {
		t.Fatalf("lost child stream: %v", es)
	}
	s.Apply(ev("first", "assistant/message", 1, `{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"checking"},{"type":"tool-call","id":"a","name":"read","arguments":"{}"}]}}`))
	s.Apply(ev("first", "tool/call", 2, `{"callId":"a","name":"read","arguments":"{}"}`))
	snap := s.Snapshot()
	result := `{"message":{"toolCallId":"a","content":[{"type":"text","text":"contents"}]}}`
	s.Apply(ev("first", "tool/result", 3, result))
	if snap.Entries[0].AgentEntries[1].Done {
		t.Fatal("live tool mutated an in-flight save")
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var saved Snapshot
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	s.RestoreLive(saved)
	s.Apply(ev("first", "tool/call", 2, `{"callId":"a","name":"read","arguments":"{}"}`))
	s.Apply(ev("first", "tool/result", 3, result))
	s.Apply("subagent.finished", json.RawMessage(`{"parentSessionId":"parent","childSessionId":"first","status":"ok","lastAssistantMessage":[{"type":"text","text":"done"}]}`))
	s.Apply(ev("parent", "tool/result", 2, `{"message":{"toolCallId":"a","content":[{"type":"text","text":"started subagent first"}]}}`))
	s.Restore(s.Snapshot())
	a := s.Call("a")
	if len(s.Entries) != 1 || len(a.AgentEntries) != 2 || a.AgentSteps != 1 || a.AgentStatus != "ok" || a.AgentResult != "done" || a.AgentEntries[0].Text != "checking" || a.AgentEntries[1].Result != "contents" || a.AgentEntries[1].Key == "" {
		t.Fatalf("bad restored child: %+v", a)
	}
}

func TestSubagentEarlyMessagesStayWithTheirOwner(t *testing.T) {
	s := NewSession("parent")
	s.Apply("subagent.started", json.RawMessage(`{"parentSessionId":"parent","childSessionId":"first"}`))
	s.Apply(ev("first", "assistant/message", 1, `{"message":{"content":[{"type":"text","text":"early"}]}}`))
	s.Apply("subagent.finished", json.RawMessage(`{"parentSessionId":"parent","childSessionId":"first","status":"error","error":"offline"}`))
	s.Apply(ev("parent", "tool/call", 1, `{"callId":"c","name":"subagent","arguments":"{}"}`))
	s.Apply(ev("parent", "tool/result", 2, `{"message":{"toolCallId":"c","content":[{"type":"text","text":"started subagent first"}]}}`))
	a := s.Call("c")
	if a.AgentStatus != "error" || a.AgentResult != "offline" || len(a.AgentEntries) != 1 || a.AgentEntries[0].Text != "early" {
		t.Fatalf("lost early events: %+v", a)
	}
}

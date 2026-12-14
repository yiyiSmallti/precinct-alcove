package termsess

import "testing"

func TestClaudeSubagentConversations(t *testing.T) {
	c := NewConversation(Claude)
	c.Feed([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Agent"},{"type":"tool_use","id":"b","name":"Task"}]}}`))
	c.Feed([]byte(`{"type":"assistant","isSidechain":true,"message":{"content":"ambiguous"}}`))
	c.Feed([]byte(`{"type":"assistant","isSidechain":true,"parentToolUseID":"a","message":{"content":[{"type":"text","text":"checking"},{"type":"tool_use","id":"b","name":"Read","input":{"path":"a"}}]}}`))
	c.Feed([]byte(`{"type":"user","isSidechain":true,"parent_tool_use_id":"a","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"contents"}]}}`))
	c.Feed([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"done"}]}}`))
	c.Feed([]byte(`{"type":"assistant","isSidechain":true,"message":{"content":"second"}}`))
	a, b := c.Call("a"), c.Call("b")
	if len(c.Entries) != 2 || len(a.AgentEntries) != 2 || a.AgentSteps != 1 || a.AgentEntries[1].Result != "contents" || a.AgentResult != "done" || len(b.AgentEntries) != 1 || b.AgentEntries[0].Text != "second" || b.Done {
		t.Fatalf("crossed sidechains: %+v %+v", a, b)
	}
}

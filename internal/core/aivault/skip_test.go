package aivault

import "testing"

func TestHistorySkipsAgents(t *testing.T) {
	sc := &Scanner{Home: t.TempDir()}
	line := `{"type":"user","message":{"content":"hello"}}`
	fixture(t, sc.Home, ".claude/projects/p/c.jsonl", line)
	fixture(t, sc.Home, ".qwen/projects/p/chats/q.json", `{"sessionId":"q","messages":[{"role":"user","content":"hello"}]}`)
	if got := scanAll(t, sc); len(got) != 2 {
		t.Fatal(got)
	}
	sc.Skip = []string{"claude"}
	if got := scanAll(t, sc); len(got) != 1 || got[0].Agent != "qwen" {
		t.Fatal(got)
	}
	sc.Skip = nil
	if got := scanAll(t, sc); len(got) != 2 {
		t.Fatal("it does not come back:", got)
	}
}

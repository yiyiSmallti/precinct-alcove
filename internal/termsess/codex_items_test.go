package termsess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestCodexMixedTimeline(t *testing.T) {
	c := NewConversation(Codex)
	for _, line := range []string{
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"id":"u1","type":"UserMessage","content":[{"type":"text","text":"开始"}]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"id":"a","type":"AgentMessage","content":[{"type":"Text","text":"检查"}]}}}`,
		`{"type":"response_item","payload":{"type":"message","id":"a","role":"assistant","content":[{"type":"output_text","text":"检查"}]}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"wrapper","input":"internal script"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c1","command":["/bin/zsh","-lc","rg files"],"exit_code":1,"aggregated_output":"failed"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"c2","tool":"list","server":"work","arguments":{},"status":"completed","result":{"ok":true}}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"wrapper","output":"internal"}}`,
		`{"type":"response_item","payload":{"type":"message","id":"b","role":"assistant","content":[{"type":"output_text","text":"检查"}]}}`,
		`{"type":"event_msg","payload":{"type":"task_complete"}}`,
	} {
		c.Feed([]byte(line))
	}
	if len(c.Entries) != 5 || c.Running || c.Entries[0].Kind != events.User || c.Entries[1].Text != "检查" || c.Entries[4].Text != "检查" {
		t.Fatalf("wrong replay: %+v", c.Entries)
	}
	if call := c.Call("c1"); call == nil || !call.IsError || !call.Done || call.Result != "failed" || !strings.Contains(call.Args, "rg files") {
		t.Fatalf("call %+v", call)
	}
	if c.Call("c2").ToolName != "work.list" {
		t.Fatal(c.Call("c2"))
	}
}

func TestCodexScreenRequiresUniqueVisibleRollout(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	start := time.Now().UTC()
	day := filepath.Join(home, "sessions", start.Format("2006/01/02"))
	if err := os.MkdirAll(day, 0700); err != nil {
		t.Fatal(err)
	}
	phrase := "The unique assistant output from this active terminal"
	write := func(id, parent string) {
		data, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": ws, "timestamp": start, "id": id, "parent_thread_id": parent}})
		data = append(data, []byte("\n"+`{"type":"response_item","payload":{"role":"assistant","type":"message","content":"`+phrase+`"}}`+"\n")...)
		if err := os.WriteFile(filepath.Join(day, "rollout-"+id+".jsonl"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("guardian", "main")
	write("main", "")
	if _, id := MatchCodexScreen(ws, start, "• "+phrase); id != "main" {
		t.Fatalf("got %q", id)
	}
	if _, id := MatchCodexScreen(ws, start, "• This line belongs to a different conversation"); id != "" {
		t.Fatal("foreign screen")
	}
	if _, id := MatchCodexScreen(ws, start, "› "+phrase); id != "" {
		t.Fatal("input field mistaken for assistant output")
	}
	write("other", "")
	if _, id := MatchCodexScreen(ws, start, "• "+phrase); id != "" {
		t.Fatal("ambiguous")
	}
}

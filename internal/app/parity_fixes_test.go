package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/connectors"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestConnectorReviewWriteAndEditShowContent(t *testing.T) {
	a := &App{}
	view := events.NewSession("s")
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i)
	}
	lines[2] = "```go"
	writeArgs, _ := json.Marshal(map[string]any{
		"file_path": "note.md",
		"content":   strings.Join(lines, "\n"),
	})
	longArgs, _ := json.Marshal(map[string]any{
		"file_path": "long.txt",
		"content":   strings.Repeat("长", 2000) + "\nline-1\nline-2",
	})
	oldLines, newLines := make([]string, 50), make([]string, 50)
	for i := range oldLines {
		oldLines[i] = fmt.Sprintf("old-%02d", i)
		newLines[i] = fmt.Sprintf("new-%02d", i)
	}
	editArgs, _ := json.Marshal(map[string]any{
		"file_path":  "edit.txt",
		"old_string": strings.Join(oldLines, "\n"),
		"new_string": strings.Join(newLines, "\n"),
	})
	view.Entries = []*events.Entry{
		{Kind: events.Tool, CallID: "w1", Args: string(writeArgs)},
		{Kind: events.Tool, CallID: "w2", Args: string(longArgs)},
		{Kind: events.Tool, CallID: "e1", Args: string(editArgs)},
		{Kind: events.Tool, CallID: "e2", Args: `{"file_path":"many.txt","edits":[{"old_string":"a1","new_string":"b1"},{"old_string":"a2","new_string":"b2"}]}`},
	}
	a.sessions.mu.Lock()
	a.sessions.byID = map[string]*pluginSession{"\x00s": {id: "s", runtime: "rt", view: view}}
	a.sessions.mu.Unlock()
	var asked []connectors.Prompt
	a.ChatLinks.active.Store(reviewKey{"rt", "s"}, connectors.Turn{Owner: true, Ask: func(_ context.Context, p connectors.Prompt) (connectors.Reply, error) {
		asked = append(asked, p)
		return connectors.Reply{Allowed: true}, nil
	}})
	review := func(call, tool string) connectors.Prompt {
		t.Helper()
		n := len(asked)
		if r := a.connectorReview(t.Context(), "rt", "s", &alrt.ApprovalRequest{ToolName: tool, CallID: call, SessionID: "s", Reason: "cut"}, nil); r.Outcome != alrt.AllowedOnce || len(asked) != n+1 {
			t.Fatalf("%s: %+v asked=%d", call, r, len(asked))
		}
		return asked[len(asked)-1]
	}

	p := review("w1", "write")
	if !p.Approval || !strings.Contains(p.Title, "note.md") || !strings.Contains(p.Text, "line-00") || !strings.Contains(p.Text, "line-39") ||
		strings.Contains(p.Text, "line-40") || !strings.Contains(p.Text, "20") || strings.Count(p.Text, "```") != 2 {
		t.Fatalf("write prompt = %+v", p)
	}

	p = review("w2", "write")
	if n := len([]rune(p.Text)); n > 1500 {
		t.Fatalf("long write prompt is %d runes", n)
	}
	if !strings.Contains(p.Text, "长") || !strings.Contains(p.Text, "还有 2 行") || strings.Contains(p.Text, "line-2") {
		t.Fatalf("long write prompt = %q", p.Text)
	}

	p = review("e1", "edit")
	if !strings.Contains(p.Title, "edit.txt") || !strings.Contains(p.Text, "- old-00") || !strings.Contains(p.Text, "+ new-00") ||
		strings.Contains(p.Text, "old-45") || strings.Contains(p.Text, "new-45") || len([]rune(p.Text)) > 1500 || strings.Count(p.Text, "```") != 2 {
		t.Fatalf("edit prompt = %+v", p)
	}

	p = review("e2", "edit")
	for _, want := range []string{"- a1", "- a2", "+ b1", "+ b2"} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("edits prompt = %+v", p)
		}
	}
}

func TestHostTerminalPermissionPromptDoesNotRepeatApprovalReminder(t *testing.T) {
	a := &App{}
	a.remote = newRemoteBroker(a, nil)
	a.remote.mu.Lock()
	a.remote.approvals["a1"] = &pendingApprovalEntry{info: mesh.PendingApproval{Request: alrt.ApprovalRequest{RequestID: "a1", SessionID: "term-1"}}}
	a.remote.mu.Unlock()
	var got []mesh.TaskAlert
	a.SetTaskAlertHandler(func(al mesh.TaskAlert) { got = append(got, al) })
	h, term := hostTermForAlertTest(a, termsess.Claude)
	h.hook(term, &termsess.Hook{Event: "Notification", Payload: json.RawMessage(`{"notification_type":"permission_prompt","message":"需要权限"}`)})
	if len(got) != 0 {
		t.Fatalf("approval reminder repeated: %+v", got)
	}
	a.remote.mu.Lock()
	delete(a.remote.approvals, "a1")
	a.remote.mu.Unlock()
	term.status, term.why = "running", ""
	h.hook(term, &termsess.Hook{Event: "Notification", Payload: json.RawMessage(`{"notification_type":"permission_prompt","message":"需要权限"}`)})
	if len(got) != 1 || got[0].Kind != mesh.AlertQuestion {
		t.Fatalf("notification without approval = %+v", got)
	}
}

func TestAutomationLinearIncludesSelfOnlyWhenChosen(t *testing.T) {
	for _, event := range []string{"linear.issue_created", "linear.issue_moved", "linear.assigned", "linear.mentioned"} {
		r, cur, now := takeRule(event)
		r.GraceMinutes = 60
		e := autoEvent{Key: "e1", Version: "v1", Text: "自己的操作", Actor: "Owner", Self: true, At: now.Add(time.Minute)}
		cur.take(r, []autoEvent{e}, now.Add(2*time.Minute))
		if len(cur.Queue) != 0 {
			t.Fatalf("%s: self event accepted by default", event)
		}
		r, cur, now = takeRule(event)
		r.GraceMinutes = 60
		r.IncludeSelf = true
		e = autoEvent{Key: "e2", Version: "v2", Text: "自己的操作", Actor: "Owner", Self: true, At: now.Add(time.Minute)}
		cur.take(r, []autoEvent{e}, now.Add(2*time.Minute))
		if len(cur.Queue) != 1 {
			t.Fatalf("%s: self event rejected with IncludeSelf", event)
		}
	}
}

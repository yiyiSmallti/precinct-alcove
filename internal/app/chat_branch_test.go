package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestChatBranchProof(t *testing.T) {
	a := &App{}
	a.Layout.Root = t.TempDir()
	a.Tasks = &tasks.Store{Path: a.Layout.Tasks(), Dir: a.Layout.Transcripts()}
	src := tasks.Task{ID: "chat-proof", Runtime: "index"}
	if err := a.Tasks.Put("ws", src); err != nil {
		t.Fatal(err)
	}
	session := events.NewSession(src.ID)
	var log strings.Builder
	emit := func(seq int, kind, data string) {
		line := fmt.Sprintf(`{"type":%q,"seq":%d,"data":%s}`, kind, seq, data)
		log.WriteString(line + "\n")
		session.Apply("session.event", []byte(fmt.Sprintf(`{"sessionId":%q,"event":%s}`, src.ID, line)))
	}
	emit(1, "user/message", `{"id":"a","source":{"kind":"user"},"content":[{"type":"text","text":"again"}]}`)
	emit(2, "tool/call", `{"callId":"tool","name":"read","arguments":"{}"}`)
	emit(3, "tool/result", `{"message":{"toolCallId":"tool","content":[{"type":"text","text":"evidence"}]}}`)
	emit(4, "assistant/message", `{"turn":1,"message":{"content":[{"type":"text","text":"answer"}]}}`)
	emit(5, "turn/end", `{"reason":{"kind":"completed"}}`)
	first := log.String()
	emit(6, "user/message", `{"id":"b","source":{"kind":"user"},"content":[{"type":"text","text":"again"}]}`)
	emit(7, "turn/end", `{"reason":{"kind":"aborted","by":"user"}}`)
	path := a.chatLog(src.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	save := func() {
		if err := os.WriteFile(path, []byte(log.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	snap := session.Snapshot()
	at := len(snap.Entries) - 1
	for at > 0 && snap.Entries[at].Kind != events.User {
		at--
	}
	p, err := a.PlanChat("ws", src, snap, at)
	if err != nil {
		t.Fatal(err)
	}
	if string(p.prefix) != first || p.MessageID != "b" || p.snapshot.Seq != 5 {
		t.Fatal("lost tool result or selected wrong repeated prompt")
	}
	snap.Entries[0].Text = "different"
	if _, err := a.PlanChat("ws", src, snap, at); !errors.Is(err, errChatChanged) {
		t.Fatal("accepted divergent history")
	}
	emit(8, "session/title", `{"title":"later"}`)
	save()
	next := tasks.Task{ID: "chat-new", Runtime: "index"}
	if err := a.PublishChat(p, next, nil); !errors.Is(err, errChatChanged) {
		t.Fatal("accepted stale plan", err)
	}
	if _, ok := a.Tasks.Get("ws", src.ID); !ok {
		t.Fatal("lost source")
	}
	if _, err := os.Stat(a.chatLog(next.ID)); !os.IsNotExist(err) {
		t.Fatal("exposed partial history")
	}
}

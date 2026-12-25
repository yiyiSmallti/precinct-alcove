package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func askTranscript(t *testing.T, a *App, req mesh.TranscriptRequest) (mesh.TranscriptResponse, string) {
	t.Helper()
	b, _ := json.Marshal(req)
	out, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: mesh.RoleReadOnly}, mesh.MethodTranscriptGet, b)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var resp mesh.TranscriptResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp, string(raw)
}

func longSnapshot(n int) events.Snapshot {
	snap := events.Snapshot{Title: "长", Seq: n, UsageLog: []events.UsageEntry{{}}}
	for i := range n {
		snap.Entries = append(snap.Entries, events.Entry{UID: fmt.Sprint("u", i), Kind: events.Assistant, Text: fmt.Sprint(i)})
	}
	return snap
}

// snapTerminals shows a terminal session's conversation.
type snapTerminals struct {
	fakeController
	snap events.Snapshot
}

func (s *snapTerminals) RemoteTerminalSnapshot(string, string) (events.Snapshot, bool) {
	return s.snap, true
}

func TestTranscriptPages(t *testing.T) {
	a, w, _ := liveApp(t)
	snap := longSnapshot(100)
	host := &snapTerminals{snap: snap}
	a.Terminals = host
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "term-a", Terminal: &tasks.Terminal{Program: "claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.SaveTranscript(w.ID, "chat-live", snap); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(snap)
	for name, req := range map[string]mesh.TranscriptRequest{
		"saved":    {WorkspaceID: w.ID, TaskID: "chat-live"},
		"live":     {WorkspaceID: w.ID, TaskID: "chat-live", Live: true},
		"terminal": {WorkspaceID: w.ID, TaskID: "term-a"},
	} {
		t.Run(name, func(t *testing.T) {
			whole, raw := askTranscript(t, a, req)
			if len(whole.Snapshot.Entries) != 100 || len(whole.Snapshot.UsageLog) != 1 {
				t.Fatal("not the whole transcript")
			}
			for _, key := range []string{`"paged"`, `"start"`, `"total"`, `"etag"`, `"unchanged"`} {
				if strings.Contains(raw, key) {
					t.Fatalf("old request answered with %s", key)
				}
			}
			for _, c := range []struct{ limit, before, start, end int }{
				{60, 0, 40, 100}, {60, 40, 0, 40}, {10, 40, 30, 40}, {200, 0, 0, 100}, {10, 500, 90, 100},
			} {
				req.Limit, req.Before, req.Etag = c.limit, c.before, ""
				got, _ := askTranscript(t, a, req)
				var want []string
				for i := c.start; i < c.end; i++ {
					want = append(want, fmt.Sprint(i))
				}
				if !got.Paged || !got.Found || *got.Start != c.start || *got.Total != 100 || got.Etag == "" || !slices.Equal(texts(got.Snapshot.Entries), want) {
					t.Fatalf("%+v: start %d total %d %q", c, *got.Start, *got.Total, texts(got.Snapshot.Entries))
				}
				req.Etag = got.Etag
				same, raw := askTranscript(t, a, req)
				if !same.Unchanged || same.Etag != got.Etag || len(same.Snapshot.Entries) != 0 || *same.Total != 100 || !strings.Contains(raw, `"entries":[]`) {
					t.Fatalf("%s", raw)
				}
			}
		})
	}
	if after, _ := json.Marshal(host.snap); string(after) != string(before) {
		t.Fatal("changed the terminal's snapshot")
	}
	// A change of an entry already there makes a new answer.
	req := mesh.TranscriptRequest{WorkspaceID: w.ID, TaskID: "term-a", Limit: 60}
	got, _ := askTranscript(t, a, req)
	host.snap.Entries[99].Result = "完"
	req.Etag = got.Etag
	if now, _ := askTranscript(t, a, req); now.Unchanged || now.Etag == got.Etag || len(now.Snapshot.Entries) != 60 {
		t.Fatalf("missed a change: %+v", now)
	}
	// Not found is told by a host that pages, too.
	if none, _ := askTranscript(t, a, mesh.TranscriptRequest{WorkspaceID: w.ID, TaskID: "chat-none", Limit: 60}); none.Found || !none.Paged || *none.Total != 0 {
		t.Fatalf("%+v", none)
	}
}

// In the middle of a turn the entries still streaming count and keep their
// place, and events of other tasks do not make a new answer.
func TestTranscriptPageMidTurn(t *testing.T) {
	a, w, send := liveApp(t)
	send("session.status", `"status":"running"`)
	for i := range 5 {
		send("session.event", durable(i+1, "user/message", fmt.Sprintf(`{"content":[{"type":"text","text":"%d"}],"source":{"kind":"user"}}`, i)))
	}
	send("session.event", durable(6, "tool/call", `{"callId":"c","name":"shell","arguments":"{}"}`))
	send("session.live", `"kind":"tool-output","callId":"c","text":"输出"`)
	send("session.live", `"kind":"chunk","turn":1,"step":2,"attempt":"x","chunk":{"type":"text-delta","index":0,"text":"写到"}`)
	req := mesh.TranscriptRequest{WorkspaceID: w.ID, TaskID: "chat-live", Live: true, Limit: 3}
	got, _ := askTranscript(t, a, req)
	if want := []string{"4", "shell输出", "写到"}; *got.Start != 4 || *got.Total != 7 || got.Status != "running" || !slices.Equal(texts(got.Snapshot.AllEntries()), want) {
		t.Fatalf("%q", texts(got.Snapshot.AllEntries()))
	}
	older := req
	older.Before = 4
	if page, _ := askTranscript(t, a, older); *page.Start != 1 || !slices.Equal(texts(page.Snapshot.AllEntries()), []string{"1", "2", "3"}) {
		t.Fatalf("%q", texts(page.Snapshot.AllEntries()))
	}
	req.Etag = got.Etag
	if same, _ := askTranscript(t, a, req); !same.Unchanged || same.Status != "running" {
		t.Fatalf("%+v", same)
	}
	send("session.live", `"kind":"chunk","turn":1,"step":2,"attempt":"x","chunk":{"type":"text-delta","index":0,"text":"一半"}`)
	if now, _ := askTranscript(t, a, req); now.Unchanged || !slices.Contains(texts(now.Snapshot.AllEntries()), "写到一半") {
		t.Fatalf("missed streamed text: %+v", now)
	}
}

func TestTranscriptPageHostHistory(t *testing.T) {
	a, w, _ := liveApp(t)
	s := events.NewSession("chat-live")
	s.Restore(longSnapshot(70))
	s.Apply("session.status", json.RawMessage(`{"sessionId":"chat-live","status":"running"}`))
	a.hostHistory = &hostHistory{views: map[[2]string]*hostView{{w.ID, "chat-live"}: {session: s, runtime: "rt"}}}
	req := mesh.TranscriptRequest{WorkspaceID: w.ID, TaskID: "chat-live", Limit: 60}
	got, raw := askTranscript(t, a, req)
	if *got.Start != 10 || len(got.Snapshot.Entries) != 60 || !strings.Contains(raw, `"running":true`) {
		t.Fatalf("%s", raw)
	}
	req.Etag = got.Etag
	if same, raw := askTranscript(t, a, req); !same.Unchanged || !strings.Contains(raw, `"running":true`) {
		t.Fatalf("%s", raw)
	}
	s.Apply("session.status", json.RawMessage(`{"sessionId":"chat-live","status":"idle"}`))
	if now, raw := askTranscript(t, a, req); now.Unchanged || strings.Contains(raw, `"running"`) {
		t.Fatalf("missed the end of the turn: %s", raw)
	}
}

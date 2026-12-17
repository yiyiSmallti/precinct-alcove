package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// liveApp has a task with a runtime whose events the test sends.
func liveApp(t *testing.T) (*App, *workspace.Workspace, func(method, body string)) {
	t.Helper()
	a := desktopTestApp(t)
	w, err := a.Workspaces.Create("实时", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Tasks.Put(w.ID, tasks.Task{ID: "chat-live", Title: "长任务"}); err != nil {
		t.Fatal(err)
	}
	a.lifeMu.Lock()
	if a.life == nil {
		a.life = map[string]*lifecycle{}
	}
	a.life["rt"] = &lifecycle{ws: sidecar.Workspace{ID: w.ID}}
	a.lifeMu.Unlock()
	return a, w, func(method, body string) {
		a.Runtimes.OnEvent("rt", alrt.Event{Method: method, Params: json.RawMessage(`{"sessionId":"chat-live",` + body + `}`)})
	}
}

func durable(seq int, typ, data string) string {
	return fmt.Sprintf(`"event":{"type":%q,"seq":%d,"data":%s}`, typ, seq, data)
}

func getTranscript(t *testing.T, a *App, ws string, live bool) mesh.TranscriptResponse {
	t.Helper()
	b, _ := json.Marshal(mesh.TranscriptRequest{WorkspaceID: ws, TaskID: "chat-live", Live: live})
	out, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{Role: mesh.RoleReadOnly}, mesh.MethodTranscriptGet, b)
	if err != nil {
		t.Fatal(err)
	}
	return out.(mesh.TranscriptResponse)
}

func texts(list []events.Entry) (out []string) {
	for _, e := range list {
		out = append(out, e.Text+e.ToolName+e.Output)
	}
	return out
}

// A device that asks in the middle of a turn gets the turn so far; one that
// does not know how to ask gets what is saved, as before.
func TestLiveTranscriptMidTurn(t *testing.T) {
	a, w, send := liveApp(t)
	send("session.status", `"status":"running"`)
	send("session.event", durable(1, "user/message", `{"content":[{"type":"text","text":"开始"}],"source":{"kind":"user"}}`))
	send("session.event", durable(2, "tool/call", `{"callId":"c","name":"shell","arguments":"{}"}`))
	send("session.live", `"kind":"tool-output","callId":"c","text":"一半输出"`)
	send("session.live", `"kind":"chunk","turn":1,"step":2,"attempt":"x","chunk":{"type":"text-delta","index":0,"text":"写到"}`)

	got := getTranscript(t, a, w.ID, true)
	if want := []string{"开始", "shell一半输出", "写到"}; got.Status != "running" || got.Through == 0 || !slices.Equal(texts(got.Snapshot.AllEntries()), want) {
		t.Fatalf("%+v %q", got, texts(got.Snapshot.AllEntries()))
	}
	if old := getTranscript(t, a, w.ID, false); old.Found || old.Status != "" {
		t.Fatalf("older controller got an unfinished turn: %+v", old)
	}

	// The web client reads the same, without a controller of any kind.
	out, err := a.webAction(context.Background(), mesh.RoleReadOnly, webAction{Action: "state", Workspace: w.ID, Task: "chat-live"})
	if err != nil {
		t.Fatal(err)
	}
	state := out.(map[string]any)
	entries := state["entries"].([]webEntry)
	if len(entries) != 3 || entries[0].Text != "开始" || entries[1].Output != "一半输出" || entries[2].Text != "写到" || !state["workspaces"].([]webWorkspace)[0].Tasks[0].Running {
		t.Fatalf("%+v", state)
	}

	// The answer goes on where the snapshot stopped, over the wire.
	b, _ := json.Marshal(got)
	var wire mesh.TranscriptResponse
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	s := events.NewSession("chat-live")
	s.RestoreLive(wire.Snapshot)
	s.Apply("session.live", json.RawMessage(`{"sessionId":"chat-live","kind":"chunk","turn":1,"step":2,"attempt":"x","chunk":{"type":"text-delta","index":0,"text":"一半"}}`))
	s.Apply("session.event", json.RawMessage(`{"sessionId":"chat-live",`+durable(3, "tool/result", `{"message":{"toolCallId":"c","content":[{"type":"text","text":"完"}]}}`)+`}`))
	if len(s.Entries) != 3 || s.Entries[2].Text != "写到一半" || s.Entries[1].Result != "完" {
		t.Fatalf("%+v", s.Snapshot())
	}

	// Without a window nothing else saves the turn.
	send("session.event", durable(4, "assistant/message", `{"turn":1,"step":2,"message":{"content":[{"type":"text","text":"写到一半，完成"}]}}`))
	send("session.event", durable(5, "turn/end", `{"reason":{"kind":"completed"}}`))
	send("session.status", `"status":"idle"`)
	var saved events.Snapshot
	if err := a.Tasks.LoadTranscript(w.ID, "chat-live", &saved); err != nil || saved.Seq != 5 || saved.Live != nil || len(saved.Entries) != 3 {
		t.Fatalf("%+v %v", saved, err)
	}
	if got := getTranscript(t, a, w.ID, true); got.Status != "idle" || len(got.Snapshot.Entries) != 3 {
		t.Fatalf("%+v", got)
	}
}

// With a window, what it saved after the turn is the better version; what it
// has not saved yet is not missed.
func TestLiveTranscriptPrefersWindowSave(t *testing.T) {
	a, w, send := liveApp(t)
	a.OnEvent = func(string, alrt.Event) {}
	user := func(seq int, text string) {
		send("session.event", durable(seq, "user/message", fmt.Sprintf(`{"content":[{"type":"text","text":%q}],"source":{"kind":"user"}}`, text)))
	}
	send("session.status", `"status":"running"`)
	user(1, "第一轮")
	send("session.status", `"status":"idle"`)
	if got := getTranscript(t, a, w.ID, true); !slices.Equal(texts(got.Snapshot.Entries), []string{"第一轮"}) {
		t.Fatalf("%+v", got)
	}
	time.Sleep(20 * time.Millisecond)
	// An older save that lands late does not hide the turn.
	a.Tasks.SaveTranscript(w.ID, "chat-live", events.Snapshot{Seq: 0})
	if got := getTranscript(t, a, w.ID, true); len(got.Snapshot.Entries) != 1 {
		t.Fatalf("%+v", got)
	}
	a.Tasks.SaveTranscript(w.ID, "chat-live", events.Snapshot{Seq: 1, Entries: []events.Entry{{Kind: events.User, Text: "第一轮（标注）"}}})
	if got := getTranscript(t, a, w.ID, true); !slices.Equal(texts(got.Snapshot.Entries), []string{"第一轮（标注）"}) {
		t.Fatalf("%+v", got)
	}
	send("session.status", `"status":"running"`)
	user(2, "第二轮")
	got := getTranscript(t, a, w.ID, true)
	if !slices.Equal(texts(got.Snapshot.AllEntries()), []string{"第一轮（标注）", "第二轮"}) {
		t.Fatalf("%+v", got)
	}
	a.runtimeExited(alrt.Key{}, "rt", errors.New("崩溃"))
	after := getTranscript(t, a, w.ID, true)
	if after.Status != "idle" || after.Through <= got.Through || len(after.Snapshot.AllEntries()) != 3 {
		t.Fatalf("%+v", after)
	}
}

func TestLiveTranscriptsBounded(t *testing.T) {
	a, w, _ := liveApp(t)
	for i := range 3 * maxIdleLive {
		id := fmt.Sprintf("chat-%d", i)
		if err := a.Tasks.Put(w.ID, tasks.Task{ID: id}); err != nil {
			t.Fatal(err)
		}
		a.Runtimes.OnEvent("rt", alrt.Event{Method: "session.event", Params: json.RawMessage(fmt.Sprintf(`{"sessionId":%q,%s}`, id, durable(1, "user/message", `{"content":[{"type":"text","text":"x"}],"source":{"kind":"user"}}`)))})
	}
	if n := len(a.live.tasks); n > maxIdleLive {
		t.Fatal(n)
	}
	a.live.drop(w.ID, "")
	if len(a.live.tasks) != 0 {
		t.Fatal("still there")
	}
}

// The page's own behaviour: run on a stand-in for the DOM.
func TestDesktopWebPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "testdata/web_client_check.cjs", "web_client.html").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

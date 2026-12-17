package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// turnHost is another device in the middle of a turn of chat-w. With old it
// answers as a version without TranscriptRequest.Live: what was saved last.
type turnHost struct {
	m       *mesh.Manager
	old     bool
	mu      sync.Mutex
	n       uint64
	session *events.Session
	saved   events.Snapshot
	gate    chan struct{} // holds the answered transcript back
	asked   chan struct{}
}

func (h *turnHost) HandleRemoteRequest(_ context.Context, p mesh.TrustedPeer, method string, raw json.RawMessage) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch method {
	case mesh.MethodSnapshot:
		snap := remoteSnap("w")
		snap.Role = p.Role
		snap.Tasks["w"][0].Runtime = "index"
		if h.session.Running() {
			snap.RunningRuntimes = []alrt.Info{{ID: "rt", Running: []string{"chat-w"}}}
		}
		return snap, nil
	case mesh.MethodTranscriptGet:
		var req mesh.TranscriptRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if h.old || !req.Live {
			return mesh.TranscriptResponse{Found: true, Snapshot: h.saved}, nil
		}
		out := mesh.TranscriptResponse{Found: true, Snapshot: h.session.LiveSnapshot(), Status: h.session.Status, Through: h.n, RuntimeID: "rt"}
		if gate := h.gate; gate != nil {
			h.gate = nil
			h.mu.Unlock()
			close(h.asked)
			<-gate
			h.mu.Lock()
		}
		return out, nil
	}
	return nil, errors.New("unsupported")
}

func (h *turnHost) send(e alrt.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.session.Apply(e.Method, e.Params)
	push := mesh.EventPush{WorkspaceID: "w", RuntimeID: "rt", Event: e}
	h.n++
	if !h.old {
		push.N = h.n
	}
	h.m.BroadcastNotification(mesh.NotifyEvent, push)
}

func (h *turnHost) exit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.session.Interrupt("")
	h.n++
	h.m.BroadcastNotification(mesh.NotifyRuntimeExit, mesh.RuntimeExitPush{RuntimeID: "rt", N: h.n})
}

func chunkEvent(text string) alrt.Event {
	b, _ := json.Marshal(text)
	return alrt.Event{Method: "session.live", Params: json.RawMessage(fmt.Sprintf(`{"sessionId":"chat-w","kind":"chunk","turn":1,"step":9,"attempt":"a","chunk":{"type":"text-delta","index":0,"text":%s}}`, b))}
}

func sayEvent(seq int, text string) alrt.Event {
	return alrt.Event{Method: "session.event", Params: userMessage("chat-w", seq, text)}
}

func turnFixture(t *testing.T, old bool) (*Shell, *turnHost, *mesh.Manager, func(string, func(tk *taskView) bool)) {
	t.Helper()
	host, local := newMeshNode(t, "desktop-B", "127.0.0.1:0"), newMeshNode(t, "desktop-A", "")
	h := &turnHost{m: host, old: old, session: events.NewSession("chat-w")}
	host.Handler = h
	s := &Shell{App: &app.App{Mesh: local}}
	local.OnPeerConnected = s.OnMeshPeerConnected
	local.OnNotification = s.OnMeshNotification
	code, _, err := host.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := local.PairWithCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	s.SwitchToDevice("desktop-B")
	t.Cleanup(func() { s.SwitchToDevice("") })
	wait := func(what string, ok func(tk *taskView) bool) {
		t.Helper()
		var last any
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			s.mu.Lock()
			var done bool
			if v := s.views["w"]; v != nil && v.tasks["chat-w"] != nil {
				tk := v.tasks["chat-w"]
				done = ok(tk)
				last = shownTexts(tk)
			}
			s.mu.Unlock()
			if done {
				return
			}
		}
		t.Fatalf("%s: shows %q", what, last)
	}
	wait("connected", func(*taskView) bool { return clientAlive(s.remote.activeClient) })
	s.mu.Lock()
	s.views["w"].current = "chat-w"
	s.mu.Unlock()
	return s, h, local, wait
}

func shownTexts(tk *taskView) (out []string) {
	for _, e := range tk.session.Entries {
		out = append(out, e.Text)
	}
	return out
}

func shows(tk *taskView, want ...string) bool { return slices.Equal(shownTexts(tk), want) }

// reconnect drops the connection, lets meanwhile happen on the host, and
// waits for the window to be back.
func (h *turnHost) reconnect(s *Shell, local *mesh.Manager, wait func(string, func(*taskView) bool), meanwhile func()) {
	s.mu.Lock()
	rc := s.remote.activeClient
	s.mu.Unlock()
	local.Disconnect("desktop-B")
	wait("dropped", func(*taskView) bool { return s.remote.activeClient != rc })
	meanwhile()
	wait("back", func(*taskView) bool { return s.remote.activeClient != rc && clientAlive(s.remote.activeClient) })
}

// What a running task did while the connection was down shows up when it is
// back, in the middle of the turn, and the reply goes on from there.
func TestDesktopReconnectMidTurn(t *testing.T) {
	s, h, local, wait := turnFixture(t, false)
	h.send(statusEvent("chat-w", "running"))
	h.send(sayEvent(1, "开始"))
	wait("first", func(tk *taskView) bool { return shows(tk, "开始") })
	h.reconnect(s, local, wait, func() {
		h.send(sayEvent(2, "断线期间"))
		h.send(chunkEvent("回答到"))
	})
	wait("the gap", func(tk *taskView) bool {
		return tk.session.Running() && shows(tk, "开始", "断线期间", "回答到")
	})
	h.send(chunkEvent("一半"))
	h.send(sayEvent(3, "之后"))
	wait("going on", func(tk *taskView) bool { return shows(tk, "开始", "断线期间", "回答到一半", "之后") })

	// The turn ends while it is down again, with a message waiting.
	h.reconnect(s, local, wait, func() { h.send(statusEvent("chat-w", "idle")) })
	wait("ended", func(tk *taskView) bool { return !tk.session.Running() && len(tk.session.Entries) == 4 })
}

// Events on their way around the answer are folded once each.
func TestRemoteTranscriptJoinsEvents(t *testing.T) {
	s, h, _, wait := turnFixture(t, false)
	h.send(statusEvent("chat-w", "running"))
	h.send(chunkEvent("一"))
	wait("running", func(tk *taskView) bool { return shows(tk, "一") })
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate, h.asked = gate, make(chan struct{})
	h.mu.Unlock()
	s.mu.Lock()
	s.fetchRemoteTranscript("w", "chat-w")
	s.mu.Unlock()
	<-h.asked
	h.send(chunkEvent("二"))
	h.exit()
	wait("exit", func(tk *taskView) bool { return !tk.session.Running() })
	close(gate) // an answer from before both
	wait("joined", func(tk *taskView) bool {
		return !tk.mirror.loading && !tk.session.Running() && len(tk.session.Entries) == 2 && tk.session.Entries[0].Text == "一二"
	})
	// One the answer has already, overtaken by it.
	late, _ := json.Marshal(mesh.EventPush{WorkspaceID: "w", RuntimeID: "rt", N: 2, Event: chunkEvent("一")})
	s.OnMeshNotification(mesh.RemoteNotification{DeviceID: "desktop-B", Method: mesh.NotifyEvent, Params: late})
	s.mu.Lock()
	defer s.mu.Unlock()
	if tk := s.views["w"].tasks["chat-w"]; len(tk.session.Entries) != 2 {
		t.Fatalf("folded twice: %q", shownTexts(tk))
	}
}

// An older host has the saved transcript only: the gap is filled once the
// turn ends and it saved it.
func TestDesktopReconnectOldHost(t *testing.T) {
	s, h, local, wait := turnFixture(t, true)
	h.send(statusEvent("chat-w", "running"))
	h.send(sayEvent(1, "开始"))
	wait("first", func(tk *taskView) bool { return shows(tk, "开始") })
	h.reconnect(s, local, wait, func() { h.send(sayEvent(2, "断线期间")) })
	wait("read", func(tk *taskView) bool { return tk.mirror.behind })
	h.send(sayEvent(3, "之后"))
	h.send(statusEvent("chat-w", "idle"))
	wait("ended", func(tk *taskView) bool { return !tk.session.Running() })
	h.mu.Lock()
	h.saved = h.session.Snapshot()
	h.mu.Unlock()
	wait("the gap", func(tk *taskView) bool { return shows(tk, "开始", "断线期间", "之后") && !tk.mirror.behind })
}

// Retries in the background leave the open menu, a removal that can still
// be undone, and the notice shown alone.
func TestDesktopRetryLeavesWindowAlone(t *testing.T) {
	s, h, local, wait := turnFixture(t, false)
	h.m.Close()
	local.Disconnect("desktop-B")
	wait("dropped", func(*taskView) bool { return s.remote.activeClient == nil })
	committed := false
	s.mu.Lock()
	s.remote.switcherOpen, s.notice = true, "用户正在看的提示"
	s.pendingUndo = &undoState{commit: func() { committed = true }}
	s.mu.Unlock()
	wait("retried twice", func(*taskView) bool { return s.remote.retry >= 3 })
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.remote.switcherOpen || s.notice != "用户正在看的提示" || s.pendingUndo == nil || committed {
		t.Fatalf("menu open %v, notice %q, undo committed %v", s.remote.switcherOpen, s.notice, committed)
	}
	s.pendingUndo = nil
}

// Pairing again replaces the connection without a disconnect reported: the
// window goes over to the new one.
func TestDesktopConnectionReplaced(t *testing.T) {
	s, h, local, wait := turnFixture(t, false)
	s.mu.Lock()
	old := s.remote.activeClient
	s.mu.Unlock()
	code, _, err := h.m.GeneratePairingCode(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := local.PairWithCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	wait("on the new connection", func(*taskView) bool {
		return s.remote.activeClient != old && clientAlive(s.remote.activeClient)
	})
}

package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func statusEvent(session, status string) alrt.Event {
	p, _ := json.Marshal(map[string]string{"sessionId": session, "status": status})
	return alrt.Event{Method: "session.status", Params: p}
}

func pushEvent(t *rapid.T, s *Shell, ws string, e alrt.Event) {
	p, err := json.Marshal(mesh.EventPush{WorkspaceID: ws, RuntimeID: "rt-remote", Event: e})
	if err != nil {
		t.Fatal(err)
	}
	s.OnMeshNotification(mesh.RemoteNotification{DeviceID: "peer", Method: mesh.NotifyEvent, Params: p})
}

// TestProp_MirrorKeepsLocalAndRemoteApart: while the window mirrors a remote
// device, any interleaving of local runtime events, remote task events,
// remote subagent traffic, stop clicks and a remote runtime exit keeps the
// two apart and the remote tasks consistent:
//   - local events land in the local state (seen after switching back), never
//     in the mirrored views;
//   - the mirrored sidebar only lists task sessions — a subagent's session
//     goes to the task that started it;
//   - a remote task that is not running is never left "stopping", and after
//     its runtime exits it is neither running nor stopping.
//
// Covers a77aa00 (#73): "远程镜像期间将本机 OnEvent/OnExit/Approve/
// AnswerQuestions 路由至缓存的本机状态，回合结束清零 stopping 标志"; "收到
// NotifyRuntimeExit 时将受影响远程任务收敛为 exited/idle 并清零 stopping";
// "远程镜像视图路由 subagent 子会话事件至父任务".
func TestProp_MirrorKeepsLocalAndRemoteApart(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		s, _ := newShell(outer)
		local := workspace.Workspace{ID: "ws-local", Name: "local", Dir: outer.TempDir()}
		s.mu.Lock()
		s.views[local.ID] = &wsView{ws: local, runtimeID: "rt-local", tasks: map[string]*taskView{
			"chat-L": {meta: tasks.Task{ID: "chat-L"}, session: events.NewSession("chat-L"), open: map[string]bool{}},
		}}
		s.byRuntime["rt-local"] = local.ID
		remoteWS := workspace.Workspace{ID: "ws-remote", Name: "remote", Profile: "ws-remote"}
		s.applyRemoteSnapshotLocked(&mesh.RemoteClient{DeviceID: "peer", DeviceName: "Peer"}, &mesh.Snapshot{
			Workspaces: []workspace.Workspace{remoteWS},
			// New tasks store their runtime; an empty one is a legacy dsh task.
			Tasks: map[string][]tasks.Task{remoteWS.ID: {{ID: "chat-R1", Runtime: alrt.KindIndex}, {ID: "chat-R2", Runtime: alrt.KindIndex}}},
		})
		// The test's client has no connection: a refresh after an exit is a no-op.
		s.remote.activeClient = nil
		s.mu.Unlock()

		localStatus := "" // what the local task's status must be after switching back
		remoteRunning := map[string]bool{}
		agents := 0
		ops := rapid.IntRange(1, 25).Draw(t, "ops")
		for i := 0; i < ops; i++ {
			switch rapid.SampledFrom([]string{"local", "remote", "stop", "subagent", "agentEvent", "exit"}).Draw(t, "op") {
			case "local":
				st := rapid.SampledFrom([]string{"running", "idle"}).Draw(t, "localStatus")
				s.OnEvent("rt-local", statusEvent("chat-L", st))
				localStatus = st
			case "remote":
				id := rapid.SampledFrom([]string{"chat-R1", "chat-R2"}).Draw(t, "task")
				st := rapid.SampledFrom([]string{"running", "idle"}).Draw(t, "remoteStatus")
				pushEvent(t, s, remoteWS.ID, statusEvent(id, st))
				remoteRunning[id] = st == "running"
			case "stop":
				id := rapid.SampledFrom([]string{"chat-R1", "chat-R2"}).Draw(t, "task")
				if remoteRunning[id] {
					s.mu.Lock()
					s.views[remoteWS.ID].tasks[id].stopping = true // the stop button
					s.mu.Unlock()
				}
			case "subagent":
				parent := rapid.SampledFrom([]string{"chat-R1", "chat-R2"}).Draw(t, "parent")
				agents++
				p, _ := json.Marshal(map[string]string{"parentSessionId": parent, "childSessionId": fmt.Sprint("agent-", agents)})
				pushEvent(t, s, remoteWS.ID, alrt.Event{Method: "subagent.started", Params: p})
			case "agentEvent":
				if agents == 0 {
					continue
				}
				child := fmt.Sprint("agent-", rapid.IntRange(1, agents).Draw(t, "agent"))
				ev, _ := json.Marshal(map[string]any{"type": "tool/call", "seq": i + 1, "data": map[string]string{"toolCallId": fmt.Sprint("c", i), "name": "read"}})
				p, _ := json.Marshal(map[string]any{"sessionId": child, "event": json.RawMessage(ev)})
				pushEvent(t, s, remoteWS.ID, alrt.Event{Method: "session.event", Params: p})
			case "exit":
				p, _ := json.Marshal(mesh.RuntimeExitPush{Key: alrt.Key{Profile: remoteWS.Profile}, RuntimeID: "rt-remote"})
				s.OnMeshNotification(mesh.RemoteNotification{DeviceID: "peer", Method: mesh.NotifyRuntimeExit, Params: p})
				remoteRunning = map[string]bool{}
			}

			s.mu.Lock()
			if _, ok := s.views[local.ID]; ok {
				s.mu.Unlock()
				t.Fatalf("the mirrored views hold the local workspace")
			}
			for id, tk := range s.views[remoteWS.ID].tasks {
				if !taskSession(id) {
					s.mu.Unlock()
					t.Fatalf("mirrored sidebar lists %q, a subagent's session", id)
				}
				if tk.session.Running() != remoteRunning[id] {
					s.mu.Unlock()
					t.Fatalf("remote %s running=%v, want %v", id, tk.session.Running(), remoteRunning[id])
				}
				if tk.stopping && !tk.session.Running() {
					s.mu.Unlock()
					t.Fatalf("remote %s is stopping but not running", id)
				}
			}
			s.mu.Unlock()
		}

		s.SwitchToDevice("")
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.views[local.ID]
		if v == nil {
			t.Fatalf("local workspace missing after switching back")
		}
		if got := v.tasks["chat-L"].session.Status; got != localStatus {
			t.Fatalf("local task status %q after switching back, want %q", got, localStatus)
		}
	})
}

// TestProp_DisconnectDropsTheActiveClient: whatever connect and disconnect
// notices arrive for the mirrored device and others, once the mirrored
// device's connection drops the window holds no client for it, so Refresh
// or a switch reconnects instead of calling a dead connection.
//
// Covers a77aa00 (#73): "远程断线时清空 activeClient 以便直接点击刷新/切换重连".
func TestProp_DisconnectDropsTheActiveClient(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		s, _ := newShell(outer)
		rc := &mesh.RemoteClient{DeviceID: "peer", DeviceName: "Peer"}
		s.mu.Lock()
		s.applyRemoteSnapshotLocked(rc, &mesh.Snapshot{})
		s.mu.Unlock()
		live := true
		for _, n := range rapid.SliceOfN(rapid.Custom(func(t *rapid.T) [2]any {
			return [2]any{rapid.SampledFrom([]string{"peer", "other"}).Draw(t, "dev"), rapid.Bool().Draw(t, "connected")}
		}), 1, 10).Draw(t, "notices") {
			dev, connected := n[0].(string), n[1].(bool)
			s.OnMeshPeerConnected(dev, "direct", connected)
			if dev == "peer" && !connected {
				live = false
			}
			s.mu.Lock()
			got := s.remote.activeClient
			s.mu.Unlock()
			if !live && got != nil {
				t.Fatalf("mirrored device disconnected but the window still holds its client")
			}
			if live && got != rc {
				t.Fatalf("client dropped though the mirrored device never disconnected")
			}
		}
	})
}

// gatedHost is a remote Alcove whose answers the test releases one by one,
// in any order.
type gatedHost struct {
	id, name   string
	mu         sync.Mutex
	open       bool // answer at once
	held       []chan struct{}
	received   int
	answered   int
	transcript events.Snapshot
}

func (h *gatedHost) HandleRemoteRequest(ctx context.Context, _ mesh.TrustedPeer, method string, _ json.RawMessage) (any, error) {
	gate := make(chan struct{})
	h.mu.Lock()
	h.received++
	if !h.open {
		h.held = append(h.held, gate)
	} else {
		close(gate)
	}
	h.mu.Unlock()
	select {
	case <-gate:
	case <-ctx.Done():
	}
	defer func() { h.mu.Lock(); h.answered++; h.mu.Unlock() }()
	switch method {
	case mesh.MethodSnapshot:
		return mesh.Snapshot{
			Device:     mesh.DeviceInfo{DeviceID: h.id, DeviceName: h.name},
			Role:       mesh.RoleFull,
			Workspaces: []workspace.Workspace{{ID: "ws-" + h.name, Name: h.name, Profile: "ws-" + h.name}},
			Tasks:      map[string][]tasks.Task{"ws-" + h.name: {{ID: "chat-1"}}},
		}, nil
	case mesh.MethodTranscriptGet:
		return mesh.TranscriptResponse{Snapshot: h.transcript, Found: true}, nil
	}
	return nil, errors.New("unsupported")
}

// release lets one held request (chosen by pick) answer; false when none is held.
func (h *gatedHost) release(pick func(n int) int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.held) == 0 {
		return false
	}
	i := pick(len(h.held))
	close(h.held[i])
	h.held = append(h.held[:i], h.held[i+1:]...)
	return true
}

// openUp answers every held request and from now on answers at once.
func (h *gatedHost) openUp() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.open = true
	for _, gate := range h.held {
		close(gate)
	}
	h.held = nil
}

func (h *gatedHost) settled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.held) == 0 && h.answered == h.received
}

// pairHosts starts n remote Alcoves and pairs the shell's device with each.
func pairHosts(t *rapid.T, outer *testing.T, s *Shell, names ...string) []*gatedHost {
	var hosts []*gatedHost
	for _, name := range names {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		dir, err := os.MkdirTemp(outer.TempDir(), "host")
		if err != nil {
			t.Fatal(err)
		}
		m, err := mesh.NewManager(mesh.Config{
			Identity:     &identity.Identity{ID: "dev-" + name, Device: name},
			PrivateKey:   priv,
			PeersPath:    filepath.Join(dir, "peers.json"),
			ListenAddr:   "127.0.0.1:0",
			AllowControl: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		h := &gatedHost{id: "dev-" + name, name: name, open: true}
		m.Handler = h
		if err := m.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Close)
		code, _, err := m.GeneratePairingCode(time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err = s.App.Mesh.PairWithCode(ctx, code)
		cancel()
		if err != nil {
			t.Fatalf("pair with %s: %v", name, err)
		}
		hosts = append(hosts, h)
	}
	t.Cleanup(s.App.Mesh.Close)
	return hosts
}

// fewerChecks lowers rapid's default check count for a test whose checks
// each pair real E2EE devices; an explicit -rapid.checks is kept.
func fewerChecks(t *testing.T, n string) {
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == "100" {
		f.Value.Set(n)
		t.Cleanup(func() { f.Value.Set("100") })
	}
}

// quiet waits until every host answered all it was asked and the shell's
// remote state has stopped changing.
func quiet(t *rapid.T, s *Shell, hosts []*gatedHost) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		all := true
		for _, h := range hosts {
			all = all && h.settled()
		}
		if all {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("hosts never settled")
		}
		time.Sleep(2 * time.Millisecond)
	}
	state := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return fmt.Sprintf("%s|%s|%v|%p", s.remote.activeID, s.remote.activeName, s.remote.switching, s.remote.activeSnap)
	}
	last, since := state(), time.Now()
	for time.Since(since) < 60*time.Millisecond {
		time.Sleep(5 * time.Millisecond)
		if cur := state(); cur != last {
			last, since = cur, time.Now()
		}
	}
}

// TestProp_LastDeviceSwitchWins: however device clicks (two remote devices
// and back to local) interleave with the remote answers arriving in any
// order, once everything has answered the window shows the device clicked
// last, its own name, and is no longer "switching".
//
// Covers a77aa00 (#73): "设备切换增加 switchGen 代次校验，丢弃过期异步切换结果".
func TestProp_LastDeviceSwitchWins(t *testing.T) {
	fewerChecks(t, "40")
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		s, _ := newShell(outer)
		hosts := pairHosts(t, outer, s, "B", "C")
		for _, h := range hosts {
			h.mu.Lock()
			h.open = false
			h.mu.Unlock()
		}
		names := map[string]string{"": "", "dev-B": "B", "dev-C": "C"}
		last := ""
		steps := rapid.IntRange(1, 10).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			if rapid.Bool().Draw(t, "click") {
				last = rapid.SampledFrom([]string{"", "dev-B", "dev-C"}).Draw(t, "target")
				s.SwitchToDevice(last)
				continue
			}
			h := hosts[rapid.IntRange(0, 1).Draw(t, "host")]
			// Let the request reach the host before choosing among the held.
			time.Sleep(time.Duration(rapid.IntRange(0, 3).Draw(t, "waitMs")) * time.Millisecond)
			h.release(func(n int) int { return rapid.IntRange(0, n-1).Draw(t, "which") })
		}
		// Everything still outstanding answers, in a drawn order. A switch's
		// request goes out asynchronously and may reach its host only after
		// this, so the hosts then answer at once whatever is still to come.
		for done := false; !done; {
			time.Sleep(5 * time.Millisecond)
			done = true
			for _, h := range hosts {
				if h.release(func(n int) int { return rapid.IntRange(0, n-1).Draw(t, "rest") }) {
					done = false
				}
			}
		}
		for _, h := range hosts {
			h.openUp()
		}
		quiet(t, s, hosts)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.remote.activeID != last {
			t.Fatalf("window shows %q, last click was %q", s.remote.activeID, last)
		}
		if last != "" && s.remote.activeName != names[last] {
			t.Fatalf("window shows %q's id with %q's name", last, s.remote.activeName)
		}
		if s.remote.switching {
			t.Fatalf("still switching after every answer arrived")
		}
	})
}

// TestProp_TranscriptFetchKeepsLiveEvents: when a mirrored task is opened its
// transcript is fetched in the background; whatever live events stream in
// before the fetch answers, they are kept — the fetched transcript only
// fills a task that has seen nothing live.
//
// Covers a77aa00 (#73): "异步拉取远程 transcript 不覆盖已流式到达的实时会话状态".
func TestProp_TranscriptFetchKeepsLiveEvents(t *testing.T) {
	fewerChecks(t, "40")
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		s, _ := newShell(outer)
		hosts := pairHosts(t, outer, s, "B")
		h := hosts[0]
		old := events.NewSession("chat-1")
		old.Apply("session.event", userMessage("chat-1", 1, "from the transcript"))
		h.transcript = old.Snapshot()

		s.SwitchToDevice("dev-B")
		quiet(t, s, hosts)
		h.mu.Lock()
		h.open = false
		h.mu.Unlock()

		s.mu.Lock()
		s.fetchRemoteTranscript("ws-B", "chat-1")
		s.mu.Unlock()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			h.mu.Lock()
			n := len(h.held)
			h.mu.Unlock()
			if n == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("transcript request never reached the host")
			}
		}

		live := rapid.SliceOfN(rapid.SampledFrom([]string{"running", "message"}), 0, 3).Draw(t, "live")
		for i, kind := range live {
			var e alrt.Event
			if kind == "running" {
				e = statusEvent("chat-1", "running")
			} else {
				e = alrt.Event{Method: "session.event", Params: userMessage("chat-1", 100+i, fmt.Sprint("live ", i))}
			}
			pushEventFrom(t, s, "dev-B", "ws-B", e)
		}
		h.release(func(int) int { return 0 })
		quiet(t, s, hosts)

		s.mu.Lock()
		defer s.mu.Unlock()
		tk := s.views["ws-B"].tasks["chat-1"]
		var texts []string
		for _, en := range tk.session.Entries {
			texts = append(texts, en.Text)
		}
		for i, kind := range live {
			if kind == "message" {
				if !slices.Contains(texts, fmt.Sprint("live ", i)) {
					t.Fatalf("live message %d lost; entries %q", i, texts)
				}
			}
		}
		if slices.Contains(live, "running") && !tk.session.Running() {
			t.Fatalf("live running status lost (status %q)", tk.session.Status)
		}
		if len(live) == 0 && !slices.Contains(texts, "from the transcript") {
			t.Fatalf("idle task without live events not filled from the transcript; entries %q", texts)
		}
	})
}

func userMessage(session string, seq int, text string) json.RawMessage {
	data, _ := json.Marshal(map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}, "source": map[string]string{"kind": "user"}})
	ev, _ := json.Marshal(map[string]any{"type": "user/message", "seq": seq, "data": json.RawMessage(data)})
	p, _ := json.Marshal(map[string]any{"sessionId": session, "event": json.RawMessage(ev)})
	return p
}

func pushEventFrom(t *rapid.T, s *Shell, dev, ws string, e alrt.Event) {
	p, err := json.Marshal(mesh.EventPush{WorkspaceID: ws, RuntimeID: "rt", Event: e})
	if err != nil {
		t.Fatal(err)
	}
	s.OnMeshNotification(mesh.RemoteNotification{DeviceID: dev, Method: mesh.NotifyEvent, Params: p})
}

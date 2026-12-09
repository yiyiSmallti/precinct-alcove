package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// HostTerminals runs terminal sessions in the resident host itself (ADR 0017
// 第 2 期 决定 4): the pseudo-terminal, the program and its hooks live as long
// as the host, not a window. Windows and phones see them through
// TerminalHost, as they see a window's. It is the host's side only: the
// conversation view and the approval cards are read from the session's
// records by whoever shows it.
type HostTerminals struct {
	a        *App
	mu       sync.Mutex
	sessions map[string]*hostTerm // by session id
	// watches are the devices watching a session's screen, by peer and
	// session; watchGen numbers them so a newer watch replaces an older.
	watches  map[[2]string]chan struct{}
	watchGen uint64
}

type hostTerm struct {
	ws, id, program string
	term            *vterm.Terminal
	hooks           *termsess.Server
	status          string // running | idle | waiting | exited
	why             string
	exitCode        int
	exited          bool
	// The conversation, read from the program's transcript as it grows.
	transcript string
	conv       *termsess.Conversation
	rec        *termsess.Records
	stop       chan struct{}
}

// NewHostTerminals is the host's terminal sessions, set as App.Terminals.
func NewHostTerminals(a *App) *HostTerminals {
	return &HostTerminals{a: a, sessions: map[string]*hostTerm{}}
}

// Start opens a terminal session running program (claude, codex, shell) in
// workspace wsID and returns its id.
func (h *HostTerminals) Start(ctx context.Context, wsID, program string) (string, error) {
	if !progstatus.Supported {
		return "", errors.New("这台电脑上的 Alcove 宿主还不能跑终端会话")
	}
	if why := h.a.TerminalCheck(ctx, wsID, program); why != "" {
		return "", errors.New(why)
	}
	w, err := h.a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	if program != termsess.Shell && termsess.Find(ctx, program) == "" {
		return "", errors.New("登录 shell 里找不到 " + program)
	}
	id := "term-" + shortRandHex(8)
	dir := h.a.TerminalDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	t := &hostTerm{ws: wsID, id: id, program: program, status: "idle", conv: termsess.NewConversation(program),
		rec: &termsess.Records{Dir: dir}, stop: make(chan struct{})}
	server, err := termsess.Listen(dir, func(hk *termsess.Hook) { h.hook(t, hk) })
	if err != nil {
		return "", err
	}
	node, hookFile, _ := h.a.TerminalHook()
	l := termsess.Launch{Program: program, Dir: w.Dir, ID: id, Socket: server.Addr, Node: node, HookFile: hookFile,
		SettingsFile: filepath.Join(dir, termsess.SettingsName)}
	if program == termsess.Claude && hookFile != "" {
		if err := os.WriteFile(l.SettingsFile, l.ClaudeSettings(), 0o600); err != nil {
			server.Close()
			return "", err
		}
	}
	conn, err := progstatus.NewConn(l.Command(), w.Dir, l.Env(), func(r progstatus.Report) { h.report(t, r) })
	if err != nil {
		server.Close()
		return "", err
	}
	term, err := vterm.New(vterm.Options{Conn: conn, OnExit: func(int) { h.exited(t, conn.ExitCode()) }})
	if err != nil {
		conn.Close()
		server.Close()
		return "", err
	}
	t.term, t.hooks = term, server
	now := time.Now().UTC()
	meta := tasks.Task{ID: id, Title: termsess.Title(program), Runtime: tasks.RuntimeTerminal,
		Terminal: &tasks.Terminal{Program: program, RepoSession: shortRandHex(16)}, CreatedAt: now, UpdatedAt: now}
	if err := h.a.Tasks.Put(wsID, meta); err != nil {
		term.Close()
		server.Close()
		return "", err
	}
	h.mu.Lock()
	h.sessions[id] = t
	h.mu.Unlock()
	go h.follow(t)
	h.a.BroadcastTerminalStateChanged("terminal.created")
	return id, nil
}

func (h *HostTerminals) hook(t *hostTerm, hk *termsess.Hook) {
	if hk.Event == "PermissionRequest" {
		// Asked on the host's controllers (its windows, phones), first
		// answer wins, as a runtime's approval is (ADR 0019 决定 1).
		go h.permission(t, hk)
		return
	}
	h.mu.Lock()
	if p := hk.Field("transcript_path"); p != "" {
		t.transcript = p
	}
	switch hk.Event {
	case "UserPromptSubmit":
		t.status, t.why = "running", ""
	case "Stop":
		t.status = "idle"
	case "Notification":
		if hk.Field("notification_type") != "idle_prompt" {
			t.status, t.why = "waiting", hk.Field("message")
		}
	}
	h.mu.Unlock()
	hk.Abstain()
	h.push(t)
}

func (h *HostTerminals) permission(t *hostTerm, hk *termsess.Hook) {
	tool := hk.Field("tool_name")
	h.mu.Lock()
	t.status, t.why = "waiting", "确认 "+tool
	h.mu.Unlock()
	h.push(t)
	req := alrt.ApprovalRequest{RequestID: "term-ask-" + shortRandHex(6), SessionID: t.id, ToolName: tool, Reason: tool + "：" + hk.Field("tool_input")}
	out, err := h.a.remote.Approve(context.Background(), "terminal:"+t.id, req)
	if err != nil {
		hk.Abstain() // the TUI asks itself
	} else {
		hk.Answer(termsess.PermissionAnswer(out == alrt.AllowedOnce, "用户在 Alcove 里拒绝了"))
	}
	h.mu.Lock()
	t.status, t.why = "running", ""
	h.mu.Unlock()
	h.push(t)
}

func (h *HostTerminals) report(t *hostTerm, r progstatus.Report) {
	h.mu.Lock()
	if t.program == termsess.Claude {
		h.mu.Unlock()
		return // its hooks say it, and more
	}
	switch r.State {
	case progstatus.Working:
		t.status, t.why = "running", ""
	case progstatus.Blocked:
		t.status, t.why = "waiting", r.Message
	default:
		t.status, t.why = "idle", ""
	}
	h.mu.Unlock()
	h.push(t)
}

func (h *HostTerminals) exited(t *hostTerm, code int) {
	h.mu.Lock()
	t.exited, t.exitCode, t.status = true, code, "exited"
	if t.hooks != nil {
		t.hooks.Close()
	}
	select {
	case <-t.stop:
	default:
		close(t.stop)
	}
	h.mu.Unlock()
	if meta, ok := h.a.Tasks.Get(t.ws, t.id); ok && meta.Terminal != nil {
		meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = true, code, time.Now().UTC()
		h.a.Tasks.Put(t.ws, meta)
	}
	h.push(t)
}

// follow reads the program's transcript while the session lives: each
// change of the conversation is saved (conversation.json) and pushed with
// its snapshot to the host's windows and phones.
func (h *HostTerminals) follow(t *hostTerm) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var tail *termsess.Tail
	read := func() {
		h.mu.Lock()
		path := t.transcript
		h.mu.Unlock()
		if path == "" {
			return
		}
		if tail == nil || tail.Path != path {
			tail = &termsess.Tail{Path: path}
		}
		lines, reset, err := tail.Read()
		if err != nil || len(lines) == 0 && !reset {
			return
		}
		h.mu.Lock()
		if reset {
			t.conv = termsess.NewConversation(t.program)
		}
		changed := reset
		for _, l := range lines {
			if t.conv.Feed(l) {
				changed = true
			}
		}
		var snap events.Snapshot
		if changed {
			snap = conversationSnapshot(t)
		}
		info := h.info(t)
		h.mu.Unlock()
		if changed {
			t.rec.SaveConversation(snap)
			h.a.BroadcastTerminalUpdate(t.ws, t.id, info, &snap)
		}
	}
	for {
		select {
		case <-t.stop:
			read()
			return
		case <-tick.C:
			read()
		}
	}
}

// conversationSnapshot is t's conversation as remote controllers read it.
// The caller holds h.mu.
func conversationSnapshot(t *hostTerm) events.Snapshot {
	snap := events.Snapshot{Title: t.conv.Title, Seq: len(t.conv.Entries)}
	for _, e := range t.conv.Entries {
		c := *e
		c.Key = ""
		snap.Entries = append(snap.Entries, c)
	}
	return snap
}

func (h *HostTerminals) info(t *hostTerm) mesh.TerminalSessionInfo {
	return mesh.TerminalSessionInfo{WorkspaceID: t.ws, SessionID: t.id, Program: t.program, Status: t.status,
		Alive: !t.exited, Ready: !t.exited, NeedsTerminal: t.status == "waiting", Why: t.why}
}

func (h *HostTerminals) push(t *hostTerm) {
	h.mu.Lock()
	info := h.info(t)
	h.mu.Unlock()
	h.a.BroadcastTerminalUpdate(t.ws, t.id, info, nil)
}

// RemoteTerminalInfos implements TerminalHost.
func (h *HostTerminals) RemoteTerminalInfos() []mesh.TerminalSessionInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []mesh.TerminalSessionInfo
	for _, t := range h.sessions {
		out = append(out, h.info(t))
	}
	return out
}

// RemoteTerminalSnapshot implements TerminalHost: the live conversation,
// or the saved one of a session that ended before this host started.
func (h *HostTerminals) RemoteTerminalSnapshot(_, sessionID string) (events.Snapshot, bool) {
	h.mu.Lock()
	t := h.sessions[sessionID]
	if t != nil && len(t.conv.Entries) > 0 {
		snap := conversationSnapshot(t)
		h.mu.Unlock()
		return snap, true
	}
	h.mu.Unlock()
	return h.a.LoadTerminalConversation(sessionID)
}

// RemoteTerminalSend implements TerminalHost: text as a bracketed paste,
// then Enter, as a window sends it.
func (h *HostTerminals) RemoteTerminalSend(_ context.Context, _, sessionID, text string) error {
	h.mu.Lock()
	t := h.sessions[sessionID]
	h.mu.Unlock()
	if t == nil || t.exited {
		return errors.New("终端会话不在运行")
	}
	t.term.Paste(text)
	time.Sleep(40 * time.Millisecond)
	t.term.Send([]byte("\r"))
	return nil
}

// RemoteTerminalStop implements TerminalHost: hangs the program up.
func (h *HostTerminals) RemoteTerminalStop(_ context.Context, _, sessionID string) (bool, error) {
	h.mu.Lock()
	t := h.sessions[sessionID]
	h.mu.Unlock()
	if t == nil || t.exited {
		return false, nil
	}
	t.term.Close()
	return true, nil
}

// RemoteTerminalWatch implements TerminalHost: the session's screen as it
// is (VT frames from a mirror of its terminal), then each change every
// 60 ms to the watching peer, until it unwatches, goes away, or the program
// ends. A session that ended shows its saved scrollback.
func (h *HostTerminals) RemoteTerminalWatch(_ context.Context, peerID, wsID, sessionID string, watch bool) (mesh.TerminalWatchResponse, error) {
	key := [2]string{peerID, sessionID}
	h.mu.Lock()
	if stop := h.watches[key]; stop != nil {
		close(stop)
		delete(h.watches, key)
	}
	t := h.sessions[sessionID]
	h.mu.Unlock()
	resp := mesh.TerminalWatchResponse{WorkspaceID: wsID, SessionID: sessionID, Cols: 80, Rows: 24, Seq: 1}
	if !watch {
		return resp, nil
	}
	if t == nil || t.exited {
		resp.Data, _ = h.a.LoadTerminalHistory(sessionID)
		return resp, nil
	}
	m, err := t.term.NewMirror()
	if err != nil {
		return mesh.TerminalWatchResponse{}, err
	}
	if cols, rows := t.term.Size(); cols > 0 && rows > 0 {
		resp.Cols, resp.Rows = cols, rows
	}
	resp.Data, _ = m.Frame()
	resp.Alive = true
	stop := make(chan struct{})
	h.mu.Lock()
	if h.watches == nil {
		h.watches = map[[2]string]chan struct{}{}
	}
	h.watchGen++
	resp.Watch = h.watchGen
	h.watches[key] = stop
	h.mu.Unlock()
	go func() {
		defer m.Close()
		defer func() {
			h.mu.Lock()
			if h.watches[key] == stop {
				delete(h.watches, key)
			}
			h.mu.Unlock()
		}()
		tick := time.NewTicker(60 * time.Millisecond)
		defer tick.Stop()
		seq := resp.Seq
		send := func(data []byte, exited bool) bool {
			cols, rows := t.term.Size()
			if cols <= 0 || rows <= 0 {
				cols, rows = 80, 24
			}
			seq++
			return h.a.NotifyTerminalFrame(peerID, mesh.TerminalFramePush{WorkspaceID: wsID, SessionID: sessionID,
				Cols: cols, Rows: rows, Data: data, Seq: seq, Exited: exited, Watch: resp.Watch})
		}
		for {
			select {
			case <-stop:
				return
			case <-t.term.Done():
				final, _ := m.Frame()
				send(final, true)
				return
			case <-tick.C:
				if frame, _ := m.Frame(); len(frame) > 0 && !send(frame, false) {
					return
				}
			}
		}
	}()
	return resp, nil
}

// HangUp ends every running session, when the host stops.
func (h *HostTerminals) HangUp() {
	h.mu.Lock()
	var ts []*hostTerm
	for _, t := range h.sessions {
		if !t.exited {
			ts = append(ts, t)
		}
	}
	h.mu.Unlock()
	for _, t := range ts {
		t.term.Close()
	}
}

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	watches  map[[2]string]*hostWatch
	resuming map[string]bool // sessions a Resume is starting
	watchGen uint64
	closing  bool
	launches sync.WaitGroup
	hangUp   sync.Once
}

// hostWatch is one device's watch of a session's screen; gen tells a
// newer request from an older one still preparing.
type hostWatch struct {
	gen  uint64
	stop chan struct{}
}

type hostTerm struct {
	ws, id, program string
	term            *vterm.Terminal
	hooks           *termsess.Server
	status          string // running | idle | waiting | exited
	why             string
	exitCode        int
	exiting, exited bool
	// The conversation, read from the program's transcript as it grows.
	transcript  string
	agentID     string
	codexHooks  bool
	conv        *termsess.Conversation
	rec         *termsess.Records
	stop        chan struct{}
	dir         string     // the workspace folder the program runs in
	repoSession string     // the session's id in the session repository (Terminal.RepoSession)
	since       time.Time  // when it started, to find codex's transcript
	ready       bool       // the program took its first hook (it reads input now)
	input       sync.Mutex // one paste-and-Enter at a time
	// ended covers process exit, the transcript follower and admitted hooks.
	// Hook admission and exit are ordered by HostTerminals.mu.
	ended sync.WaitGroup
}

// NewHostTerminals is the host's terminal sessions, set as App.Terminals.
func NewHostTerminals(a *App) *HostTerminals {
	return &HostTerminals{a: a, sessions: map[string]*hostTerm{}, watches: map[[2]string]*hostWatch{}}
}

// Start opens a terminal session running program (claude, codex, shell) in
// workspace wsID and returns its id.
func (h *HostTerminals) Start(ctx context.Context, wsID, program string) (string, error) {
	return h.launch(ctx, wsID, program, nil)
}

// Resume opens again a session whose program ended, or that a stop of the
// host ended (ADR 0017 第 2 期): claude and codex go on with the same agent
// session, a shell starts afresh, under the same task.
func (h *HostTerminals) Resume(ctx context.Context, wsID, sessionID string) error {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return errHostClosing
	}
	t := h.sessions[sessionID]
	if t != nil && !t.exited || h.resuming[sessionID] {
		h.mu.Unlock()
		return nil // runs already, or another device's resume starts it
	}
	if h.resuming == nil {
		h.resuming = map[string]bool{}
	}
	h.resuming[sessionID] = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.resuming, sessionID)
		h.mu.Unlock()
	}()
	if t != nil {
		t.ended.Wait()
	}
	meta, ok := h.a.Tasks.Get(wsID, sessionID)
	if !ok || meta.Terminal == nil {
		return errors.New("找不到终端会话")
	}
	_, err := h.launch(ctx, wsID, meta.Terminal.Program, &meta)
	return err
}

// Recover marks the sessions the host ran before it stopped as ended: their
// programs ended with it (the next start reaps what was left). They can be
// resumed (Resume).
func (h *HostTerminals) Recover() {
	wss, err := h.a.Workspaces.All()
	if err != nil {
		return
	}
	for _, w := range wss {
		list, _ := h.a.Tasks.List(w.ID)
		for _, meta := range list {
			if meta.Terminal != nil && !meta.Terminal.Exited {
				meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = true, -1, time.Now().UTC()
				h.a.Tasks.Put(w.ID, meta)
			}
		}
	}
}

var errHostClosing = errors.New("宿主正在关闭")

// launch starts program for a new task (meta nil) or for meta again.
func (h *HostTerminals) launch(ctx context.Context, wsID, program string, meta *tasks.Task) (string, error) {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return "", errHostClosing
	}
	h.launches.Add(1)
	h.mu.Unlock()
	defer h.launches.Done()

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
	now := time.Now().UTC()
	resume := meta != nil
	if meta == nil {
		id := "term-" + shortRandHex(8)
		meta = &tasks.Task{ID: id, Title: termsess.Title(program), Runtime: tasks.RuntimeTerminal,
			Terminal: &tasks.Terminal{Program: program, RepoSession: shortRandHex(16)}, CreatedAt: now}
		if program == termsess.Claude {
			meta.Terminal.AgentSession = newUUID()
		}
	}
	id := meta.ID
	dir := h.a.TerminalDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	t := &hostTerm{ws: wsID, id: id, program: program, status: "idle", conv: termsess.NewConversation(program),
		rec: &termsess.Records{Dir: dir}, stop: make(chan struct{}), dir: w.Dir, since: time.Now(), ready: program == termsess.Shell,
		repoSession: meta.Terminal.RepoSession, transcript: meta.Terminal.Transcript, agentID: meta.Terminal.AgentSession}
	launched := make(chan struct{})
	started := false
	defer close(launched)
	server, err := termsess.Listen(dir, func(hk *termsess.Hook) {
		<-launched
		if started {
			h.hook(t, hk)
		} else {
			hk.Abstain()
		}
	})
	if err != nil {
		return "", err
	}
	node, hookFile, _ := h.a.TerminalHook()
	t.codexHooks = program == termsess.Codex && hookFile != ""
	l := termsess.Launch{Program: program, Dir: w.Dir, ID: id, Socket: server.Addr, Node: node, HookFile: hookFile,
		SettingsFile: filepath.Join(dir, termsess.SettingsName), AgentSession: meta.Terminal.AgentSession,
		Resume: resume && meta.Terminal.AgentSession != "" && program != termsess.Shell}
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
	term, err := vterm.New(vterm.Options{Conn: conn, OnExit: func(int) {
		<-launched
		if started {
			h.exited(t, conn.ExitCode())
		}
	}})
	if err != nil {
		conn.Close()
		server.Close()
		return "", err
	}
	t.term, t.hooks = term, server
	meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = false, 0, time.Time{}
	meta.UpdatedAt = now
	if err := h.a.Tasks.Put(wsID, *meta); err != nil {
		term.Close()
		server.Close()
		return "", err
	}
	t.ended.Add(2) // process exit and the follower
	h.mu.Lock()
	h.sessions[id] = t
	h.mu.Unlock()
	started = true
	go h.follow(t)
	// Codex names its session at its first turn, so no hook says it is up:
	// it takes input once its screen settled.
	if program == termsess.Codex {
		go func() {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-t.stop:
			case <-timer.C:
				h.mu.Lock()
				t.ready = !t.exiting
				h.mu.Unlock()
			}
		}()
	}
	h.a.BroadcastTerminalStateChanged("terminal.created")
	return id, nil
}

// noteAgent updates the in-memory binding and persists it for Resume.
// The caller holds h.mu.
func (h *HostTerminals) noteAgent(t *hostTerm, agentSession, transcript string) {
	if agentSession != "" && t.agentID != agentSession {
		t.agentID = agentSession
		t.transcript = ""
	}
	if transcript != "" {
		t.transcript = transcript
	}
	meta, ok := h.a.Tasks.Get(t.ws, t.id)
	if !ok || meta.Terminal == nil {
		return
	}
	if meta.Terminal.AgentSession != t.agentID || meta.Terminal.Transcript != t.transcript {
		meta.Terminal.AgentSession, meta.Terminal.Transcript = t.agentID, t.transcript
		h.a.Tasks.Put(t.ws, meta)
	}
}

func (h *HostTerminals) hook(t *hostTerm, hk *termsess.Hook) {
	// The program's own agents in other folders (codex's memory agent) run
	// the same hooks: they are not this session's.
	if cwd := hk.Field("cwd"); cwd != "" && !sameFolder(cwd, t.dir) {
		hk.Abstain()
		return
	}
	h.mu.Lock()
	if h.closing || t.exiting || t.exited {
		h.mu.Unlock()
		hk.Abstain()
		return
	}
	t.ended.Add(1)
	defer t.ended.Done()
	if id, p := hk.Field("session_id"), hk.Field("transcript_path"); id != "" || p != "" {
		h.noteAgent(t, id, p)
	}
	if hk.Event == "PreToolUse" && hk.Field("tool_name") == "AskUserQuestion" {
		h.mu.Unlock()
		h.question(t, hk)
		return
	}
	if hk.Event == "PreToolUse" && hk.Field("tool_name") == "ExitPlanMode" {
		// Its plan confirmation is the TUI's own dialog: answered on the screen.
		t.status, t.why = "waiting", "在终端里确认计划"
		h.mu.Unlock()
		hk.Abstain()
		h.push(t)
		return
	}
	if hk.Event == "PermissionRequest" {
		// Asked on the host's controllers (its windows, phones), first
		// answer wins, as a runtime's approval is (ADR 0019 决定 1).
		h.mu.Unlock()
		h.permission(t, hk)
		return
	}
	t.ready = true
	switch hk.Event {
	case "UserPromptSubmit":
		t.status, t.why = "running", ""
	case "PostToolUse":
		// A dialog the TUI showed (a plan to confirm) was answered.
		if t.status == "waiting" {
			t.status, t.why = "running", ""
		}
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
	// No window or phone to ask: the program asks in its terminal.
	if h.a.Mesh == nil || h.a.Mesh.Controllers() == 0 {
		hk.Abstain()
		return
	}
	h.mu.Lock()
	if t.exiting || t.exited {
		h.mu.Unlock()
		hk.Abstain()
		return
	}
	t.status, t.why, t.ready = "waiting", "确认 "+tool, true
	h.mu.Unlock()
	h.push(t)
	var payload struct {
		Input json.RawMessage `json:"tool_input"`
	}
	json.Unmarshal(hk.Payload, &payload)
	what := string(payload.Input)
	var in map[string]any
	if json.Unmarshal(payload.Input, &in) == nil {
		if c, ok := in["command"].(string); ok {
			what = c
		} else if f, ok := in["file_path"].(string); ok {
			what = f
		}
	}
	req := alrt.ApprovalRequest{RequestID: "term-ask-" + shortRandHex(6), SessionID: t.id, ToolName: tool, Reason: tool + "：" + clipText(what, 500)}
	// The wait ends with the session, or after ten minutes (the TUI asks then).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	go func() {
		select {
		case <-t.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	out, err := h.a.remote.Approve(ctx, "terminal:"+t.id, req)
	// Kept as a window's terminal session keeps its decisions (decisions.jsonl of the session).
	outcome := "deny"
	if err == nil && out == alrt.AllowedOnce {
		outcome = "allow"
	}
	if err == nil {
		t.rec.Decide(termsess.Decision{Time: time.Now().UTC(), WorkspaceID: t.ws, SessionID: t.repoSession, RequestID: req.RequestID,
			Tool: tool, Input: payload.Input, Outcome: outcome, AnsweredIn: "alcove", Device: h.a.Identity.Device})
	}
	if err != nil {
		hk.Abstain() // the TUI asks itself
	} else {
		hk.Answer(termsess.PermissionAnswer(out == alrt.AllowedOnce, "用户在 Alcove 里拒绝了"))
	}
	h.mu.Lock()
	if !t.exiting && !t.exited {
		t.status, t.why = "running", ""
	}
	h.mu.Unlock()
	h.push(t)
}

// question puts claude's AskUserQuestion to the host's controllers, first
// answer wins; claude gets the picks as the hook's answer and asks nothing
// in its terminal. With no controller, or none answering, the TUI asks.
func (h *HostTerminals) question(t *hostTerm, hk *termsess.Hook) {
	var p struct {
		Input json.RawMessage `json:"tool_input"`
	}
	json.Unmarshal(hk.Payload, &p)
	var in struct {
		Questions []struct {
			Question string `json:"question"`
			Header   string `json:"header"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
			MultiSelect bool `json:"multiSelect"`
		} `json:"questions"`
	}
	if h.a.Mesh == nil || h.a.Mesh.Controllers() == 0 || json.Unmarshal(p.Input, &in) != nil || len(in.Questions) == 0 {
		hk.Abstain()
		return
	}
	req := alrt.QuestionRequest{RequestID: "term-q-" + shortRandHex(6), SessionID: t.id}
	for i, q := range in.Questions {
		qq := alrt.Question{ID: strconv.Itoa(i), Question: q.Question, Header: q.Header, MultiSelect: q.MultiSelect}
		for _, o := range q.Options {
			qq.Options = append(qq.Options, struct {
				Label       string `json:"label"`
				Description string `json:"description,omitempty"`
			}{o.Label, o.Description})
		}
		req.Questions = append(req.Questions, qq)
	}
	h.mu.Lock()
	if t.exiting || t.exited {
		h.mu.Unlock()
		hk.Abstain()
		return
	}
	t.status, t.why, t.ready = "waiting", "回答提问", true
	h.mu.Unlock()
	h.push(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	go func() {
		select {
		case <-t.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	out, err := h.a.remote.AnswerQuestions(ctx, "terminal:"+t.id, req)
	answers := map[string]string{}
	for i, a := range out {
		if i >= len(req.Questions) {
			break
		}
		picked := a.Selected
		if a.Custom != "" {
			picked = append(picked, a.Custom)
		}
		if len(picked) > 0 {
			answers[req.Questions[i].Question] = strings.Join(picked, ", ")
		}
	}
	if err != nil || len(answers) < len(req.Questions) {
		hk.Abstain()
	} else {
		hk.Answer(termsess.QuestionAnswer(p.Input, answers))
	}
	h.mu.Lock()
	if !t.exiting && !t.exited {
		t.status, t.why = "running", ""
	}
	h.mu.Unlock()
	h.push(t)
}

// sameFolder reports whether a and b name the same folder.
func sameFolder(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

func (h *HostTerminals) report(t *hostTerm, r progstatus.Report) {
	h.mu.Lock()
	if t.program == termsess.Claude || t.exiting {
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
	defer t.ended.Done()
	h.mu.Lock()
	t.exiting = true
	if t.hooks != nil {
		t.hooks.Close()
	}
	select {
	case <-t.stop:
	default:
		close(t.stop)
	}
	h.mu.Unlock()
	saveScreen(t)

	h.mu.Lock()
	t.exited, t.exitCode, t.status = true, code, "exited"
	if meta, ok := h.a.Tasks.Get(t.ws, t.id); ok && meta.Terminal != nil {
		meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = true, code, time.Now().UTC()
		h.a.Tasks.Put(t.ws, meta)
	}
	h.mu.Unlock()
	h.push(t)
}

// follow reads the program's transcript while the session lives: each
// change of the conversation is saved (conversation.json) and pushed with
// its snapshot to the host's windows and phones.
func (h *HostTerminals) follow(t *hostTerm) {
	defer t.ended.Done()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var tail *termsess.Tail
	var convPath string
	read := func() {
		h.mu.Lock()
		path, agentID := t.transcript, t.agentID
		waitForHook := t.codexHooks && agentID == ""
		h.mu.Unlock()
		if path == "" && t.program == termsess.Codex && !waitForHook {
			p, id := termsess.FindCodexTranscript(t.dir, t.since, agentID)
			h.mu.Lock()
			if p != "" && t.transcript == "" && t.agentID == agentID {
				h.noteAgent(t, id, p)
			}
			path = t.transcript
			h.mu.Unlock()
		}
		if path == "" {
			return
		}
		if tail == nil || tail.Path != path {
			tail = &termsess.Tail{Path: path}
		}
		lines, reset, err := tail.Read()
		if err != nil {
			return
		}
		h.mu.Lock()
		if t.transcript != path {
			tail = nil
			h.mu.Unlock()
			return
		}
		newPath := convPath != "" && convPath != path
		convPath = path
		if reset || newPath {
			t.conv = termsess.NewConversation(t.program)
		}
		changed := reset || newPath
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
		Alive: !t.exited, Ready: !t.exited && t.ready, NeedsTerminal: t.status == "waiting", Why: t.why}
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

func (h *HostTerminals) running(sessionID string) *hostTerm {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.sessions[sessionID]
	if h.closing || t == nil || t.exiting || t.exited {
		return nil
	}
	return t
}

// RemoteTerminalSend implements TerminalHost: text as a bracketed paste,
// then Enter, as a window sends it.
func (h *HostTerminals) RemoteTerminalSend(_ context.Context, _, sessionID, text string) error {
	t := h.running(sessionID)
	if t == nil {
		return errors.New("终端会话不在运行")
	}
	// The TUI takes input once it is up (its first hook); a startup dialog
	// would swallow the message.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		h.mu.Lock()
		ready, stopping := t.ready, h.closing || t.exiting || t.exited
		h.mu.Unlock()
		if stopping {
			return errors.New("终端会话不在运行")
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("终端里的程序还没准备好接收消息，去终端里看看")
		}
	}
	t.input.Lock()
	defer t.input.Unlock()
	t.term.Paste(text)
	time.Sleep(40 * time.Millisecond)
	t.term.Send([]byte("\r"))
	return nil
}

// Input sends keys a window typed into its view of the session's screen.
func (h *HostTerminals) Input(sessionID string, data []byte) error {
	t := h.running(sessionID)
	if t == nil {
		return errors.New("终端会话不在运行")
	}
	t.input.Lock()
	defer t.input.Unlock()
	t.term.Send(data)
	return nil
}

// RemoteTerminalStop implements TerminalHost: hangs the program up.
func (h *HostTerminals) RemoteTerminalStop(_ context.Context, _, sessionID string) (bool, error) {
	t := h.running(sessionID)
	if t == nil {
		return false, nil
	}
	// Claude and Codex stop the turn on Esc and keep the session; a shell
	// has no turn, and stopping it ends it.
	if t.program != termsess.Shell {
		t.input.Lock()
		t.term.Send([]byte{0x1b})
		t.input.Unlock()
		return true, nil
	}
	saveScreen(t)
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
	if old := h.watches[key]; old != nil {
		close(old.stop)
	}
	// This request is the newest for key from now on: an older one still
	// preparing finds itself replaced and installs nothing.
	h.watchGen++
	mine := &hostWatch{gen: h.watchGen, stop: make(chan struct{})}
	h.watches[key] = mine
	if !watch {
		delete(h.watches, key)
	}
	t := h.sessions[sessionID]
	alive := t != nil && !t.exited
	h.mu.Unlock()
	resp := mesh.TerminalWatchResponse{WorkspaceID: wsID, SessionID: sessionID, Cols: 80, Rows: 24, Seq: 1}
	if !watch {
		return resp, nil
	}
	if !alive {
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
	stop := mine.stop
	h.mu.Lock()
	current := h.watches[key] == mine
	h.mu.Unlock()
	if !current {
		m.Close()
		return mesh.TerminalWatchResponse{}, errors.New("这次画面订阅已被之后的订阅或取消取代")
	}
	resp.Watch = mine.gen
	go func() {
		defer m.Close()
		defer func() {
			h.mu.Lock()
			if h.watches[key] == mine {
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

// Unwatch ends peerID's watch gen of the session, if it is still the
// current one: a discarded view's cancel leaves a newer watch alone.
func (h *HostTerminals) Unwatch(peerID, wsID, sessionID string, gen uint64) mesh.TerminalWatchResponse {
	key := [2]string{peerID, sessionID}
	h.mu.Lock()
	if w := h.watches[key]; w != nil && w.gen == gen {
		close(w.stop)
		delete(h.watches, key)
	}
	h.mu.Unlock()
	return mesh.TerminalWatchResponse{WorkspaceID: wsID, SessionID: sessionID}
}

// HangUpWorkspace ends the sessions running in workspace wsID, when it is
// removed.
func (h *HostTerminals) HangUpWorkspace(wsID string) {
	h.mu.Lock()
	var ts []*hostTerm
	for _, t := range h.sessions {
		if t.ws == wsID && !t.exited {
			ts = append(ts, t)
		}
	}
	h.mu.Unlock()
	for _, t := range ts {
		t.term.Close()
	}
}

// Workspace is the workspace of the session a "terminal:<id>" runtime id
// names, for approvals (RuntimeWorkspace).
func (h *HostTerminals) Workspace(runtimeID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.sessions[strings.TrimPrefix(runtimeID, "terminal:")]; t != nil {
		return t.ws
	}
	return ""
}

// saveScreen keeps the session's screen (history.vt) for whoever opens its
// raw view after it ended. Called before a hang-up closes the terminal too:
// a closed terminal has no screen left.
func saveScreen(t *hostTerm) {
	history := t.term.History()
	if len(history) == 0 {
		history = t.term.Snapshot()
	}
	if len(history) > 0 {
		t.rec.SaveHistory(history)
	}
}

// clipText cuts s to at most n bytes on a rune boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// HangUp ends every running session, when the host stops.
func (h *HostTerminals) HangUp() {
	h.stopAdmission()
	h.hangUp.Do(func() {
		h.launches.Wait()
		h.mu.Lock()
		var sessions, running []*hostTerm
		for _, t := range h.sessions {
			sessions = append(sessions, t)
			if !t.exited {
				running = append(running, t)
			}
		}
		h.mu.Unlock()

		var closed sync.WaitGroup
		for _, t := range running {
			closed.Go(func() {
				saveScreen(t)
				t.term.Close()
			})
		}
		closed.Wait()
		for _, t := range sessions {
			t.ended.Wait()
		}
	})
}

func (h *HostTerminals) stopAdmission() {
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
}

// newUUID is a random UUID (v4), as claude takes for --session-id.
func newUUID() string {
	r := make([]byte, 16)
	rand.Read(r)
	r[6] = r[6]&0x0f | 0x40
	r[8] = r[8]&0x3f | 0x80
	b := hex.EncodeToString(r)
	return b[:8] + "-" + b[8:12] + "-" + b[12:16] + "-" + b[16:20] + "-" + b[20:]
}

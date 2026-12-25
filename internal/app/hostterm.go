package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/artifacts"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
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
	// closing is set once the host stops: no session, hook or input is
	// admitted after it; launches counts the starts under way.
	closing  bool
	launches sync.WaitGroup
	hangUp   sync.Once
	// archiveTails keeps each host terminal task's artifact archives in
	// order while allowing different tasks to archive in parallel.
	archiveTails map[string]chan struct{}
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
	marks           *termmarks.Book // the commands its shell ran
	hooks           *termsess.Server
	// gone is closed once the program's process exited (its terminal
	// ending does not say so).
	gone func() <-chan struct{}
	// code is the process's exit code once it exited (nil without
	// progstatus); the terminal's end may come first and report 0.
	code     func() int
	status   string // running | idle | waiting | exited
	why      string
	exitCode int
	exited   bool
	// exiting is set once the program's end began (its hooks closed):
	// nothing new is admitted, the follower makes its last read.
	exiting bool
	// byAlcove: Alcove ended the program (a stop, the workspace's removal,
	// the host stopping), not the program itself; its end is done.
	byAlcove bool
	// The conversation, read from the program's transcript as it grows.
	transcript  string
	codexHooks  bool // codex has Alcove's hooks: its first hook names its rollout
	conv        *termsess.Conversation
	rec         *termsess.Records
	stop        chan struct{}
	dir         string // the workspace folder the program runs in
	repoSession string // the session's id in the session repository (Terminal.RepoSession)
	agent       string // the program's own session id (claude's session_id, codex's), once known
	base        string // the folder's HEAD when it started: the diff of a session the ledger cannot read is against it
	// pending are the permission requests answered in the terminal, their
	// outcome still to be read from the transcript.
	pending []hostPending
	since   time.Time  // when it started, to find codex's transcript
	ready   bool       // the program took its first hook (it reads input now)
	input   sync.Mutex // one paste-and-Enter at a time
	// draft is what was typed into it (Input) and not sent.
	draft termsess.Draft
	// ended is done once the program's end is recorded, the transcript
	// read for the last time and every admitted hook answered: nothing of
	// the session writes after it. Hook admission and the end are ordered
	// by HostTerminals.mu.
	ended sync.WaitGroup
	// inflight counts the hooks admitted and not yet through: the
	// follower's last read settles the requests they leave to the
	// transcript.
	inflight sync.WaitGroup
	// ledger runs the session's ledger writes one at a time, in the order
	// its state changed (they are queued under h.mu); ledgerStatus is the
	// status the last queued write leaves the record with.
	ledger       hostLedger
	ledgerStatus string
	// ledgerFrom is how many of conv's entries are a run's before this one
	// (a resumed agent session's transcript holds them): the ledger has
	// them under that run. ledgerUntil is the transcript's size when this
	// run started; until it was read that far (ledgerReady) nothing is
	// exported.
	ledgerFrom  int
	ledgerUntil int64
	ledgerReady bool
	ports       *hostTermPorts // what it tells the port panel
}

// draftMarked lets the session's draft see the program's output. Its input
// reaches the draft from Input, so it is not counted here again.
type draftMarked struct {
	*MarkedConn
	d *termsess.Draft
}

func (m draftMarked) Read(p []byte) (int, error) {
	n, err := m.MarkedConn.Read(p)
	if n > 0 {
		m.d.Output(p[:n])
	}
	return n, err
}

// hostLedger is a session's queue of ledger writes. Its drain is counted in
// the session's ended while it runs; closed once the end is queued, after
// which nothing is added.
type hostLedger struct {
	mu     sync.Mutex
	q      []func()
	busy   bool
	closed bool
}

// hostPending is a permission request the program asked in its terminal:
// the transcript tells its outcome by the call's id, as a window's.
type hostPending struct {
	reqID, tool, callID string
	input               json.RawMessage
	session             string // the repository session of the run that asked
}

// NewHostTerminals is the host's terminal sessions, set as App.Terminals.
func NewHostTerminals(a *App) *HostTerminals {
	return &HostTerminals{a: a, sessions: map[string]*hostTerm{}, watches: map[[2]string]*hostWatch{}}
}

// Start opens a terminal session running program (claude, codex, shell) in
// workspace wsID and returns its id.
func (h *HostTerminals) Start(ctx context.Context, wsID, program string) (string, error) {
	return h.launch(ctx, wsID, program, nil, termsess.Options{}, "")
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
	// The last run's end first: its follower's last read and its ledger
	// queue (its end, with its own outcome) finish before this run's start
	// (bounded, as a window waits for its last follower).
	if t != nil {
		done := make(chan struct{})
		go func() { t.ended.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			// Its follower is stuck: this run's start ends the last run's
			// record (launch), and what that follower still has goes
			// nowhere, as a window's restart does.
			t.ledger.mu.Lock()
			t.ledger.closed, t.ledger.q = true, nil
			t.ledger.mu.Unlock()
		}
	}
	meta, ok := h.a.Tasks.Get(wsID, sessionID)
	if !ok || meta.Terminal == nil {
		return errors.New("找不到终端会话")
	}
	if meta.Terminal.View == "acp" {
		return errors.New("请在本机窗口恢复原生对话")
	}
	_, err := h.launch(ctx, wsID, meta.Terminal.Program, &meta, termsess.Options{}, "")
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
				// Its record ends now, not once someone resumes it: the
				// host ended that program, so it is done.
				if meta.Terminal.Task == "" && meta.Terminal.RepoSession != "" {
					p := meta.Terminal.Program
					m := sessexport.Meta{SessionID: meta.Terminal.RepoSession, Runtime: p, Title: termsess.Title(p), Kind: "terminal", AgentSession: meta.Terminal.AgentSession}
					if p == termsess.Shell {
						m.Kind = "shell"
					}
					h.a.ExportTerminalEnd(w.ID, meta.ID, "", nil, "", false, true, sessexport.StatusDone, m)
				}
			}
		}
	}
}

var errHostClosing = errors.New("宿主正在关闭")

// launch starts program for a new task (meta nil) or for meta again.
func (h *HostTerminals) launch(ctx context.Context, wsID, program string, meta *tasks.Task, options termsess.Options, worktreeTaskID string) (string, error) {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return "", errHostClosing
	}
	h.launches.Add(1)
	h.mu.Unlock()
	defer h.launches.Done()
	if why := h.a.TerminalCheck(ctx, wsID, program); why != "" {
		return "", errors.New(why)
	}
	projectEnv, err := h.a.TerminalProjectEnv(ctx, wsID)
	if err != nil {
		return "", err
	}
	w, err := h.a.Workspaces.Find(wsID)
	if err != nil {
		return "", err
	}
	inv, err := h.a.AgentSettings().Resolve(ctx, program, false)
	if err != nil {
		return "", fmt.Errorf("无法启动 %s：%w", program, err)
	}
	now := time.Now().UTC()
	resume := false
	if meta != nil {
		_, resume = h.a.Tasks.Get(wsID, meta.ID) // StartTerminal names a new one itself
	}
	if resume && meta.PendingWorktree != nil {
		return "", errPendingCopy
	}
	if resume && meta.Worktree != nil {
		wt, err := h.a.taskWorktree(wsID, meta)
		if err != nil {
			return "", err
		}
		w.Dir = wt.Dir()
	}
	if meta == nil {
		id := "term-" + shortRandHex(8)
		meta = &tasks.Task{ID: id, Title: termsess.Title(program), Runtime: tasks.RuntimeTerminal,
			Terminal: &tasks.Terminal{Program: program, RepoSession: sessexport.NewID()}, CreatedAt: now}
		if program == termsess.Claude {
			meta.Terminal.AgentSession = newUUID()
		}
	}
	cwd, err := h.terminalWorkDir(wsID, w.Dir, worktreeTaskID, meta)
	if err != nil {
		return "", err
	}
	if wt, err := h.a.taskWorktree(wsID, meta); err != nil {
		return "", err
	} else if wt != nil {
		cwd = wt.Dir()
	}
	w.Dir = cwd
	id := meta.ID
	dir := h.a.TerminalDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	t := &hostTerm{ws: wsID, id: id, program: program, status: "idle", conv: termsess.NewConversation(program),
		rec: &termsess.Records{Dir: dir, Redact: h.a.RedactProjectSecrets}, stop: make(chan struct{}), dir: cwd, since: time.Now(), ready: program == termsess.Shell,
		repoSession: meta.Terminal.RepoSession, transcript: meta.Terminal.Transcript, agent: meta.Terminal.AgentSession,
		ledgerStatus: sessexport.StatusIdle, ledgerReady: true}
	// The folder's HEAD now: a session the ledger cannot read leaves its
	// diff since then, commits it made included.
	if head, err := worktree.Head(&worktree.Info{Path: cwd}); err == nil {
		t.base = head
	}
	// Run again: the ledger's record of the last run is closed (ended when
	// its program did; one the host's stop cut off is ended now), and this
	// run is a new repository session, as a window's is. What the
	// transcript holds already is the last run's: not exported again.
	var lastRun, lastStatus string
	if resume {
		// Ended already, unless the host's stop cut it off (done then: Alcove
		// ended it) or its end is still on its way (its own outcome).
		lastStatus = sessexport.StatusDone
		h.mu.Lock()
		if old := h.sessions[id]; old != nil && old.exited {
			lastStatus = sessexport.EndStatus(program == termsess.Shell || old.byAlcove, old.exitCode)
		}
		h.mu.Unlock()
		lastRun = t.repoSession
		t.repoSession = sessexport.NewID()
		meta.Terminal.RepoSession = t.repoSession
		if t.transcript != "" {
			if fi, err := os.Stat(t.transcript); err == nil {
				t.ledgerUntil, t.ledgerReady = fi.Size(), false
			}
		}
	}
	// Hooks and the program's end count only once the session is in place:
	// one that comes while it starts waits for that, and is dropped if the
	// start failed.
	launched := make(chan struct{})
	started := false
	defer close(launched)
	server, err := termsess.Listen(dir, func(hk *termsess.Hook) {
		<-launched
		if started {
			if !h.a.AgentToolHook(wsID, id, program, hk) {
				h.hook(t, hk)
			}
		} else {
			hk.Abstain()
		}
	})
	if err != nil {
		return "", err
	}
	node, hookFile, _ := h.a.TerminalHook()
	t.codexHooks = program == termsess.Codex && hookFile != ""
	l := termsess.Launch{Executable: inv.Command, ExtraArgs: inv.Args, ExtraEnv: inv.Env, Options: options, Program: program, Dir: cwd, ID: id, Socket: server.Addr, Node: node, HookFile: hookFile,
		SettingsFile: filepath.Join(dir, termsess.SettingsName), LogFile: filepath.Join(dir, termsess.AgyLogName),
		AgentSession: meta.Terminal.AgentSession, CLI: h.a.CLIEnv(),
		Resume: resume && meta.Terminal.AgentSession != "" && program != termsess.Shell}
	if len(projectEnv) > 0 {
		l.ExtraEnv = append(append([]string(nil), l.ExtraEnv...), projectEnv...)
	}
	if err := h.a.BrowserCLI(wsID, &l); err != nil {
		server.Close()
		return "", err
	}
	if program == termsess.Agy {
		_ = os.Remove(l.LogFile)
	}
	if a, ok := agents.Get(program); ok && !termsess.Rich(program) {
		l.Argv, l.ArgvHead = a.Argv(""), a.ArgvHead("")
	}
	if err := h.a.HookLaunch(ctx, w, &l); err != nil {
		server.Close()
		return "", err
	}
	if program == termsess.Claude && hookFile != "" {
		if err := os.WriteFile(l.SettingsFile, l.ClaudeSettings(), 0o600); err != nil {
			server.Close()
			return "", err
		}
	}
	// The program's status reports (OSC 7501) are read on the way from its
	// pseudo-terminal where Alcove has its own (macOS, Linux); on Windows
	// MyGo's pseudo-console runs it, without them.
	prefs, _ := h.a.TerminalPreferences()
	command := TerminalCommand(l, prefs)
	env := TerminalEnv(l, prefs)
	opts := vterm.Options{Command: command, Dir: cwd, Env: env}
	t.marks = &termmarks.Book{}
	var conn *progstatus.Conn
	var marked *MarkedConn
	if progstatus.Supported {
		if conn, err = progstatus.NewConn(command, cwd, env, func(r progstatus.Report) { h.report(t, r) }); err != nil {
			server.Close()
			return "", err
		}
		marked = &MarkedConn{Conn: conn, Book: t.marks}
		opts = vterm.Options{Conn: draftMarked{MarkedConn: marked, d: &t.draft}}
	}
	opts.Scrollback = prefs.Scrollback()
	opts.ImageLimit = termimage.StorageLimit
	opts.OnNotify = func(title, body string) { t.marks.Notify(title, body) }
	t.ports = newHostTermPorts(conn)
	opts.OnExit = func(code int) {
		<-launched
		if !started {
			return
		}
		if conn != nil {
			code = conn.ExitCode()
		}
		h.exited(t, code)
	}
	term, err := vterm.New(opts)
	if err != nil {
		if conn != nil {
			conn.Close()
		}
		server.Close()
		return "", err
	}
	t.term, t.hooks = term, server
	if conn == nil {
		t.draft.SetAltQuery(func() bool { return termsess.AltScreen(term.Snapshot()) })
	}
	if marked != nil {
		marked.Attach(term)
	}
	t.ports.watch(term)
	if conn != nil {
		t.gone, t.code = conn.Exited, conn.ExitCode
	}
	meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = false, 0, time.Time{}
	meta.Terminal.Shell = TerminalShellKind(program, prefs)
	meta.UpdatedAt = now
	if err := h.a.Tasks.Put(wsID, *meta); err != nil {
		term.Close()
		server.Close()
		return "", err
	}
	t.ended.Add(2) // the program's end and the follower
	h.mu.Lock()
	h.sessions[id] = t
	// The session ledger (ADR 0013 S5), as a window's terminal session.
	m := h.metaLocked(t)
	if lastRun != "" {
		last := m
		last.SessionID = lastRun
		h.ledgerWrite(t, func() {
			h.a.ExportTerminalEnd(wsID, id, cwd, nil, "", false, true, lastStatus, last)
		})
	}
	h.ledgerWrite(t, func() { h.a.ExportTerminalStart(wsID, id, m) })
	h.mu.Unlock()
	started = true
	go h.follow(t)
	// Codex, Antigravity CLI, and non-Rich CLI agents have no startup hook
	// saying they are up: mark them ready to take input once their screen settles.
	if program == termsess.Codex || program == termsess.Agy || (program != termsess.Shell && !termsess.Rich(program)) {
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

// noteAgent binds t to the agent's session and transcript (a different
// session drops the transcript known for the last one) and keeps them in
// the task, for a later Resume. The caller holds h.mu.
func (h *HostTerminals) noteAgent(t *hostTerm, agentSession, transcript string) {
	if agentSession != "" && t.agent != agentSession {
		t.agent = agentSession
		t.transcript = ""
	}
	if transcript != "" {
		t.transcript = transcript
	}
	meta, ok := h.a.Tasks.Get(t.ws, t.id)
	if !ok || meta.Terminal == nil {
		return
	}
	if meta.Terminal.AgentSession != t.agent || meta.Terminal.Transcript != t.transcript {
		meta.Terminal.AgentSession, meta.Terminal.Transcript = t.agent, t.transcript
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
	if r, ok := termsess.HookReport(t.program, hk); ok {
		hk.Abstain()
		if r != nil {
			h.report(t, *r)
		}
		return
	}
	// Admitted while the session runs, and then counted in ended: the end
	// (and the host's stop) waits for its answer and what it writes.
	h.mu.Lock()
	if h.closing || t.exiting || t.exited {
		h.mu.Unlock()
		hk.Abstain()
		return
	}
	t.ended.Add(1)
	defer t.ended.Done()
	t.inflight.Add(1)
	defer t.inflight.Done()
	// Every hook names the agent's own session.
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
		h.a.alertIn(t.ws, mesh.AlertQuestion, t.id, "终端里的任务在等你确认计划")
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
	alertKind, alertMessage := "", ""
	approvalReminder := false
	switch hk.Event {
	case "UserPromptSubmit":
		t.status, t.why = "running", ""
		h.runningLocked(t)
	case "PostToolUse":
		// A dialog the TUI showed (a plan to confirm) was answered.
		if t.status == "waiting" {
			t.status, t.why = "running", ""
		}
	case "Stop":
		if t.status != "idle" {
			alertKind, alertMessage = mesh.AlertDone, "终端里的这一轮处理已结束"
		}
		t.status, t.why = "idle", ""
		// The turn's last lines may have been read while it still ran.
		h.exportTurnLocked(t)
		h.queueArchiveLocked(t)
	case "Notification":
		if hk.Field("notification_type") != "idle_prompt" {
			wasWaiting := t.status == "waiting" && t.why == hk.Field("message")
			t.status, t.why = "waiting", hk.Field("message")
			if !wasWaiting {
				alertKind, alertMessage = mesh.AlertQuestion, "终端里的程序在等你处理"
				approvalReminder = true
			}
		}
	}
	h.mu.Unlock()
	if approvalReminder && h.a.remote.hasPendingApproval(t.id) {
		alertMessage = ""
	}
	hk.Abstain()
	h.push(t)
	if alertMessage != "" {
		h.a.alertIn(t.ws, alertKind, t.id, alertMessage)
	}
}

func (h *HostTerminals) permission(t *hostTerm, hk *termsess.Hook) {
	tool := hk.Field("tool_name")
	var payload struct {
		Input json.RawMessage `json:"tool_input"`
	}
	json.Unmarshal(hk.Payload, &payload)
	// No window or phone to ask: the program asks in its terminal, and the
	// transcript tells the outcome.
	callID := hk.Field("tool_use_id")
	reqID := "term-ask-" + shortRandHex(6)
	if h.a.Mesh == nil || h.a.Mesh.Controllers() == 0 {
		h.mu.Lock()
		unknown := h.askedInTerminalLocked(t, reqID, tool, callID, payload.Input, t.repoSession)
		h.mu.Unlock()
		if unknown != nil {
			t.rec.Decide(*unknown) // within the hook: the end waits for it
		}
		hk.Abstain()
		return
	}
	h.mu.Lock()
	if t.exiting || t.exited {
		h.mu.Unlock()
		hk.Abstain()
		return
	}
	session := t.repoSession // the run that asks
	t.status, t.why, t.ready = "waiting", "确认 "+tool, true
	h.mu.Unlock()
	h.push(t)
	what := string(payload.Input)
	var in map[string]any
	if json.Unmarshal(payload.Input, &in) == nil {
		if c, ok := in["command"].(string); ok {
			what = c
		} else if f, ok := in["file_path"].(string); ok {
			what = f
		}
	}
	req := alrt.ApprovalRequest{RequestID: reqID, SessionID: t.id, ToolName: tool, Reason: tool + "：" + clipText(what, 500)}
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
	out, by, err := h.a.remote.ApproveBy(ctx, "terminal:"+t.id, req)
	if by == "" {
		by = h.a.Identity.Device // answered on this host's own side
	}
	// Kept as a window's terminal session keeps its decisions
	// (decisions.jsonl of the session): allowed or refused here; anything
	// else (no answer in time, the session ending, another outcome) is the
	// TUI's to ask, and the transcript tells what came of it.
	outcome := ""
	if err == nil && out == alrt.AllowedOnce {
		outcome = "allow"
	} else if err == nil && out == alrt.Rejected {
		outcome = "deny"
	}
	h.mu.Lock()
	if t.exiting || t.exited {
		outcome = "" // the program ended first: the answer never reaches it
	}
	dec := termsess.Decision{Time: time.Now().UTC(), WorkspaceID: t.ws, SessionID: session, RequestID: req.RequestID,
		Tool: tool, Input: payload.Input, Outcome: outcome, AnsweredIn: "alcove", Device: by}
	if outcome != "" {
		m := h.metaLocked(t)
		m.SessionID = session
		reason := termsess.PermissionReason(tool, payload.Input)
		h.ledgerWrite(t, func() { h.a.ExportTerminalDecision(t.ws, t.id, dec, reason, m) })
	}
	var unknown *termsess.Decision
	if outcome == "" {
		unknown = h.askedInTerminalLocked(t, reqID, tool, callID, payload.Input, session)
	}
	if !t.exiting && !t.exited {
		t.status, t.why = "running", ""
	}
	h.mu.Unlock()
	if unknown != nil {
		t.rec.Decide(*unknown) // within the hook: the end waits for it
	}
	if outcome != "" {
		t.rec.Decide(dec)
		hk.Answer(termsess.PermissionAnswer(outcome == "allow", "用户在 Alcove 里拒绝了这一步"))
	} else {
		hk.Abstain() // the TUI asks itself
	}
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
	if t.program == termsess.Claude || t.exiting || t.exited {
		h.mu.Unlock()
		return // its hooks say it, and more; or it ended
	}
	alertKind, alertMessage := "", ""
	switch r.State {
	case progstatus.Working:
		t.status, t.why = "running", ""
		h.runningLocked(t)
	case progstatus.Blocked:
		wasWaiting := t.status == "waiting" && t.why == r.Message
		t.status, t.why = "waiting", r.Message
		if !wasWaiting {
			alertKind, alertMessage = mesh.AlertQuestion, "终端里的程序在等你处理"
		}
	default:
		turnEnded := t.status != "idle"
		t.status, t.why = "idle", ""
		if turnEnded {
			h.exportTurnLocked(t)
			h.queueArchiveLocked(t)
			alertKind, alertMessage = mesh.AlertDone, "终端里的这一轮处理已结束"
		}
	}
	h.mu.Unlock()
	h.push(t)
	if alertMessage != "" {
		h.a.alertIn(t.ws, alertKind, t.id, alertMessage)
	}
}

func (h *HostTerminals) exited(t *hostTerm, code int) {
	defer t.ended.Done()
	// First nothing more is admitted and the follower makes its last read
	// (its end in the ledger takes the exit code), then the session is
	// marked ended.
	h.mu.Lock()
	t.exiting, t.exitCode = true, code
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
	t.exited, t.status = true, "exited"
	if meta, ok := h.a.Tasks.Get(t.ws, t.id); ok && meta.Terminal != nil {
		meta.Terminal.Exited, meta.Terminal.ExitCode, meta.Terminal.EndedAt = true, t.exitCode, time.Now().UTC()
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
	// read takes the transcript's next chunk and reports whether it got
	// anything; final is the read after the program ended (a last line
	// without a newline counts then).
	read := func(final bool) bool {
		h.mu.Lock()
		path, agentID := t.transcript, t.agent
		// Codex with Alcove's hooks names its session at its first hook: no
		// guessing its rollout before that (another codex's could match).
		waitForHook := t.codexHooks && agentID == ""
		h.mu.Unlock()
		// Antigravity CLI logs its conversation id to its per-session --log-file
		// on first turn (and again on /clear or /resume).
		if t.program == termsess.Agy {
			if id := termsess.FindAgyConversation(filepath.Join(h.a.TerminalDir(t.id), termsess.AgyLogName)); id != "" && (id != agentID || path == "") {
				p := termsess.AgyTranscript(id)
				h.mu.Lock()
				if t.agent != id || t.transcript != p {
					h.noteAgent(t, id, p)
				}
				path = t.transcript
				h.mu.Unlock()
			}
		}
		// Codex may name no transcript in its hooks: find it by folder, time
		// and, once known, its session.
		if path == "" && t.program == termsess.Codex && !waitForHook {
			p, id := termsess.FindCodexTranscript(t.dir, t.since, agentID)
			h.mu.Lock()
			if p != "" && t.transcript == "" && t.agent == agentID {
				h.noteAgent(t, id, p)
			}
			path = t.transcript
			h.mu.Unlock()
		}
		if path == "" {
			return false
		}
		newFile := tail != nil && tail.Path != path
		if tail == nil || newFile {
			tail = &termsess.Tail{Path: path}
		}
		tail.Final = final
		// Progress counts a line still being read; positions count only
		// whole lines (a chunk can end inside one).
		start, took := tail.Offset(), tail.Consumed()
		lines, reset, err := tail.Read()
		if err != nil {
			return false
		}
		if len(lines) == 0 && !reset {
			// A chunk inside a line longer than one read: progress all the
			// same, so the final drain goes on.
			return tail.Consumed() > took
		}
		h.mu.Lock()
		if t.transcript != path {
			// Bound to another session meanwhile: read that one next.
			tail = nil
			h.mu.Unlock()
			return true
		}
		if reset {
			// A truncated transcript is read again from the start, as a
			// window's: the entries keep their indexes (those an earlier
			// run left stay its own), so what the ledger has is compared,
			// not taken again.
			t.conv = termsess.NewConversation(t.program)
			start = 0
		}
		if newFile {
			t.ledgerReady = true // a new transcript (/clear) is all this run's
		}
		changed := reset
		off := start
		for _, l := range lines {
			if t.conv.Feed(l) {
				changed = true
			}
			// The lines the transcript held when this run started are the
			// last run's.
			off += int64(len(l)) + 1
			if !t.ledgerReady && off <= t.ledgerUntil {
				t.ledgerFrom = len(t.conv.Entries)
			}
		}
		if !t.ledgerReady && off >= t.ledgerUntil {
			t.ledgerReady = true
		}
		var snap events.Snapshot
		if changed {
			snap = conversationSnapshot(t)
			// The ledger takes the finished entries between turns: lines
			// read after the turn ended. Not while it waits on the user,
			// which is still the turn.
			if t.status == "idle" && !final {
				h.exportTurnLocked(t)
			}
		}
		info := h.info(t)
		h.mu.Unlock()
		if changed {
			t.rec.SaveConversation(snap)
			h.a.BroadcastTerminalUpdate(t.ws, t.id, info, &snap)
		}
		if changed {
			h.settle(t, false)
		}
		return tail.Consumed() > took || reset
	}
	for {
		select {
		case <-t.stop:
			time.Sleep(e2eDelay("ALCOVE_E2E_FOLLOW_END_DELAY"))
			// The terminal's end does not wait for the process: a program
			// handling the hang-up may still write its transcript's last
			// lines or files. Its exit first (bounded).
			h.mu.Lock()
			gone := t.gone
			h.mu.Unlock()
			if gone != nil {
				select {
				case <-gone():
					h.exitCodeAfterExit(t)
				case <-time.After(5 * time.Second):
				}
			}
			// All the program wrote (a far-behind read takes several
			// chunks, bounded), then the end of the session in the ledger.
			for n := 0; n < 256 && read(true); n++ {
			}
			// Requests whose outcome the transcript never told: unknown;
			// those of hooks still on their way (a card the end cut off)
			// first (bounded: the end cancels their waits).
			inflight := make(chan struct{})
			go func() { t.inflight.Wait(); close(inflight) }()
			select {
			case <-inflight:
			case <-time.After(5 * time.Second):
			}
			h.settle(t, true)
			// The program ended: all its entries, a tool it never finished
			// included (as a window's session exports them then).
			h.mu.Lock()
			// This run's own: after those of an earlier run.
			// Until the transcript was read past what an earlier run
			// left (ledgerReady), its entries would be copies: none.
			from := min(t.ledgerFrom, len(t.conv.Entries))
			var all []events.Entry
			if t.ledgerReady {
				all = ledgerEntries(t.conv.Entries[from:], false)
			}
			m := h.metaLocked(t)
			if t.program != termsess.Shell && len(all) > 0 {
				h.ledgerWrite(t, func() { h.a.ExportTerminalEntries(t.ws, t.id, from, all, m, sessexport.StatusIdle) })
			}
			// A shell, or an agent whose transcript gave nothing (not
			// found, unreadable), leaves the ledger the folder's diff since
			// it started instead of a conversation.
			diff := t.program == termsess.Shell || t.conv.Unreadable() || len(all) == 0
			status := sessexport.EndStatus(t.program == termsess.Shell || t.byAlcove, t.exitCode)
			h.ledgerWrite(t, func() { h.a.ExportTerminalEnd(t.ws, t.id, t.dir, nil, t.base, diff, true, status, m) })
			h.queueArchiveLocked(t)
			// The end is the last write: the queue takes nothing more, and
			// ended waits for its drain.
			t.ledger.mu.Lock()
			t.ledger.closed = true
			t.ledger.mu.Unlock()
			h.mu.Unlock()
			return
		case <-tick.C:
			read(false)
		}
	}
}

// exitCodeAfterExit takes the exit code from the process once it exited:
// the terminal's end, which may come before it, reported one too early.
func (h *HostTerminals) exitCodeAfterExit(t *hostTerm) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t.code == nil || t.byAlcove {
		return // one Alcove ended keeps its own
	}
	code := t.code()
	if code == t.exitCode {
		return
	}
	t.exitCode = code
	if !t.exited {
		return
	}
	if meta, ok := h.a.Tasks.Get(t.ws, t.id); ok && meta.Terminal != nil && meta.Terminal.Exited {
		meta.Terminal.ExitCode = code
		h.a.Tasks.Put(t.ws, meta)
	}
}

// metaLocked is what the session ledger records of t. The caller holds
// h.mu.
func (h *HostTerminals) metaLocked(t *hostTerm) sessexport.Meta {
	m := sessexport.Meta{SessionID: t.repoSession, Runtime: t.program, Title: termsess.Title(t.program), Kind: "terminal", AgentSession: t.agent}
	if t.program == termsess.Shell {
		m.Kind = "shell"
	}
	return m
}

// ledgerWrite queues a write of t's ledger. The caller holds h.mu, so the
// writes reach the ledger in the order t's state changed: a turn's entries
// before the next turn's start, a decision before the end. Once the end is
// queued nothing more is.
func (h *HostTerminals) ledgerWrite(t *hostTerm, write func()) {
	l := &t.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.q = append(l.q, write)
	if l.busy {
		return
	}
	l.busy = true
	// Added while follow still holds ended (the queue closes before it
	// returns): HangUp's wait covers the drain.
	t.ended.Add(1)
	go func() {
		defer t.ended.Done()
		for {
			l.mu.Lock()
			if len(l.q) == 0 {
				l.busy = false
				l.mu.Unlock()
				return
			}
			next := l.q[0]
			l.q = l.q[1:]
			l.mu.Unlock()
			next()
		}
	}()
}

// runningLocked records that a turn started, once (a wait on the user in
// the turn is still the turn). The caller holds h.mu.
func (h *HostTerminals) runningLocked(t *hostTerm) {
	if t.ledgerStatus == sessexport.StatusRunning {
		return
	}
	t.ledgerStatus = sessexport.StatusRunning
	ws, id := t.ws, t.id
	h.ledgerWrite(t, func() { h.a.ExportTerminalStatus(ws, id, sessexport.StatusRunning) })
}

// queueArchiveLocked archives the code blocks of a finished turn from a
// resident-host terminal, using the same collection rules as a window's
// session. It skips old entries when the workspace's full secret set was
// not resolved, and orders archives of the same task. The caller holds h.mu.
func (h *HostTerminals) queueArchiveLocked(t *hostTerm) {
	if h.a == nil || h.a.Artifacts == nil || t == nil || t.program == termsess.Shell || t.conv == nil {
		return
	}
	if len(t.conv.Entries) == 0 {
		return
	}
	fallback := t.id
	if meta, ok := h.a.Tasks.Get(t.ws, t.id); ok && strings.TrimSpace(meta.Title) != "" {
		fallback = meta.Title
	}
	blocks := artifacts.CollectBlocks(t.conv.Entries, t.id, fallback)
	if len(blocks) == 0 {
		return
	}
	key := t.ws + "\x00" + t.id
	if h.archiveTails == nil {
		h.archiveTails = map[string]chan struct{}{}
	}
	prev := h.archiveTails[key]
	next := make(chan struct{})
	h.archiveTails[key] = next
	ws, id := t.ws, t.id
	go func() {
		if prev != nil {
			<-prev
		}
		defer func() {
			close(next)
			h.mu.Lock()
			if h.archiveTails[key] == next {
				delete(h.archiveTails, key)
			}
			h.mu.Unlock()
		}()
		// Asked here, without h.mu: it reads the keychain.
		if !h.a.ProjectSecretsReadyForArchive(ws) {
			return
		}
		for _, b := range blocks {
			_, _, _ = h.a.ArchiveArtifact(artifacts.AddInput{
				WorkspaceID: ws,
				TaskID:      id,
				SourceKey:   b.SourceKey,
				Title:       b.Title,
				Kind:        b.Kind,
				Language:    b.Language,
				Content:     []byte(b.Content),
			})
		}
	}()
}

// exportTurnLocked hands the ledger t's finished entries between turns,
// and that it is idle (also when the turn added none). The caller holds
// h.mu.
func (h *HostTerminals) exportTurnLocked(t *hostTerm) {
	t.ledgerStatus = sessexport.StatusIdle
	if t.program == termsess.Shell {
		// No conversation: a command it ran ended.
		ws, id := t.ws, t.id
		h.ledgerWrite(t, func() { h.a.ExportTerminalStatus(ws, id, sessexport.StatusIdle) })
		return
	}
	from := min(t.ledgerFrom, len(t.conv.Entries))
	var finished []events.Entry
	if t.ledgerReady {
		finished = ledgerEntries(t.conv.Entries[from:], true)
	}
	m := h.metaLocked(t)
	h.ledgerWrite(t, func() { h.a.ExportTerminalEntries(t.ws, t.id, from, finished, m, sessexport.StatusIdle) })
}

// askedInTerminalLocked keeps a request the program asks in its own
// terminal, to settle from the transcript by its call's id; one without an
// id (some agents omit it) is unknown at once: its decisions.jsonl row is
// returned for the caller to write once it let go of h.mu, still within
// its hook (counted in ended). The caller holds h.mu.
func (h *HostTerminals) askedInTerminalLocked(t *hostTerm, reqID, tool, callID string, input json.RawMessage, session string) *termsess.Decision {
	p := hostPending{reqID: reqID, tool: tool, callID: callID, input: input, session: session}
	if callID != "" {
		t.pending = append(t.pending, p)
		return nil
	}
	dec := h.terminalDecisionLocked(t, p, "unknown")
	return &dec
}

// terminalDecisionLocked records p answered in the terminal with outcome in
// the ledger (after what is queued) and returns its row. The caller holds
// h.mu.
func (h *HostTerminals) terminalDecisionLocked(t *hostTerm, p hostPending, outcome string) termsess.Decision {
	dec := termsess.Decision{Time: time.Now().UTC(), WorkspaceID: t.ws, SessionID: p.session, RequestID: p.reqID,
		Tool: p.tool, Input: p.input, Outcome: outcome, AnsweredIn: "terminal", Device: h.a.Identity.Device}
	m := h.metaLocked(t)
	m.SessionID = p.session
	reason := termsess.PermissionReason(p.tool, p.input)
	h.ledgerWrite(t, func() { h.a.ExportTerminalDecision(t.ws, t.id, dec, reason, m) })
	return dec
}

// settle records the requests answered in the terminal whose outcome the
// transcript shows now (final: all that are left, unknown when it shows
// none), in decisions.jsonl and the ledger.
func (h *HostTerminals) settle(t *hostTerm, final bool) {
	type decided struct{ dec termsess.Decision }
	var out []decided
	h.mu.Lock()
	defer func() {
		for _, d := range out {
			t.rec.Decide(d.dec)
		}
	}()
	defer h.mu.Unlock()
	kept := t.pending[:0]
	for _, p := range t.pending {
		o := t.conv.PermissionOutcome(p.callID)
		if o == "" && final {
			o = "unknown"
		}
		if o == "" {
			kept = append(kept, p)
			continue
		}
		out = append(out, decided{h.terminalDecisionLocked(t, p, o)})
	}
	t.pending = kept
}

// ledgerEntries is a conversation's entries as the ledger takes them: while
// the program lives (live), the finished prefix (no streaming text, no tool
// still running); once it ended, all.
func ledgerEntries(es []*events.Entry, live bool) []events.Entry {
	var out []events.Entry
	for _, e := range es {
		if live && (e.Streaming || e.Kind == events.Tool && !e.Done) {
			break
		}
		c := *e
		c.AgentEntries, c.AgentSeq = nil, 0 // the export ledger contains the summary only
		c.Key, c.Streaming = "", false
		out = append(out, c)
	}
	return out
}

// conversationSnapshot is t's conversation as remote controllers read it.
// The caller holds h.mu.
func conversationSnapshot(t *hostTerm) events.Snapshot {
	snap := events.Snapshot{Title: t.conv.Title, Seq: len(t.conv.Entries)}
	for _, e := range t.conv.Entries {
		snap.Entries = append(snap.Entries, e.SnapshotEntry())
	}
	return snap
}

func (h *HostTerminals) info(t *hostTerm) mesh.TerminalSessionInfo {
	return mesh.TerminalSessionInfo{WorkspaceID: t.ws, SessionID: t.id, Program: t.program, Status: t.status,
		Alive: !t.exited, Ready: !t.exited && t.ready, NeedsTerminal: t.status == "waiting", Draft: !t.exited && t.draft.Held(), Why: t.why}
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

// running is the session sessionID while its program runs and the host
// does not stop, or nil.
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
func (h *HostTerminals) RemoteTerminalSend(ctx context.Context, _, sessionID, text string) error {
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
	if IsUnattended(ctx) && t.draft.Held() {
		return ErrTerminalDraft
	}
	t.term.Paste(text)
	time.Sleep(40 * time.Millisecond)
	t.term.Send([]byte("\r"))
	t.draft.Write([]byte("\r"))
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
	t.draft.Write(data)
	return nil
}

var _ TerminalController = (*HostTerminals)(nil)

// RemoteTerminalInput implements TerminalController.
func (h *HostTerminals) RemoteTerminalInput(_, sessionID string, data []byte) error {
	return h.Input(sessionID, data)
}

// Clear clears the session's screen and scrollback, as the window's 清空 does
// for a terminal of its own: the window only shows a mirror of this one.
func (h *HostTerminals) Clear(sessionID string) error {
	t := h.running(sessionID)
	if t == nil {
		return errors.New("终端会话已退出")
	}
	if t.term.ClearScreen() {
		t.marks.Clear()
	}
	return nil
}

// RemoteTerminalClear clears the session for a window that shows it.
func (h *HostTerminals) RemoteTerminalClear(_, sessionID string) error { return h.Clear(sessionID) }

// RemoteTerminalResume implements TerminalController.
func (h *HostTerminals) RemoteTerminalResume(ctx context.Context, wsID, sessionID string) error {
	return h.Resume(ctx, wsID, sessionID)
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
	h.mu.Lock()
	t.byAlcove = true
	h.mu.Unlock()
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
	marks, marksVersion := t.marks.Set()
	resp.Commands = &marks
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
			push := mesh.TerminalFramePush{WorkspaceID: wsID, SessionID: sessionID,
				Cols: cols, Rows: rows, Data: data, Seq: seq, Exited: exited, Watch: resp.Watch}
			if set, v := t.marks.Set(); v != marksVersion {
				push.Commands, marksVersion = &set, v
			}
			return h.a.NotifyTerminalFrame(peerID, push)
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
				frame, _ := m.Frame()
				if (len(frame) > 0 || t.marks.Version() != marksVersion) && !send(frame, false) {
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
			t.byAlcove = true
			ts = append(ts, t)
		}
	}
	h.mu.Unlock()
	// Its screen kept first, as the host's stop does: a closed terminal has
	// none left.
	var closed sync.WaitGroup
	for _, t := range ts {
		closed.Go(func() {
			saveScreen(t)
			t.term.Close()
		})
	}
	closed.Wait()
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
	// Nothing new from here on; the starts under way finish first.
	h.stopAdmission()
	h.hangUp.Do(func() {
		h.launches.Wait()
		h.mu.Lock()
		var sessions, running []*hostTerm
		for _, t := range h.sessions {
			sessions = append(sessions, t)
			if !t.exited {
				t.byAlcove = true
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
		// Each program's end recorded, its hooks answered and written:
		// nothing of a session writes into the data directory after the
		// host stopped (those that ended just before may still be writing).
		for _, t := range sessions {
			t.ended.Wait()
		}
	})
}

// stopAdmission refuses new sessions, hooks and input from now on (the
// host is stopping).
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

// e2eDelay is a delay the end-to-end tests set to hold a step:
// ALCOVE_E2E_FOLLOW_END_DELAY a transcript follower's last read.
func e2eDelay(name string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(name))); err == nil && d > 0 {
		return d
	}
	return 0
}

var _ TerminalDriver = (*HostTerminals)(nil)

// StartTerminal implements TerminalDriver.
func (h *HostTerminals) StartTerminal(ctx context.Context, start TerminalStart) error {
	meta := NewTerminalTask(start)
	_, err := h.launch(ctx, start.Workspace, start.Program, &meta, start.Options, "")
	return err
}

// TerminalText implements TerminalDriver.
func (h *HostTerminals) TerminalText(_, sessionID string) (string, bool) {
	t := h.running(sessionID)
	if t == nil {
		return "", false
	}
	return t.term.Text(), true
}

// CloseTerminal implements TerminalDriver: hangs the program up, keeping
// its screen.
func (h *HostTerminals) CloseTerminal(_ context.Context, _, sessionID string) error {
	t := h.running(sessionID)
	if t == nil {
		return nil
	}
	saveScreen(t)
	h.mu.Lock()
	t.byAlcove = true
	h.mu.Unlock()
	t.term.Close()
	return nil
}

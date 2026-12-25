package shell

// Terminal sessions (ADR 0014): the user's own claude, codex or login shell
// in a pseudo-terminal of the MyGo terminal plugin, listed with the tasks.
// Under them is always the real TUI process; over it two views, the
// conversation (from the agent's transcript and hooks, drawn as a task's)
// and the terminal itself, one button apart.
//
// Ways this can go wrong, and what guards against each:
//   - the view's entries and the TUI disagree: the conversation is only ever
//     the transcript's lines and the hooks' events, never the screen;
//   - a message typed in the conversation lands in a dialog of the TUI:
//     while the TUI waits on the user (a notification, OSC 9, the bell, no
//     SessionStart after launch) the composer is paused;
//   - a permission is decided by Alcove when the user did not: the hook
//     waits for the user's click; no click, no answer, and the TUI asks;
//   - two processes write one agent session: a session resumes only once
//     its own process is gone (one terminal per session record);
//   - Alcove's own variables or API keys leak into the user's program:
//     termsess.Launch unsets them before exec;
//   - closing a window must not hang up a daemon-owned PTY: detach
//     the mirror separately from an explicit hang-up;
//   - the transcript is in a format this version does not read: the view
//     says so and the session falls back to the terminal view.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/ports"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/progstatus"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/termdaemon"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// Views of a terminal session.
const (
	viewConversation = "conversation"
	viewTerminal     = "terminal"
)

// draftTerminal marks a destination of the new task page that opens a
// terminal session: "terminal:claude", "terminal:codex".
const draftTerminal = "terminal:"

// Local-only handovers and local folder pickers cannot use a remote path.
const remoteTerminalErr = "请在目标设备的项目中选择「新终端任务」。"

// startupGrace is how long after launch a program has to start its
// session (SessionStart) before Alcove takes it that the TUI waits on the
// user: a first login, trusting the folder or Alcove's hooks.
var startupGrace = 8 * time.Second

// codexReady tells from codex's screen that its TUI is ready for a
// message: the foot of its input shows, and no dialog of its startup
// (trusting the folder, reviewing hooks, which draw over the input) waits
// for a key. Codex (0.174) runs no SessionStart hook for its session until
// the first turn, so its session counts as started at this, or at its
// first hook.
func codexReady(screen string) bool {
	return strings.Contains(screen, "for shortcuts") && !codexDialog(screen)
}

// codexDialog tells that one of codex's own dialogs waits for a key: its
// startup dialogs, which may come after the input shows (reviewing hooks),
// and those of a turn. The conversation view cannot answer them.
func codexDialog(screen string) bool {
	return strings.Contains(screen, "enter confirm") || strings.Contains(screen, "enter continue")
}

// codexSettle is how long codex's input has to show with no dialog over
// it before its session counts as started.
var codexSettle = 3 * time.Second

// codexWaits is why a session waits while codexDialog holds.
const codexWaits = "Codex 在终端里等你确认（信任文件夹、hooks 或它自己的提问）"

// agyReady tells from Antigravity CLI's screen that its TUI is ready for
// input: its shortcut hint is up and no blocking dialog is over it.
func agyReady(screen string) bool {
	return strings.Contains(screen, "for shortcuts") && !agyDialog(screen)
}

// agyDialog tells that Antigravity CLI is showing a blocking confirmation
// or sign-in dialog in its TUI that the conversation view cannot answer.
func agyDialog(screen string) bool {
	for _, pat := range []string{
		"Allow once", "Always allow", "Sign in to", "enter confirm", "enter continue",
	} {
		if strings.Contains(screen, pat) {
			return true
		}
	}
	return false
}

// agySettle is how long Antigravity CLI's input has to show with no dialog
// over it before its session counts as started.
var agySettle = 1500 * time.Millisecond

// agyWaits is why a session waits while agyDialog holds.
const agyWaits = "Antigravity CLI 在终端里等你确认（登录、权限或它自己的提问）"

// termState is a terminal session's live state, on its task view.
type termState struct {
	pid      func() int
	sampleID string

	link      *termdaemon.Link // to the daemon that holds the PTY; nil when this process does
	rejoining bool             // its PTY may run on in the daemon: being taken back
	restored  bool             // taken back from the daemon by this window
	marks     *termmarks.Book  // the commands its shell ran
	inv       agents.Invocation
	acp       *acpState
	options   termsess.Options
	plugin    termsess.PluginLaunch // what plugins made of this start
	term      *vterm.Terminal       // the running program; nil once it ended
	hist      *vterm.Terminal       // the scrollback of a session that ended
	// exitHistory is the scrollback taken when the program last ended, the
	// same history.vt gets: remote controllers read it while the save is
	// still under way.
	exitHistory []byte
	hooks       *termsess.Server
	// Read-only preview when hooks have not provided a durable identity.
	screenEntries []*events.Entry
	conv          *termsess.Conversation
	tail          *termsess.Tail
	rec           *termsess.Records
	dir           string // where the program runs
	// exited is closed once the running program's process exited (wait
	// off the UI thread); set with term.
	exited     func() <-chan struct{}
	code       func() int // the exit code once exited (with exited, or nil)
	stop       chan struct{}
	gen        int    // counts launches; callbacks of an earlier one are dropped
	codexHooks bool   // wait for a hook identity before discovering a new rollout
	starts     int    // programs started, for the e2e's pid check
	ptyID      string // the running terminal's id in the port URL watcher

	launching bool
	// run is the gen of the program that runs (or last ran); gen moves on
	// as a new one is being launched. followDone closes once that run's
	// transcript follower returned, its end in the ledger queued.
	run        int
	followDone chan struct{}
	endQueued  int // the run whose end the ledger has queued: once each
	// byAlcove: Alcove ended the program (hang-up, handover, the
	// workspace's removal, quitting), not the program itself.
	byAlcove bool
	base     string // the folder's HEAD when the program started
	started  time.Time
	// sessionStarted is set once the program's SessionStart hook came.
	sessionStarted bool
	// nextSend is when a message may be pasted: after the Enter of the
	// one before.
	nextSend time.Time
	// draft is what the user typed into the terminal and did not send.
	draft *termsess.Draft
	// needsTerminal is set while the TUI waits on the user for something
	// the conversation cannot draw; why says what, as far as Alcove knows.
	needsTerminal bool
	why           string
	// status is the program's latest status report (OSC 7501), "" when it
	// reported none; statusWaits is set while needsTerminal is that
	// report's, which a later one clears.
	status      string
	statusWaits bool
	// lastStop is when the latest turn ended: a bell or notification just
	// after it is the turn's own, not a TUI waiting.
	lastStop time.Time
	// unreadable is why the transcript cannot be shown, "" when it can.
	unreadable string
	// missing is set when the login shell does not find the program: the
	// view shows how to install it.
	missing  bool
	ending   bool // asking whether to end the program
	checking bool
	// installing runs the install command in this session's terminal.
	installing bool
	// pending are the permission requests answered in the terminal, to be
	// resolved from the transcript (ADR 0013 §3).
	pending []termPending
	err     string
	// changes is the side panel's 改动: git's view of the session's
	// folder, and the patch of each file opened in it.
	changes     []termChange
	changesAt   time.Time
	changesBusy bool
	patches     map[string]string
	// commands are the 「/」 menu's, read once (cmdLoading meanwhile).
	commands   []termsess.Command
	cmdLoading bool
	// attach are the images to go with the next message.
	attach []string
	// convSeq increases monotonically whenever conv.Entries changes, so
	// remote controllers can tell a newer snapshot from an older one even
	// when a tool result updates an existing entry in place.
	convSeq int
	// ledgerFrom is how many of conv's entries the session ledger had
	// before this program started: a resumed agent session's transcript
	// also holds the turns of the task it was handed from (that task
	// exported them) and of this session's earlier runs. ledgerUntil is the
	// transcript's size at the start; until the tail has read that far
	// (ledgerReady) nothing is exported, as the entries would be copies.
	ledgerFrom  int
	ledgerUntil int64
	ledgerReady bool
	// projectEnv are the workspace's project secret variables for this run.
	projectEnv []string
}

type termPending struct {
	reqID, tool, callID string
	input               json.RawMessage
	// session is the repository session of the run that asked.
	session string
}

type termChange struct{ code, path string }

// termAsk is a permission request of a terminal session's hook, on an
// approval card.
type termAsk struct {
	tk     *taskView
	hook   *termsess.Hook
	tool   string
	input  json.RawMessage
	callID string
	// session is the repository session of the run that asked: an answer
	// that comes after the run ended is that run's, not a later one's.
	session string
}

// isTerminal reports whether tk is a terminal session.
func (tk *taskView) isTerminal() bool { return tk != nil && tk.meta.Terminal != nil }

// termView is the view the session shows: the conversation unless the user
// last chose the terminal, a shell (no transcript) or an unreadable
// transcript.
func termView(tk *taskView) string {
	if tk.isACP() {
		return viewConversation
	}
	if !termsess.Rich(tk.meta.Terminal.Program) {
		return viewTerminal
	}
	if tk.meta.Terminal.View == viewTerminal || tk.term != nil && tk.term.unreadable != "" {
		return viewTerminal
	}
	return viewConversation
}

// attachTerminal gives a terminal session's view its state, from what was
// saved. Look for a live PTY before closing a previous run's record.
func (s *Shell) attachTerminal(v *wsView, tk *taskView) {
	ts := &termState{dir: terminalDir(v, tk), rec: &termsess.Records{Dir: s.App.TerminalDir(tk.meta.ID), Redact: s.App.RedactProjectSecrets}, patches: map[string]string{}}
	if s.App != nil {
		if saved, ok := s.App.LoadTerminalConversation(tk.meta.ID); ok {
			ts.convSeq = saved.Seq
			if tk.isACP() {
				tk.session.RestoreLive(saved)
			} else if saved.Seq > 0 {
				tk.session.Restore(saved)
			}
		}
	}
	tk.term = ts
	ts.conv = termsess.NewConversation(tk.meta.Terminal.Program)
	if s.reattachTerminal(v, tk) {
		return
	}
	if !tk.meta.Terminal.Exited {
		// No owner survived, or the program exited while we were away.
		tk.meta.Terminal.Exited = true
		if tk.meta.Terminal.EndedAt.IsZero() {
			tk.meta.Terminal.EndedAt = tk.meta.UpdatedAt
		}
		s.saveTask(v, tk)
		if s.daemon.manager != nil {
			s.saveTerminalManifest(v, tk)
		}
		// Its record ends now, not once someone continues it: Alcove
		// ended that program, so it is done. One a task goes on with is
		// the task's to end.
		if s.exportsTerminal(v, tk) && tk.meta.Terminal.Task == "" {
			ws, task, dir, m := v.ws.ID, tk.meta.ID, ts.dir, s.ledgerMeta(v, tk)
			s.ledgerWrite(func() { s.App.ExportTerminalEnd(ws, task, dir, nil, "", false, true, sessexport.StatusDone, m) })
		}
	}
	tk.session.Status = "idle"
	if tk.isACP() {
		ts.conv.Entries = tk.session.Entries
		return
	}
	s.reloadTranscript(v, tk)
}

// terminalDir is where a session's program runs: its worktree, or the
// workspace's folder.
func terminalDir(v *wsView, tk *taskView) string {
	return taskDir(v, tk)
}

// transcriptPath is where the session's agent writes its transcript, as
// far as Alcove knows yet.
func transcriptPath(tk *taskView, dir string) string {
	t := tk.meta.Terminal
	switch {
	case t.Transcript != "":
		return t.Transcript
	case t.Program == termsess.Claude && t.AgentSession != "":
		return termsess.ClaudeTranscript(dir, t.AgentSession)
	case t.Program == termsess.Agy && t.AgentSession != "":
		return termsess.AgyTranscript(t.AgentSession)
	}
	return ""
}

// reloadTranscript reads the whole transcript again, in the background,
// into a fresh conversation (a session reopened after a restart).
func (s *Shell) reloadTranscript(v *wsView, tk *taskView) {
	ts := tk.term
	path := transcriptPath(tk, ts.dir)
	if path == "" {
		return
	}
	program, starts := tk.meta.Terminal.Program, ts.starts
	go func() {
		conv := termsess.NewConversation(program)
		tail := &termsess.Tail{Path: path}
		for {
			took := tail.Consumed()
			lines, _, err := tail.Read()
			if err != nil {
				s.post(func() { ts.unreadable = tx("读不了这个会话的转录：") + describe(err) })
				return
			}
			if len(lines) == 0 && tail.Consumed() == took {
				break
			}
			for _, l := range lines {
				conv.Feed(l)
			}
		}
		s.post(func() {
			s.withLocalState(func() {
				if tk.term != ts || ts.term != nil || ts.starts != starts {
					return // a launch took over
				}
				ts.conv, ts.tail = conv, tail
				s.showConversation(v, tk)
				s.archiveTaskOutputs(v, tk)
			})
		})
	}()
}

// showConversation puts the conversation's entries on the task view.
func (s *Shell) showConversation(v *wsView, tk *taskView) {
	ts := tk.term
	ts.convSeq++
	if ts.convSeq < len(ts.conv.Entries) {
		ts.convSeq = len(ts.conv.Entries)
	}
	tk.session.Entries = ts.conv.Entries
	if ts.conv.Unreadable() && ts.unreadable == "" {
		ts.unreadable = fmt.Sprintf(tx("这个 %s 版本的转录格式 Alcove 读不懂，已换成终端视图；终端照常可用。"), termsess.Title(tk.meta.Terminal.Program))
	}
	if (ts.conv.Program == termsess.Codex || ts.conv.Program == termsess.Agy) && ts.term != nil {
		if ts.conv.Running {
			if tk.session.Status != "running" {
				s.exportTerminalRunning(v, tk)
			}
			tk.session.Status = "running"
		} else if tk.session.Status == "running" && ts.conv.Known > 0 {
			tk.session.Status = "idle"
			s.archiveTaskOutputs(v, tk)
		}
	}
	title := ts.conv.Title
	if title == "" {
		for _, e := range ts.conv.Entries {
			if e.Kind == events.User {
				title = titleFrom(e.Text)
				break
			}
		}
	}
	titleChanged := false
	if title != "" && title != tk.meta.Title {
		tk.meta.Title = title
		s.saveTask(v, tk)
		titleChanged = true
	}
	s.resolvePending(v, tk)
	s.notifyTerminalRemote(v, tk, true)
	if titleChanged && s.App != nil {
		s.App.BroadcastTerminalStateChanged("terminal.title")
	}
}

// newTerminal adds a terminal session running program to v and starts it;
// first, when set, is its first message.
// startHostTerminal opens a terminal session on the resident host this
// window shows, sends it the first message once the program runs, and
// shows it when the host's state comes back.
func (s *Shell) startHostTerminal(v *wsView, program, first string) {
	s.startHostWithOptions(v, program, first, termsess.Options{}, nil, "")
}
func (s *Shell) startHostWithOptions(v *wsView, program, first string, options termsess.Options, side *sideState, worktreeTaskID string) {
	if !s.canControlDesktop() {
		v.err = tx("打开终端需要完全控制权限和有效连接")
		return
	}
	wsID, hostID := v.ws.ID, s.remote.activeID
	inline := s.remote.activeSnap != nil && s.remote.activeSnap.DesktopEpoch != ""
	req := mesh.TerminalStartRequest{WorktreeTaskID: worktreeTaskID, Options: options, WorkspaceID: wsID, Program: program}
	if inline {
		req.First = first
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rc, err := s.App.Mesh.Connect(ctx, hostID)
		var started struct {
			SessionID string `json:"sessionId"`
		}
		if err == nil {
			err = rc.Call(ctx, mesh.MethodTerminalStart, req, &started)
		}
		// The host holds the message until the program is up.
		if !inline && err == nil && strings.TrimSpace(first) != "" {
			err = rc.Call(ctx, mesh.MethodTaskSend, mesh.TaskSendRequest{WorkspaceID: wsID, SessionID: started.SessionID, Text: first, InputKind: "launch"}, nil)
		}
		s.post(func() {
			if s.remote.activeID != hostID || s.views[wsID] != v {
				return
			}
			if err != nil {
				if side != nil {
					s.notice = tx("无法打开终端：") + describe(err)
					return
				}
				if vv := s.views[wsID]; vv != nil {
					vv.err = tx("打开远端终端失败：") + describe(err)
					if vv.draft == "" && started.SessionID == "" {
						setDraft(&vv.draft, first)
					}
				}
				return
			}
			// The new session is the one shown once the host's state is back.
			if side != nil {
				s.showSideTerminal(v, side, started.SessionID)
			} else {
				if vv := s.views[wsID]; vv != nil {
					vv.pendingCurrent = started.SessionID
				}
				s.focus(wsID)
			}
			s.refreshActiveRemote()
		})
	}()
}

func (s *Shell) newTerminal(v *wsView, program string, worktree bool, first string) *taskView {
	if s.isRemote() {
		s.startHostWithOptions(v, program, first, v.cliOptions(program, first), nil, "")
		return nil
	}
	return s.startTerminal(v, program, worktree, nil, "", "", first, nil)
}

// newTerminalIn starts a terminal session that takes over task from (切换
// Agent 继续): in from's worktree when it has one, titled as from.
func (s *Shell) newTerminalIn(v *wsView, program string, wt *worktree.Info, title, from, first string) *taskView {
	if s.isRemote() {
		v.err = tx(remoteTerminalErr)
		return nil
	}
	return s.startTerminal(v, program, false, wt, title, from, first, nil)
}

func (s *Shell) startTerminal(v *wsView, program string, worktree bool, wt *worktree.Info, title, from, first string, side *sideState) *taskView {
	return s.startDeviceTerminal(v, program, worktree, wt, title, from, first, nil, side)
}

// startDeviceTerminal starts the session on this device: for another device
// (remote, its options), in the right column side, or as the page shown.
func (s *Shell) startDeviceTerminal(v *wsView, program string, worktree bool, wt *worktree.Info, title, from, first string, remote *termsess.Options, side *sideState) *taskView {
	id := "term-" + newID()[:16]
	if title == "" {
		title = termsess.Title(program)
	}
	meta := tasks.Task{ID: id, Title: title, Runtime: tasks.RuntimeTerminal, Worktree: wt, HandedFrom: from,
		Terminal: &tasks.Terminal{Program: program, RepoSession: uuid4(), View: viewConversation}}
	if program == termsess.Claude {
		meta.Terminal.AgentSession = uuid4()
	}
	meta.Terminal.View = s.initialAgentView(program)
	if worktree {
		meta.PendingWorktree = s.pendingCopy(v, first)
	}
	tk := s.addTask(v, meta)
	tk.term = &termState{rec: &termsess.Records{Dir: s.App.TerminalDir(id), Redact: s.App.RedactProjectSecrets}, patches: map[string]string{}}
	if from == "" {
		tk.term.options = v.cliOptions(program, first)
	}
	tk.term.conv = termsess.NewConversation(program)
	if remote != nil {
		tk.term.options = *remote
	} else if side != nil {
		s.showSideTerminal(v, side, id)
	} else {
		v.current = id
		s.focus(v.ws.ID)
	}
	if s.App != nil {
		s.App.BroadcastTerminalStateChanged("terminal.created")
	}
	s.launchDeviceTerminal(v, tk, false, worktree, first)
	return tk
}

// launchTerminal starts the session's program: new, or resuming the agent's
// session. It checks the organization's rules and that the login shell
// finds the program first; a new session in its own worktree gets it.
func (s *Shell) launchTerminal(v *wsView, tk *taskView, resume, worktree bool, first string) {
	if s.isRemote() {
		tk.term.err = tx(remoteTerminalErr)
		return
	}
	ts := tk.term
	if ts.alive() || ts.launching {
		return
	}
	s.launchDeviceTerminal(v, tk, resume, worktree, first)
}
func (s *Shell) launchDeviceTerminal(v *wsView, tk *taskView, resume, worktree bool, first string) {
	ts := tk.term
	if ts.term != nil || ts.launching {
		return
	}
	ts.launching, ts.err, ts.missing = true, "", false
	ts.gen++
	gen := ts.gen
	wsRec, meta := v.ws, *tk.meta.Terminal
	if worktree && tk.meta.Worktree == nil && tk.meta.PendingWorktree == nil {
		tk.meta.PendingWorktree = s.pendingCopy(v, first)
		s.saveTask(v, tk)
	}
	pending := tk.meta.PendingWorktree
	copyCtx, copyDone := s.beginCopy(tk)
	// Retrying after installing a missing CLI must still resume its old session.
	resume = resume || meta.Exited && meta.AgentSession != ""
	id := tk.meta.ID
	prevFollower := ts.followDone
	go func() {
		defer copyDone()
		// The last run's follower first reads its transcript to the end and
		// closes that run in the ledger (bounded: a stuck read does not
		// keep the session from starting).
		if prevFollower != nil {
			select {
			case <-prevFollower:
			case <-time.After(10 * time.Second):
			}
		}
		// The first message stays in the input when the program does not
		// start, to send once it does.
		keep := func() {
			if first != "" && tk.input == "" {
				setDraft(&tk.input, first)
			}
		}
		fail := func(msg string) {
			s.post(func() {
				ts.launching = false
				if tk.copyCancel != nil {
					tk.copyCancel()
					tk.copyCancel = nil
				}
				s.finishCopyRemoval(v, tk)
				ts.err = msg
				keep()
				s.releaseHold(v, tk) // a task it was to take is the task's again
			})
		}
		ctx := copyCtx
		if why := s.App.TerminalCheck(ctx, wsRec.ID, meta.Program); why != "" {
			fail(why)
			return
		}
		projectEnv, err := s.App.TerminalProjectEnv(ctx, wsRec.ID)
		if err != nil {
			fail(tx(err.Error()))
			return
		}
		inv, err := s.App.AgentSettings().Resolve(ctx, meta.Program, meta.View == viewACP)
		note := ""
		if err == nil && meta.View == viewACP {
			if inv, note, err = s.acpOrTerminal(ctx, meta.Program, inv, resume); err != nil {
				fail(describe(err))
				return
			}
		}
		if err != nil && (err != os.ErrNotExist || meta.View == viewACP) {
			fail(fmt.Sprintf(tx("无法启动 %s，请检查 Agent 设置和安装路径：%s"), termsess.Title(meta.Program), describe(err)))
			return
		}
		if err != nil {
			s.post(func() {
				ts.launching, ts.missing = false, true
				if tk.copyCancel != nil {
					tk.copyCancel()
					tk.copyCancel = nil
				}
				s.finishCopyRemoval(v, tk)
				keep()
				s.releaseHold(v, tk)
			})
			return
		}
		if m := s.daemon.manager; m != nil && (meta.View != viewACP || note != "") {
			if _, err := m.Ensure(); err != nil {
				fail(tx("终端守护进程启动失败：") + describe(err))
				return
			}
		}
		if pending != nil {
			wt, err := s.prepareDesktopCopy(copyCtx, &wsRec, id, *pending)
			err = s.finishCopy(v, tk, copyCtx, wt, err)
			if err != nil {
				fail(tx("创建独立副本失败：") + describe(err))
				return
			}
		}
		if note != "" {
			// The plugins are asked about the terminal it now is.
			s.now(func() {
				s.withLocalState(func() {
					if ts.gen == gen && v.tasks[id] == tk {
						first = s.acpToTerminal(v, tk, first)
						meta.View = tk.meta.Terminal.View
					}
				})
			})
		}
		h, err := s.hookTerminal(v, tk, wsRec, meta, gen, resume, first, inv)
		if err != nil {
			fail(describe(err))
			return
		}
		s.post(func() {
			s.withLocalState(func() {
				if ts.gen == gen && s.views[wsRec.ID] == v && v.tasks[id] == tk {
					ts.projectEnv = projectEnv
					ts.inv, ts.plugin = h.inv, h.plugin
					s.startProgram(v, tk, gen, resume, h.first)
					ts.fallbackNote(meta.Program, note)
					if h.refused != "" {
						// The program starts without the refused message.
						keep()
						ts.err = h.refused
					}
				}
			})
		})
	}()
}

// programLaunch is how the program of terminal session id starts, its hook
// socket aside, and what of first is left to paste once it is up.
func (s *Shell) programLaunch(ws, id, dir string, meta tasks.Terminal, inv agents.Invocation, options termsess.Options, resume bool, first string) (termsess.Launch, string, error) {
	node, hookFile, err := s.App.TerminalHook()
	if err != nil {
		node, hookFile = "", ""
	}
	s.ensureStatusHooks(meta.Program, node, hookFile)
	data := s.App.TerminalDir(id)
	l := termsess.Launch{Executable: inv.Command, ExtraArgs: inv.Args, ExtraEnv: inv.Env, CLI: s.App.CLIEnv(), Options: options, Program: meta.Program, Dir: dir, ID: id, Node: node, HookFile: hookFile,
		SettingsFile: filepath.Join(data, termsess.SettingsName), LogFile: filepath.Join(data, termsess.AgyLogName),
		AgentSession: meta.AgentSession, Resume: resume}
	if err := s.App.BrowserCLI(ws, &l); err != nil {
		return l, first, errors.New(tx("无法准备浏览器工具：") + describe(err))
	}
	if resume && meta.AgentSession != "" && !termsess.Rich(meta.Program) {
		l.Argv = historyResumeArgs(meta.Program, meta.AgentSession)
		if l.Argv == nil {
			return l, first, errors.New(tx("无法恢复此会话，请核对会话编号"))
		}
		if a, ok := agents.Get(meta.Program); ok {
			l.ArgvHead = a.ArgvHead("") // the user's own arguments go after a subcommand
		}
	} else if a, ok := agents.Get(meta.Program); ok && !termsess.Rich(meta.Program) {
		// Another agent of the agent page: its first message goes on its
		// command line when it takes one there, else in a paste once its
		// screen settles.
		if a.InlinePrompt(first) {
			l.Argv, l.ArgvHead, first = a.Argv(first), a.ArgvHead(first), ""
		} else {
			l.Argv, l.ArgvHead = a.Argv(""), a.ArgvHead("")
		}
	}
	return l, first, nil
}

// startProgram makes the pseudo-terminal and the hook socket (UI thread).
func (s *Shell) startProgram(v *wsView, tk *taskView, gen int, resume bool, first string) {
	ts := tk.term
	if ts.gen != gen {
		return
	}
	wsID, taskID := v.ws.ID, tk.meta.ID
	ptyID := fmt.Sprintf("term:%s:%s:%d", wsID, taskID, gen)
	ts.launching = false
	// The login-shell lookup can finish after HangUpTerminals has already
	// visited this task. Do not start a new process during shutdown.
	if s.quitting.Load() || v.tasks[tk.meta.ID] != tk || tk.meta.PendingWorktree != nil {
		return
	}
	inv := ts.inv
	ts.inv = agents.Invocation{}
	if tk.isACP() {
		s.openACP(v, tk, inv, first)
		return
	}
	prevExited := tk.meta.Terminal.Exited
	// The last run's follower still reading (launchTerminal gave up waiting
	// for it): this start ends that run in the ledger with what was read of
	// it, before the session's id may change below; the follower, finding
	// ts.run moved on, then writes nothing more.
	stuck := false
	if d := ts.followDone; d != nil && prevExited {
		select {
		case <-d:
		default:
			stuck = true
		}
	}
	if stuck {
		s.resolvePending(v, tk)
	}
	// Approvals the last run left unsettled (its follower's last word came
	// after this start) are that run's: unknown.
	s.flushPending(v, tk)
	if stuck {
		s.exportTerminalEnd(v, tk)
	}
	// A run no follower of this Alcove ever read (Alcove quit or crashed
	// with it running; attachTerminal marked it exited): its record is
	// still open. It ends now, under its own id, before the id changes
	// below: otherwise the record stays open and takes the new run's
	// entries. Alcove ended that program, so it is done.
	if ts.followDone == nil && ts.run == 0 && prevExited && s.exportsTerminal(v, tk) && s.linkedTask(v, tk) == nil {
		ws, task, dir, m := v.ws.ID, tk.meta.ID, ts.dir, s.ledgerMeta(v, tk)
		s.ledgerWrite(func() { s.App.ExportTerminalEnd(ws, task, dir, nil, "", false, true, sessexport.StatusDone, m) })
	}
	ts.run = gen
	defer func() {
		if ts.term == nil && !ts.rejoining {
			// It did not start: a task it was to take is the task's again.
			s.releaseHold(v, tk)
		}
	}()
	meta := tk.meta.Terminal
	ts.dir = terminalDir(v, tk)
	dir := s.App.TerminalDir(tk.meta.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		ts.err = tx("无法准备会话目录：") + describe(err)
		return
	}
	wsID, program := v.ws.ID, meta.Program
	server, err := termsess.Listen(dir, func(h *termsess.Hook) {
		if s.App.AgentToolHook(wsID, tk.meta.ID, program, h) {
			return
		}
		s.post(func() { s.withLocalState(func() { s.terminalHook(v, tk, gen, h) }) })
	})
	if err != nil {
		ts.err = tx("无法打开 hook 套接字：") + describe(err)
		return
	}
	var l termsess.Launch
	if ts.rejoining {
		// The program runs already: nothing of a launch is made again.
		l = termsess.Launch{Program: meta.Program, Dir: ts.dir, ID: tk.meta.ID}
		if _, hookFile, err := s.App.TerminalHook(); err == nil {
			l.HookFile = hookFile
		}
	} else if l, first, err = s.programLaunch(v.ws.ID, tk.meta.ID, ts.dir, *meta, inv, ts.options, resume, first); err != nil {
		server.Close()
		ts.err = describe(err)
		return
	} else if len(ts.projectEnv) > 0 {
		l.ExtraEnv = append(append([]string(nil), l.ExtraEnv...), ts.projectEnv...)
	}
	l.Socket, l.PluginLaunch = server.Addr, ts.plugin
	ts.plugin = termsess.PluginLaunch{}
	if !ts.rejoining && meta.Program == termsess.Agy {
		_ = os.Remove(l.LogFile)
	}
	if !ts.rejoining && meta.Program == termsess.Claude && l.HookFile != "" {
		if err := os.WriteFile(l.SettingsFile, l.ClaudeSettings(), 0o600); err != nil {
			server.Close()
			ts.err = tx("无法写入 hook 设置：") + describe(err)
			return
		}
	}
	prefs := s.termPrefs().active
	command, env := app.TerminalCommand(l, prefs), app.TerminalEnv(l, prefs)
	if !ts.rejoining {
		meta.Shell = app.TerminalShellKind(meta.Program, prefs)
	}
	marks := &termmarks.Book{}
	// The program's status reports (OSC 7501, ADR 0017 决定 5) are read on
	// the way from its pseudo-terminal, where MyGo's terminal would drop
	// them; Windows keeps MyGo's pseudo-console and has none.
	var conn terminalConn // nil where MyGo runs the program
	report := func(r progstatus.Report) {
		s.post(func() { s.withLocalState(func() { s.terminalStatus(v, tk, gen, r) }) })
	}
	if m := s.daemon.manager; m != nil {
		if !ts.rejoining {
			origin := &termdaemon.Origin{}
			if resume {
				origin.Transcript = transcriptPath(tk, ts.dir)
				if size, e := termsess.TranscriptSize(origin.Transcript); e == nil {
					origin.Until = size
				}
			}
			origin.Base, _ = worktree.Head(&worktree.Info{Path: ts.dir})
			program := termdaemon.Program{Command: command, Env: env, Scrollback: prefs.Scrollback()}
			ts.link, err = m.OpenProgram(v.ws.ID, l, program, origin)
			if err == nil && ts.link.Info.Origin == nil {
				ts.link.Info.Origin = origin
			}
		}
		conn = ts.link
	} else if progstatus.Supported {
		conn, err = progstatus.NewConn(command, ts.dir, env, report)
	}
	if err != nil {
		server.Close()
		ts.err = tx("无法打开终端：") + describe(err)
		if s.daemon.manager != nil {
			// Open may have started the program before its reply was
			// interrupted. Reconcile with the owner before releasing it.
			ts.rejoining, ts.launching = true, true
			meta.Exited = false
			if first != "" {
				setDraft(&tk.input, first)
			}
			s.saveTask(v, tk)
			s.openMirror(v, tk)
		}
		return
	}
	var term *vterm.Terminal
	opts := vterm.Options{Command: command, Dir: ts.dir, Env: env,
		OnNotify: func(title, body string) {
			if marks.Notify(title, body) {
				return
			}
			s.post(func() {
				s.withLocalState(func() { s.terminalAttention(v, tk, gen, strings.TrimSpace(title+" "+body)) })
			})
		},
		OnBell: func() {
			s.post(func() {
				s.withLocalState(func() {
					s.terminalAttention(v, tk, gen, "")
					s.notifyTerminalBell(v, tk, gen)
				})
			})
		},
		OnTitle: func(title string) {
			s.post(func() {
				s.withLocalState(func() {
					if ts.gen == gen && meta.Program == termsess.Shell && strings.TrimSpace(title) != "" && tk.meta.Title != title {
						tk.meta.Title = clip(strings.TrimSpace(title), 60)
						s.saveTask(v, tk)
					}
				})
			})
		},
		OnExit: func(code int) {
			if conn != nil {
				code = conn.ExitCode()
			}
			s.post(func() { s.withLocalState(func() { s.terminalExited(v, tk, gen, code) }) })
		},
		OpenLink: func(link string) bool { return s.terminalLink(v, tk, term, link) },
		OnClear: func(vterm.Clear) bool {
			marks.Clear()
			s.post(func() { tk.termTools.cleared(term) })
			return false // the terminal clears itself
		},
	}
	draft := &termsess.Draft{}
	started := s.configureTerminal(&opts)
	var marked *app.MarkedConn
	switch pty := conn.(type) {
	case *progstatus.Conn:
		marked = &app.MarkedConn{Conn: pty, Book: marks}
		opts.Conn = marked
		pty.SetOnOutput(s.portTerminalOutput(ptyID))
	case *termdaemon.Link:
		// The daemon reads the program's output: it clears the screen and
		// keeps the marks, which come with its frames.
		pty.Marks = marks
		opts.Conn, opts.ResizeByConn = pty, true
		clear := opts.OnClear
		opts.OnClear = func(c vterm.Clear) bool {
			clear(c)
			return pty.Clear(c)
		}
	}
	ts.sampleID = app.MarkTerminal(opts.Command)
	watchDraft(&opts, conn, draft)
	term, err = vterm.New(opts)
	if marked != nil {
		marked.Attach(term)
	}
	if err != nil {
		if ts.link != nil && ts.rejoining {
			ts.link.Detach()
		} else if conn != nil {
			conn.Close()
		}
		server.Close()
		ts.err = tx("无法打开终端：") + describe(err)
		return
	}
	started(term)
	if conn == nil {
		draft.SetAltQuery(func() bool { return termsess.AltScreen(term.Snapshot()) })
	}
	ts.closeHistory()
	ts.term, ts.hooks, ts.marks, ts.draft = term, server, marks, draft
	ts.byAlcove = false
	ts.ptyID = ptyID
	s.portBindTerminal(wsID, taskID, ptyID)
	if p, ok := conn.(portProgram); ok {
		go s.portTrackProgram(p, wsID, taskID, ptyID)
	}
	if marked == nil {
		// MyGo or the terminal daemon reads the program's output; what the
		// daemon sends only redraws the screen.
		output := s.portTerminalOutput(ptyID)
		go ports.WatchScreen(term.Done(), term.Text, func(found string) { output([]byte(found)) })
	}
	// What says the program itself is gone: the pseudo-terminal's process
	// where Alcove runs it, else MyGo's terminal (Windows).
	ts.code = nil
	if conn != nil {
		switch c := conn.(type) {
		case *progstatus.Conn:
			ts.pid = c.PID
		case *termdaemon.Link:
			ts.pid = c.Pid
		}
		ts.exited, ts.code = conn.Exited, conn.ExitCode
	} else {
		ts.exited = term.Done
	}
	ts.starts++
	ts.screenEntries = nil
	ts.codexHooks = meta.Program == termsess.Codex && l.HookFile != ""
	ts.started = time.Now()
	ts.sessionStarted, ts.needsTerminal, ts.why, ts.unreadable = false, false, "", ""
	ts.statusWaits, ts.status = false, ""
	if ts.link != nil {
		ts.started = ts.link.Info.Started
		ts.restored = ts.rejoining
		if ts.restored && meta.Program == termsess.Claude {
			ts.needsTerminal, ts.why = true, "请先在终端里确认 Claude Code 已就绪，收到会话通知后可在对话里发送。"
		}
		go ts.link.Follow(term, opts, report)
	}
	// The folder's HEAD now: a session the ledger cannot read leaves its
	// diff since then, commits it made included.
	ts.base = ""
	if ts.link == nil {
		if head, err := worktree.Head(&worktree.Info{Path: ts.dir}); err == nil {
			ts.base = head
		}
	}
	ts.stop = make(chan struct{})
	meta.Exited, meta.ExitCode, meta.EndedAt = false, 0, time.Time{}
	if !resume || ts.rejoining {
		ts.conv = termsess.NewConversation(meta.Program)
		ts.tail = nil
		tk.session.Entries = nil
	}
	tk.session.Status = "idle"
	tk.meta.UpdatedAt = time.Now().UTC()
	ts.ledgerFrom, ts.ledgerUntil, ts.ledgerReady = 0, 0, true
	if ts.link != nil {
		s.restoreOrigin(v, tk, ts.link.Info)
		if resume && !ts.rejoining {
			ts.ledgerFrom = len(ts.conv.Entries)
		}
	} else if resume {
		ts.ledgerFrom = len(ts.conv.Entries)
		if p := transcriptPath(tk, ts.dir); p != "" {
			if size, err := termsess.TranscriptSize(p); err == nil {
				ts.ledgerUntil, ts.ledgerReady = size, false
			}
		}
	}
	// The ledger's record of this session ended (the program exited with no
	// task going on): Cloister keeps an ended session ended, so this run is
	// a new repository session; the old one stays as it was.
	// Decided as the last run's end decided it (exportTerminalEnd): the end
	// itself is queued before this start, not necessarily written yet.
	if s.exportsTerminal(v, tk) && prevExited && s.linkedTask(v, tk) == nil {
		meta.RepoSession = uuid4()
	}
	s.saveTask(v, tk)
	s.saveTerminalManifest(v, tk)
	s.exportTerminalStart(v, tk)
	s.notifyTerminalRemote(v, tk, true)
	if s.App != nil {
		s.App.BroadcastTerminalStateChanged("terminal.started")
	}
	if !termsess.Rich(meta.Program) && meta.Program != termsess.Shell {
		go s.watchSettle(v, tk, gen, ts.stop)
	}
	if termsess.Rich(meta.Program) {
		s.startFollower(v, tk, gen, ts.stop)
		go func(stop chan struct{}) {
			startup := fmt.Sprintf(terminalStartup, termsess.Title(meta.Program))
			grace := time.After(startupGrace)
			var readySince time.Time // codex's input up, no dialog over it
			tick := time.NewTicker(500 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-grace:
					grace = nil
					s.post(func() {
						s.withLocalState(func() {
							if ts.gen == gen && ts.term != nil && !ts.sessionStarted && !ts.needsTerminal {
								ts.needsTerminal, ts.why = true, startup
							}
						})
					})
				case <-tick.C:
				}
				done := false
				s.now(func() {
					if ts.gen != gen || ts.term == nil {
						done = true
						return
					}
					if meta.Program != termsess.Codex && meta.Program != termsess.Agy {
						// Claude Code says it all with hooks.
						done = ts.sessionStarted
						return
					}
					// Codex and Antigravity CLI are watched for as long as they run.
					screen := ts.term.Text()
					isReady, hasDialog, settle, waits := codexReady(screen), codexDialog(screen), codexSettle, codexWaits
					if meta.Program == termsess.Agy {
						isReady, hasDialog, settle, waits = agyReady(screen), agyDialog(screen), agySettle, agyWaits
					}
					if !isReady {
						readySince = time.Time{}
					} else if readySince.IsZero() {
						readySince = time.Now()
					}
					if !ts.sessionStarted && !readySince.IsZero() && time.Since(readySince) >= settle {
						ts.sessionStarted = true
						if ts.needsTerminal && ts.why == startup {
							ts.needsTerminal, ts.why = false, ""
						}
						s.notifyTerminalRemote(v, tk, false)
					}
					switch {
					case hasDialog && !ts.needsTerminal && !s.termAsking(v, tk):
						ts.needsTerminal, ts.why = true, waits
						s.notifyTerminalRemote(v, tk, false)
					case !hasDialog && ts.needsTerminal && ts.why == waits:
						ts.needsTerminal, ts.why = false, ""
						s.notifyTerminalRemote(v, tk, false)
					}
				})
				if done {
					return
				}
			}
		}(ts.stop)
	}
	if first != "" && meta.Program == termsess.Shell {
		term.Paste(first)
		term.Send([]byte("\r"))
		return
	}
	if first != "" {
		// The first message goes once the program has started its
		// session and draws its input.
		go func(stop chan struct{}) {
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				ready := false
				s.now(func() { ready = ts.gen == gen && ts.sessionStarted })
				if ready {
					time.Sleep(300 * time.Millisecond)
					s.post(func() { s.withLocalState(func() { s.terminalSend(v, tk, first) }) })
					return
				}
				select {
				case <-stop:
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
			s.post(func() {
				setDraft(&tk.input, first)
				ts.err = tx("程序没有在 30 秒内准备好，第一句话留在了输入框里。")
			})
		}(ts.stop)
	}
}

// watchSettle counts the session of an agent Alcove has no hooks for as
// started once its screen has drawn and stayed still a moment: its input
// is up then, and a message can be pasted.
func (s *Shell) watchSettle(v *wsView, tk *taskView, gen int, stop chan struct{}) {
	const still = 1500 * time.Millisecond
	deadline := time.Now().Add(30 * time.Second)
	last, since := "", time.Time{}
	select {
	case <-stop:
		return
	case <-time.After(time.Second):
	}
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		done := false
		s.now(func() {
			ts := tk.term
			if ts == nil || ts.gen != gen || ts.term == nil || ts.sessionStarted {
				done = true
				return
			}
			screen := strings.TrimSpace(ts.term.Text())
			switch {
			case screen == "" || screen != last:
				last, since = screen, time.Now()
			case time.Since(since) >= still || time.Now().After(deadline):
				ts.sessionStarted, done = true, true
				// A phone watching it waits for this to send (Ready).
				s.notifyTerminalRemote(v, tk, false)
			}
		})
		if done {
			return
		}
	}
}

// stripLine drops a path's :line:col.
func stripLine(p string) string {
	for i := 0; i < 2; i++ {
		j := strings.LastIndexByte(p, ':')
		if j <= 0 || strings.Trim(p[j+1:], "0123456789") != "" || j == len(p)-1 {
			break
		}
		p = p[:j]
	}
	return p
}

// followTranscript reads the transcript as it grows, until the session
// ends (and then once more).
func (s *Shell) followTranscript(v *wsView, tk *taskView, gen int, stop chan struct{}) {
	ts := tk.term
	var program, dir string
	var since time.Time
	s.now(func() { program, dir, since = tk.meta.Terminal.Program, ts.dir, ts.started })
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var tail *termsess.Tail
	var screenTail *termsess.Tail
	var screenConv *termsess.Conversation
	var nextMatch time.Time
	final := false // the program ended: a last line without a newline counts
	// read takes the transcript's next chunk (at most termsess's maxRead)
	// and reports whether it got anything. What it read goes into the
	// session at once, under mu on this goroutine, not queued for the UI
	// thread: the end that follows (and quitting, which waits for it) sees
	// every line. ts.run is the run this follower reads for; a new run
	// starts only once it returned (launchTerminal waits).
	read := func() bool {
		var path, agentID string
		var until int64
		var active, waitForHook bool
		var screen string
		ready := true
		s.now(func() {
			active = ts.run == gen
			if active {
				path, agentID = transcriptPath(tk, dir), tk.meta.Terminal.AgentSession
				waitForHook = ts.codexHooks && agentID == ""
				if waitForHook && path == "" && screenTail == nil && ts.term != nil && !ts.needsTerminal && time.Now().After(nextMatch) && !final {
					nextMatch = time.Now().Add(3 * time.Second)
					for _, line := range terminalProgress(ts.term.Text()) {
						screen += "• " + line + "\n"
					}
				}
				if ts.tail != nil && ts.tail.Path == path {
					tail = ts.tail
				}
				until, ready = ts.ledgerUntil, ts.ledgerReady
			}
		})
		// A match from the screen is display-only. Never bind resume, ledger,
		// remote export or permissions to a guessed agent session.
		if active && waitForHook && path == "" && program == termsess.Codex {
			if screen != "" {
				if p, _ := termsess.MatchCodexScreen(dir, since, screen); p != "" {
					screenTail = &termsess.Tail{Path: p}
					screenConv = termsess.NewConversation(program)
				}
			}
			if screenTail == nil {
				return false
			}
			before := screenTail.Consumed()
			lines, reset, err := screenTail.Read()
			if err != nil || len(lines) == 0 && !reset {
				return false
			}
			s.now(func() {
				if ts.run != gen || tk.meta.Terminal.AgentSession != "" || transcriptPath(tk, dir) != "" {
					return
				}
				if reset {
					screenConv = termsess.NewConversation(program)
				}
				for _, line := range lines {
					screenConv.Feed(line)
				}
				ts.screenEntries = screenConv.Entries
			})
			return screenTail.Consumed() > before
		}
		if active && program == termsess.Agy {
			if id := termsess.FindAgyConversation(filepath.Join(s.App.TerminalDir(tk.meta.ID), termsess.AgyLogName)); id != "" && (id != agentID || path == "") {
				p := termsess.AgyTranscript(id)
				s.now(func() {
					s.withLocalState(func() {
						meta := tk.meta.Terminal
						if ts.run == gen && (meta.AgentSession != id || meta.Transcript != p) {
							meta.AgentSession, meta.Transcript = id, p
							s.saveTask(v, tk)
							s.saveTerminalManifest(v, tk)
						}
						if ts.run == gen {
							path = transcriptPath(tk, dir)
						}
					})
				})
			}
		}
		if active && path == "" && program == termsess.Codex && !waitForHook {
			p, id := termsess.FindCodexTranscript(dir, since, agentID)
			s.now(func() {
				s.withLocalState(func() {
					meta := tk.meta.Terminal
					if p != "" && ts.run == gen && meta.Transcript == "" && meta.AgentSession == agentID {
						meta.Transcript, meta.AgentSession = p, id
						s.saveTask(v, tk)
						s.saveTerminalManifest(v, tk)
					}
					if ts.run == gen {
						path = transcriptPath(tk, dir)
					}
				})
			})
		}
		if path == "" {
			return false
		}
		if tail == nil || tail.Path != path {
			tail = &termsess.Tail{Path: path}
		}
		tail.Final = final
		start, took := tail.Offset(), tail.Consumed()
		lines, reset, err := tail.Read()
		if reset {
			start = 0
		}
		// Caught up with what the transcript held at the start: what
		// follows is this run's own.
		caughtUp := !ready && tail.Offset() >= until
		if err != nil {
			return false
		}
		if len(lines) == 0 && !reset && !caughtUp {
			// A chunk inside a line longer than one read: progress all the
			// same, so the final drain goes on.
			return tail.Consumed() > took
		}
		t := tail
		s.now(func() {
			s.withLocalState(func() {
				if ts.run != gen || transcriptPath(tk, dir) != t.Path {
					return
				}
				if ts.tail != t || reset {
					// A truncated transcript is read again from the start. A
					// new one (/clear) goes on in the same conversation, as
					// the resident host's does: the ledger takes its entries
					// after those it has, and nothing it has is revised.
					if reset {
						ts.conv = termsess.NewConversation(program)
					} else if ts.tail != nil && ts.tail.Path != t.Path {
						ts.ledgerReady = true // all of the new file is this run's own
					}
					ts.tail = t
				}
				changed := false
				off := start
				for _, l := range lines {
					if ts.conv.Feed(l) {
						changed = true
					}
					off += int64(len(l)) + 1
					if !ts.ledgerReady && off <= ts.ledgerUntil {
						ts.ledgerFrom = len(ts.conv.Entries)
					}
				}
				if !ts.ledgerReady && off >= ts.ledgerUntil {
					ts.ledgerReady = true
				}
				if changed || reset {
					s.showConversation(v, tk)
					s.saveTerminalConversation(tk)
					s.exportTerminal(v, tk)
				} else if ts.conv.Unreadable() && ts.unreadable == "" {
					// Lines none of which this version reads change no
					// entry: say so and show the terminal.
					s.showConversation(v, tk)
					s.saveTerminalManifest(v, tk)
				}
			})
		})
		return tail.Consumed() > took || reset
	}
	for {
		select {
		case <-stop:
			time.Sleep(e2eDelay("ALCOVE_E2E_FOLLOW_END_DELAY"))
			// Everything the program wrote, not only the next chunk: a
			// follower far behind needs several reads (bounded, as a
			// transcript that keeps growing must not hold the end).
			final = true
			for n := 0; n < 256 && read(); n++ {
			}
			// After the last lines: approvals whose outcome the transcript
			// never told, then the end of this run in the session ledger.
			s.now(func() {
				s.withLocalState(func() {
					if ts.run != gen || ts.term != nil {
						return // a new run started (its start gave up waiting)
					}
					s.resolvePending(v, tk)
					s.flushPending(v, tk)
					s.exportTerminalEnd(v, tk)
				})
			})
			return
		case <-tick.C:
			read()
		}
	}
}

// terminalHook handles a call of the session's hooks (UI thread).
func (s *Shell) terminalHook(v *wsView, tk *taskView, gen int, h *termsess.Hook) {
	ts := tk.term
	if ts.gen != gen || ts.term == nil {
		h.Abstain()
		return
	}
	meta := tk.meta.Terminal
	// The program's own agents in other folders (codex's memory agent) run
	// the same hooks: they are not this session's.
	if cwd := h.Field("cwd"); cwd != "" && !sameDir(cwd, ts.dir) {
		h.Abstain()
		return
	}
	if r, ok := termsess.HookReport(meta.Program, h); ok {
		h.Abstain()
		if r != nil {
			s.terminalStatus(v, tk, gen, *r)
			s.notifyTerminalRemote(v, tk, false)
		}
		return
	}
	if meta.Program == termsess.Codex || h.Event == "SessionStart" || meta.AgentSession == "" && meta.Transcript == "" {
		oldID, oldPath := meta.AgentSession, meta.Transcript
		id, path := h.Field("session_id"), h.Field("transcript_path")
		if id != "" && meta.AgentSession != id {
			meta.AgentSession = id
			meta.Transcript = "" // a different identity invalidates the previous path
		}
		if path != "" {
			meta.Transcript = path
		}
		if oldID != meta.AgentSession || oldPath != meta.Transcript {
			s.saveTask(v, tk)
			s.saveTerminalManifest(v, tk)
		}
	}
	switch h.Event {
	case "SessionStart":
		ts.statusWaits = false
		ts.sessionStarted = true
		ts.needsTerminal, ts.why = false, ""
		s.notifyTerminalRemote(v, tk, false)
		h.Abstain()
	case "UserPromptSubmit":
		ts.sessionStarted = true
		ts.needsTerminal, ts.why = false, ""
		if tk.session.Status != "running" {
			s.exportTerminalRunning(v, tk)
		}
		tk.session.Status = "running"
		tk.meta.UpdatedAt = time.Now().UTC()
		s.saveTask(v, tk)
		s.notifyTerminalRemote(v, tk, false)
		h.Abstain()
	case "Stop":
		s.notifyTerminalTurn(tk, false)
		if ts.restored {
			ts.sessionStarted = true
		}
		tk.session.Status = "idle"
		// The turn is over: what the TUI waited on in the terminal (a
		// permission or question answered there; its own notice of it may
		// have come in before this) is done.
		ts.needsTerminal, ts.why, ts.statusWaits = false, "", false
		ts.lastStop = time.Now()
		tk.meta.UpdatedAt = time.Now().UTC()
		s.saveTask(v, tk)
		s.exportTerminal(v, tk)
		s.archiveTaskOutputs(v, tk)
		s.staleFiles(ts.dir)
		ts.changesAt = time.Time{}
		s.notifyTerminalRemote(v, tk, false)
		h.Abstain()
	case "Notification":
		typ := h.Field("notification_type")
		msg := h.Field("message")
		h.Abstain()
		switch {
		case typ == "idle_prompt":
			if ts.restored && !ts.statusWaits && !s.termAsking(v, tk) {
				ts.sessionStarted, ts.needsTerminal, ts.why = true, false, ""
				s.notifyTerminalRemote(v, tk, false)
			}
			// Waiting for the next message: the composer is there for it.
		case typ == "permission_prompt" && s.termAsking(v, tk):
			// The approval card asks.
		default:
			s.notifyTerminalWaiting(tk)
			ts.needsTerminal = true
			ts.why = msg
			s.notifyTerminalRemote(v, tk, false)
		}
	case "PreToolUse":
		// A choice is answered on a card (phase 2); a plan to approve, or
		// a choice the card cannot show, in a dialog of the TUI's own.
		if h.Field("tool_name") == "AskUserQuestion" && termView(tk) == viewConversation && s.terminalQuestion(v, tk, h) {
			s.notifyTerminalRemote(v, tk, false)
			return
		}
		h.Abstain()
		s.notifyTerminalWaiting(tk)
		ts.needsTerminal = true
		switch h.Field("tool_name") {
		case "ExitPlanMode":
			ts.why = "在终端里确认计划"
		default:
			ts.why = "在终端里回答它的提问"
		}
		s.notifyTerminalRemote(v, tk, false)
	case "PostToolUse":
		h.Abstain()
		ts.needsTerminal, ts.why = false, ""
		s.notifyTerminalRemote(v, tk, false)
	case "PermissionRequest":
		tool := h.Field("tool_name")
		var p struct {
			Input json.RawMessage `json:"tool_input"`
		}
		json.Unmarshal(h.Payload, &p)
		reqID := "term-ask-" + newID()[:12]
		a := &approval{runtimeID: "terminal:" + tk.meta.ID, answer: make(chan string, 1), cancel: make(chan struct{}),
			req:  alrt.ApprovalRequest{RequestID: reqID, SessionID: tk.meta.ID, ToolName: tool, Reason: permissionReason(tool, p.Input)},
			term: &termAsk{tk: tk, hook: h, tool: tool, input: p.Input, callID: h.Field("tool_use_id"), session: meta.RepoSession}}
		v.approvals = append(v.approvals, a)
		remoteReq := a.req
		remoteReq.Reason = remotePermissionReason(meta.Program, tool, p.Input)
		var remoteCh <-chan app.RemoteApprovalAnswer
		var finishRemote func() (app.RemoteApprovalAnswer, bool)
		if s.App != nil {
			remoteCh, finishRemote = s.App.TrackExternalApproval(v.ws.ID, a.runtimeID, remoteReq)
		}
		s.notifyTerminalRemote(v, tk, false)
		go func() {
			select {
			case out := <-a.answer:
				device := ""
				if finishRemote != nil {
					if ans, remoteWon := finishRemote(); remoteWon {
						out, device = ans.Outcome, ans.DeviceName
					}
				}
				s.post(func() { s.withLocalState(func() { s.terminalAnswered(v, tk, a, out, device) }) })
			case ans := <-remoteCh:
				if finishRemote != nil {
					finishRemote()
				}
				s.post(func() { s.withLocalState(func() { s.terminalAnswered(v, tk, a, ans.Outcome, ans.DeviceName) }) })
			case <-a.cancel:
				// The card went with the program: an answer given now
				// never reached it. The request is the transcript's to
				// settle (endTerminal).
				if finishRemote != nil {
					finishRemote()
				}
			}
		}()
	default:
		h.Abstain()
	}
}

// answerInTerminal is the outcome of 在终端里回答.
const answerInTerminal = "terminal"

// terminalAnswered gives a permission request the user's answer (UI
// thread): the hook's output, a decision row, and the card gone.
func (s *Shell) terminalAnswered(v *wsView, tk *taskView, a *approval, out, device string) {
	ta := a.term
	open := false
	for i, x := range v.approvals {
		if x == a {
			v.approvals = append(v.approvals[:i], v.approvals[i+1:]...)
			open = true
			break
		}
	}
	if !open {
		return // the program ended first: endTerminal left it to the transcript
	}
	if device == "" {
		device = s.localDevice()
	}
	d := termsess.Decision{WorkspaceID: v.ws.ID, SessionID: ta.session, RequestID: a.req.RequestID, Tool: ta.tool, Input: ta.input, Device: device}
	switch out {
	case alrt.AllowedOnce:
		ta.hook.Answer(termsess.PermissionAnswer(true, ""))
		d.Outcome, d.AnsweredIn = "allow", "alcove"
	case alrt.Rejected:
		ta.hook.Answer(termsess.PermissionAnswer(false, tx("用户在 Alcove 里拒绝了这一步")))
		d.Outcome, d.AnsweredIn = "deny", "alcove"
	default:
		// In the terminal (or the program went away): no answer, and the
		// TUI asks itself.
		ta.hook.Abstain()
		if tk.term == nil || tk.term.term == nil {
			return
		}
		s.setTermView(v, tk, viewTerminal)
		if ta.callID != "" {
			tk.term.pending = append(tk.term.pending, termPending{reqID: a.req.RequestID, tool: ta.tool, input: ta.input, callID: ta.callID, session: ta.session})
			s.resolvePending(v, tk)
			s.notifyTerminalRemote(v, tk, false)
			return
		}
		// Some agents omit the ID from PermissionRequest.
		d.Outcome, d.AnsweredIn = "unknown", "terminal"
	}
	s.notifyTerminalRemote(v, tk, false)
	s.termDecide(v, tk, d)
}

// termAsking reports whether a permission card of tk is open.
func (s *Shell) termAsking(v *wsView, tk *taskView) bool {
	if tk != nil && tk.term != nil && tk.term.acp != nil && len(tk.term.acp.asks) > 0 {
		return true
	}
	for _, a := range v.approvals {
		if a.term != nil && a.term.tk == tk && !a.answered {
			return true
		}
	}
	for _, q := range v.questions {
		if q.term != nil && q.term.tk == tk {
			return true
		}
	}
	return false
}

// resolvePending decides the requests answered in the terminal from what
// the transcript shows after them (ADR 0013 §3): the tool ran → allow, it
// was refused → deny.
func (s *Shell) resolvePending(v *wsView, tk *taskView) {
	ts := tk.term
	if len(ts.pending) == 0 {
		return
	}
	kept := ts.pending[:0]
	for _, p := range ts.pending {
		outcome := ts.conv.PermissionOutcome(p.callID)
		if outcome == "" {
			kept = append(kept, p)
			continue
		}
		d := termsess.Decision{WorkspaceID: v.ws.ID, SessionID: p.session, RequestID: p.reqID, Tool: p.tool,
			Input: p.input, Outcome: outcome, AnsweredIn: "terminal", Device: s.localDevice()}
		s.termDecide(v, tk, d)
	}
	ts.pending = kept
}

// permissionReason is the card's line for a request: what the tool wants
// to do.
func permissionReason(tool string, input json.RawMessage) string {
	return termsess.PermissionReason(tool, input)
}

// terminalAttention is OSC 9/777 or the bell (UI thread): the TUI may
// wait on the user. Right after a turn ended, or while a card asks, it is
// the program's own notice of that.
func (s *Shell) terminalAttention(v *wsView, tk *taskView, gen int, what string) {
	ts := tk.term
	if ts.gen != gen || ts.term == nil || !termsess.Rich(tk.meta.Terminal.Program) {
		return
	}
	if time.Since(ts.lastStop) < 2*time.Second || s.termAsking(v, tk) {
		return
	}
	if what != "" { // a bell has its own notice (notifyTerminalBell)
		s.notifyTerminalWaiting(tk)
	}
	ts.needsTerminal = true
	ts.why = what
	s.notifyTerminalRemote(v, tk, false)
}

// terminalStatus takes a status report of the session's program (OSC 7501,
// ADR 0017 决定 5): working shows it running, blocked waiting on the user,
// the rest idle. Any program in a login shell can report; Claude Code's
// hooks say the same and more (what a permission asks about), so once its
// session started they win.
func (s *Shell) terminalStatus(v *wsView, tk *taskView, gen int, r progstatus.Report) {
	ts := tk.term
	if ts.gen != gen || ts.term == nil {
		return
	}
	ts.status = r.State
	if tk.meta.Terminal.Program == termsess.Claude && ts.sessionStarted && !ts.restored {
		return
	}
	clear := func() {
		if ts.statusWaits {
			ts.needsTerminal, ts.why, ts.statusWaits = false, "", false
		}
	}
	switch r.State {
	case progstatus.Working:
		if tk.session.Status != "running" {
			s.exportTerminalRunning(v, tk)
		}
		tk.session.Status = "running"
		clear()
	case progstatus.Blocked:
		if s.termAsking(v, tk) {
			return // the approval card asks
		}
		why := r.Message
		if why == "" {
			why = map[string]string{"permission": "在终端里确认它要做的事", "question": "在终端里回答它的提问", "auth": "在终端里登录"}[r.Kind]
		}
		if why == "" {
			why = "在终端里等你"
		}
		s.notifyTerminalWaiting(tk)
		ts.needsTerminal, ts.why, ts.statusWaits = true, clip(why, 200), true
	default:
		wasRunning := tk.session.Status == "running"
		tk.session.Status = "idle"
		clear()
		if wasRunning {
			s.notifyTerminalTurn(tk, false)
			// The turn's last lines may have been read while it still ran:
			// the ledger takes the turn now, not at the next change.
			s.exportTerminal(v, tk)
			s.archiveTaskOutputs(v, tk)
		}
	}
}

// terminalExited is the program's end (UI thread).
func (s *Shell) terminalExited(v *wsView, tk *taskView, gen int, code int) {
	ts := tk.term
	if ts.gen != gen || ts.term == nil {
		return
	}
	if ts.link != nil && !ts.link.ConfirmedExit() && !s.quitting.Load() {
		s.detachTerminal(v, tk)
		ts.link = nil
		ts.rejoining, ts.launching = true, true
		ts.err = tx("与后台终端失去连接，正在重试")
		s.openMirror(v, tk)
		return
	}
	delete(s.daemon.initial, tk.meta.ID)
	s.endTerminal(v, tk, code)
}

// exitCodeAfterExit takes the exit code of run's program from its process
// once it exited: the terminal's end, which may come before it, reported
// one too early (a slow exit read as 0). One Alcove ended keeps its own.
func (s *Shell) exitCodeAfterExit(v *wsView, tk *taskView, run int) {
	ts, m := tk.term, tk.meta.Terminal
	if ts == nil || ts.run != run || ts.term != nil || ts.code == nil || ts.byAlcove || m == nil || !m.Exited {
		return
	}
	if code := ts.code(); code != m.ExitCode {
		m.ExitCode = code
		s.saveTask(v, tk)
		s.saveTerminalManifest(v, tk)
	}
}

// flushPending records the approvals answered in the terminal whose
// outcome the transcript never told as unknown.
func (s *Shell) flushPending(v *wsView, tk *taskView) {
	ts := tk.term
	for _, p := range ts.pending {
		d := termsess.Decision{WorkspaceID: v.ws.ID, SessionID: p.session, RequestID: p.reqID, Tool: p.tool,
			Input: p.input, Outcome: "unknown", AnsweredIn: "terminal", Device: s.localDevice()}
		s.termDecide(v, tk, d)
	}
	ts.pending = nil
}

// endTerminalByAlcove ends the session's program on Alcove's behalf: its
// end is done in the ledger, whatever signal it took.
func (s *Shell) endTerminalByAlcove(v *wsView, tk *taskView) {
	if tk.isACP() {
		s.closeACP(v, tk, true)
		return
	}
	tk.term.byAlcove = true
	s.endTerminal(v, tk, -1)
}

// endTerminal records that the session's program ended with code, keeping
// its scrollback, and drops what waited on it.
func (s *Shell) endTerminal(v *wsView, tk *taskView, code int) {
	ts := tk.term
	if ts.ptyID != "" {
		s.portReleaseTerminal(v.ws.ID, tk.meta.ID, ts.ptyID)
		ts.ptyID = ""
	}
	term := ts.term
	ts.term = nil
	ts.marks = nil
	tk.termTools = terminalTools{}
	history := term.History()
	if len(history) == 0 {
		history = term.Snapshot()
	}
	ts.closeHistory()
	if len(history) > 0 {
		ts.exitHistory = history
	}
	rec := ts.rec
	delay := e2eDelay("ALCOVE_E2E_HISTORY_SAVE_DELAY")
	s.termWrite(func() {
		time.Sleep(delay)
		rec.SaveHistory(history)
	})
	term.Close()
	if ts.hooks != nil {
		ts.hooks.Close()
		ts.hooks = nil
	}
	// The program's process gone: the terminal's output ending (term.Done)
	// does not mean that.
	gone := term.Done()
	if ts.exited != nil && !(ts.link != nil && s.quitting.Load()) {
		gone = ts.exited()
	}
	run := ts.run
	if stop := ts.stop; stop != nil {
		// Hanging up only signals the program: what it writes as it exits
		// (its transcript's last lines, files) is there once it is gone,
		// so the follower's last read waits for that (bounded).
		ts.stop = nil
		go func() {
			select {
			case <-gone:
				s.now(func() { s.withLocalState(func() { s.exitCodeAfterExit(v, tk, run) }) })
			case <-time.After(5 * time.Second):
			}
			close(stop)
		}()
	}
	ts.needsTerminal, ts.why = false, ""
	kept := v.approvals[:0]
	for _, a := range v.approvals {
		if a.term != nil && a.term.tk == tk {
			// Unanswered when the program ended: what came of it is the
			// transcript's to tell (before the end), as for one answered in
			// the terminal.
			close(a.cancel)
			a.term.hook.Abstain()
			ta := a.term
			if ta.callID != "" {
				ts.pending = append(ts.pending, termPending{reqID: a.req.RequestID, tool: ta.tool, input: ta.input, callID: ta.callID, session: ta.session})
			} else {
				s.termDecide(v, tk, termsess.Decision{WorkspaceID: v.ws.ID, SessionID: ta.session, RequestID: a.req.RequestID, Tool: ta.tool,
					Input: ta.input, Outcome: "unknown", AnsweredIn: "terminal", Device: s.localDevice()})
			}
			continue
		}
		kept = append(kept, a)
	}
	v.approvals = kept
	dropTermQuestions(v, tk)
	if !termsess.Rich(tk.meta.Terminal.Program) {
		s.flushPending(v, tk) // no transcript to settle them from
	}
	// Otherwise the transcript may still hold the outcome of an approval
	// answered just before the program ended: followTranscript settles the
	// pending ones after its last read.
	meta := tk.meta.Terminal
	meta.Exited, meta.ExitCode, meta.EndedAt = true, code, time.Now().UTC()
	tk.session.Status = "idle"
	tk.meta.UpdatedAt = time.Now().UTC()
	s.saveTask(v, tk)
	s.saveTerminalManifest(v, tk)
	s.saveTerminalConversation(tk)
	s.archiveTaskOutputs(v, tk)
	s.notifyTerminalRemote(v, tk, true)
	if s.App != nil {
		s.App.BroadcastTerminalStateChanged("terminal.exited")
	}
	s.staleFiles(ts.dir)
	if !termsess.Rich(tk.meta.Terminal.Program) {
		// No transcript to follow to its end (a shell, an agent Alcove
		// cannot read; followTranscript does this for the others). A
		// hang-up only signals the program, which may still save files as
		// it handles it: its diff is taken once it is gone (bounded),
		// counted in followers so quitting waits for it.
		// Done like an agent's follower: a restart waits for it.
		done := make(chan struct{})
		ts.followDone = done
		s.followers.Add(1)
		go func() {
			defer s.followers.Done()
			defer close(done)
			exited := false
			select {
			case <-gone:
				exited = true
			case <-time.After(5 * time.Second):
			}
			s.now(func() {
				s.withLocalState(func() {
					if exited {
						s.exitCodeAfterExit(v, tk, run)
					}
					if ts.run == run && ts.term == nil {
						s.exportTerminalEnd(v, tk)
					}
				})
			})
		}()
	}
	// A task it held (在终端里打开) is the task's again, once the program
	// let go of the agent session.
	go func() {
		<-term.Done()
		s.post(func() {
			s.withLocalState(func() {
				if tk.term.term == nil {
					s.releaseHold(v, tk)
				}
			})
		})
	}()
}

// e2eDelay is how long the e2e holds a step back, from the environment
// variable name (a duration; unset or invalid is none). Only the e2e sets
// these, to keep a race's window open for as long as a check needs:
// ALCOVE_E2E_HISTORY_SAVE_DELAY the save of an ended session's history.vt,
// ALCOVE_E2E_WATCH_DELAY a raw-screen watch before it takes its turn,
// ALCOVE_E2E_UNWATCH_DELAY an unwatch after it took its turn,
// ALCOVE_E2E_CLOSE_CLEANUP_DELAY the cleanup after a closed connection,
// ALCOVE_E2E_FOLLOW_END_DELAY a transcript follower's last read.
func e2eDelay(name string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(name))); err == nil && d > 0 {
		return d
	}
	return 0
}

// terminalSend types text (and any staged desktop image attachments) into the
// TUI's input as bracketed paste and sends Enter (ADR 0014 决定 4).
func (s *Shell) terminalSend(v *wsView, tk *taskView, text string) {
	if s.wakeTask(v, tk, text) {
		return // pasted once it resumed
	}
	if tk.isACP() {
		s.sendACP(v, tk, text, nil)
		return
	}
	ts := tk.term
	if ts.term == nil || ts.needsTerminal || !ts.sessionStarted {
		return
	}
	images, err := s.sendAttachments(tk)
	if err != nil {
		ts.err = describe(err)
		setDraft(&tk.input, text)
		return
	}
	// Each image's path first, a paste of its own as a drop is: both
	// programs take a pasted path alone as the image; then the text.
	pastes := images
	if text != "" {
		pastes = append(pastes, text)
	}
	ts.err = ""
	s.terminalPaste(v, tk, pastes, len(images) == 0)
}

// terminalPaste writes pastes into the TUI's PTY as bracketed paste followed by
// Enter, without touching desktop draft state (staged attachments or input).
func (s *Shell) terminalPaste(v *wsView, tk *taskView, pastes []string, switchIfPicker bool) {
	ts := tk.term
	if ts == nil || ts.term == nil || ts.needsTerminal || !ts.sessionStarted || len(pastes) == 0 {
		return
	}
	if switchIfPicker && len(pastes) == 1 && termsess.OpensTerminal(tk.meta.Terminal.Program, pastes[0]) {
		// A picker or a screen of the TUI's own: shown in the terminal.
		s.setTermView(v, tk, viewTerminal)
	}
	// Enter apart from the paste, as typed after it; a message sent before
	// the last one's Enter went waits for it, not to be pasted into it.
	term := ts.term
	now := time.Now()
	at := max(ts.nextSend.Sub(now), 0)
	paste := func() {
		for i, p := range pastes {
			if i > 0 {
				time.Sleep(40 * time.Millisecond)
			}
			term.Paste(p)
		}
	}
	if at == 0 && len(pastes) == 1 {
		paste()
	} else {
		time.AfterFunc(at, paste)
	}
	enterAt := at + 80*time.Millisecond + time.Duration(len(pastes)-1)*40*time.Millisecond
	ts.nextSend = now.Add(enterAt + 70*time.Millisecond)
	draft := ts.draft
	seen := progstatus.Supported || ts.link != nil
	time.AfterFunc(enterAt, func() { term.Send([]byte("\r")); sentApart(draft, []byte("\r"), seen) })
	tk.meta.UpdatedAt = time.Now().UTC()
}

// terminalStop sends the TUI its interrupt key: Esc, for claude and codex.
func (s *Shell) terminalStop(tk *taskView) {
	if tk.copyCancel != nil {
		tk.copyCancel()
		return
	}
	if a := tk.term.acp; a != nil && a.cancel != nil {
		a.cancel()
		return
	}
	if ts := tk.term; ts.term != nil {
		ts.term.Send([]byte{0x1b})
	}
}

// hangUp ends the session's program (SIGHUP).
func (s *Shell) hangUp(v *wsView, tk *taskView) {
	if !tk.term.alive() {
		return
	}
	if link := tk.term.link; link != nil {
		// A failed end request disconnects the mirror. Only a real receipt
		// may finish the session, release the task, or allow a handover.
		tk.term.byAlcove = true
		link.Close()
		return
	}
	s.endTerminalByAlcove(v, tk)
}

// setTermView switches the session's view and remembers it.
func (s *Shell) setTermView(v *wsView, tk *taskView, view string) {
	if tk.meta.Terminal.View == view {
		return
	}
	if view == viewConversation && tk.term != nil && !tk.term.restored {
		// Back from the terminal: what it waited on is taken to be done,
		// startup too.
		tk.term.needsTerminal, tk.term.why = false, ""
		if tk.term.term != nil {
			tk.term.sessionStarted = true
		}
	}
	tk.meta.Terminal.View = view
	s.saveTask(v, tk)
	s.notifyTerminalRemote(v, tk, false)
}

// RunningTerminals counts the terminal sessions whose program runs, for
// the quit confirmation (ADR 0014 决定 8).
func (s *Shell) RunningTerminals() int {
	n := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	s.withLocalState(func() {
		for _, v := range s.views {
			for _, tk := range v.tasks {
				if tk.term.alive() || tk.term != nil && tk.term.rejoining {
					n++
				}
			}
		}
	})
	return n
}

// Activity counts, for the menu bar (ADR 0017), this device's tasks whose
// turn runs, terminal sessions running a program, and what waits on the
// user. Safe from any goroutine.
func (s *Shell) Activity() (running, waiting int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.withLocalState(func() {
		for _, v := range s.views {
			for _, tk := range v.tasks {
				if tk.term.alive() || tk.term != nil && tk.term.rejoining ||
					tk.term == nil && tk.session != nil && (tk.starting || tk.session.Status == "running") {
					running++
				}
			}
		}
		waiting = s.waitingSummary("").n
		s.setDockBadge(waiting, false)
	})
	return running, waiting
}

// UpdateReady is the version downloaded and waiting for a restart, "" when
// there is none. Safe from any goroutine.
func (s *Shell) UpdateReady() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateReady()
}

// HangUpTerminals ends every running terminal session, keeping each one's
// scrollback and record, and the dictation under way, before Alcove quits.
func (s *Shell) HangUpTerminals() { s.finishTerminals(false) }

// finishTerminals readies the window's terminals for quitting; with keep,
// those the daemon holds run on without it.
func (s *Shell) finishTerminals(keep bool) {
	// From here the window's UI thread may be the one waiting below: what
	// the followers post runs at once instead of queueing behind it.
	s.quitting.Store(true)
	stopNotificationSoundPlayers()
	s.stopAllTerminalWatchers()
	if s.App != nil {
		s.App.FinishRuntimeWaits()
	}
	s.mu.Lock()
	s.stopRoomReplies()
	for _, link := range s.links.sessions {
		link.cancel()
	}
	s.flushDrafts()
	for p := range s.emulators {
		p.detach()
	}
	s.dropForm()
	s.withLocalState(func() {
		for _, v := range s.views {
			for _, tk := range v.tasks {
				tk.endWork("")
				tk.cancelIdleCompact()
				if tk.copyCancel != nil {
					tk.copyCancel()
				}
				tk.term.closeHistory()
				if keep && tk.term != nil && tk.term.term != nil && tk.term.link != nil {
					s.detachTerminal(v, tk)
					continue
				}
				if tk.term.alive() || tk.isACP() && tk.term != nil && tk.term.acp != nil {
					s.endTerminalByAlcove(v, tk)
				}
			}
		}
	})
	voice := s.voice.dict
	s.mu.Unlock()
	if voice != nil {
		voice.Close(voiceCloseTimeout)
	}
	s.dropBrowserTemp()
	emulator.Shutdown(5 * time.Second)
	// Each follower reads its transcript a last time and exports the end of
	// its session (counted in saves) before it returns; bounded, so a stuck
	// read does not keep Alcove from quitting.
	done := make(chan struct{})
	go func() { s.followers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	s.saves.pending.Wait()
	// A write still pending at the initial flush may itself have failed.
	s.mu.Lock()
	s.flushDrafts()
	s.mu.Unlock()
	s.saves.pending.Wait()
}

// termWrite writes a session record off the UI thread, counted in the
// saves HangUpTerminals waits for before Alcove quits.
func (s *Shell) termWrite(write func()) {
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		write()
	}()
}

// termWriteLatest writes a session record that a newer one replaces: a
// write scheduled before another of the same key never lands after it.
func (s *Shell) termWriteLatest(key string, write func()) {
	s.saves.background("term\x00"+key, s.saves.next(), write)
}

// hangUpWorkspace ends the running terminal sessions of a workspace that
// goes, keeping their records.
func (s *Shell) hangUpWorkspace(v *wsView) {
	if v == nil {
		return
	}
	v.cancelIdleCompacts()
	for _, tk := range v.tasks {
		tk.term.closeHistory()
		if tk.term.alive() || tk.isACP() && tk.term != nil && tk.term.acp != nil {
			s.endTerminalByAlcove(v, tk)
		}
	}
}

// saveTerminalManifest writes the session's manifest.json (ADR 0013).
func (s *Shell) saveTerminalManifest(v *wsView, tk *taskView) {
	t := *tk.meta.Terminal
	m := termsess.Manifest{ID: t.RepoSession, Workspace: v.ws.ID, Tasks: []string{tk.meta.ID}, Runtime: t.Program, Title: tk.meta.Title,
		Device: s.localDevice(), Transcript: t.Transcript, StartedAt: tk.meta.CreatedAt, EndedAt: t.EndedAt, Status: "running"}
	if t.Exited {
		m.Status = "ended"
	}
	if t.Task != "" {
		// The task it was turned into or opened from: one conversation.
		m.Tasks = append(m.Tasks, t.Task)
	}
	if t.AgentSession != "" {
		m.AgentSessions = []string{t.AgentSession}
	}
	if tk.term != nil {
		m.Unreadable = tk.term.unreadable != ""
	}
	if t.Exited && t.ExitCode >= 0 {
		code := t.ExitCode
		m.ExitCode = &code
	}
	rec := tk.term.rec
	s.termWriteLatest(tk.meta.ID+"\x00manifest", func() { rec.SaveManifest(m) })
}

// saveTerminalConversation writes conversation.json: the entries, the
// format ADR 0013 uploads, with the monotonic seq kept across restarts.
func (s *Shell) saveTerminalConversation(tk *taskView) {
	ts := tk.term
	if ts == nil || len(ts.conv.Entries) == 0 {
		return
	}
	snap := s.termConversationSnapshot(tk)
	rec := ts.rec
	s.termWriteLatest(tk.meta.ID+"\x00conversation", func() { rec.SaveConversation(snap) })
}

// historyTerminal is a terminal that shows a session's saved scrollback,
// read-only, after its program ended: kept, the scrollback taken at its
// exit (history.vt may still be saving), or else history.vt in dir.
func (s *Shell) historyTerminal(v *wsView, tk *taskView, dir string, kept []byte) *vterm.Terminal {
	b := kept
	if len(b) == 0 {
		var err error
		if b, err = os.ReadFile(filepath.Join(dir, termsess.HistoryName)); err != nil || len(b) == 0 {
			return nil
		}
	}
	var t *vterm.Terminal
	opts := vterm.Options{Conn: &replay{data: b, done: make(chan struct{})}, OpenLink: func(link string) bool { return s.terminalLink(v, tk, t, link) }}
	s.configureTerminal(&opts)
	t, err := vterm.New(opts)
	if err != nil {
		return nil
	}
	return t
}

// replay is a Conn that reads data once, then nothing until closed; what
// is typed goes nowhere.
type replay struct {
	data []byte
	mu   sync.Mutex
	done chan struct{}
	once sync.Once
}

func (r *replay) Read(p []byte) (int, error) {
	r.mu.Lock()
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		r.mu.Unlock()
		return n, nil
	}
	r.mu.Unlock()
	<-r.done
	return 0, io.EOF
}

func (r *replay) Write(p []byte) (int, error) { return len(p), nil }
func (r *replay) Close() error {
	r.once.Do(func() { close(r.done) })
	return nil
}

// refreshChanges reads git's view of the session's folder for the side
// panel's 改动, in the background.
func (s *Shell) refreshChanges(tk *taskView) {
	ts := tk.term
	if ts.changesBusy || time.Since(ts.changesAt) < 3*time.Second {
		return
	}
	ts.changesBusy = true
	dir := ts.dir
	go func() {
		list := readTaskGit(dir).files
		s.post(func() {
			ts.changes, ts.changesAt, ts.changesBusy = list, time.Now(), false
			ts.patches = map[string]string{}
		})
	}()
}

// parseStatusZ reads `git status --porcelain=v1 -z`: "XY path" records,
// a rename or copy followed by a record with its old path.
func parseStatusZ(out string) []termChange {
	var list []termChange
	recs := strings.Split(out, "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if len(r) < 4 {
			continue
		}
		code := r[:2]
		list = append(list, termChange{code: strings.TrimSpace(code), path: r[3:]})
		if code[0] == 'R' || code[0] == 'C' {
			i++ // the old path
		}
	}
	return list
}

// loadPatch reads one changed file's diff for the side panel.
func (s *Shell) loadPatch(tk *taskView, path string) {
	ts := tk.term
	dir := ts.dir
	ts.patches[path] = "…"
	go func() {
		out, err := exec.Command("git", "-C", dir, "diff", "HEAD", "--", path).Output()
		text := string(out)
		if err != nil || text == "" {
			if b, rerr := os.ReadFile(filepath.Join(dir, path)); rerr == nil {
				text = "+++ " + path + "\n" + addLines(string(b))
			}
		}
		s.post(func() { ts.patches[path] = text })
	}()
}

func addLines(text string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(headLines(text, 200), "\n"), "\n") {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

// uuid4 is a random UUID (version 4).
func uuid4() string {
	r := make([]byte, 16)
	rand.Read(r)
	r[6] = r[6]&0x0f | 0x40
	r[8] = r[8]&0x3f | 0x80
	b := hex.EncodeToString(r)
	return b[:8] + "-" + b[8:12] + "-" + b[12:16] + "-" + b[16:20] + "-" + b[20:]
}

// sameDir reports whether a and b are the same directory, symbolic links
// resolved (macOS's /var is /private/var).
func sameDir(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// terminalsLife is the terminal sessions' bookkeeping kept on Shell.
type terminalsLife struct {
	daemon daemonState
	ledger ledgerQueue // terminal sessions' session-ledger writes, in order
	// followers counts the terminal transcript followers; quitting makes
	// post run at once, so their last read and the ledger's end of each
	// session land before Alcove closes (HangUpTerminals).
	followers sync.WaitGroup
	quitting  atomic.Bool
}

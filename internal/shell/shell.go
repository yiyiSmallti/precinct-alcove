// Package shell is Alcove's window (PRD 3.1–3.5, SPEC 2 internal/ui): the
// sidebar of workspaces, each workspace's conversation with its runtime,
// approval cards and question forms, and the settings page for model
// credentials. It drives Alcove only through app.App.
//
// State lives in Shell and changes on the UI thread: the view builds from it
// under mu, and everything that happens elsewhere (runtime events, approval
// requests from the bridge, results of slow calls) comes in through post.
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// Page ids in the sidebar. Workspaces use "ws:<id>".
const (
	PageSettings = "settings"
	pageWS       = "ws:"
)

// Shell is the window's state and Alcove's UI services (approval answerer,
// sidecar UI sink, inbox).
type Shell struct {
	// thumbs are decoded pictures: of an image file by its path, of a
	// user message's images by its entry.
	thumbs map[any][]ui.ImageSource
	// slashes are the task composers' 「/」 commands, by composer.
	slashes map[*string]*runtimeSlash
	App     *app.App
	// inboxSaves counts conversation views still being written, so tests can
	// wait for them before their data directory goes.
	inboxSaves sync.WaitGroup
	// Post runs fn on the UI thread and redraws; nil runs fn under mu (tests).
	Post func(fn func())
	// PickFolder asks the user for a directory; "" means cancelled.
	PickFolder func() (string, error)
	// PickFile asks the user for a plugin package (.tgz); "" means cancelled.
	PickFile func() (string, error)
	// PickImages asks the user for images to attach (a terminal session's
	// message); none means cancelled.
	PickImages func() ([]string, error)
	// PickFiles asks the user for files to attach to a message; none means
	// cancelled.
	PickFiles func() ([]string, error)
	// SaveFile asks where to save a file named name; "" means cancelled.
	SaveFile func(name string) (string, error)
	// OpenPath opens a file with its default application; Reveal shows it
	// in the file manager; CopyText writes text to the clipboard. Nil hides what needs them.
	OpenPath func(path string) error
	Reveal   func(path string)
	CopyText func(text string)
	// OnBackground is called (on the UI thread) when Alcove starts or stops
	// having a plugin that runs in the background: the window then hides to
	// the tray / menu bar on close instead of quitting (SPEC 3.2 常驻).
	OnBackground func(on bool)
	// Lang picks displayReason texts ("zh", "en").
	Lang string
	// Version is Alcove's version, shown in settings.
	Version string
	// Updater checks for and installs new versions; nil hides updates.
	Updater update.Updater
	// NewWebView makes a page for the browser; nil: no browser.
	NewWebView func() (*mygo.WebView, error)
	// Notify shows a system notification for a new item in plugin's
	// conversation view; SetBadge shows the unread total on the app icon
	// ("" clears it); Active reports whether the window is in front. Nil:
	// none of these.
	Notify func(plugin, title, subtitle, body string)
	// panelSeen are the panel tasks already waiting on the user, as last
	// told (PanelTasksChanged): only new ones notify.
	panelSeen map[string]bool
	// panelTasks stands in for App.PanelTasks in screen tests, where no
	// plugin runs to push them.
	panelTasks func() []app.PanelTask
	SetBadge   func(text string)
	Active     func() bool

	mu            sync.Mutex
	page          string
	curWS         string                  // the workspace a new task goes to
	curProj       string                  // the project last shown, open in the sidebar's tree
	scratchID     string                  // the workspace of tasks outside a project (最近会话)
	wsOpen        map[string]bool         // workspaces opened or folded in the sidebar's tree, by id
	wsAll         map[string]bool         // workspaces listing all their tasks, by id
	runMenu       bool                    // the run panel (model, effort, context) is open
	ctxMenu       bool                    // the context panel (what the task's context holds) is open
	filesMenu     bool                    // the list of the files the shown task changed is open
	effortPos     float64                 // the effort control's position
	effortClock   effortClock             // how far its particles have gone
	ring          ringClock               // how far Index's ring at the foot has gone
	index         map[string][]tasks.Task // tasks by workspace, as last read
	workspaces    []workspace.Workspace
	views         map[string]*wsView // by workspace id
	byRuntime     map[string]string  // runtime id → workspace id
	creds         []credentials.Credential
	availRuntimes []alrt.ProviderInfo
	soul          personal.Soul
	settings      app.Settings
	form          credForm
	search        searchForm
	searchGen     int                   // counts 搜索方式 switches; a 试一下 from before one is dropped
	picks         map[string]*modelPick // credential id → its open model picker
	modelLists    map[string]bool       // credential ids whose service is being asked for its models
	notice        string                // one line shown at the top, e.g. an error
	startErr      string                // why Alcove could not start; tasks are refused
	preparing     bool                  // 最近会话's workspace is being added on first start
	scratchBusy   bool                  // 最近会话 is moving to another folder
	diagBusy      bool
	diagStatus    string
	contribs      map[string]sidecar.Contribution
	contribSeq    map[string]int   // when each was registered: the plugin's order
	hostContribs  map[string]bool  // the keys of contribs the resident host registered (applyHostUI)
	hostUISeq     map[string]int64 // per key, the Seq of the newest host UI change applied
	hostUIEpoch   string           // the host run hostUISeq counts in
	contribN      int
	browsers      map[string]*browserTab // by workspace id
	previewViews  map[string]*mygo.WebView
	previewSrvMu  sync.Mutex
	previewSrv    *filepreview.Server
	lastDark      bool
	paneMu        sync.Mutex // one paneChanged report at a time
	updates       updatesState
	// keepAwake is this device's Settings.KeepAwake, for the menu bar's
	// keeper, which reads it off the UI thread.
	keepAwake atomic.Bool

	legacyInstalling bool
	legacyInstallErr string

	pluginsState
	// bots are the contacts besides Index and their conversations.
	bots         botsState
	panels       panelState
	panelDetails map[string]bool // expandable task details open in the task panel
	panelFilter  string          // the task panel's filter: "" all, panelFilterTerminal
	diff         *diffState      // the diff overlay, when open
	runtimes     runtimesState
	agents       agentsState
	saves        transcriptSaves
	ledger       ledgerQueue // terminal sessions' session-ledger writes, in order
	// followers counts the terminal transcript followers; quitting makes
	// post run at once, so their last read and the ledger's end of each
	// session land before Alcove closes (HangUpTerminals).
	followers sync.WaitGroup
	quitting  atomic.Bool
	prefs     prefsState
	remote    remoteState
	// AttachHost and hostID are set on a window of a resident host
	// (UseHost): how to connect to it, and its device.
	AttachHost   func(context.Context) (string, error)
	hostID       string
	sidecarCalls sidecarCalls // nil: App.Sidecars

	palette      paletteState    // the command palette (⌘K)
	slipTarget   any             // the slip ⌘↵ answers on the page shown: *approval or *question
	pendingUndo  *undoState      // a removal that can still be undone
	hiddenWS     map[string]bool // workspaces removed on screen, waiting on their undo
	hiddenTasks  map[string]bool // tasks so removed, by workspace id + "\x00" + task id
	renamingWS   string          // workspace of the sidebar task being renamed inline
	renamingID   string          // task id being renamed inline; "" when none
	renameDraft  string          // editable title while renaming inline
	renameFocus  bool            // focus the inline rename input on its first frame
	termWatchMu  sync.Mutex      // guards termWatchers and termWatchTurns
	termWatchers map[termWatcherKey]*termWatcher
	// termWatchTurns is the latest watch or unwatch request of each key,
	// so an earlier one still being answered does not undo it.
	termWatchTurns map[termWatcherKey]termWatchTurn
}

// wsView is one workspace: its tasks, the runtime they run in, and the
// approvals and questions that runtime is waiting on.
type wsView struct {
	ws        workspace.Workspace
	runtimeID string
	tasks     map[string]*taskView // by session id
	current   string               // the task shown; "" is a new task
	// pendingCurrent is a session opened on the shown device (the resident
	// host), current once its state lists it.
	pendingCurrent string
	draft          string // what is typed for a new task
	draftRuntime   string // runtime chosen for a new task; "" uses default
	draftWorktree  bool   // the new task gets its own git worktree
	// draftPermission is the tier chosen for a new task (ADR 0018); ""
	// is the default.
	draftPermission string
	wtChecked       bool   // worktree availability was probed
	wtReason        string // why it cannot, "" when it can
	err             string // why a new task did not start
	approvals       []*approval
	questions       []*question
	layer           wsLayerState
	browsing        bool // the browser pane shows
	// previewing names the file whose preview is starting in the pane; ""
	// when none is. previewSeq and previewCancel invalidate an in-flight
	// openPreview when a newer preview or explicit pane action supersedes it.
	previewing    string
	previewSeq    uint64
	previewCancel context.CancelFunc
	// filePreview is the built-in right-hand file preview open for this workspace.
	filePreview *filePreviewState
}

// queuedMsg is a user message waiting to be sent after the running turn ends.
type queuedMsg struct {
	id   string
	text string
}

// taskView is one task: a session of the workspace.
type taskView struct {
	// hostScreen is the screen of a session the resident host runs, once
	// shown; hostScreenOn shows it in place of an agent's conversation
	// (always for a shell), as the host's dialogs need (ExitPlanMode).
	hostScreen   *hostScreen
	hostScreenOn bool
	meta         tasks.Task
	runtimeID    string
	// wantWorktree asks send to give this new task its own worktree.
	wantWorktree bool
	session      *events.Session
	input        string
	starting     bool
	stopping     bool
	err          string
	// queued holds user messages queued while a turn is running, drained FIFO
	// when the turn completes normally.
	queued []queuedMsg
	// steering holds messages sent immediately (mode:"steer") while running
	// that are waiting for their user/message event.
	steering []string
	// pendingImmediate holds a message waiting to be sent right after the
	// running turn stops, for runtimes that do not support mid-turn steer.
	pendingImmediate string
	// turnAt is when the turn now running began, and turnTook how long each
	// turn that ended took, by the key of the message that started it: what
	// a turn's line says after what it did.
	turnAt   time.Time
	turnTook map[string]time.Duration
	// decided keeps the answers the user gave on the task's approvals, each
	// with the turn it was given in; decidedN numbers them, so that two that
	// read alike still have a key each.
	decided  []decision
	decidedN int
	// railFiles shows the task's file tree in the rail, rather than its
	// summary; prOpen opens its pull request's checks.
	railFiles bool
	prOpen    bool
	// stepAt is when each running tool call started, by its entry key, for
	// the rail's 后台.
	stepAt map[string]time.Time
	// confirmDiscard is set after removing the task was refused for its
	// unmerged worktree: the menu then offers to discard the changes.
	confirmDiscard bool
	merging        bool
	// resolving are the conflicting paths of the task's session layer
	// whose choice is being carried out; resolveErr why one failed.
	resolving  map[string]bool
	resolveErr string
	// undoing is set while 撤销这一轮 runs; undoErr says why it failed.
	undoing bool
	undoErr string
	open    map[string]bool // tool entries shown in full, by entry key
	legacy  bool            // the conversation from before tasks; no transcript
	// fengong is the 分工 rail's state: the subagent cards opened by entry
	// key, the one to bring into view in the frame it is built (fengongReveal),
	// and whether the rail shows over the page, a window too narrow for it
	// beside the conversation.
	fengong       map[string]bool
	fengongReveal string
	fengongFloat  bool
	// scroll is where the conversation is scrolled; it follows the end
	// while it is there, and starts there.
	scroll ui.ScrollState
	// term is a terminal session's live state; nil for a task.
	term *termState
	// pr is the side panel's 拉取请求 of a terminal session (prpanel.go).
	pr prState
	// confirmFull is set while raising the task to 完全放行 waits for the
	// user's confirmation (ADR 0018 决定 3).
	confirmFull bool
	// modeSend lets one of the task's mode sends out at a time (pushMode).
	modeSend sync.Mutex
}

type approval struct {
	runtimeID string
	req       alrt.ApprovalRequest
	answer    chan string
	// cancel, for an approval mirrored from a remote device, ends the
	// goroutine waiting for its answer when it is dropped unanswered.
	cancel chan struct{}
	// term is set on a terminal session's permission request.
	term *termAsk
	// answered is set the moment the user answers: the slip leaves at
	// once, before the runtime (or the remote device) takes the answer.
	answered bool
	// expanded is set when the user expands a long approval card.
	expanded bool
}

type question struct {
	runtimeID string
	req       alrt.QuestionRequest
	choice    []int    // chosen option per single-select question
	multi     [][]bool // ticked options per multi-select question
	custom    []string
	answer    chan []alrt.Answer
	cancel    chan struct{}
	// term is set on a terminal session's question (claude's
	// AskUserQuestion, through its PreToolUse hook); a nil answer leaves
	// it to the terminal.
	term     *termQuestion
	answered bool // as approval's
}

type credForm struct {
	open                       bool // the form shows, under provider's row
	label, baseURL, key, model string
	provider                   string // the provider's Name
	protocol                   string // a custom endpoint's protocol, by Name
	err                        string
}

// New returns a shell for a; call Load once a is started.
func New(a *app.App) *Shell {
	s := &Shell{App: a, Lang: "zh", views: map[string]*wsView{}, byRuntime: map[string]string{}, index: map[string][]tasks.Task{}, panelDetails: map[string]bool{},
		contribs: map[string]sidecar.Contribution{}, browsers: map[string]*browserTab{}, previewViews: map[string]*mygo.WebView{},
		pluginsState: pluginsState{sidecars: map[string]sidecar.Status{}, busy: map[string]bool{},
			forms: map[string]*settingsForm{}, chats: map[string]*chat{}, cards: map[string]*contribCard{}}}
	if a != nil {
		a.Terminals = s
	}
	return s
}

func (s *Shell) post(fn func()) {
	if s.Post != nil && !s.quitting.Load() {
		s.Post(func() { s.mu.Lock(); defer s.mu.Unlock(); fn() })
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// now runs fn under mu at once, on the caller's goroutine, and has the window
// redraw. Unlike post, its effects are visible when it returns: the window's
// Post only queues fn for the UI thread.
func (s *Shell) now(fn func()) {
	s.mu.Lock()
	fn()
	s.mu.Unlock()
	if s.Post != nil {
		s.Post(func() {})
	}
}

// Load reads workspaces, credentials and settings and opens 最近会话, the
// workspace of tasks outside a project. Without it, it adds it in the
// background, showing that it is being prepared
// meanwhile, and falls back to the first workspace or the settings page if
// that fails. Without a credential the new task page says where to add one.
func (s *Shell) Load() {
	if s.App != nil {
		s.App.Terminals = s
	}
	if s.App != nil && s.App.Mesh != nil {
		s.App.Mesh.OnPeersChanged = s.refreshPeers
		s.App.Mesh.OnNotification = s.OnMeshNotification
		s.App.Mesh.OnPeerConnected = s.OnMeshPeerConnected
		s.App.Mesh.OnInboundClosed = s.stopTerminalWatchersForConn
	}
	if s.App != nil && s.App.OnBots == nil {
		s.App.OnBots = s.refreshContacts
	}
	if s.App != nil && s.App.OnBotDraft == nil {
		s.App.OnBotDraft = s.onBotDraft
	}
	s.reload()
	s.refreshPeers()
	s.refreshContacts()
	s.post(func() {
		s.preparing = s.scratchID == ""
		s.openFirst()
		// The windows services state change with their deployments: ask
		// again on every start, in the background.
		for _, cr := range s.creds {
			s.fetchModels(cr)
		}
	})
	w, err := s.App.EnsureWorkspace(context.Background())
	if w != nil {
		s.reload()
	}
	s.post(func() {
		s.preparing = false
		if err != nil {
			s.notice = "无法准备最近会话的文件夹：" + describe(err)
		}
		s.openFirst()
	})
}

// openFirst shows 最近会话 (else the first workspace), or the model
// settings when there is none and none is being prepared. It keeps a page
// the user has gone to.
func (s *Shell) openFirst() {
	if s.page != "" && s.page != pageWS {
		return
	}
	switch {
	case s.scratchID != "":
		s.page, s.curWS = pageWS+s.scratchID, s.scratchID
	case len(s.workspaces) > 0:
		s.page, s.curWS = pageWS+s.workspaces[0].ID, s.workspaces[0].ID
	case s.preparing:
		s.page = pageWS
	default:
		s.page, s.prefs.tab = PageSettings, tabModel
	}
}

// projects are the workspaces but 最近会话's.
func (s *Shell) projects() []workspace.Workspace {
	var ps []workspace.Workspace
	for _, w := range s.workspaces {
		if w.ID != s.scratchID {
			ps = append(ps, w)
		}
	}
	return ps
}

// StartFailed records that the app failed to start: the window still opens
// (settings stay usable) but tasks are refused and the reason is shown.
func (s *Shell) StartFailed(err error) {
	s.post(func() {
		s.startErr = describe(err)
		s.notice = "Alcove 没有正常启动：" + s.startErr
	})
}

func (s *Shell) reload() {
	s.reloadPlugins()
	wss, err1 := s.App.Workspaces.All()
	creds, err2 := s.App.Creds.List()
	st, err3 := s.App.Settings()
	scratch, err4 := s.App.ScratchWorkspace()
	avail := s.App.AvailableRuntimes()
	soul, _ := s.App.Personal.Soul()
	searchProblem, searchKeys := s.App.WebSearchProblem(), searchKeysKept(s.App)
	idx := map[string][]tasks.Task{}
	if err1 == nil {
		s.App.MigrateTasks(wss)
		for _, w := range wss {
			idx[w.ID], _ = s.App.Tasks.List(w.ID)
		}
	}
	s.post(func() {
		s.workspaces, s.creds, s.settings = s.shownWorkspaces(wss), creds, st
		s.availRuntimes, s.soul = avail, soul
		s.search.problem, s.search.kept, s.search.switching = searchProblem, searchKeys, false
		if err1 == nil {
			s.index = s.shownTasks(idx)
		}
		for _, w := range wss {
			if v := s.views[w.ID]; v != nil {
				v.ws = w
				s.addIndexed(v)
			}
		}
		s.scratchID = ""
		if scratch != nil {
			s.scratchID = scratch.ID
		}
		if s.find(s.curWS) == nil {
			s.curWS = s.scratchID
			if s.curWS == "" && len(wss) > 0 {
				s.curWS = wss[0].ID
			}
		}
		if s.find(s.curProj) == nil || s.curProj == s.scratchID {
			s.curProj = ""
			if ps := s.projects(); len(ps) > 0 {
				s.curProj = ps[0].ID
			}
		}
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			s.notice = err.Error()
		}
	})
}

// RuntimesChanged updates the list of selectable runtimes when a plugin
// registers or unregisters a runtime provider.
func (s *Shell) RuntimesChanged() {
	if s.App == nil {
		return
	}
	avail := s.App.AvailableRuntimes()
	s.post(func() { s.availRuntimes = avail })
}

// TaskChanged is App's TaskChanged: another device changed a task's
// record. The window takes its permission mode, the field the phone
// changes; the rest of the record is the window's own.
func (s *Shell) TaskChanged(wsID, taskID string) {
	if s.App == nil {
		return
	}
	stored, ok := s.App.Tasks.Get(wsID, taskID)
	if !ok {
		return
	}
	// The task is this device's, also while the window mirrors another.
	s.post(func() {
		s.withLocalState(func() {
			for i := range s.index[wsID] {
				if s.index[wsID][i].ID == taskID {
					s.index[wsID][i].Permission = stored.Permission
				}
			}
			if v := s.views[wsID]; v != nil {
				if tk := v.tasks[taskID]; tk != nil {
					tk.meta.Permission, tk.confirmFull = stored.Permission, false
				}
			}
		})
	})
}

// OnEvent is App.OnEvent: it folds the event into the workspace whose
// runtime sent it.
func (s *Shell) OnEvent(runtimeID string, e alrt.Event) {
	// A runtime a plugin started (the cloud bot's local tasks) is not yet
	// the window's: adopt it by its workspace.
	ws := s.App.RuntimeWorkspace(runtimeID)
	s.post(func() {
		s.withLocalState(func() {
			v := s.runtimeView(runtimeID, ws)
			if v == nil {
				return
			}
			sid := events.SessionOf(e.Params)
			t := v.tasks[sid]
			if t == nil && !taskSession(sid) {
				// A subagent's progress goes to the task that started it.
				for _, tk := range v.tasks {
					finished := tk.session.Finished
					applied := tk.session.Apply(e.Method, e.Params)
					if tk.session.Finished != finished {
						s.staleFiles(v.ws.Dir) // a subagent's call may have written files
					}
					if applied {
						if e.Method == "subagent.finished" {
							s.saveTranscript(v, tk)
						}
						return
					}
				}
				return
			}
			if t == nil {
				if !taskSession(sid) {
					return // subagents and sessions Alcove did not start
				}
				meta := tasks.Task{ID: sid, Source: s.sourceOf(v.ws, sid), Runtime: alrt.KindIndex}
				if s.App != nil {
					for _, rt := range s.App.RunningRuntimes() {
						if rt.ID == runtimeID {
							meta.Runtime = alrt.NormalizeKind(rt.Kind)
							break
						}
					}
					if saved, ok := s.App.Tasks.Get(v.ws.ID, sid); ok {
						meta = saved
					}
				}
				t = s.addTask(v, meta)
			}
			t.runtimeID = runtimeID
			s.apply(v, t, e)
		})
	})
}

// OnExit is App.OnRuntimeExit: the workspace's next message starts a new
// runtime; a crash is shown.
func (s *Shell) OnExit(k alrt.Key, runtimeID string, err error) {
	s.post(func() {
		s.withLocalState(func() {
			s.onExitLocal(k, runtimeID, err)
		})
	})
}

func (s *Shell) onExitLocal(k alrt.Key, runtimeID string, err error) {
	id := s.byRuntime[runtimeID]
	delete(s.byRuntime, runtimeID)
	v := s.views[id]
	if v == nil {
		return
	}
	if v.runtimeID == runtimeID {
		v.runtimeID = ""
	}
	// A call cut off by the exit gets no result, but may have written
	// files: the file tree reads the workspace again.
	s.staleFiles(v.ws.Dir)
	exitedKind := alrt.NormalizeKind(k.Kind)
	for _, t := range v.tasks {
		if t.runtimeID != runtimeID && !(t.runtimeID == "" && t.meta.RuntimeKind() == exitedKind) {
			continue
		}
		t.runtimeID = ""
		stopped := t.session.Exited()
		if t.session.Running() {
			t.session.Status = "idle"
			if err != nil {
				t.err = "运行时退出：" + err.Error()
			}
			stopped = true
		}
		if stopped {
			s.saveTranscript(v, t)
		}
		t.recoverOnExit()
	}
	// Requests of the gone runtime can no longer be answered.
	keptA := v.approvals[:0]
	for _, a := range v.approvals {
		if a.runtimeID == runtimeID || a.runtimeID == "" {
			close(a.answer)
		} else {
			keptA = append(keptA, a)
		}
	}
	v.approvals = keptA
	keptQ := v.questions[:0]
	for _, q := range v.questions {
		if q.runtimeID == runtimeID || q.runtimeID == "" {
			close(q.cancel)
		} else {
			keptQ = append(keptQ, q)
		}
	}
	v.questions = keptQ
}

func (s *Shell) runtimeWorkspace(runtimeID string) string {
	if s.App == nil {
		return ""
	}
	return s.App.RuntimeWorkspace(runtimeID)
}

// runtimeView is the view of the workspace runtimeID belongs to. A runtime
// a plugin started (session.prompt) is adopted, so its approvals and
// questions reach the user on that workspace.
func (s *Shell) runtimeView(runtimeID, ws string) *wsView {
	if id := s.byRuntime[runtimeID]; id != "" {
		return s.views[id]
	}
	if ws == "" {
		return nil
	}
	v := s.view(ws)
	if v != nil {
		s.byRuntime[runtimeID] = ws
		if v.runtimeID == "" {
			v.runtimeID = runtimeID
		}
	}
	return v
}

func (s *Shell) view(id string) *wsView {
	v := s.views[id]
	if v == nil {
		w := s.find(id)
		if w == nil {
			return nil
		}
		v = &wsView{ws: *w, tasks: map[string]*taskView{}}
		s.views[id] = v
		s.addIndexed(v)
	}
	return v
}

func (s *Shell) find(id string) *workspace.Workspace {
	for i := range s.workspaces {
		if s.workspaces[i].ID == id {
			return &s.workspaces[i]
		}
	}
	return nil
}

// Approve is the bridge's approval card: it waits for the user's choice on
// the workspace the runtime belongs to.
func (s *Shell) Approve(ctx context.Context, runtimeID string, req alrt.ApprovalRequest) (string, error) {
	a := &approval{runtimeID: runtimeID, req: req, answer: make(chan string, 1)}
	ok := false
	ws := s.runtimeWorkspace(runtimeID)
	s.now(func() {
		s.withLocalState(func() {
			if v := s.runtimeView(runtimeID, ws); v != nil {
				v.approvals = append(v.approvals, a)
				ok = true
			}
		})
	})
	if !ok {
		return alrt.Rejected, nil // nobody to ask: deny
	}
	defer s.post(func() { s.withLocalState(func() { s.dropApproval(runtimeID, a) }) })
	select {
	case out, open := <-a.answer:
		if !open {
			return alrt.Cancelled, nil
		}
		return out, nil
	case <-ctx.Done():
		return alrt.Cancelled, nil
	}
}

func (s *Shell) dropApproval(runtimeID string, a *approval) {
	v := s.views[s.byRuntime[runtimeID]]
	if v == nil {
		return
	}
	for i, x := range v.approvals {
		if x == a {
			v.approvals = append(v.approvals[:i], v.approvals[i+1:]...)
			return
		}
	}
}

// AnswerQuestions is the bridge's question form.
func (s *Shell) AnswerQuestions(ctx context.Context, runtimeID string, req alrt.QuestionRequest) ([]alrt.Answer, error) {
	q := &question{runtimeID: runtimeID, req: req, choice: make([]int, len(req.Questions)), multi: make([][]bool, len(req.Questions)),
		custom: make([]string, len(req.Questions)), answer: make(chan []alrt.Answer, 1), cancel: make(chan struct{})}
	for i, qq := range req.Questions {
		q.multi[i] = make([]bool, len(qq.Options))
	}
	ok := false
	ws := s.runtimeWorkspace(runtimeID)
	s.now(func() {
		s.withLocalState(func() {
			if v := s.runtimeView(runtimeID, ws); v != nil {
				v.questions = append(v.questions, q)
				ok = true
			}
		})
	})
	if !ok {
		return nil, errors.New("no window to ask in")
	}
	defer s.post(func() {
		s.withLocalState(func() {
			if v := s.views[s.byRuntime[runtimeID]]; v != nil {
				for i, x := range v.questions {
					if x == q {
						v.questions = append(v.questions[:i], v.questions[i+1:]...)
						break
					}
				}
			}
		})
	})
	select {
	case ans := <-q.answer:
		return ans, nil
	case <-q.cancel:
		return nil, errors.New("cancelled")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Register, Update and Unregister are the sidecars' UI sink. Contributions
// are kept for the plugin views.
func (s *Shell) Register(plugin string, c sidecar.Contribution) error {
	s.post(func() { s.registerLocked(plugin, c) })
	return nil
}

func (s *Shell) Update(plugin, id string, data json.RawMessage) error {
	s.post(func() { s.updateLocked(plugin, id, data) })
	return nil
}

func (s *Shell) Unregister(plugin, id string) {
	s.post(func() { s.unregisterLocked(plugin, id) })
}

// registerLocked, updateLocked and unregisterLocked keep a contribution;
// the caller holds s.mu. A resident host's come through applyHostUI.
func (s *Shell) registerLocked(plugin string, c sidecar.Contribution) {
	key := plugin + "#" + c.ID
	if _, ok := s.contribSeq[key]; !ok {
		if s.contribSeq == nil {
			s.contribSeq = map[string]int{}
		}
		s.contribN++
		s.contribSeq[key] = s.contribN
	}
	s.contribs[key] = c
}

func (s *Shell) updateLocked(plugin, id string, data json.RawMessage) {
	if c, ok := s.contribs[plugin+"#"+id]; ok {
		c.Raw = data
		s.contribs[plugin+"#"+id] = c
	}
}

func (s *Shell) unregisterLocked(plugin, id string) {
	delete(s.contribs, plugin+"#"+id)
	// A new version registers its pages afresh, in its own order.
	delete(s.contribSeq, plugin+"#"+id)
}

// createWorkspace asks for a folder and adds it.
func (s *Shell) createWorkspace() {
	if s.isRemote() {
		s.remote.newWSOpen = true
		s.remote.newWSErr = ""
		return
	}
	if s.PickFolder == nil {
		return
	}
	go func() {
		dir, err := s.PickFolder()
		if err != nil || dir == "" {
			return
		}
		w, err := s.App.CreateWorkspace(context.Background(), "", dir)
		s.reload()
		s.post(func() {
			if err != nil {
				s.notice = "无法添加工作区：" + describe(err)
				return
			}
			s.notice = ""
			s.page, s.curWS, s.curProj = pageWS+w.ID, w.ID, w.ID
		})
	}()
}

// pickScratchDir asks for 最近会话's folder and moves it there.
func (s *Shell) pickScratchDir() {
	if s.PickFolder == nil {
		return
	}
	go func() {
		dir, err := s.PickFolder()
		if err != nil || dir == "" {
			return
		}
		s.post(func() { s.setScratchDir(dir) })
	}()
}

// setScratchDir moves 最近会话 to dir ("" for the default folder).
func (s *Shell) setScratchDir(dir string) {
	s.scratchBusy = true
	go func() {
		err := s.App.SetScratchDir(context.Background(), dir)
		s.reload()
		s.post(func() {
			s.scratchBusy = false
			if err != nil {
				s.notice = "无法更换默认文件夹：" + describe(err)
			}
		})
	}()
}

// removeWorkspaceUndoable takes a workspace off the sidebar at once, with
// 撤销 for a few seconds before it is removed from Alcove for good (its
// task records go, its folder stays): the design system's undo in place
// of asking first.
func (s *Shell) removeWorkspaceUndoable(v *wsView) {
	id, name := v.ws.ID, v.ws.Name
	remote, rc := s.isRemote(), s.remote.activeClient
	at := -1
	for i, w := range s.workspaces {
		if w.ID == id {
			at = i
		}
	}
	if s.hiddenWS == nil {
		s.hiddenWS = map[string]bool{}
	}
	s.hiddenWS[id] = true
	s.workspaces = s.shownWorkspaces(s.workspaces)
	if s.curWS == id {
		s.curWS = s.scratchID
	}
	if s.curProj == id {
		s.curProj = ""
		if ps := s.projects(); len(ps) > 0 {
			s.curProj = ps[0].ID
		}
	}
	if s.page == pageWS+id {
		s.page = ""
		s.openFirst()
	}
	restore := func() {
		delete(s.hiddenWS, id)
		if at >= 0 && s.find(id) == nil {
			at = min(at, len(s.workspaces))
			s.workspaces = append(s.workspaces[:at:at], append([]workspace.Workspace{v.ws}, s.workspaces[at:]...)...)
		}
	}
	s.offerUndo("已移除工作区「"+clipRunes(name, 30)+"」", restore, func() {
		delete(s.hiddenWS, id)
		// Only on the device it was removed from: removeWorkspace acts on
		// whichever device the window shows when it runs.
		if s.isRemote() != remote || remote && s.remote.activeClient != rc {
			s.notice = "已切换设备，工作区「" + clipRunes(name, 30) + "」没有移除。"
			return
		}
		s.removeWorkspace(id, func() {
			// Not removed: back in the sidebar, if the window still shows
			// that device, and the device asked again for what it holds.
			if s.isRemote() == remote && s.remote.activeClient == rc {
				restore()
				s.refreshActiveRemote()
			}
		})
	})
}

// shownWorkspaces leaves out the workspaces waiting on their undo.
func (s *Shell) shownWorkspaces(wss []workspace.Workspace) []workspace.Workspace {
	if len(s.hiddenWS) == 0 {
		return wss
	}
	out := make([]workspace.Workspace, 0, len(wss))
	for _, w := range wss {
		if !s.hiddenWS[w.ID] {
			out = append(out, w)
		}
	}
	return out
}

// shownTasks leaves out of a task index the tasks waiting on their undo.
func (s *Shell) shownTasks(idx map[string][]tasks.Task) map[string][]tasks.Task {
	if len(s.hiddenTasks) == 0 {
		return idx
	}
	for ws, list := range idx {
		kept := list[:0:0]
		for _, t := range list {
			if !s.hiddenTasks[ws+"\x00"+t.ID] {
				kept = append(kept, t)
			}
		}
		idx[ws] = kept
	}
	return idx
}

// removeWorkspace removes a workspace from Alcove on the device shown (its
// task records go, its folder stays); failed runs on the UI thread when a
// remote device could not remove it (a local failure reloads instead).
func (s *Shell) removeWorkspace(id string, failed func()) {
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := rc.Call(ctx, mesh.MethodWorkspaceRemove, mesh.WorkspaceIDRequest{ID: id}, nil)
			s.post(func() {
				if err != nil {
					s.notice = "无法移除远程工作区：" + describe(err)
					failed()
					return
				}
				delete(s.views, id)
				if s.page == pageWS+id {
					s.page = ""
					s.openFirst()
				}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		err := s.App.RemoveWorkspace(context.Background(), id)
		s.reload()
		if err == nil {
			// After reload: a plugin can no longer make a new page for it.
			s.closeBrowser(id)
			s.closeFilePreview(id)
		}
		s.post(func() {
			if err != nil {
				s.notice = "无法移除工作区：" + describe(err)
				return
			}
			s.hangUpWorkspace(s.views[id])
			delete(s.views, id)
			if s.page == pageWS+id {
				s.page = ""
				s.openFirst()
			}
		})
	}()
}

func (s *Shell) addCredential() {
	f := s.form
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			p, _ := providerNamed(f.provider)
			err := rc.Call(ctx, mesh.MethodCredentialAdd, mesh.CredentialAddRequest{
				Provider: p.ID,
				Protocol: protocolNamed(f.protocol),
				Label:    f.label,
				BaseURL:  strings.TrimSpace(f.baseURL),
				Model:    f.model,
				Key:      f.key,
			}, nil)
			s.post(func() {
				if err != nil {
					s.form.err = describe(err)
					return
				}
				s.form = credForm{}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		var c *credentials.Credential
		var err error
		if p, _ := providerNamed(f.provider); p.ID == credentials.Custom {
			c, err = s.App.Creds.AddCustom(f.label, strings.TrimSpace(f.baseURL), protocolNamed(f.protocol), f.key, f.model)
		} else {
			c, err = s.App.Creds.Add(f.label, p.ID, f.baseURL, f.key, f.model)
		}
		if err == nil {
			st, _ := s.App.Settings()
			if st.DefaultCredential == "" {
				st.DefaultCredential = c.ID
				err = s.App.SaveSettings(st)
			}
		}
		s.reload()
		s.post(func() {
			if err != nil {
				s.form.err = describe(err)
				return
			}
			s.form = credForm{}
			// Its models come next, from the service's own list.
			s.openPick(*c)
		})
	}()
}

func (s *Shell) removeCredential(id string) {
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := rc.Call(ctx, mesh.MethodCredentialRemove, mesh.CredentialIDRequest{ID: id}, nil)
			s.post(func() {
				if err != nil {
					s.notice = "无法删除远程凭据：" + describe(err)
					return
				}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		err := s.App.Creds.Remove(id)
		st, _ := s.App.Settings()
		if err == nil && (st.DefaultCredential == id || st.WebSearch.Credential == id) {
			if st.DefaultCredential == id {
				st.DefaultCredential = ""
			}
			if st.WebSearch.Credential == id {
				// Its searching model goes with it, back to dsh's own.
				delete(st.WebSearchEarlier, st.WebSearch.Key())
				st.WebSearch = app.WebSearch{}
			}
			err = s.App.SaveSettings(st)
		}
		s.reload()
		if err != nil {
			s.post(func() { s.notice = "无法删除凭据：" + describe(err) })
		}
	}()
}

func (s *Shell) saveSettings(st app.Settings) {
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := rc.Call(ctx, mesh.MethodSettingsSave, st, nil)
			s.post(func() {
				if err != nil {
					s.notice = "无法保存远程设置：" + describe(err)
					return
				}
				s.settings = st
				s.refreshActiveRemote()
			})
		}()
		return
	}
	// Counted with the other saves: quitting (and a test's cleanup) waits
	// for the write instead of racing it.
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		err := s.App.SaveSettings(st)
		s.reload()
		if err != nil {
			s.post(func() { s.notice = "无法保存设置：" + describe(err) })
		}
	}()
}

// modelPick is a credential's model picker on the settings page: the
// service's models, fetched when it opens, and the ones ticked.
type modelPick struct {
	fetching bool
	remote   []string
	err      string
	picked   []string // in the order ticked
	filter   string
	saving   bool
}

func (m *modelPick) has(model string) bool {
	for _, p := range m.picked {
		if p == model {
			return true
		}
	}
	return false
}

func (m *modelPick) toggle(model string) {
	for i, p := range m.picked {
		if p == model {
			m.picked = append(m.picked[:i], m.picked[i+1:]...)
			return
		}
	}
	m.picked = append(m.picked, model)
}

// openPick opens credential cr's model picker with its enabled models
// ticked, and asks the service for the rest.
func (s *Shell) openPick(cr credentials.Credential) {
	if s.picks == nil {
		s.picks = map[string]*modelPick{}
	}
	s.picks[cr.ID] = &modelPick{picked: append([]string(nil), credentials.EnabledModels(cr)...)}
	s.fetchModels(cr)
}

// fetchModels asks cr's service for its models in the background (on
// start, and when its picker opens): the open picker lists them, and the
// windows the list states (ReportedContext) are kept on the credential for
// the model rows and the next runtime. One request per credential at a
// time; a picker opened meanwhile takes the answer of the one out.
func (s *Shell) fetchModels(cr credentials.Credential) {
	if !credentials.CanList(cr) {
		return
	}
	if m := s.picks[cr.ID]; m != nil {
		m.fetching = true
	}
	if s.modelLists[cr.ID] {
		return
	}
	if s.modelLists == nil {
		s.modelLists = map[string]bool{}
	}
	s.modelLists[cr.ID] = true
	go func() {
		list, err := s.App.Creds.RemoteModels(context.Background(), cr.ID)
		var saved credentials.Credential
		if err == nil {
			saved, err = s.App.Creds.Get(cr.ID)
		}
		s.post(func() {
			delete(s.modelLists, cr.ID)
			if err == nil {
				for i := range s.creds {
					if s.creds[i].ID == cr.ID {
						s.creds[i].ReportedContext = saved.ReportedContext
					}
				}
			}
			if m := s.picks[cr.ID]; m != nil {
				m.fetching = false
				if err != nil {
					m.err = describe(err)
				} else {
					m.remote = list
				}
			}
		})
	}()
}

// savePick stores the ticked models of credential cr; when the model it
// runs is no longer among them, it runs the first ticked one.
func (s *Shell) savePick(cr credentials.Credential, m *modelPick) {
	picked := append([]string(nil), m.picked...)
	m.saving, m.err = true, ""
	go func() {
		err := s.App.Creds.SetModels(cr.ID, picked)
		if err == nil && len(picked) > 0 {
			cur, keep := credentials.ModelOf(cr), false
			for _, p := range picked {
				keep = keep || p == cur
			}
			if !keep {
				err = s.App.Creds.SetModel(cr.ID, picked[0])
			}
		}
		s.reload()
		s.post(func() {
			m.saving = false
			if err != nil {
				m.err = describe(err)
				return
			}
			delete(s.picks, cr.ID)
		})
	}()
}

// switchModel makes model of credential id the one tasks run with.
func (s *Shell) switchModel(id, model string) {
	if s.isRemote() {
		rc := s.remote.activeClient
		if rc == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := rc.Call(ctx, mesh.MethodCredentialSetModel, mesh.CredentialSetModelRequest{ID: id, Model: model}, nil)
			if err != nil {
				s.post(func() { s.notice = "无法切换远程模型：" + describe(err) })
				return
			}
			s.refreshActiveRemote()
		}()
		return
	}
	go func() {
		st, err := s.App.Settings()
		if err == nil && st.DefaultCredential != id {
			st.DefaultCredential = id
			err = s.App.SaveSettings(st)
		}
		if err == nil {
			err = s.App.Creds.SetModel(id, model)
		}
		s.reload()
		if err != nil {
			s.post(func() { s.notice = "无法切换模型：" + describe(err) })
		}
	}()
}

// defaultCred is the credential tasks run with: the default one, else the
// first; nil when there is none.
func (s *Shell) defaultCred() *credentials.Credential {
	for i := range s.creds {
		if s.creds[i].ID == s.settings.DefaultCredential {
			return &s.creds[i]
		}
	}
	if len(s.creds) > 0 {
		return &s.creds[0]
	}
	return nil
}

func providerNamed(name string) (credentials.Provider, bool) {
	for _, p := range credentials.Providers {
		if p.Name == name {
			return p, true
		}
	}
	return credentials.Provider{}, false
}

// protocolNames lists the protocols a custom endpoint may speak as the
// settings page names them.
func protocolNames() []string {
	names := make([]string, len(credentials.Protocols))
	for i, p := range credentials.Protocols {
		names[i] = p.Name
	}
	return names
}

// protocolNamed is the id of the protocol the settings page calls name.
func protocolNamed(name string) string {
	for _, p := range credentials.Protocols {
		if p.Name == name {
			return p.ID
		}
	}
	return ""
}

// providerName is how the settings page names route id.
func providerName(id string) string {
	if p, ok := credentials.ProviderOf(id); ok {
		return p.Name
	}
	return id
}

// describe turns an error into the line the user sees.
func describe(err error) string {
	switch {
	case errors.Is(err, workspace.ErrTaken):
		return "这个文件夹已经是工作区了"
	case errors.Is(err, workspace.ErrInData):
		return "不能用 Alcove 数据目录里的文件夹"
	case errors.Is(err, workspace.ErrNotDir):
		return "请选择一个文件夹"
	case errors.Is(err, alrt.ErrLocalDisabled):
		return "本地执行已被策略关闭"
	case errors.Is(err, fs.ErrNotExist):
		return "它已被移动或删除"
	case errors.Is(err, fs.ErrPermission):
		return "Alcove 没有访问权限，可以在系统设置的「隐私与安全性」里授权"
	}
	return fmt.Sprint(err)
}

// exportDiagnostics asks where to save the diagnostics bundle and writes it.
func (s *Shell) exportDiagnostics() {
	if s.SaveFile == nil {
		return
	}
	name := "alcove-diagnostics-" + time.Now().Format("20060102-150405") + ".zip"
	go func() {
		path, err := s.SaveFile(name)
		if err != nil || path == "" {
			return
		}
		s.post(func() { s.diagBusy, s.diagStatus = true, "" })
		err = writeDiagnostics(s.App, path)
		s.post(func() {
			s.diagBusy = false
			if err != nil {
				s.diagStatus = "导出失败：" + describe(err)
				return
			}
			s.diagStatus = "已导出到 " + path
		})
	}()
}

func writeDiagnostics(a *app.App, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = a.ExportDiagnostics(context.Background(), f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

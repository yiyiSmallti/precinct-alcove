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
	"github.com/egoist/mygo/ui/markdown"
	"io/fs"
	"iter"
	"maps"
	"os"
	"slices"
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
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Page ids in the sidebar. Workspaces use "ws:<id>".
const (
	PageSettings = "settings"
	pageWS       = "ws:"
)

// scratchName is what the window calls the workspace of tasks outside a
// project: one name everywhere (the sidebar's group, the home page, the
// command palette), never 最近会话 or 无文件夹 as well.
const scratchName = "默认文件夹"

// Shell is the window's state and Alcove's UI services (approval answerer,
// sidecar UI sink, inbox).
//
// Only state every screen shares lives in this body. A feature keeps its
// state in a struct declared in its own file and embedded here on one line,
// so parallel changes to features touch their own files, not these lines.
type Shell struct {
	space     spaceUI
	codeNav   codeNav
	deskFrame *deskWindow // nil in the main window, scoped to a locked frame
	deskSaves map[string]*deskSave
	deskWidth float32 // nonzero inside a split, for the existing adaptive page controls
	chatTools chatTools
	writing   writingAids
	// statusHooks are the terminal agents' status hooks (terminal_status_hooks.go).
	statusHooks statusHookUI

	App *app.App
	windowHooks
	sharedReply *markdown.Options

	mu            sync.Mutex
	page          string
	curWS         string                  // the workspace a new task goes to
	curProj       string                  // the project last shown, open in the sidebar's tree
	scratchID     string                  // the workspace of tasks outside a project (最近会话)
	index         map[string][]tasks.Task // tasks by workspace, as last read
	workspaces    []workspace.Workspace
	views         map[string]*wsView // by workspace id
	byRuntime     map[string]string  // runtime id → workspace id
	orgModels     map[string]*orgCatalog
	creds         []credentials.Credential
	availRuntimes []alrt.ProviderInfo
	soul          personal.Soul
	settings      app.Settings
	terminalPrefs terminalPreferences
	taskAlert     mesh.TaskAlert
	alertHistory  bool
	alertVersion  uint64
	notice        string // one line shown at the top, e.g. an error
	startErr      string // why Alcove could not start; tasks are refused
	preparing     bool   // 最近会话's workspace is being added on first start
	scratchBusy   bool   // 最近会话 is moving to another folder
	diagBusy      bool
	foldRows      bool // a foldGroup is being drawn: its groups are rows of one card
	// confirmDefaultFull is set while making 完全放行 the default for new
	// tasks waits for the user's confirmation.
	confirmDefaultFull bool
	diagStatus         string
	// inboxSaves counts conversation views still being written, so tests can
	// wait for them before their data directory goes.
	inboxSaves sync.WaitGroup

	// Features' state, each declared in its own file.
	recovery recoveryState
	worktreeUI
	project projectSettingsUI // the 项目设置 part of 工作区与 Git
	pluginsState
	contribState
	legacyState
	sidebarState
	commandsUI
	voice           voiceUI
	homeSuggestions homeSuggestions
	modelsUI
	searchUI
	effortUI
	faces faceUI
	composeState
	slashState
	conversationUI
	taskPanelUI
	schedulerUI
	cliUI
	moreUI
	usage usageState
	cli   cliStatus
	// StatusPorts returns cached local port labels without blocking the UI.
	StatusPorts func() []string
	waitingState
	activityState
	taskPicks     taskPicks   // tasks chosen together (task_picks.go)
	inboxPicks    inboxPicks  // approvals chosen together on 待处理 (inbox_picks.go)
	cardCheck     cardCheckUI // card check return form (cardchecks.go)
	notifications notificationsUI
	browserTabsState
	emulators      map[*emulatorPane]*deskWindow // capturing, by the window that draws them (nil: main)
	cloisterMember cloisterMembership
	// orgWrites caches, by workspace, whether this computer may write an
	// org workspace now (orgWriteFor).
	orgWrites map[string]*orgWriteCheck
	previewViewsState
	gitHistoryState
	filesUI
	terminalsLife
	termWatchState
	hostLink
	guidanceState
	ports portsState

	skills skillsState
	mcp    mcpState
	vault  *vaultForm

	gitReview *gitReview
	gitPrefs  *gitRecipeEditor

	// clock is the window's time: nil for the wall clock (a test sets one).
	clock   func() time.Time
	updates updatesState
	mail    mailView  // mail_view.go
	bots    botsState // the contacts besides Index and their conversations
	botImportState
	autos         automationsUI // the 自动化 page: the bots' schedule triggers
	issues        issuesUI      // the Issue page: multi-provider issues and GitHub Projects
	panels        panelState
	diff          *diffState // the diff overlay, when open
	diffSave      diffPrefWrites
	runtimes      runtimesState
	projSecrets   projectSecretsUI
	artifacts     artifactsUI
	artifactQueue taskArchiveQueue
	cardResults   cardResultsUI
	danger        dangerConfirm // the dangerous button that asked once and waits
	agents        agentsState
	history       aiHistory
	saves         transcriptSaves
	// settingsSave keeps a settings write and the reload after it in order:
	// two saves in a row (drag the effort, then another setting) would
	// otherwise read the settings back at the same time, and the read taken
	// before the second write could land after it, putting the older
	// settings back in memory.
	settingsSave sync.Mutex
	// settingsSaved counts local settings saves: only the latest one reads
	// the settings back, so an earlier save's read never puts the older
	// settings over a change made while it was writing.
	settingsSaved atomic.Uint64
	prefs         prefsState
	appearanceUI
	remote remoteState
	links  hostLinks
	// viewing is set while View builds the window (UI thread).
	viewing bool
	// mdEntry is the entry whose reply is being drawn, and mdBlocks the
	// state of the figures and forms in the replies (blockState).
	mdEntry  string
	mdBlocks map[string]any
	// errFolds is which error cards show their raw error (「详情」), by key.
	errFolds map[string]bool
}

// wsView is one workspace: its tasks, the runtime they run in, and the
// approvals and questions that runtime is waiting on.
type wsView struct {
	savedDraft draftSnapshot
	editor     chatEditor
	desk       workspaceDesk
	ws         workspace.Workspace
	runtimeID  string
	tasks      map[string]*taskView // by session id
	current    string               // the task shown; "" is a new task
	// pendingCurrent is a session opened on the shown device (the resident
	// host), current once its state lists it.
	pendingCurrent string
	draft          string // what is typed for a new task
	draftRuntime   string // runtime chosen for a new task; "" uses default
	// pendingDraft goes in the composer of pendingCurrent: a message the
	// device took back when it rewound the task (chat_remote.go).
	pendingDraft string
	// overview is the project's overview docked beside its home page.
	overview bool
	// overviewFilter is the day or state the overview narrows its list to.
	overviewFilter string
	// draftPermission is the tier chosen for a new task (ADR 0018); ""
	// is the default.
	draftPermission string
	work            workOptions
	cliDrafts       map[string]*cliDraft
	wtOptions       projectOptions
	wtChecked       bool   // worktree availability was probed
	wtReason        string // why it cannot, "" when it can
	err             string // why a new task did not start
	approvals       []*approval
	questions       []*question
	layer           wsLayerState
	// homeSide is the right column's state on the new-task page; a task's
	// is its own (taskView.side).
	homeSide sideState
	// previewing names the file whose preview is starting in the pane; ""
	// when none is. previewSeq and previewCancel invalidate an in-flight
	// openPreview when a newer preview or explicit pane action supersedes it.
	previewing    string
	previewSeq    uint64
	previewCancel context.CancelFunc
}

// queuedMsg is a user message waiting to be sent after the running turn ends.
type queuedMsg struct {
	id   string
	text string
}

// taskView is one task: a session of the workspace.
type taskView struct {
	// flush finishes the last save of meta, for a caller off the UI thread
	// that needs it on disk; it does nothing once that is written.
	flush          func()
	quotaContinued bool
	mirror         remoteMirror // a task of the shown device (remote_transcript.go)
	branch         *chatAction  // a rewind or fork under way (chat_branch.go)
	chat           chatState
	// Cache the ticket for the exact first message, not the current title.
	ticketPrompt, ticketID string
	vaultAsk               *vaultAsk
	// hostScreen is the screen of a session the resident host runs, once
	// shown; hostScreenOn shows it in place of an agent's conversation
	// (always for a shell), as the host's dialogs need (ExitPlanMode).
	hostScreen   *hostScreen
	hostScreenOn bool
	meta         tasks.Task
	runtimeID    string
	// Only an in-flight checkout can be cancelled before sending.
	copyCancel   context.CancelFunc
	removeOnStop bool
	session      *events.Session
	input        string
	work         workOptions
	run          *workRun
	workNote     string
	workStopped  bool
	starting     bool
	stopping     bool
	err          string
	// idleFrom is since when automatic hibernation has seen the task idle
	// (hibernate.go); zero while it is not.
	idleFrom time.Time
	// commandFeedback is derived from the task transcript, never persisted.
	commandFeedback commandFeedbackCache
	// queued holds user messages queued while a turn is running, drained FIFO
	// when the turn completes normally.
	queued []queuedMsg
	// steering holds messages sent immediately (mode:"steer") while running
	// that are waiting for their user/message event.
	steering []string
	// pendingImmediate holds a message waiting to be sent right after the
	// running turn stops, for runtimes that do not support mid-turn steer.
	pendingImmediate string
	// confirmRestart is 现在重启 waiting for the user to know that it
	// interrupts the tasks running on the runtime this task waits for.
	confirmRestart bool
	// confirmInsert is the queued message whose 插入 waits for the user to
	// know that a message put in now cannot be taken back.
	confirmInsert string
	// turnAt is when the turn now running began, and turnTook how long each
	// turn that ended took, by the key of the message that started it: what
	// a turn's line says after what it did.
	turnAt       time.Time
	lastProgress time.Time // most recent visible event while running
	turnTook     map[string]time.Duration
	// sentAt is when the user sent the message a turn is starting with: its
	// clocks count from there (turnBegan), not from when the runtime first
	// says it runs, and the turn keeps it as its turnAt.
	sentAt time.Time
	// decided keeps the answers the user gave on the task's approvals, each
	// with the turn it was given in; decidedN numbers them, so that two that
	// read alike still have a key each.
	decided  []decision
	decidedN int
	// cut are the steps a stop of the user's cut short, by entry key
	// (markCut); stopWhat is what was on its way when the stop came, by the
	// turn it stopped, for a call the runtime drops as never made.
	cut      map[string]bool
	stopWhat map[string]string
	// side is the right column's state: the panels open, the tab in front,
	// and whether the column is folded; prOpen opens its pull request's checks.
	side   sideState
	prOpen bool
	// prPanel opens the pull request under its row in the 改动 list.
	prPanel bool
	// stepAt is when each running tool call started, by its entry key, for
	// the rail's 后台, and when the thinking still coming in began.
	stepAt map[string]time.Time
	// stepTook is how long each call the window saw run took, by its entry
	// key, for its row once it is done; and how long each stretch of
	// thinking went on, for 思考 N 秒.
	stepTook map[string]time.Duration
	// stopOnStart is a stop pressed while the turn was still starting: it
	// goes through once the prompt is in.
	stopOnStart bool
	// intents are what the words before a call said it would do, by the
	// call's entry key: the row of a command that says nothing of itself.
	intents map[string]string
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
	// md draws the replies, its pictures loaded from mdDir; mdBase is the
	// palette's options it was copied from (replyMarkdown).
	md, liveMD, mdBase *markdown.Options
	mdDir              string
	// previewMD is md for 看板's preview (previewMarkdown).
	previewMD, previewBase *markdown.Options
	previewDir             string
	legacy                 bool // the conversation from before tasks; no transcript
	botTurn                bool // a bot's turn (bot_steps.go): its steps send nothing back
	overview               taskOverview
	agentReveal            string // subagent entry to open and scroll to from a request
	// sideAgents is its subagents' rows in the sidebar (subagent_rows.go).
	sideAgents sideAgents
	// scroll is where the conversation is scrolled; it follows the end
	// while it is there, and starts there.
	scroll         ui.ScrollState
	readAt         int // entry count when the reader left the end of this conversation
	readingHistory bool
	thread         threadList
	changed        changesCache
	// slipsPinned keeps the cards the task waits on pinned over the
	// composer, once the conversation scrolled with them, until none waits.
	slipsPinned bool
	// sending is a message on its way, shown as the user's own from the
	// moment it is sent until the transcript has it; sentUsers is how many
	// of the user's messages the transcript held then.
	sending   string
	sentUsers int
	// term is a terminal session's live state; nil for a task.
	term      *termState
	termTools terminalTools
	// remoteWait is why a terminal session on the shown remote device waits
	// for the user in its own terminal (terminal updates and snapshots).
	remoteWait string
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
	saving                     bool // the save is in flight
	gen                        int  // which form this is, so a late save leaves a newer one alone
	// zcode is a ZCode sign-in in flight or just failed on this form, for
	// the GLM Coding gateway whose key ZCode mints (models_view).
	zcode   *zcodeLoginUI
	chatGPT *chatGPTLoginUI
}

// New returns a shell for a; call Load once a is started.
func New(a *app.App) *Shell {
	s := &Shell{App: a, windowHooks: windowHooks{Lang: "zh"}, views: map[string]*wsView{}, byRuntime: map[string]string{}, index: map[string][]tasks.Task{},
		taskPanelUI:       taskPanelUI{panelDetails: map[string]bool{}},
		contribState:      contribState{contribs: map[string]sidecar.Contribution{}},
		browserTabsState:  browserTabsState{browsers: map[string]*browserTab{}},
		previewViewsState: previewViewsState{previewViews: map[string]*mygo.WebView{}},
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
	s.loadCLI()
	s.post(s.loadShortcuts)
	if s.App != nil {
		s.App.Terminals = s
		s.loadIdlePreference()
		s.loadNotificationHistory()
		s.loadFeed()
		s.App.SetTaskAlertHandler(func(alert mesh.TaskAlert) {
			// Terminal prompts can originate inside View with s.mu already held.
			// Without a window queue, post would try to take the same lock inline.
			show := func() { s.showTaskAlert(alert) }
			if s.Post == nil {
				go s.post(show)
				return
			}
			s.post(show)
		})
	}
	if s.App != nil && s.App.Mesh != nil {
		s.App.Mesh.OnPeersChanged = s.refreshPeers
		s.App.Mesh.OnNotification = s.OnMeshNotification
		s.App.Mesh.OnPeerConnected = s.OnMeshPeerConnected
		s.App.Mesh.OnInboundClosed = func(deviceID string, conn uint64) {
			s.stopTerminalWatchersForConn(deviceID, conn)
			if s.App.Screen != nil {
				s.App.Screen.OnPeerDisconnected(deviceID, conn)
			}
		}
	}
	if s.App != nil && s.App.OnBots == nil {
		s.App.OnBots = s.refreshContacts
	}
	if s.App != nil && s.App.OnBotDraft == nil {
		s.App.OnBotDraft = s.onBotDraft
	}
	s.reload()
	s.post(func() { s.armDeviceWatch(watchFirst) })
	s.loadSpace()
	s.restoreTerminals()
	s.startStatusHooks()
	s.refreshPeers()
	s.refreshContacts()
	s.post(func() {
		s.refreshCloisterStateLocked()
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
			s.notice = tx("无法准备默认文件夹：") + describe(err)
		}
		s.openFirst()
	})
}

// openFirst shows Index's conversation when she is here and a model is set
// up for her, else 默认文件夹 (else the first workspace), or the model
// settings when there is none and none is being prepared. It keeps a page
// the user has gone to.
func (s *Shell) openFirst() {
	index := s.indexPage()
	if s.page != "" && s.page != pageWS && s.page != index {
		return
	}
	if index != "" && len(s.creds) > 0 && !s.isRemote() {
		// The workspace a new task goes to is known all the same, as soon as
		// there is one.
		if s.page != index {
			if plugin := s.assistantPlugin(); plugin != "" {
				s.beginIndexVisit(plugin)
			}
			s.page = index
		}
		if s.curWS == "" {
			switch {
			case s.scratchID != "":
				s.curWS = s.scratchID
			case len(s.workspaces) > 0:
				s.curWS = s.workspaces[0].ID
			}
		}
		return
	}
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
		s.notice = tx("Alcove 没有正常启动：") + s.startErr
	})
}

func (s *Shell) reload() {
	s.reloadAt(s.settingsSaved.Load())
}

func (s *Shell) reloadAt(generation uint64) {
	notifVer := s.notifications.saveVersion.Load()
	notifSaved := s.notifications.savedVersion.Load()
	s.loadExtensionChoices()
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
	s.postLocalWindow(func() {
		s.notifOff.Store(!st.NotificationsOn())
		if s.ApplyPresence != nil && generation == s.settingsSaved.Load() {
			s.ApplyPresence(st.Interface.Presence())
		}
		// Voice input is this computer's, whichever device the window shows.
		if generation == s.settingsSaved.Load() {
			s.voiceLoaded(st.Voice)
		}
		if s.isRemote() {
			return // nothing was put aside for this device to update
		}
		ver, saved := s.notifications.saveVersion.Load(), s.notifications.savedVersion.Load()
		if ver != notifVer || saved != notifSaved || ver != saved {
			// A notification change landed (or is still being written) while
			// the settings file was read: keep the newer in-memory prefs.
			st.Notifications = *s.localNotifications()
		}
		s.workspaces, s.creds = s.shownWorkspaces(wss), creds
		if generation == s.settingsSaved.Load() {
			s.settings = st
		}
		s.preloadOrgModels()
		s.availRuntimes, s.soul = avail, soul
		s.search.problem, s.search.kept, s.search.switching = searchProblem, searchKeys, false
		s.ext.listed = s.ext.listed || err1 == nil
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
			s.notice = tx(err.Error())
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
					if tk.meta.Permission != stored.Permission {
						tk.work = workOptions{}
						tk.endWork("")
					}
					tk.meta.Permission, tk.confirmFull = stored.Permission, false
				}
			}
		})
	})
}

// OnEvent is App.OnEvent: it folds the event into the workspace whose
// runtime sent it.
func (s *Shell) OnEvent(runtimeID string, e alrt.Event) {
	if bot, dir := s.App.BotBrain(runtimeID); bot != "" {
		s.onBotEvent(bot, dir, runtimeID, e)
		return
	}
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
						tk.lastProgress = s.nowT()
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
			s.apply(v, t, runtimeID, e)
		})
	})
}

// OnExit settles the old incarnation before any continuation.
func (s *Shell) OnExit(k alrt.Key, runtimeID string, err error) {
	s.post(func() {
		s.botBrainExited(runtimeID, err)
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
		var why string
		if err != nil {
			why = err.Error()
		}
		s.lostTurn(v, t, runtimeID, err)
		if t.runtimeExited(why) {
			s.saveTranscript(v, t)
		}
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
	// A phone can create a project and start a task before the window has
	// reloaded its list. Adopt the stored workspace on the first event so
	// the transcript and approvals have a view from the very first turn.
	if s.views[ws] == nil && s.find(ws) == nil && !s.hiddenWS[ws] && s.App != nil && s.App.Workspaces != nil {
		if w, err := s.App.Workspaces.Find(ws); err == nil {
			s.workspaces = append(s.workspaces, *w)
		}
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
		s.restoreComposer(id, "", &v.draft, nil, &v.savedDraft)
		s.addIndexed(v)
	}
	return v
}

// wsName is a workspace's name as the window says it: the one holding the
// tasks outside a project is 默认文件夹, whatever its record is called.
func (s *Shell) wsName(w workspace.Workspace) string {
	if w.ID != "" && w.ID == s.scratchID {
		return tx(scratchName)
	}
	return w.Name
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
				s.requireConsent(v.tasks[req.SessionID])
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
				s.requireConsent(v.tasks[req.SessionID])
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
	if plugin == cloisterPluginName {
		s.refreshCloisterStateLocked()
	}
}

func (s *Shell) updateLocked(plugin, id string, data json.RawMessage) {
	if c, ok := s.contribs[plugin+"#"+id]; ok {
		c.Raw = data
		s.contribs[plugin+"#"+id] = c
		if plugin == marketPlugin && id == "market" && s.pluginCheck.running() {
			var page settingsPage
			if json.Unmarshal(data, &page) != nil || len(page.Sections) == 0 {
				s.pluginCheck.finish(tx("插件市场返回了无效数据，请重试"))
			} else if !marketReading(page) {
				s.pluginCheck.finish("")
			}
		}
	}
	if plugin == cloisterPluginName {
		s.refreshCloisterStateLocked()
	}
}

func (s *Shell) unregisterLocked(plugin, id string) {
	if plugin == marketPlugin && id == "market" {
		s.pluginCheck.finish("")
		s.pluginCheck = nil
	}
	delete(s.contribs, plugin+"#"+id)
	// A new version registers its pages afresh, in its own order.
	delete(s.contribSeq, plugin+"#"+id)
	if plugin == cloisterPluginName {
		s.refreshCloisterStateLocked()
	}
}

// createWorkspace asks for a folder and adds it.
func (s *Shell) createWorkspace() {
	s.addWorkspaceFolder(true)
}

// The sidebar management button only registers the folder. Other entry
// points can open it immediately as before.
func (s *Shell) addWorkspaceFolder(open bool) {
	if s.isRemote() && (!s.showsHost() || s.PickFolder == nil) {
		s.remote.newWSFocus = open
		s.remote.newWSOpen = true
		s.remote.newWSErr = ""
		return
	}
	if s.PickFolder == nil {
		s.notice = tx("当前环境不支持选择文件夹")
		return
	}
	pick, device, rc := s.PickFolder, s.remote.activeID, s.remote.activeClient
	go func() {
		dir, err := pick()
		if err != nil {
			s.post(func() { s.notice = tx("无法选择文件夹：") + describe(err) })
			return
		}
		if dir == "" {
			return
		}
		if device != "" {
			s.post(func() {
				if s.remote.activeID == device && rc != nil && s.remote.activeClient == rc {
					s.remoteCreateWorkspace("", dir, open)
				} else {
					s.notice = tx("设备连接已改变，请重新选择")
				}
			})
			return
		}
		w, err := s.App.CreateWorkspace(context.Background(), "", dir)
		if err == nil {
			s.reload()
		}
		s.post(func() {
			if err != nil {
				s.notice = tx("无法添加项目：") + describe(err)
				return
			}
			s.notice = ""
			if s.isRemote() {
				return
			}
			if open {
				s.openPersonalWorkspace(w.ID)
			} else {
				s.addedFolder = w.Name
				time.AfterFunc(3*time.Second, func() {
					s.post(func() {
						if s.addedFolder == w.Name {
							s.addedFolder = ""
						}
					})
				})
			}
		})
	}()
}

func (s *Shell) openPersonalWorkspace(id string) {
	w := s.find(id)
	if w == nil || w.OwnerName() != workspace.Personal {
		return
	}
	if s.scope != scopeAll {
		s.scope = scopePersonal
	}
	s.newTask(id)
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
				s.notice = tx("无法更换默认文件夹：") + describe(err)
			}
		})
	}()
}

// removeWorkspaceUndoable takes a workspace off the sidebar at once, with
// 撤销 for a few seconds before it is removed from Alcove for good (its
// task records go, its folder stays): the design system's undo in place
// of asking first.
func (s *Shell) removeWorkspaceUndoable(v *wsView) {
	if s.unsavedHoldWorkspace(v) {
		return
	}
	if !s.isRemote() {
		for _, t := range v.tasks {
			if t.copyCancel != nil {
				s.notice = tx("正在创建独立副本，请先停止任务再移除项目")
				return
			}
		}
	}
	if !s.reviewWorkspaceRemoval(v) {
		s.removeReviewedWorkspace(v, nil)
	}
}

func (s *Shell) removeReviewedWorkspace(v *wsView, reviewed []app.SpaceRow) {
	if s.unsavedHoldWorkspace(v) {
		return // a cell's output came in during the review
	}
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
	for _, tk := range v.tasks {
		tk.endWork("")
	}
	v.cancelIdleCompacts()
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
	s.offerUndo(tx("已移除项目「")+clipRunes(name, 30)+"」", restore, func() {
		delete(s.hiddenWS, id)
		// Only on the device it was removed from: removeWorkspace acts on
		// whichever device the window shows when it runs.
		if s.isRemote() != remote || remote && s.remote.activeClient != rc {
			s.notice = tx("已切换设备，项目「") + clipRunes(name, 30) + tx("」没有移除。")
			return
		}
		if s.ext.removing == nil {
			s.ext.removing = map[string]bool{}
		}
		s.ext.removing[id] = true
		s.removeWorkspace(id, reviewed, func() {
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
func (s *Shell) removeWorkspace(id string, reviewed []app.SpaceRow, failed func()) {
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
					s.notice = tx("无法移除远程项目：") + describe(err)
					failed()
					return
				}
				s.disposeDesk(id)
				if tab := s.detachMainWeb(id); tab != nil {
					go tab.destroy()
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
		ctx := context.Background()
		err := s.withCopyTrust(ctx, func() error { return s.App.RemoveWorkspaceReviewed(ctx, id, reviewed) })
		s.reload()
		if err == nil {
			// After reload: a plugin can no longer make a new page for it.
			s.closeBrowser(id)
			s.closeFilePreview(id)
		}
		s.post(func() {
			if err != nil {
				s.notice = tx("无法移除项目：") + describe(err)
				return
			}
			s.withLocalState(func() {
				s.hangUpWorkspace(s.views[id])
				s.disposeDesk(id) // before the view goes, it finds the pages and windows there
				delete(s.views, id)
				delete(s.index, id)
				s.settings.SetProject(id, app.ProjectOptions{})
				s.detachSpaceChildren(tasks.Ref{Workspace: id})
				s.workspaces = slices.DeleteFunc(s.workspaces, func(w workspace.Workspace) bool { return w.ID == id })
			})
			if !s.isRemote() && s.page == pageWS+id {
				s.page = ""
				s.openFirst()
			}
		})
	}()
}

func (s *Shell) saveCredential(auth *credentials.ChatGPTAuth) {
	s.saveCredentialAuth(auth, nil)
}

func (s *Shell) saveZCodeCredential(zcode *credentials.ZCodeAuth) {
	s.saveCredentialAuth(nil, zcode)
}

func (s *Shell) saveCredentialAuth(auth *credentials.ChatGPTAuth, zcode *credentials.ZCodeAuth) {
	f := s.form
	if (auth != nil || zcode != nil) && s.isRemote() {
		s.dropForm()
		return
	}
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
				same := s.form.gen == f.gen
				if err != nil {
					if same {
						s.form.saving = false
						s.form.err = describe(err)
					} else {
						s.notice = tx("无法连接远程服务：") + describe(err)
					}
					return
				}
				if same {
					s.dropForm()
				}
				s.litAddedLabel(f.label)
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		var c *credentials.Credential
		var err error
		p, _ := providerNamed(f.provider)
		if auth != nil {
			c, err = s.App.Creds.AddChatGPT(f.label, *auth)
		} else if zcode != nil {
			c, err = s.App.Creds.AddZCode(f.label, *zcode)
		} else if p.ID == credentials.Custom {
			c, err = s.App.Creds.AddCustom(f.label, strings.TrimSpace(f.baseURL), protocolNamed(f.protocol), f.key, f.model)
		} else {
			c, err = s.App.Creds.Add(f.label, p.ID, f.baseURL, f.key, f.model)
		}
		if err == nil {
			// Read and write under the settings save lock; only set a
			// default when none was configured yet.
			s.settingsSave.Lock()
			st, e := s.App.Settings()
			if e == nil && st.DefaultCredential == "" {
				st.DefaultCredential = c.ID
				err = s.App.SaveSettings(st)
			}
			s.settingsSave.Unlock()
		}
		s.reload()
		s.post(func() {
			same := s.form.gen == f.gen
			if err != nil {
				if same {
					s.form.saving = false
					s.form.err = describe(err)
				} else {
					s.notice = tx("无法连接服务：") + describe(err)
				}
				return
			}
			if same {
				s.dropForm()
			}
			s.litAddedCred(c.ID)
			// A listed service's models come next, from its own list. A
			// custom endpoint has one model and no list to fetch.
			// Not over a picker the user opened meanwhile.
			if len(s.picks) == 0 && (p.ID == credentials.ChatGPT || (p.ID != credentials.Custom && credentials.CanList(*c))) {
				s.openPick(*c)
			}
		})
	}()
}

// litAddedCred marks the service just connected so its card is lit for a
// moment, then clears the mark. The list order is by creation, so clearing
// the mark does not move the card.
func (s *Shell) litAddedCred(id string) {
	s.prefs.addedCred = id
	// What was to add is added, and a search would hide it.
	s.setSectionOpen("model:add", false)
	s.prefs.serviceQuery = ""
	time.AfterFunc(2500*time.Millisecond, func() {
		s.post(func() {
			if s.prefs.addedCred == id {
				s.prefs.addedCred = ""
			}
		})
	})
}

// litAddedLabel is litAddedCred for a service a remote device adds, whose id
// is known only once its snapshot arrives.
func (s *Shell) litAddedLabel(label string) {
	s.prefs.addedLabel = label
	time.AfterFunc(4*time.Second, func() {
		s.post(func() {
			if s.prefs.addedLabel == label {
				s.prefs.addedLabel = ""
			}
		})
	})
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
					s.notice = tx("无法删除远程凭据：") + describe(err)
					return
				}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		err := s.App.Creds.Remove(id)
		if err == nil {
			err = s.editLocalSettings(func(st *app.Settings) {
				if st.DefaultCredential == id {
					st.DefaultCredential = ""
				}
				if st.WebSearch.Credential == id {
					// Its searching model goes with it, back to dsh's own.
					delete(st.WebSearchEarlier, st.WebSearch.Key())
					st.WebSearch = app.WebSearch{}
				}
			})
		}
		s.reload()
		if err != nil {
			s.post(func() { s.notice = tx("无法删除凭据：") + describe(err) })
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
					s.notice = tx("无法保存远程设置：") + describe(err)
					return
				}
				s.settings = st
				s.refreshActiveRemote()
			})
		}()
		return
	}
	st.Voice = s.voice.cfg
	// Counted with the other saves: quitting (and a test's cleanup) waits
	// for the write instead of racing it.
	s.saves.pending.Add(1)
	n := s.settingsSaved.Add(1)
	go func() {
		defer s.saves.pending.Done()
		s.settingsSave.Lock()
		defer s.settingsSave.Unlock()
		if n != s.settingsSaved.Load() {
			return
		}
		// Notification preferences have their own save path; keep whatever
		// they hold on disk now so this snapshot cannot write an older one.
		if cur, err := s.App.Settings(); err == nil {
			st.Notifications = cur.Notifications
			st.Browser = cur.Browser
		}
		err := s.App.SaveSettings(st)
		if n == s.settingsSaved.Load() {
			s.reloadAt(n)
		}
		if err != nil {
			s.post(func() { s.notice = tx("无法保存设置：") + describe(err) })
		}
	}()
}

// modelPick is a credential's model picker on the settings page: the
// service's models, fetched when it opens, and the ones ticked.
type modelPick struct {
	fetching bool
	remote   []string
	err      string   // the service could not list its models
	saveErr  string   // the picked models could not be saved
	edited   bool     // preserve changes while the list is loading
	picked   []string // in the order ticked
	// first are the models listed before the service's own: those enabled
	// when the picker opened and those typed in. A tick moves no row.
	first []string
	// context and efforts are the credential's Context and Efforts as edited
	// here; they are stored with the ticks.
	context map[string]int
	efforts map[string][]string
	filter  string
	saving  bool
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
	m.edited = true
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
	// One at a time: the picker is a dialog.
	enabled := credentials.EnabledModels(cr)
	s.picks = map[string]*modelPick{cr.ID: {
		picked: slices.Clone(enabled), first: slices.Clone(enabled),
		context: maps.Clone(cr.Context), efforts: maps.Clone(cr.Efforts),
	}}
	if cr.Provider == credentials.ChatGPT {
		m := s.picks[cr.ID]
		m.remote = cr.ReportedModels
		if len(m.remote) == 0 {
			m.remote = s.App.Catalog.ModelIDs(cr.Provider)
		}
	}
	s.fetchModels(cr)
}

// fetchModels asks cr's service for its models in the background (on
// start, and when its picker opens): the open picker lists them, and the
// windows the list states (ReportedContext) are kept on the credential for
// the model rows and the next runtime. One request per credential at a
// time; a picker opened meanwhile takes the answer of the one out.
func (s *Shell) fetchModels(cr credentials.Credential) {
	// Only query custom endpoints and subscription accounts on demand.
	if (cr.Provider == credentials.Custom || cr.Provider == credentials.ChatGPT) && s.picks[cr.ID] == nil {
		return
	}
	if cr.Provider == credentials.ChatGPT {
		if s.isRemote() {
			return
		}
	} else if !credentials.CanList(cr) {
		return
	}
	if m := s.picks[cr.ID]; m != nil {
		m.err = ""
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
		var list []string
		var err error
		if cr.Provider == credentials.ChatGPT {
			list, err = s.App.ChatGPTModels(context.Background(), cr.ID)
		} else {
			list, err = s.App.Creds.RemoteModels(context.Background(), cr.ID)
		}
		var saved credentials.Credential
		if err == nil {
			saved, err = s.App.Creds.Get(cr.ID)
		}
		s.post(func() {
			delete(s.modelLists, cr.ID)
			if err == nil {
				for i := range s.creds {
					if s.creds[i].ID == cr.ID {
						s.creds[i].ReportedModels = saved.ReportedModels
						s.creds[i].ReportedTotal = saved.ReportedTotal
						s.creds[i].ReportedContext = saved.ReportedContext
						s.creds[i].ReportedMaxContext = saved.ReportedMaxContext
						s.creds[i].ReportedEfforts = saved.ReportedEfforts
					}
				}
			}
			if m := s.picks[cr.ID]; m != nil {
				m.fetching = false
				if err != nil {
					m.err = describe(err)
				} else {
					m.remote = list
					if cr.Provider == credentials.ChatGPT && !m.edited && !m.saving {
						m.picked = slices.Clone(credentials.EnabledModels(saved))
						m.first = slices.Clone(m.picked)
					}
				}
			}
		})
	}()
}

// savePick stores the ticked models of credential cr and how each was
// tuned; when the model it
// runs is no longer among them, it runs the first ticked one.
func (s *Shell) savePick(cr credentials.Credential, m *modelPick) {
	picked := slices.Clone(m.picked)
	context, efforts := maps.Clone(m.context), maps.Clone(m.efforts)
	m.saving, m.err, m.saveErr = true, "", ""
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
		if err == nil {
			err = s.saveTuning(cr, context, efforts)
		}
		s.reload()
		s.post(func() {
			m.saving = false
			if err != nil {
				m.saveErr = describe(err)
				return
			}
			if s.picks[cr.ID] == m {
				delete(s.picks, cr.ID)
			}
		})
	}()
}

// saveTuning stores what of a credential's context caps and efforts was
// changed from cr's.
func (s *Shell) saveTuning(cr credentials.Credential, context map[string]int, efforts map[string][]string) error {
	models := map[string]bool{}
	for _, keys := range []iter.Seq[string]{maps.Keys(cr.Context), maps.Keys(context), maps.Keys(cr.Efforts), maps.Keys(efforts)} {
		for model := range keys {
			models[model] = true
		}
	}
	for model := range models {
		if n := context[model]; n != cr.Context[model] {
			if err := s.App.Creds.SetContext(cr.ID, model, n); err != nil {
				return err
			}
		}
		was, had := cr.Efforts[model]
		now, has := efforts[model]
		if had != has || !slices.Equal(was, now) {
			if err := s.App.Creds.SetEfforts(cr.ID, model, now, !has); err != nil {
				return err
			}
		}
	}
	return nil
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
				s.post(func() { s.notice = tx("无法切换远程模型：") + describe(err) })
				return
			}
			s.refreshActiveRemote()
		}()
		return
	}
	go func() {
		err := s.editLocalSettings(func(st *app.Settings) {
			if st.DefaultCredential != id {
				st.DefaultCredential = id
			}
		})
		if err == nil {
			err = s.App.Creds.SetModel(id, model)
		}
		s.reload()
		if err != nil {
			s.post(func() { s.notice = tx("无法切换模型：") + describe(err) })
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

// runChoice is the service and the model tasks run with here: the default
// service and the model chosen on it, both empty when there is none. The
// settings page's check and the model panel's read this one place, so
// the two never name different models.
func (s *Shell) runChoice() (id, model string) {
	def := s.defaultCred()
	if def == nil {
		return "", ""
	}
	return def.ID, credentials.ModelOf(*def)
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
	var launch *alrt.LaunchError
	if errors.As(err, &launch) {
		hint, cause := tx(launch.Hint), ""
		if launch.Cause != nil {
			cause = tx(launch.Cause.Error())
		}
		return fmt.Sprintf(tx("%s（%s）"), hint, cause)
	}
	switch {
	case errors.Is(err, workspace.ErrTaken):
		return tx("这个文件夹已经是项目了")
	case errors.Is(err, workspace.ErrInData):
		return tx("不能用 Alcove 数据目录里的文件夹")
	case errors.Is(err, workspace.ErrNotDir):
		return tx("请选择一个文件夹")
	case errors.Is(err, alrt.ErrLocalDisabled):
		return tx("本地执行已被策略关闭")
	case errors.Is(err, fs.ErrNotExist):
		return tx("它已被移动或删除")
	case errors.Is(err, fs.ErrPermission):
		return tx("Alcove 没有访问权限，可以在系统设置的「隐私与安全性」里授权")
	}
	if text := tx(err.Error()); text != err.Error() {
		return text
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
				s.diagStatus = tx("导出失败：") + describe(err)
				return
			}
			s.diagStatus = tx("已导出到 ") + path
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

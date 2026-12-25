// Package app wires Alcove's parts together: data directory, identity,
// credentials, workspaces, profiles, runtimes, the bridge, plugins and their
// sidecars. The UI drives Alcove only through App.
package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/awake"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/cliusage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/identity"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/layers"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/paths"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	coretheme "github.com/yiyiSmallti/precinct-alcove/internal/core/theme"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/vault"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/netproxy"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/screen"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/speech"
)

// Config is what the entry point knows before anything is loaded.
type Config struct {
	// ReadSystemProxy permits platform-reader injection without changing OS settings.
	ReadSystemProxy netproxy.Reader
	DataDir         string // <数据目录>
	AlcoveVersion   string
	Node            string
	RuntimeModules  string              // Alcove-owned node_modules containing pi-ai
	IndexBin        string              // bundled Index runtime entry script (index/bin.js)
	TrustedKeys     []ed25519.PublicKey // first entry is the built-in first-party key
	AllowUnsigned   bool
	Secrets         credentials.SecretStore // nil: the system credential store
	// SandboxInit is the Linux bot sandbox's init executable; "" finds it
	// next to Alcove (sandbox.Config.InitExe).
	SandboxInit string
	Answerer    alrt.Answerer // approval cards and question forms
	SidecarUI   sidecar.UISink
	// Browser is the window's browser (browser capability); nil: none.
	Browser sidecar.Browser
	Inbox   func(plugin string, item json.RawMessage) error
	// InboxSent is called after a message from another device was handed to
	// the assistant plugin, so the desktop window's conversation shows it.
	InboxSent func(plugin, id, text string, ts time.Time, files []sidecar.InboxFile)
	// ScratchDir is the default folder of tasks outside a project, whose
	// workspace Alcove adds when it is missing (the window lists its tasks
	// as 最近会话); "" adds none.
	ScratchDir string
	// ConfirmInstall shows a package a plugin market (plugin_install cap)
	// asks to install or update and reports whether the user agreed; nil
	// declines every such request.
	ConfirmInstall func(ctx context.Context, plugin string, plan *host.Plan) bool
	// ConfirmTask asks the user whether a plugin may run a task in one of
	// their own workspaces (task.start) and returns the workspace they
	// picked; false when they declined or ctx ended. nil declines all.
	ConfirmTask  func(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool)
	ConfirmVault vault.Confirm // local desktop only, nil disables the tool
	// PluginsChanged is called after plugins were installed or updated
	// without the plugin page's own buttons (a market, a preinstall).
	PluginsChanged func()
	// SoulChanged is called after a plugin rewrote SOUL.md (personal.setSoul,
	// personal.appendSoulHabit).
	SoulChanged func()
	// RuntimesChanged is called when a runtime_provider plugin registers or
	// unregisters a runtime.
	RuntimesChanged func()
	// TaskChanged is called after another device changed a task's record
	// (its permission mode, from the phone), so the window shows it.
	TaskChanged func(wsID, taskID string)
	// Preinstall are signed packages shipped with Alcove (the market): each
	// is installed on the first start that finds it, and updated when the
	// shipped version is newer. One the user uninstalled stays uninstalled.
	Preinstall []string
	// RuntimeIdle is how long a runtime may sit idle before it exits; zero
	// keeps the runtime's own default (alrt.DefaultIdleTimeout).
	RuntimeIdle time.Duration
	// Pane is the window's pane and file opener, for what plugins ask
	// through the bridge's alcoveHost service (preview.go); nil refuses
	// them.
	Pane Pane
	// PreviewWait is how long after a runtime became ready a click on a
	// previewed file waits for the plugin's page; zero is
	// DefaultPreviewWait.
	PreviewWait time.Duration
	// TaskGrants bounds the task grants kept; zero is maxTaskGrants.
	TaskGrants int
	// TaskEditTimeout is how long the panel waits for the next upsert
	// after an accepted edit; zero is DefaultTaskEditTimeout.
	TaskEditTimeout time.Duration
	// LayerFS is the layerfs command for session layers (ADR 0015); its
	// daemon is layerfs-daemon beside it. "" or a missing file: no session
	// layers, folders that are not git repositories run as before.
	LayerFS string
	// LayerLimits bounds the folders that get session layers; zero is
	// layers.DefaultLimits.
	LayerLimits layers.Limits
	// LayerCheckpoint is how often a running turn's session layer is
	// committed (ADR 0015 决定 4); zero uses ALCOVE_LAYER_CHECKPOINT or
	// DefaultLayerCheckpoint (3 minutes).
	LayerCheckpoint time.Duration
	// MeshListenAddr overrides the multi-device E2EE direct TCP listen address
	// (default ":0" when empty). Set "-" to disable the direct listener.
	MeshListenAddr string
	// BotRetry is how often what waits for a bot's home or brain is
	// retried; zero is DefaultBotRetry.
	BotRetry time.Duration
	// HostPressure reads the process table and whether memory is low, which
	// pause task starts; nil reads this host's.
	HostPressure func() (children map[int][]int, low bool)
	// Clock is the time the board's schedule triggers go by; nil is the
	// wall clock.
	Clock func() time.Time
	// Notify shows a system notification (a bot started working on this
	// device for another one); nil shows none.
	Notify func(title, body string)
	// CanNotify reports whether Notify reaches the system; nil: it does.
	CanNotify func() bool
	// HandStopWait is how long an executor of a card gets to stop before
	// its process is ended; zero is DefaultHandStopWait.
	HandStopWait time.Duration
	// PromptAckWait is how long a runtime gets to accept a prompt (answer
	// session/prompt) before the start is given up; zero is
	// DefaultPromptAckWait.
	PromptAckWait time.Duration
	// RemoteSandboxIdle is how long a sandbox opened for another device's
	// card may sit idle while that home is offline; zero is
	// DefaultRemoteSandboxIdle.
	RemoteSandboxIdle time.Duration
	// DetectLocalAgents enables automatic discovery of installed local CLI
	// agents on Start, registering them as bot contacts.
	DetectLocalAgents bool
	// LocalAgentDetector overrides agents.DetectInstalled when non-nil (for tests).
	LocalAgentDetector func(context.Context) []agents.Agent
	// TrialWait is how long a test-run case of 造 bot waits for the
	// trial bot's answer; TrialQuiet ends the wait once answers stop
	// coming. Zero is DefaultTrialWait, DefaultTrialQuiet.
	TrialWait  time.Duration
	TrialQuiet time.Duration
}

// Settings are Alcove's own preferences (settings.json).
type Settings struct {
	SidebarGTD         bool                         `json:"sidebarGTD,omitempty"`
	OrganizationModels map[string]OrganizationModel `json:"organizationModels,omitempty"`
	NetworkProxy       netproxy.Settings            `json:"networkProxy"`
	DefaultCredential  string                       `json:"defaultCredential,omitempty"`
	// ReasoningEffort is the legacy/global effort tasks run at (catalog.Efforts);
	// "" and one the model does not take leave the provider's default.
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// ModelEfforts remembers the chosen reasoning effort per credential/model
	// ("<credID>/<model>"), so switching between models with different effort
	// sets does not clobber each model's choice.
	ModelEfforts map[string]string `json:"modelEfforts,omitempty"`
	// Compaction is when a conversation nearing its window is compacted.
	Compaction Compaction `json:"compaction"`
	// UpdateSource is a mirror of the release files (an https directory);
	// "" is the feed built into the app.
	UpdateSource string `json:"updateSource,omitempty"`
	// ManualUpdates turns off downloading a new version as soon as it is
	// found; the user then downloads it from the 更新 settings.
	ManualUpdates bool `json:"manualUpdates,omitempty"`
	// KeepAwake keeps the computer from sleeping while tasks run (ADR
	// 0017 决定 6); off by default.
	KeepAwake bool `json:"keepAwake,omitempty"`
	// DefaultPermission is the tier new tasks get (ADR 0018); "" is
	// permission.Workspace.
	DefaultPermission string `json:"defaultPermission,omitempty"`
	// AcceptRemoteTasks lets other paired devices hand this one plugins'
	// tasks (ADR 0019 决定 3); off by default.
	AcceptRemoteTasks bool `json:"acceptRemoteTasks,omitempty"`
	// ScratchDir is the folder of tasks outside a project (最近会话); ""
	// is Config.ScratchDir.
	ScratchDir string `json:"scratchDir,omitempty"`
	// Appearance is how the window looks; zero is Alcove's default look.
	Appearance Appearance `json:"appearance"`
	// CustomThemes are the appearance themes the user imported.
	CustomThemes []coretheme.ThemeDef `json:"customThemes,omitempty"`
	// TaskView is how the 任务 page lists work: "board" or "list" ("和
	// it was left). It is the page's own switch, kept across starts.
	TaskView string `json:"taskView,omitempty"`
	// ToolModel is what plugins' engines run background work on; zero is
	// the model the runtime runs on.
	ToolModel ToolModel `json:"toolModel"`
	// DefaultRuntime, DailyTaskRuntime and ScheduledTaskRuntime select the
	// runtime kind for new conversations, daily-launched tasks and scheduled
	// tasks in personal workspaces. Scheduled tasks inherit the daily default, daily
	// tasks inherit the conversation default, and an unset default means Index.
	DefaultRuntime       string `json:"defaultRuntime,omitempty"`
	DailyTaskRuntime     string `json:"dailyTaskRuntime,omitempty"`
	ScheduledTaskRuntime string `json:"scheduledTaskRuntime,omitempty"`
	// WebSearch is where tasks' web_search searches; zero is dsh's own.
	WebSearch WebSearch `json:"webSearch"`
	// WebSearchEarlier is each choice's model or address as last set, by
	// WebSearch.Key, so switching back to a choice brings them back.
	WebSearchEarlier map[string]WebSearch `json:"webSearchEarlier,omitempty"`
	// Remote configures built-in multi-device E2EE and remote control.
	Remote RemoteSettings `json:"remote,omitempty"`
	// Bots is this device's part in bots' work (ADR 0012 design 4).
	Bots BotsSettings `json:"bots,omitzero"`
	// Orchestration limits agents that start agents (orchestration.go).
	Orchestration Orchestration `json:"orchestration,omitzero"`
	// Voice configures local whisper.cpp or OpenAI-compatible dictation; off by default.
	Voice speech.Settings `json:"voice,omitzero"`
	// Notifications configures desktop notifications, sounds and Dock badge.
	Notifications NotificationSettings `json:"notifications,omitzero"`
	// Editor holds preferences for the built-in file editor.
	Editor EditorSettings `json:"editor,omitzero"`
	// Files is the file tree and the editors open in.
	Files FilesSettings `json:"files,omitzero"`
	// UpdateChannel ("stable" or "prerelease"), UpdateMode ("auto", "notify", "off"),
	// and UpdateDelayDays control update feed and cadence.
	UpdateChannel   string `json:"updateChannel,omitempty"`
	UpdateMode      string `json:"updateMode,omitempty"`
	UpdateDelayDays int    `json:"updateDelayDays,omitempty"`
	// NotificationsEnabled controls desktop notifications; nil defaults to true.
	NotificationsEnabled *bool `json:"notificationsEnabled,omitempty"`
	// Onboarding and Tips hold first-run wizard, setup checklist, and contextual tips state.
	Onboarding OnboardingSettings `json:"onboarding,omitzero"`
	Tips       TipsSettings       `json:"tips,omitzero"`
	// Each is declared in its own settings_*.go.
	Chat      ChatOptions      `json:"chatOptions,omitzero"`
	Browser   BrowserOptions   `json:"browserOptions,omitzero"`
	Git       GitOptions       `json:"gitOptions,omitzero"`
	Interface InterfaceOptions `json:"interfaceOptions,omitzero"`
	Diff      DiffOptions      `json:"diffOptions,omitzero"`
	More      MoreOptions      `json:"moreOptions,omitzero"`
	// Projects are the projects' own choices by workspace id
	// (settings_project.go). nil is left out, an empty map is not: a device
	// that does not know the field must not clear it here.
	Projects map[string]ProjectOptions `json:"projects,omitzero"`
}

// BotsSettings is the device's switch "允许 bot 在这台设备上运行" and the
// labels the owner gave it.
type BotsSettings struct {
	ManualReview bool `json:"manualReview,omitempty"`
	// Allow is "on", "off" or "" (default: on for this device and
	// same-account desktops, off for devices only paired).
	Allow  string   `json:"allow,omitempty"`
	Labels []string `json:"labels,omitempty"`
	// Models are the models the owner picked for the bots whose home is
	// this device, by bot id; a bot without one runs on the default
	// credential and its model, as Index does.
	Models map[string]BotModel `json:"models,omitempty"`
	// Memory is how the bots' memory folders stand to each other:
	// BotMemoryShared lets bots read each other's memory; anything else
	// keeps each out of all but its own (the default).
	Memory string `json:"memory,omitempty"`
}

// BotMemoryShared is BotsSettings.Memory for 互通.
const BotMemoryShared = "shared"

// BotModel is a bot's own model: one of a credential's models.
type BotModel struct {
	Credential string `json:"credential"`
	// Model is one of the credential's models; "" is the one it is set to.
	Model string `json:"model,omitempty"`
}

// ToolModel is a fast, cheap model plugins' engines do background work
// with, such as the daily bot's tidying and learning (its tidy.run). It
// reaches a runtime a plugin runs on the personal credentials in
// ALCOVE_TOOL_MODEL, with its credential's key when that is another one.
type ToolModel struct {
	Credential string `json:"credential,omitempty"`
	// Model is one of the credential's models; "" is the one it is set to.
	Model string `json:"model,omitempty"`
}

// ToolConflict is whether tool cannot be the tool credential of a runtime
// on main: one runtime takes one key per service (its environment
// variable), so another credential of main's service has no place.
func ToolConflict(main, tool credentials.Credential) bool {
	return tool.ID != main.ID && tool.Provider == main.Provider
}

// Compaction tunes dsh's compaction-basic for every task.
type Compaction struct {
	// Off stops automatic compaction; a full window then fails the turn.
	Off bool `json:"off,omitempty"`
	// Threshold is how full the context gets before it is compacted, in
	// percent of the window (or of the model's cap); 0 is DefaultThreshold.
	Threshold int `json:"threshold,omitempty"`
}

// DefaultThreshold is compaction-basic's own thresholdRatio, in percent.
const DefaultThreshold = 80

// Appearance is the look the user chose in settings.
type Appearance struct {
	// Mode is "light" or "dark"; "" follows the system.
	Mode string `json:"mode,omitempty"`
	// Accent is the institution's color, a #rrggbb that primary buttons,
	// running tasks and links take, made fit for light and dark paper; ""
	// (and a preset name older versions kept) is 石青.
	Accent string `json:"accent,omitempty"`
	// CodeFont is the font family of code, commands and the terminal; ""
	// is the system's monospace.
	CodeFont string `json:"codeFont,omitempty"`
	// Zoom scales the whole window; 0 is 1.
	Zoom float32 `json:"zoom,omitempty"`
	// EffortStyle is how the run panel draws the thinking effort: ""
	// (简洁, a plain slider with a solid knob), "orbit" (环绕, a knob of
	// particles circling a core), "stream" (流光,
	// particles flowing along the track into the knob) or "embers" (火星,
	// the efforts as labeled segments, embers rising from the chosen one).
	EffortStyle string `json:"effortStyle,omitempty"`
	// LightTheme and DarkTheme are ids from the built-in theme library or
	// Settings.CustomThemes; "" is 石青.
	LightTheme string `json:"lightTheme,omitempty"`
	DarkTheme  string `json:"darkTheme,omitempty"`
	// EditorLightTheme and EditorDarkTheme choose the editor and diff
	// highlight theme in each mode; "" follows the interface theme.
	EditorLightTheme string `json:"editorLightTheme,omitempty"`
	EditorDarkTheme  string `json:"editorDarkTheme,omitempty"`
	// UIFont is the interface font; "" is the system's. ChatFont is the
	// conversation font; "" uses the interface font. EditorFont is the
	// file editor's font; "" uses CodeFont.
	UIFont     string `json:"uiFont,omitempty"`
	ChatFont   string `json:"chatFont,omitempty"`
	EditorFont string `json:"editorFont,omitempty"`
	// ChatFontSize is conversation text size in DIPs; 0 is 13.
	ChatFontSize int `json:"chatFontSize,omitempty"`
	// ChatLineHeight is conversation line height; 0 is 1.5.
	ChatLineHeight float32 `json:"chatLineHeight,omitempty"`
	// Density is "", "compact" or "roomy".
	Density string `json:"density,omitempty"`
	// WindowMaterial is "" (the platform's material) or "off".
	WindowMaterial string `json:"windowMaterial,omitempty"`
	// ReduceMotion keeps the window's own motion still.
	ReduceMotion bool `json:"reduceMotion,omitempty"`
}

// App is one running Alcove.
//
// Only what every part of Alcove shares lives in this body. A feature keeps
// its state in a struct declared in its own file and embedded or named here
// on one line, so parallel changes to features touch their own files, not
// these lines.
type App struct {
	CLI        *cliusage.Store
	Power      awake.Keeper
	spaceUse   checkoutUse
	computer   computerAccess
	loginEnv   loginEnv
	ChatLinks  externalChats
	SkillLinks http.RoundTripper // reads share links in tests; nil is the guarded network
	Vault      *vault.Store
	alerts     taskAlerts
	sent       sentOnce
	// roomsSent remembers the group messages phones sent, so one sent
	// again after a cut connection goes in once (remote.room.send).
	roomsSent    roomSent
	deviceRelays sync.Map // channel -> context.CancelFunc
	Layout       paths.Layout
	Identity     *identity.Identity
	Creds        *credentials.Store
	Workspaces   *workspace.Store
	Tasks        *tasks.Store
	// Personal is the personal context (paths.Layout.PersonalHome).
	Personal *personal.Store
	Plugins  *host.Host
	Bridge   *alrt.Bridge
	Runtimes *alrt.Manager
	Sidecars *sidecar.Manager
	// Catalog is what the bundled runtime knows of each model.
	Catalog *catalog.Catalog
	// Mesh is Alcove's core multi-device E2EE and remote-control manager.
	Mesh *mesh.Manager
	// Layers are the session layers of folders that are not git
	// repositories (ADR 0015).
	Layers *layers.Manager
	// Sandboxes opens bot sandboxes on this device (ADR 0012 §5).
	Sandboxes *sandbox.Manager
	// Terminals bridges live terminal sessions (owned by the UI shell) with
	// remote-control RPCs and snapshots (ADR 0014 phase 3).
	Terminals TerminalHost
	// Screen manages on-demand direct-only Remote Desktop capture and input.
	Screen *screen.Manager
	speech speechHost

	// StopResident ends this process: set by a host without a window, which
	// a window may ask to end (StopHost). Set it before ServeWindows.
	StopResident func()
	// OnRuntimeExit is called after a runtime exits (the UI's hook); set it
	// before Start.
	OnRuntimeExit func(k alrt.Key, runtimeID string, err error)
	// OnBackgroundNote says why these tasks that went on in the background
	// are not back yet, or were ended; "" once they are. Set it before
	// Start.
	OnBackgroundNote func(wsID string, tasks []string, note string)
	background       backgroundTasks
	// OnEvent receives every runtime notification (the UI's hook); set it
	// before Start.
	OnEvent func(runtimeID string, e alrt.Event)
	// Only a headless host folds events here while windows are disconnected.
	hostHistory *hostHistory
	// OnSidecarState receives every sidecar state change (the UI's hook).
	OnSidecarState func(name string, st sidecar.Status)
	// OnPanelTasks is called after the panel's tasks changed (the UI's
	// redraw hook); set it before Start.
	OnPanelTasks func()
	// TrashItem moves a file or folder to the system's trash, for another
	// device that deletes one here (remote_tree.go); nil uses moveToTrash.
	TrashItem func(path string) error
	trees     treeState

	cfg    Config
	mu     sync.Mutex
	cancel context.CancelFunc
	// botsDone closes once the bots' pump (runBots) has ended.
	botsDone chan struct{}
	// Workspace lifecycle (opened/closed), by runtime id: each started
	// workspace runtime gets one opened and one closed, in that order.
	lifeMu sync.Mutex
	life   map[string]*lifecycle
	// ownMu serializes workspace.attach and workspace.detach, so an owner
	// check and the change it allows cannot interleave with another.
	ownMu   sync.Mutex
	wsEpoch map[string]uint64
	// modeLocks holds a *sync.Mutex per task (taskModeLock).
	modeLocks           sync.Map
	proxyNotice         sync.Once
	proxyReadNotice     sync.Once
	pluginVersionsMu    sync.RWMutex // launch preparation must finish before version reclamation
	botMemoryMu         sync.RWMutex
	autoInstallRuntimes map[string]bool
	autoInstallCall     func(ctx context.Context, plugin, pageID, action string, payload json.RawMessage) error

	// Features' state, each declared in its own file.
	layerHooks
	exportState
	grantState
	archiveApprovals sync.Map // checkout path -> one-use archiveApproval
	remotePlanState
	memberClaimState
	botStores
	task41State
	activityState
	issuesState

	// claims are runtimes of plugins' own profiles other plugins hold.
	claims claims
	// pluginChan is alcove-plugin/1, the host channel of plugins' MCP servers.
	pluginChan pluginChannel
	// mcpProbes are the last tests of the MCP servers (mcp.go).
	mcpProbes mcpProbes
	held      holds
	restoring restoreDirs
	// sessions are plugin sessions (session.prompt), by workspace and id.
	sessions pluginSessions
	// sends are what plugins sent into tasks, until their message comes
	// back from the runtime (plugin_sends.go).
	sends    pluginSends
	dispatch dispatchState
	mail     mailState // mail.go
	// delivery is the coding tasks' commit/publish service (codedelivery.go).
	delivery *codeDelivery
	inbox    inboxFiles
	// assistant is Index's assistant conversation mirrored for other devices.
	assistant assistantInbox
	// preview is what plugins registered with the window (preview.go).
	preview previewState
	// panel is the task_source plugins' pushed tasks (paneltasks.go).
	panel panelState
	// queues serialize worktree tasks that share a slot (taskqueue.go).
	queues taskQueues
	// waits holds prompts whose runtime must restart first (runtimewait.go).
	waits runtimeWaits
	// remote bridges local approvals/questions with connected remote controllers.
	remote *remoteBroker
	bots   botsState
	maker  makerState
	// desktop owns transient controller state, never persisted in settings.
	desktop desktopService
	// live is the running tasks' conversations, for other devices.
	live liveTasks
	// handIdle is the coding cards' turn reports waiting for their home
	// (codecards.go).
	handIdle handIdleState
	// hands are cards' hands: the ones this device runs (for its own cards
	// or another device's) and the stops waiting for a device (hands.go).
	hands   handsState
	botLive botLive
	// orch is agents coordinating others (orchestration.go), control the
	// alcove command's service (control.go).
	orch    orchState
	control controlState
	// progress is the line each agent left about its task (task_progress.go).
	progress progressState
}

// New loads Alcove's state from cfg.DataDir, creating it on first start.
func New(cfg Config) (*App, error) {
	l := paths.Layout{Root: cfg.DataDir}
	for _, d := range []string{l.Root, l.Logs(), l.Plugins(), l.IndexHome(), l.RunDir(), l.MeshDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	id, err := identity.LoadOrCreate(l.Identity())
	if err != nil {
		return nil, err
	}
	if cfg.Secrets == nil {
		cfg.Secrets = credentials.MygoSecrets{}
		if testing.Testing() {
			cfg.Secrets = &credentials.MemorySecrets{}
		}
	}
	devKey, err := id.EnsureKey(l.Identity(), l.DeviceKey(), cfg.Secrets)
	if err != nil {
		return nil, err
	}
	speech.SweepRecordings(l.SpeechDir())
	a := &App{Layout: l, Identity: id, cfg: cfg, Catalog: catalog.FromModules(cfg.RuntimeModules)}
	a.Vault = vault.New(filepath.Join(l.Root, "vault.bin"))
	a.CLI = &cliusage.Store{Path: filepath.Join(l.Root, "cli-usage.json"), Secrets: cfg.Secrets}
	a.Creds = &credentials.Store{Path: l.Credentials(), Secrets: cfg.Secrets}
	a.initTask41()
	a.Sandboxes = a.newSandboxes()
	if err := a.migrateModel(); err != nil {
		a.pluginLog("host", "warn", fmt.Sprintf("moving the saved model onto its credential: %v", err))
	}
	a.Workspaces = &workspace.Store{Path: l.Workspaces(), DataDir: l.Root}
	a.Tasks = &tasks.Store{Path: l.Tasks(), Dir: l.Transcripts()}
	a.Personal = &personal.Store{Dir: l.PersonalHome()}
	a.Plugins = &host.Host{
		Dir: l.Plugins(), AlcoveVersion: cfg.AlcoveVersion, GOOS: runtime.GOOS,
		TrustedKeys: cfg.TrustedKeys, AllowUnsigned: cfg.AllowUnsigned,
		Log: func(msg string) { a.pluginLog("host", "info", msg) },
	}
	a.remote = newRemoteBroker(a, cfg.Answerer)
	a.Bridge = &alrt.Bridge{Answerer: a.remote, Review: a.connectorReview, AuditLog: filepath.Join(l.Logs(), "decisions.jsonl"), Host: pluginHost{a}, Redact: a.RedactProjectSecrets,
		Annotate: a.annotateDecision, OnDecision: a.exportDecision}
	a.Export = &sessexport.Store{Dir: filepath.Join(l.Root, "session-export"), Secrets: a.knownSecrets}
	a.Runtimes = &alrt.Manager{
		Ledger: &alrt.Ledger{Path: filepath.Join(l.HostState(), "children.json")},
		Node:   cfg.Node, DataDir: l.Root, IndexBin: cfg.IndexBin, IndexHome: l.IndexHome(), RuntimeModules: cfg.RuntimeModules,
		Bridge: a.Bridge, LocalEnabled: a.localEnabled,
		OnExit: a.runtimeExited,
		OnProvidersChanged: func() {
			if cfg.RuntimesChanged != nil {
				cfg.RuntimesChanged()
			}
			a.Sidecars.ProvidersChanged(a.runtimeProviders())
			a.wakeBackgroundTasks()
		},
		Adopt: a.adoptTask,
	}
	a.background.wake = make(chan struct{}, 1)
	a.Layers = a.newLayers()
	a.Runtimes.OnEvent = func(id string, e alrt.Event) {
		e = a.sends.mark(e)
		if a.tapReviewEvent(id, e) {
			return
		}
		a.tapEvent(id, e)
		a.scheduleUsage(id, e)
		a.taskModeEvent(id, e)
		a.layerEvent(id, e)
		a.exportEvent(id, e)
		a.botLiveEvent(id, e)
		a.broadcastEvent(id, e)
		a.alertEvent(id, e)
		if a.OnEvent != nil {
			a.OnEvent(id, e)
		}
	}
	curSettings, _ := a.Settings()
	startMore(curSettings.More)
	listenAddr := cfg.MeshListenAddr
	if listenAddr == "" {
		listenAddr = curSettings.Remote.ListenAddr
	}
	if listenAddr == "" {
		listenAddr = ":29443"
	}
	if listenAddr == "-" {
		listenAddr = ""
	}
	m, err := mesh.NewManager(mesh.Config{
		Identity:     id,
		PrivateKey:   devKey,
		Secrets:      cfg.Secrets,
		PeersPath:    l.MeshPeers(),
		AuthPath:     l.MeshAuth(),
		ListenAddr:   listenAddr,
		RelayAddr:    curSettings.Remote.RelayAddr,
		AllowControl: !curSettings.Remote.Disabled,
	})
	if err != nil {
		return nil, err
	}
	m.ConfigureNetwork(curSettings.Remote.Punch, curSettings.Remote.AccountLocalOnly, curSettings.Remote.SignalURL)
	a.Mesh = m
	a.applyMore(curSettings.More)
	m.Handler = a
	m.PluginMessages = a.pluginMessage
	a.Screen = screen.New(m)
	a.initBots()
	a.initConnectors()
	a.Bridge.OnLive = a.Runtimes.OnEvent
	a.Bridge.ChatGPTAccess = a.chatGPTAccess
	a.Bridge.ZCodeAccess = a.zcodeAccess
	a.delivery = &codeDelivery{a: a}
	a.Sidecars = &sidecar.Manager{
		OnState:         a.sidecarState,
		AlcoveVersion:   cfg.AlcoveVersion,
		DeviceID:        a.Identity.ID,
		DevicePublicKey: base64.StdEncoding.EncodeToString(m.PrivateKey.Public().(ed25519.PublicKey)),
		Env:             []string{"ALCOVE_NODE=" + cfg.Node, "ALCOVE_DATA_DIR=" + l.Root},
		Settings: &sidecar.Settings{
			Dir: l.PluginSettings(),
			Defaults: map[string]func(json.RawMessage) json.RawMessage{
				dovetailPlugin: withDefaultMarketIndex,
			},
			// A new policy (joining, leaving, its bots) is followed now,
			// not at the pump's next round: the organisation's bots, the
			// coding bot's instance among them, start with it.
			Written: func(ns string) {
				if ns == sidecar.PolicyNS {
					a.kickBots()
				}
			},
		},
		Services: sidecar.Services{
			Workspaces:      workspace.Source{Store: a.Workspaces},
			CreateWorkspace: a.assistantWorkspace,
			UI:              &runtimeAutoInstallSink{a: a, inner: cfg.SidecarUI},
			Inbox: func(plugin string, raw json.RawMessage) error {
				if a.cfg.Inbox != nil {
					if err := a.cfg.Inbox(plugin, raw); err != nil {
						return err
					}
				}
				a.assistantPosted(plugin, raw)
				return nil
			},
			EnsureRuntime:     a.ensureForPlugin,
			PromptRuntime:     a.promptPluginRuntime,
			CancelRuntime:     a.cancelPluginRuntime,
			Attach:            a.attachWorkspace,
			Detach:            a.detachWorkspace,
			PromptSession:     a.promptSession,
			CancelSession:     a.cancelSession,
			StartTask:         a.startTask,
			Delivery:          handDelivery{a: a, inner: a.delivery},
			KeychainRef:       a.keychainRef,
			Log:               a.pluginLog,
			Market:            market{a},
			Browser:           cfg.Browser,
			Personal:          personalService{a},
			RegisterRuntime:   a.registerRuntime,
			UnregisterRuntime: a.unregisterRuntime,
			RuntimeProviders:  a.runtimeProviders,
			UpsertTask:        a.upsertTask,
			RemoveTask:        a.removeTask,
			HostCall:          a.pluginHostCall,
			Layers:            a.layersCall,
			Sessions:          a.sessionsCall,
			Bots:              botsService{a},
			Mesh:              pluginMesh{a},
		},
	}
	a.pluginChan.a = a
	a.Sidecars.OnHandshake = func(plugin string) {
		a.dropPluginTasks(plugin)
		// A brain that (re)started gets what waits for it.
		a.kickBots()
	}
	a.Sidecars.OnSpawn = a.dropSidecarPreviews
	return a, nil
}

// Start opens the bridge endpoint and starts the sidecars of installed
// plugins. A sidecar that fails to start is reported through its status and
// does not stop Alcove.
func (a *App) Start(ctx context.Context) error {
	ctx, a.cancel = context.WithCancel(ctx)
	// A short name: the endpoint lands in the temp dir (macOS caps socket
	// paths at 104 bytes) or becomes \\.\pipe\<name> on Windows.
	a.clearMCPConfigs()
	if err := a.pluginChan.start(ctx, "alcove-p-"+a.Identity.ID[:8]); err != nil {
		return err
	}
	if err := a.Bridge.Start(ctx, "alcove-"+a.Identity.ID[:8]); err != nil {
		return err
	}
	if err := a.Plugins.Migrate(); err != nil {
		return err
	}
	a.prunePluginVersions()
	// Runtimes a crash of this Alcove left running end now, with what they
	// started; their tasks resume on their next message (ADR 0017 决定 3).
	if n := a.Runtimes.Ledger.Reap(); n > 0 {
		a.pluginLog("host", "warn", fmt.Sprintf("ended %d runtime process(es) left by an earlier run", n))
	}
	go a.Runtimes.Ledger.Beat(ctx) // ends with Close
	// The runtimes pinned before the restart stay pinned (ADR 0017 决定 2).
	a.restorePins()
	if a.Mesh != nil {
		if err := a.Mesh.Start(ctx); err != nil {
			a.pluginLog("mesh", "warn", fmt.Sprintf("start mesh listener: %v", err))
		}
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return err
	}
	// The panel tasks pushed before the restart show until their plugins
	// push again (ADR 0017 决定 2).
	installed := map[string]bool{}
	for _, r := range recs {
		installed[r.Name] = !r.Incomplete
	}
	a.restorePanel(installed)
	// Sidecars are separate processes: start them side by side, so a
	// start waits for the slowest handshake, not for their sum.
	var started sync.WaitGroup
	for _, r := range recs {
		if !r.Incomplete && r.Sidecar != "" {
			spec := a.sidecarSpec(r)
			started.Go(func() { a.Sidecars.Start(ctx, spec) })
		}
	}
	started.Wait()
	a.startScheduler(ctx)
	a.startControl(ctx)
	a.startMail(ctx)
	done := make(chan struct{})
	a.botsDone = done
	go func() {
		defer close(done)
		a.runBots(ctx)
	}()
	a.ChatLinks.Start(ctx)
	if a.cfg.DetectLocalAgents || a.cfg.LocalAgentDetector != nil {
		go a.detectLocalAgentBots(ctx)
	}
	if len(a.cfg.Preinstall) > 0 {
		go a.preinstall(ctx)
	}
	go a.resumeLayers(ctx)
	go a.runPRWatches(ctx)
	go a.runPRMerges(ctx)
	return nil
}

// Close stops sidecars, runtimes and bot sandboxes.
func (a *App) Close() {
	a.Power.Set(false)
	a.StopWebClient()
	speech.UnloadModel()
	a.closeAutomations()
	if a.ChatLinks.Manager != nil {
		a.ChatLinks.Close()
	}
	if a.Vault != nil {
		a.Vault.Lock()
	}
	a.deviceRelays.Range(func(_, v any) bool { v.(context.CancelFunc)(); return true })
	ctx := context.Background()
	terms, _ := a.Terminals.(*HostTerminals)
	if terms != nil {
		terms.stopAdmission()
	}
	if a.Screen != nil {
		a.Screen.Close()
	}
	if a.Mesh != nil {
		a.Mesh.Close()
	}
	a.closeControl()
	a.mailClose()
	a.queueClose()
	a.waitsClose()
	if terms != nil {
		terms.HangUp()
	}
	a.Sidecars.StopAll(ctx)
	a.Runtimes.StopAll()
	a.Sandboxes.CloseAll()
	_ = os.RemoveAll(filepath.Join(a.Layout.RunDir(), "pins"))
	a.pluginChan.close()
	if a.cancel != nil {
		a.cancel()
	}
	told := make(chan struct{})
	go func() { a.bots.telling.Wait(); close(told) }()
	select {
	case <-told:
	case <-time.After(botsCloseWait):
	}
	if a.botsDone != nil {
		// A round under way still writes the cards: the data folder is left
		// alone only once it ends. Bounded, so that nothing it waits on can
		// keep Alcove from quitting.
		select {
		case <-a.botsDone:
		case <-time.After(botsCloseWait):
		}
	}
}

// botsCloseWait is how long Close waits for the bots' pump to end.
const botsCloseWait = 3 * time.Second

func (a *App) sidecarSpec(r host.Installed) sidecar.Spec {
	spec := sidecar.Spec{Name: r.Name, Version: r.Version, Exe: a.Plugins.SidecarPath(r), Caps: r.Capabilities}
	if r.SidecarNode {
		// A Node sidecar: the script runs on the Node Alcove ships, from its own folder.
		spec.Args, spec.Dir, spec.Exe = []string{spec.Exe}, filepath.Dir(spec.Exe), a.cfg.Node
	}
	return spec
}

func (a *App) CreateWorkspace(ctx context.Context, name, dir string) (*workspace.Workspace, error) {
	return a.createWorkspace(ctx, name, dir, nil)
}

func (a *App) createWorkspace(ctx context.Context, name, dir string, isolation *workspace.Isolation) (*workspace.Workspace, error) {
	// Alcove's own folder for tasks outside a project is not the plugins' to
	// refuse: without it there is nowhere to start.
	if name != Scratch {
		var err error
		if name, err = a.hookNewWorkspace(ctx, name, dir); err != nil {
			return nil, err
		}
	}
	w, err := a.Workspaces.CreateWithIsolation(name, dir, isolation)
	if err != nil {
		return nil, err
	}
	a.Sidecars.WorkspaceEvent(ctx, "created", sidecarView(w))
	a.NotifyPluginHook("workspace.create.after", w.OwnerName(), HookPayload{}.set("workspaceId", w.ID).
		set("kind", "folder").set("path", w.Dir).set("name", w.Name).set("branch", ""))
	return w, nil
}

// assistantWorkspace is workspace.create: Index making the project folder
// a task of hers runs in. "~/" is the user's home; the folder is made
// when missing and must be under home; one that already is a workspace
// gives that workspace back, so she may ask twice.
func (a *App) assistantWorkspace(ctx context.Context, _ string, name, dir string) (*sidecar.Workspace, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		dir = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("项目文件夹要写绝对路径或 ~/ 开头：%s", dir)
	}
	dir = filepath.Clean(dir)
	// Links count where they lead: ~/link → /etc must not make /etc/x.
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	outside := fmt.Errorf("项目文件夹要在用户目录（%s）下面：%s", home, dir)
	if !underDir(home, dir) {
		return nil, outside
	}
	if real, err := realExisting(dir); err != nil {
		return nil, err
	} else if !underDir(realHome, real) {
		return nil, outside
	}
	theirs := func(w *workspace.Workspace) (*sidecar.Workspace, error) {
		if w.OwnerName() != workspace.Personal {
			return nil, fmt.Errorf("「%s」是组织或插件的工作区，不能作为个人项目：%s", w.Name, w.Dir)
		}
		v := sidecarView(w)
		return &v, nil
	}
	if w, err := a.Workspaces.ByDir(dir); err != nil {
		return nil, err
	} else if w != nil {
		return theirs(w)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	w, err := a.CreateWorkspace(ctx, name, dir)
	if errors.Is(err, workspace.ErrTaken) {
		// Made meanwhile, by a call of hers for the same folder.
		if w, err := a.Workspaces.ByDir(dir); err == nil && w != nil {
			return theirs(w)
		}
	}
	if err != nil {
		return nil, err
	}
	return theirs(w)
}

// underDir reports whether p is strictly inside dir.
func underDir(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// realExisting is p with its links resolved: the deepest part of it that
// exists, resolved, joined to the rest that does not exist yet.
func realExisting(p string) (string, error) {
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest), nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("找不到 %s 的上级目录", p)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// Scratch is the name of the workspace in ScratchDir, which holds every
// task outside a project; the window lists its tasks as 最近会话 rather
// than as a workspace.
const Scratch = "最近会话"

// EnsureWorkspace adds the workspace of ScratchDir when there is none,
// and returns it; with one there already, or no ScratchDir, it returns nil.
func (a *App) EnsureWorkspace(ctx context.Context) (*workspace.Workspace, error) {
	dir := a.ScratchDir()
	if dir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if w, err := a.Workspaces.ByDir(dir); err != nil || w != nil {
		return nil, err
	}
	return a.CreateWorkspace(ctx, Scratch, dir)
}

// ScratchWorkspace is the workspace of ScratchDir, or nil.
func (a *App) ScratchWorkspace() (*workspace.Workspace, error) {
	if dir := a.ScratchDir(); dir != "" {
		return a.Workspaces.ByDir(dir)
	}
	return nil, nil
}

// ScratchDir is the folder of tasks outside a project: the one chosen in
// settings, else Config.ScratchDir.
func (a *App) ScratchDir() string {
	if st, err := a.Settings(); err == nil && st.ScratchDir != "" {
		return st.ScratchDir
	}
	return a.cfg.ScratchDir
}

// DefaultScratchDir is Config.ScratchDir, the folder of tasks outside a
// project when settings choose none.
func (a *App) DefaultScratchDir() string { return a.cfg.ScratchDir }

// SetScratchDir makes dir ("" for the default) the folder of tasks outside
// a project. Their workspace moves there, its runtime stopped (and with it
// any task running in it); with none, one is added there. A folder that is
// a project's workspace is refused.
func (a *App) SetScratchDir(ctx context.Context, dir string) error {
	st, err := a.Settings()
	if err != nil {
		return err
	}
	next := dir
	if next == "" {
		next = a.cfg.ScratchDir
	}
	cur, err := a.ScratchWorkspace()
	if err != nil {
		return err
	}
	there, err := a.Workspaces.ByDir(next)
	switch {
	case err != nil:
		return err
	case there != nil && (cur == nil || there.ID != cur.ID):
		return fmt.Errorf("%w: %s", workspace.ErrTaken, there.Name)
	}
	if err := os.MkdirAll(next, 0o755); err != nil {
		return err
	}
	switch {
	case there != nil:
	case cur == nil:
		if _, err := a.CreateWorkspace(ctx, Scratch, next); err != nil {
			return err
		}
	default:
		a.clearWorkspacePins(cur.ID)
		a.Runtimes.StopWorkspace(cur.Profile, cur.Dir)
		a.closeWorkspace(cur.Profile, cur.Dir)
		if err := a.Workspaces.Move(cur.ID, next); err != nil {
			return err
		}
	}
	st.ScratchDir = dir
	return a.SaveSettings(st)
}

func sidecarViewWt(w *workspace.Workspace, wt *worktree.Info) sidecar.Workspace {
	v := sidecarView(w)
	if wt != nil {
		v.Worktree = wt.Path
	}
	return v
}

func sidecarView(w *workspace.Workspace) sidecar.Workspace {
	return sidecar.Workspace{ID: w.ID, Name: w.Name, Dir: w.Dir, Profile: w.Profile, Owner: w.OwnerName()}
}

// localEnabled reads policy executors.local.enabled (PRD F7) from the
// protected settings namespace. Absent means enabled; a policy that cannot
// be read or parsed disables local execution rather than ignoring it.
func (a *App) localEnabled() bool {
	enabled, err := a.localPolicy()
	return err == nil && enabled
}

// RemoveWorkspace stops its runtime, deletes its profile and forgets it.
// The folder and its files are left alone.
func (a *App) RemoveWorkspace(ctx context.Context, id string) error {
	return a.RemoveWorkspaceReviewed(ctx, id, nil)
}

// RemoveWorkspaceReviewed also deletes the reviewed checkouts that are still
// as they were seen. It returns a *WorktreeReview, with nothing changed, when
// an archive script has yet to be approved.
func (a *App) RemoveWorkspaceReviewed(ctx context.Context, id string, reviewed []SpaceRow) error {
	w, err := a.Workspaces.Find(id)
	if err != nil {
		return err
	}
	copies, err := a.planCopyRemoval(w, reviewed)
	if err != nil {
		return err
	}
	a.clearWorkspacePins(id)
	a.Runtimes.StopWorkspace(w.Profile, w.Dir)
	// Terminal sessions the resident host runs there end too.
	if ht, ok := a.Terminals.(*HostTerminals); ok {
		ht.HangUpWorkspace(id)
	}
	a.closeWorkspace(w.Profile, w.Dir)
	if err := a.removeWorkspaceWorktrees(w, copies); err != nil {
		return err
	}
	if a.ProjectSecrets != nil {
		if err := a.ProjectSecrets.DeleteWorkspace(id); err != nil {
			return err
		}
	}
	if a.SecretResolver != nil {
		a.SecretResolver.Invalidate(id)
	}
	if err := a.Workspaces.Remove(id); err != nil {
		return err
	}
	if err := a.forgetProject(w); err != nil {
		a.pluginLog("host", "warn", "forgetting a removed project's settings: "+err.Error())
	}
	a.Tasks.RemoveWorkspace(id)
	a.removeIsolatedState(w)
	a.live.drop(id, "")
	a.clearChatFiles(w.Dir, w.Dir)
	// Conversations of an organization workspace are organization data:
	// they do not stay once the workspace is gone (ADR 0013 §5).
	a.exportRemove(id)
	a.Sidecars.WorkspaceEvent(ctx, "removed", sidecarView(w))
	a.wakeBackgroundTasks()
	return nil
}

// OpenWorkspace returns the workspace's Index runtime, starting it with the
// default credential and the plugins' launch hooks. An attached workspace
// runs only on its owner's route.
func (a *App) OpenWorkspace(ctx context.Context, id string) (*alrt.Process, error) {
	return a.OpenWorkspaceRuntime(ctx, id, alrt.KindIndex)
}

// OpenWorkspaceRuntime returns the workspace's runtime of kind, starting it
// with the default credential and the plugins' launch hooks. An attached
// workspace always runs on its owner's route.
func (a *App) OpenWorkspaceRuntime(ctx context.Context, id, kind string) (*alrt.Process, error) {
	return a.openRuntime(ctx, id, kind, nil)
}

// OpenTaskRuntime opens the runtime a task runs on: in its own worktree
// when the task has one, else the workspace's shared runtime.
func (a *App) OpenTaskRuntime(ctx context.Context, id string, task *tasks.Task) (*alrt.Process, error) {
	if task != nil && task.PendingWorktree != nil {
		return nil, errPendingCopy
	}
	if task != nil && task.Worktree != nil {
		release, err := a.spaceUse.acquire(task.Worktree.Path, false)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if task != nil {
		if p := a.autoProcess(task.ID); p != nil {
			return p, nil
		}
	}
	ctx = withTask(ctx, task)
	if task != nil && task.Worktree == nil {
		return a.OpenSessionRuntime(ctx, id, task.ID, task.RuntimeKind())
	}
	wt, err := a.taskWorktree(id, task)
	if err != nil {
		return nil, err
	}
	return a.openRuntime(ctx, id, task.RuntimeKind(), wt)
}

// taskWorktree validates the task's worktree for launching; nil task or no
// worktree is nil (the shared runtime). A worktree the user deleted is a
// clear error, and git's stale administrative copy pruned.
func (a *App) taskWorktree(wsID string, task *tasks.Task) (*worktree.Info, error) {
	if task == nil || task.Worktree == nil {
		return nil, nil
	}
	wt := task.Worktree
	if st, err := os.Stat(wt.Path); err == nil && st.IsDir() {
		return wt, nil
	}
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil, err
	}
	if root, err := worktree.Available(w.Dir); err == nil {
		worktree.Prune(root)
	}
	return nil, fmt.Errorf("任务的分支文件夹已不存在：%s", wt.Path)
}

func (a *App) openRuntime(ctx context.Context, id, kind string, wt *worktree.Info) (*alrt.Process, error) {
	kind = alrt.NormalizeKind(kind)
	// attach/detach can change the owner, and moving the tasks folder the
	// directory, while a launch is in flight (they stop the runtime, but
	// the launch may not have reached the runtime manager yet). Check the
	// runtime against the workspace afterwards and start again if they
	// differ.
	for try := 0; ; try++ {
		epoch := a.workspaceEpoch(id)
		w, err := a.Workspaces.Find(id)
		if err != nil {
			return nil, err
		}
		if err := a.checkBotWorkspace(ctx, w.Dir); err != nil {
			return nil, err
		}
		// Attached workspaces may run any registered executor (ADR 0008
		// 决定 8); the org rules are in openOnce.
		p, err := a.openOnce(ctx, w, kind, wt)
		if err != nil {
			if errors.Is(err, alrt.ErrRestarted) && try < 2 {
				continue
			}
			return nil, err
		}
		k := p.Spec.Key()
		now, err := a.Workspaces.Find(id)
		if err != nil {
			a.Runtimes.Stop(k)
			return nil, err
		}
		if p.Spec.Owner == ownerKey(now) && now.Dir == w.Dir && a.workspaceEpoch(id) == epoch && !p.Stopping() {
			a.opened(p, k, sidecarViewWt(now, wt))
			return p, nil
		}
		a.Runtimes.Stop(k)
		if try == 2 {
			return nil, fmt.Errorf("workspace %s changed while opening; try again", w.Name)
		}
	}
}

// ownerKey is LaunchSpec.Owner for w: empty when personal.
func ownerKey(w *workspace.Workspace) string {
	if o := w.OwnerName(); o != workspace.Personal {
		return o
	}
	return ""
}

type runtimeCmd struct {
	isolation       *alrt.BotMemoryPolicy
	workspace       string
	orgWorkspace    string
	orgSelection    *OrganizationModel
	orgEnv          []string
	routeGeneration string
	kind            string
	command         string
	args            []string
	readOnly        bool // effective owner policy for this launch
	// permission is the tier the launch runs at (ADR 0018); "" is the
	// default, permission.Workspace.
	permission string
	// permissionMax is the organization's cap an Index launch keeps its
	// sessions' modes within; "" is none.
	permissionMax string
	// botModel is the model a bot's brain runs on (botmodel.go); nil runs
	// on the default credential and its model.
	botModel *BotModel
	botBrain bool
	// pick is the model the task was started with (modelpick.go).
	pick *tasks.ModelPick
	// projectEnv and projectTuning carry a workspace's project secrets into
	// the launch and restart an idle runtime when those values change.
	projectEnv    []string
	projectTuning string
}

func (a *App) openOnce(ctx context.Context, w *workspace.Workspace, kind string, wti *worktree.Info) (*alrt.Process, error) {
	if w.Missing() {
		return nil, fmt.Errorf("工作区目录已不可用，请恢复目录或重新选择工作区（%s）", w.Dir)
	}
	projectEnv, projectTuning, err := a.projectSecretLaunch(ctx, w.ID)
	if err != nil {
		if env, tuning, ok := a.runningProjectLaunch(w, kind, wti); ok {
			projectEnv, projectTuning, err = env, tuning, nil
		} else {
			return nil, err
		}
	}
	rc := runtimeCmd{kind: alrt.NormalizeKind(kind)}
	if w.Isolation != nil {
		sid, _ := ctx.Value(isolatedSessionKey{}).(string)
		if sid == "" || sid != w.Isolation.Session || rc.kind != alrt.KindIndex || wti != nil || ownerKey(w) != "" {
			return nil, errors.New("隔离工作区只允许原任务使用内置执行者")
		}
		rc.isolation, err = a.taskIsolation(w)
		if err != nil {
			return nil, err
		}
	}
	rc.projectEnv, rc.projectTuning = projectEnv, projectTuning
	var provEnv []string
	native := false
	provReadOnly := false
	var provPermissions []string
	provTitle := ""
	switch rc.kind {
	case alrt.KindIndex:
		provReadOnly = true // refuses write/edit/bash under ALCOVE_READ_ONLY
		provTitle = executorTitle(alrt.KindIndex, "", "")
		if a.cfg.IndexBin == "" {
			return nil, errors.New("内置执行者运行时未配置，请更新或重新安装 Alcove")
		}
		if _, err := os.Stat(a.cfg.IndexBin); err != nil {
			return nil, &alrt.LaunchError{Hint: "内置执行者运行时未就绪，请检查文件权限或重新安装 Alcove", Cause: err}
		}
		rc.command = a.cfg.Node
		rc.args = []string{a.cfg.IndexBin, "--home", a.Layout.IndexHome()}
	default:
		prov, ok := a.Runtimes.Provider(rc.kind)
		if !ok {
			return nil, fmt.Errorf("运行时 %q 未安装或尚未就绪，请在插件设置中安装或检查后再试", rc.kind)
		}
		rc.command = prov.Command
		rc.args = append([]string(nil), prov.Args...)
		provEnv = append([]string(nil), prov.Env...)
		native = prov.Mode == "native"
		provReadOnly = prov.ReadOnly
		provPermissions = prov.Permissions
		provTitle = executorTitle(prov.Kind, prov.Title, prov.Mode)
	}
	if rc.kind == alrt.KindIndex && w.OwnerName() == workspace.Personal {
		rc.usePick(a.UsablePick(modelPickFrom(ctx)))
	}
	lc := sidecar.LaunchContext{WorkspaceID: w.ID, Profile: w.Profile, Cwd: w.Dir}
	if wti != nil {
		lc.Worktree = wti.Path
	}
	hooks := a.Sidecars.LaunchHooks(ctx, lc)
	if len(hooks.ProfilePatch) > 0 {
		// Phase one reserves profilePatch (SPEC 3.2): say so rather than
		// drop it silently.
		a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %d launch-hook profilePatch value(s) ignored; profilePatch is reserved in phase one", w.ID, len(hooks.ProfilePatch)))
	}
	owner := ownerKey(w)
	var route *sidecar.Provider
	var customEnv []string
	orgMax := ""
	if owner != "" {
		// The owner's hook gates every executor, native included: failing
		// or blocked, nothing launches; never the personal credential.
		if err := hooks.Failed[owner]; err != nil {
			a.pluginLog("host", "warn", fmt.Sprintf("workspace %s: %s launch hook failed: %v", w.ID, owner, err))
			return nil, orgRefusal(msgOrgHookFailed)
		}
		if !a.pluginInstalled(owner) {
			// Kept on purpose: the folder may hold the owner's data,
			// which must not reach the personal credential.
			return nil, orgRefusal(msgOrgPluginGone)
		}
		if !hooks.Answered[owner] {
			return nil, orgRefusal(msgOrgHookSilent)
		}
		ownerEnv := hooks.EnvBy[owner]
		if owner == CloisterOwner && native {
			// Kept on purpose (PRD F12): a native executor's model calls
			// skip the organization's gateway, its redaction and audit.
			return nil, orgRefusal(a.orgNativeRefusal())
		}
		if why := envValue(ownerEnv, "PRECINCT_ORG_BLOCKED"); why != "" {
			return nil, orgRefusal(orgBlockedWhy(why))
		}
		// In a session layer the session writes its own layer, not the
		// folder: write permission only gates the merge back (ADR 0015
		// 决定 5), so the executor launches writable.
		rc.readOnly = envValue(ownerEnv, "PRECINCT_READ_ONLY") == "1" && !isLayer(wti)
		orgMax = envValue(ownerEnv, "PRECINCT_PERMISSION_MAX")
		if !native {
			pr, ok := hooks.Providers[owner]
			if !ok {
				return nil, orgRefusal(msgOrgNoRoute)
			}
			route = &pr
			if envValue(ownerEnv, "PRECINCT_GATEWAY_URL") != "" {
				// Index and managed plugin runtimes read the org gateway
				// route through the custom-provider translation (SPEC 3.1):
				// the gateway base, the renewing credentials file and
				// the gatehouse header. A plain provider_endpoint route
				// without a gateway passes through as is.
				if owner == CloisterOwner {
					st, e := a.Settings()
					if e != nil {
						return nil, e
					}
					choice := st.OrganizationModel(w.ID)
					pr.Model = choice.Model
					rc.orgWorkspace = w.ID
					rc.orgSelection = &choice
					rc.orgEnv = ownerEnv
				}
				customEnv = orgCustomEnv(ownerEnv, pr.Model)
				route = &sidecar.Provider{Route: "custom", Model: pr.Model}
			}
		}
		if rc.readOnly {
			if !provReadOnly {
				return nil, orgRefusal(readOnlyRefusal(provTitle))
			}
			customEnv = append(customEnv, "ALCOVE_READ_ONLY=1")
		}
	} else if len(hooks.Providers) > 0 {
		a.pluginLog("host", "warn", fmt.Sprintf("workspace %s is personal: launch-hook model routes ignored", w.ID))
	}
	// The task's tier, within the organization's cap; a read-only period
	// is read-only already (ADR 0018 决定 3). Index takes each task's mode
	// with its prompts, on one process for them all; the cap goes with the
	// launch, and Index keeps every session within it.
	if !rc.readOnly && rc.kind == alrt.KindIndex {
		if orgMax != "" {
			rc.permissionMax = permission.Norm(orgMax)
			customEnv = append(customEnv, "ALCOVE_PERMISSION_MAX="+rc.permissionMax)
		}
	} else if !rc.readOnly {
		tier, err := effectivePermission(permissionFrom(ctx), orgMax, provReadOnly, provPermissions, provTitle)
		if err != nil {
			return nil, err
		}
		if tier == permission.ReadOnly {
			customEnv = append(customEnv, "ALCOVE_READ_ONLY=1")
		}
		if tier != permission.Workspace {
			rc.permission = tier
			customEnv = append(customEnv, PermissionEnv+"="+tier)
		}
	}
	// The owner's variables win over other plugins' (e.g. the same model
	// endpoint variables pointing somewhere else). A native runtime gets
	// none of them: it works as itself, on the user's own login.
	env := append(provEnv, hooks.EnvFor(owner)...)
	if native {
		env = provEnv
	}
	env = append(env, customEnv...)
	if isLayer(wti) {
		// The session writes its own layer: the owner's read-only
		// variables (and the dsh sandbox mode that goes with them) are
		// for the folder, which only the merge back touches.
		env = withoutEnv(env, "PRECINCT_READ_ONLY", "DSH_PERMISSION_MODE")
	}
	if owner == "" && !native {
		// Only a personal workspace reads the personal context: an org
		// workspace's sessions go out through the org's gateway.
		env = append(env, PersonalHomeEnv+"="+a.Layout.PersonalHome())
	}
	var wtName, dir string
	if wti != nil {
		wtName = wti.Name
		dir = wti.Dir()
		if err := a.checkBotWorkspace(ctx, dir); err != nil {
			return nil, err
		}
		// Index draws their writable boundary at the session cwd
		// and cannot be widened per path; other runtimes get the git
		// paths a commit inside the worktree writes (the spike's set).
		if rc.kind != alrt.KindIndex && !isLayer(wti) {
			if wtEnv, err := worktreeWritableEnv(wti, w.Dir); err == nil {
				env = append(env, wtEnv)
			} else {
				a.pluginLog("host", "warn", "worktree git writable paths: "+err.Error())
			}
		}
	}
	pick, err := a.gitModel(ctx, owner, native)
	if err != nil {
		return nil, err
	}
	if pick != nil { // else the task's own model (usePick) stays
		rc.botModel = pick
		rc.routeGeneration += "git:" + pick.Credential + ":" + pick.Model
	}
	if !botExecutor(ctx) {
		rc.workspace = w.ID
	}
	return a.launchWith(ctx, rc, w.Profile, w.Dir, env, route, owner, false, wtName, dir, native)
}

func (a *App) pluginInstalled(name string) bool {
	recs, err := a.Plugins.List()
	if err != nil {
		return true // unknown: do not claim it is gone
	}
	for _, r := range recs {
		if r.Name == name {
			return true
		}
	}
	return false
}

type lifecycle struct {
	started  time.Time
	alertSeq map[string]int64
	key      alrt.Key
	ws       sidecar.Workspace
	closed   bool
}

// opened sends opened the first time a runtime is seen. A runtime that
// already exited (its exit callback may have run before this) is closed
// right after.
func (a *App) opened(p *alrt.Process, k alrt.Key, ws sidecar.Workspace) {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	if a.life == nil {
		a.life = map[string]*lifecycle{}
	}
	if a.life[p.ID] != nil {
		return
	}
	l := &lifecycle{started: p.Started, key: k, ws: ws}
	a.life[p.ID] = l
	a.Sidecars.WorkspaceEvent(context.Background(), "opened", ws)
	select {
	case <-p.Exited():
		a.closeLocked(l)
	default:
	}
}

// closeLocked sends closed once per opened.
func (a *App) closeLocked(l *lifecycle) {
	if l.closed {
		return
	}
	l.closed = true
	l.alertSeq = nil
	a.Sidecars.WorkspaceEvent(context.Background(), "closed", l.ws)
}

// closeWorkspace sends closed for every open runtime of profile in cwd
// (RemoveWorkspace, after stopping it, so closed goes out before removed).
func (a *App) closeWorkspace(profile, cwd string) {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	for _, l := range a.life {
		if l.key.Profile == profile && l.key.Cwd == cwd {
			a.closeLocked(l)
		}
	}
}

// runtimeExited tells workspace_hook plugins that a workspace's runtime is
// gone (closed: idle exit, crash or stop), then the UI.
func (a *App) runtimeExited(k alrt.Key, runtimeID string, err error) {
	defer a.prunePluginVersions()
	a.forgetPluginRuntime(runtimeID)
	a.exportRuntimeExited(runtimeID)
	a.forgetLiveRuntime(runtimeID)
	a.lifeMu.Lock()
	// A runtime not seen yet exited before OpenWorkspace got it back;
	// opened closes it then.
	if l := a.life[runtimeID]; l != nil {
		a.closeLocked(l)
	}
	a.lifeMu.Unlock()
	a.broadcastRuntimeExit(k, runtimeID, err)
	if a.OnRuntimeExit != nil {
		a.OnRuntimeExit(k, runtimeID, err)
	}
}

func (a *App) launchWith(ctx context.Context, rc runtimeCmd, prof, cwd string, extra []string, route *sidecar.Provider, owner string, tool bool, wtName, dir string, native bool) (*alrt.Process, error) {
	a.botMemoryMu.RLock()
	defer a.botMemoryMu.RUnlock()
	a.pluginVersionsMu.RLock()
	defer a.pluginVersionsMu.RUnlock()
	s, err := a.Settings()
	if err != nil {
		return nil, err
	}
	if err := a.applyAutomationRoute(ctx, &rc, &s, owner, native); err != nil {
		return nil, err
	}
	memory := a.botMemoryPolicy(ctx, s, cwd, rc.botBrain)
	// The launch profile owns this value, never a provider or launch hook.
	extra = slices.DeleteFunc(append([]string(nil), extra...), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(key, "ALCOVE_PLUGIN_SKILL_DIRS") || strings.EqualFold(key, "ALCOVE_PLUGIN_PACKAGES") ||
			strings.EqualFold(key, PluginReadDirsEnv) || strings.EqualFold(key, MCPConfigEnv)
	})
	if len(rc.projectEnv) > 0 {
		extra = append(extra, rc.projectEnv...)
	}
	if native {
		// Native mode: no SOUL, no credential, no tuning or route env,
		// no provider/model in initialize — the executor works as itself.
		// It does get the skills of the plugins the workspace enables, which
		// load only on the user's (or the coding bot's) `/name`, and may read
		// their packages (Charter ADR 0011 决定 7: pstack for a coding task).
		skillDirs, readDirs, err := a.pluginSkillRoots(prof, codingTask(ctx))
		if err != nil {
			return nil, err
		}
		hostEnv, generation, err := a.cliLaunch(rc.kind, owner, extra)
		if err != nil {
			return nil, err
		}
		gitEnv, err := gitNativeLaunch(rc, extra)
		if err != nil {
			return nil, err
		}
		hostEnv = append(hostEnv, gitEnv...)
		rc.routeGeneration += generation
		if skillDirs != "" {
			hostEnv = append(hostEnv, "ALCOVE_PLUGIN_SKILL_DIRS="+skillDirs, PluginReadDirsEnv+"="+readDirs)
		}
		return a.ensure(ctx, alrt.LaunchSpec{
			Workspace: rc.workspace,
			Kind:      rc.kind, Command: rc.command, Args: rc.args, RouteGeneration: rc.routeGeneration,
			Profile: prof, Cwd: cwd, Dir: dir, Worktree: wtName,
			BotMemory:  memory,
			Owner:      owner,
			ReadOnly:   rc.readOnly,
			Permission: rc.permission,
			Tuning:     rc.projectTuning,
			Redact:     a.RedactProjectSecrets,
			Env:        append([]string(nil), extra...),
			HostEnv:    hostEnv,
		})
	}
	var hostEnv []string
	if rc.isolation != nil {
		memory = *rc.isolation
		rc.args = []string{a.cfg.IndexBin, "--home", memory.TaskHome, "--isolated-task"}
		rc.permissionMax = permission.Workspace
		// No plugin launch variables, shared personal context, MCP servers or
		// project secrets. The model credential and proxy are applied below.
		extra = []string{"ALCOVE_PERMISSION_MAX=" + rc.permissionMax}
		for _, dir := range memory.Reads {
			if filepath.Base(dir) == "skills" {
				hostEnv = append(hostEnv, "ALCOVE_PLUGIN_SKILL_DIRS="+dir)
			}
		}
	} else {
		packages, err := a.pluginPackageDirs(prof)
		if err != nil {
			return nil, err
		}
		hostEnv = []string{"ALCOVE_PLUGIN_PACKAGES=" + packages}
		skillDirs, err := a.pluginSkillDirs(prof, codingTask(ctx))
		if err != nil {
			return nil, err
		}
		if skillDirs != "" {
			extra = append(extra, "ALCOVE_PLUGIN_SKILL_DIRS="+skillDirs)
		}
		personal := ""
		for _, kv := range extra {
			if key, v, _ := strings.Cut(kv, "="); key == PersonalHomeEnv {
				personal = v
			}
		}
		memory = a.sealBrain(memory, rc.kind, packages, skillDirs, personal)
		if err := a.sealIsolatedBot(&memory, rc.kind); err != nil {
			return nil, err
		}
		// A task in its own worktree runs in dir; its plugin servers must too.
		mcpDir := cwd
		if dir != "" {
			mcpDir = dir
		}
		mcpConfig, err := a.buildMCPConfig(prof, mcpDir, rc.readOnly, rc.kind == alrt.KindIndex && owner == "" && !tool, !tool)
		if err != nil {
			return nil, err
		}
		if mcpConfig != "" {
			extra = append(extra, MCPConfigEnv+"="+mcpConfig)
		}
	}
	readProxy := a.cfg.ReadSystemProxy
	if readProxy == nil {
		readProxy = netproxy.ReadSystem
	}
	proxy, notice, err := netproxy.Resolve(ctx, s.NetworkProxy, os.Environ(), readProxy)
	if notice != "" {
		once := &a.proxyReadNotice
		if notice == netproxy.PACNotice {
			once = &a.proxyNotice
		}
		once.Do(func() { a.pluginLog("host", "warn", notice) })
	}
	if err != nil {
		return nil, err
	}
	// User network settings also apply to org routes; no plugin may revive an
	// inherited proxy after the user's explicit choice.
	extra = append(netproxy.Strip(extra), proxy.Env()...)
	soulEnv, soulHash, soulCleanup, err := a.runtimeSoul(ctx, owner != "", rc.isolation != nil)
	if err != nil {
		return nil, err
	}
	if owner != "" {
		soulEnv = append(soulEnv, "ALCOVE_ORG_BASELINE=1")
	}
	if route != nil {
		effort, tuning := a.tuning(s, credentials.Credential{Provider: route.Route}, route.Model, nil)
		if choice := rc.orgSelection; choice != nil {
			effort = choice.Effort
			tuning = append(tuning, "ALCOVE_ORG_SOURCE="+choice.Source())
			if choice.Credential != "" {
				channel, cancel, e := a.startDevice(ctx, rc.orgWorkspace, rc.orgEnv, *choice)
				if e != nil {
					soulCleanup()
					return nil, e
				}
				cleanup := soulCleanup
				soulCleanup = func() { cancel(); cleanup() }
				extra = withoutEnv(extra, "ALCOVE_CUSTOM_HEADERS")
				extra = append(extra, "ALCOVE_CUSTOM_HEADERS="+`{"X-Gatehouse-Source":"alcove","X-Alcove-Device-Channel":"`+channel+`"}`)
			}
		}
		return a.ensure(ctx, alrt.LaunchSpec{
			Workspace: rc.workspace,
			Kind:      rc.kind, Command: rc.command, Args: rc.args, RouteGeneration: rc.routeGeneration,
			Profile: prof, Cwd: cwd, Dir: dir, Worktree: wtName, Provider: route.Route, Model: route.Model, ReasoningEffort: effort,
			BotMemory:     memory,
			Tuning:        rc.orgSelection.fingerprint() + effort + "\n" + strings.Join(tuning, "\n") + "\nsoul:" + soulHash + proxy.Fingerprint() + rc.projectTuning,
			Redact:        a.RedactProjectSecrets,
			Owner:         owner,
			ReadOnly:      rc.readOnly,
			Permission:    rc.permission,
			PermissionMax: rc.permissionMax,
			Env:           append(append(append([]string(nil), extra...), soulEnv...), tuning...),
			HostEnv:       hostEnv,
			OnCleanup:     soulCleanup,
			ClearProxyEnv: true,
		})
	}
	credID := s.DefaultCredential
	if bm := a.usableBotModel(rc.botModel); bm != nil {
		credID = bm.Credential
	}
	if credID == "" {
		list, err := a.Creds.List()
		if err != nil {
			soulCleanup()
			return nil, err
		}
		if len(list) == 0 {
			soulCleanup()
			return nil, errors.New("add a model API credential first")
		}
		credID = list[0].ID
	}
	cr, err := a.Creds.Get(credID)
	if err != nil {
		soulCleanup()
		return nil, err
	}
	provider, model, env, err := a.Creds.LaunchEnv(credID)
	if err != nil {
		soulCleanup()
		return nil, err
	}
	if bm := a.usableBotModel(rc.botModel); bm != nil && bm.Credential == credID && bm.Model != "" {
		model = bm.Model
		if provider == credentials.Custom {
			replaced := false
			for i, kv := range env {
				if strings.HasPrefix(kv, "ALCOVE_CUSTOM_MODEL=") {
					env[i] = "ALCOVE_CUSTOM_MODEL=" + model
					replaced = true
					break
				}
			}
			if !replaced {
				env = append(env, "ALCOVE_CUSTOM_MODEL="+model)
			}
		}
	}
	var tr *toolRoute
	if tool {
		var toolEnv []string
		if tr, toolEnv = a.toolRoute(s, cr); tr != nil {
			env = append(env, toolEnv...)
		}
	}
	var chatGPTCredential string
	if cr.Provider == credentials.ChatGPT {
		chatGPTCredential = cr.ID
	} else if tr != nil && tr.cred.Provider == credentials.ChatGPT {
		chatGPTCredential = tr.cred.ID
	}
	if chatGPTCredential != "" && alrt.NormalizeKind(rc.kind) != alrt.KindIndex {
		soulCleanup()
		return nil, errors.New("ChatGPT 登录仅支持内置执行者，请切换执行者")
	}
	var zcodeCredential string
	if cr.ZCode {
		zcodeCredential = cr.ID
	} else if tr != nil && tr.cred.ZCode {
		zcodeCredential = tr.cred.ID
	}
	if zcodeCredential != "" && alrt.NormalizeKind(rc.kind) != alrt.KindIndex {
		soulCleanup()
		return nil, errors.New("ZCode 登录仅支持内置执行者，请切换执行者")
	}
	if rc.pick != nil && rc.pick.Effort != "" {
		s.SetEffortFor(cr.ID, model, rc.pick.Effort) // this launch's copy
	}
	effort, tuning := a.tuning(s, cr, model, tr)
	search, searchFP := a.webSearchEnv(s, rc.kind)
	return a.ensure(ctx, alrt.LaunchSpec{
		Workspace: rc.workspace,
		Kind:      rc.kind, Command: rc.command, Args: rc.args, RouteGeneration: rc.routeGeneration,
		Profile: prof, Cwd: cwd, Dir: dir, Worktree: wtName, Provider: provider, Model: model, ReasoningEffort: effort,
		Pick:      rc.pickKey(),
		BotMemory: memory,
		// The tool model, its credential and the SOUL hash are in the tuning:
		// a change restarts an idle runtime, even to a credential of the same model;
		// so is the web search chosen.
		Tuning:            effort + "\n" + strings.Join(tuning, "\n") + tr.fingerprint() + "\nsoul:" + soulHash + searchFP + proxy.Fingerprint() + rc.projectTuning,
		Redact:            a.RedactProjectSecrets,
		Credential:        credID,
		ChatGPTCredential: chatGPTCredential,
		ZCodeCredential:   zcodeCredential,
		Permission:        rc.permission,
		PermissionMax:     rc.permissionMax,
		// Plugin variables first: the credentials always win.
		Env:           append(append(append(append(append([]string(nil), extra...), soulEnv...), tuning...), search...), env...),
		HostEnv:       hostEnv,
		OnCleanup:     soulCleanup,
		ClearProxyEnv: true,
	})
}

// Targets are workspace kinds; a plugin is available before any dsh profile
// exists. Attached organisation plugins also belong to their own workspaces.
func (a *App) pluginPackageDirs(prof string) (string, error) {
	recs, err := a.Plugins.List()
	if err != nil {
		return "", err
	}
	kind, err := a.pluginWorkspaceKind(prof)
	if err != nil {
		return "", err
	}
	slices.SortStableFunc(recs, func(left, right host.Installed) int { return left.InstalledAt.Compare(right.InstalledAt) })
	var dirs []string
	for _, rec := range recs {
		if !pluginEnabled(rec, kind) {
			continue
		}
		dir := a.Plugins.PackageDir(rec)
		if dir == "" {
			continue
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		dirs = append(dirs, abs)
	}
	return strings.Join(dirs, string(os.PathListSeparator)), nil
}

// PluginReadDirsEnv lists the plugin package directories a native executor
// may read (its runtime adapter makes them readable and not writable).
const PluginReadDirsEnv = "ALCOVE_PLUGIN_READ_DIRS"

// pluginSkillRoots is pluginSkillDirs for a native executor, and the
// package directories those skills live in.
func (a *App) pluginSkillRoots(prof string, coding bool) (skillDirs, readDirs string, err error) {
	skillDirs, err = a.pluginSkillDirs(prof, coding)
	if err != nil || skillDirs == "" {
		return "", "", err
	}
	recs, err := a.Plugins.List()
	if err != nil {
		return "", "", err
	}
	var roots []string
	for _, rec := range recs {
		root := a.Plugins.PackageDir(rec)
		if root == "" || len(rec.SkillDirs) == 0 {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		for _, dir := range filepath.SplitList(skillDirs) {
			if rel, err := filepath.Rel(abs, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				roots = append(roots, abs)
				break
			}
		}
	}
	if own, err := a.builtinSkillDir(prof); err == nil && own != "" {
		roots = append(roots, own)
	}
	return skillDirs, strings.Join(roots, string(filepath.ListSeparator)), nil
}

func (a *App) pluginSkillDirs(prof string, coding bool) (string, error) {
	dirs, err := a.pluginSkillDirList(prof, true, coding)
	if err != nil {
		return "", err
	}
	return strings.Join(dirs, string(filepath.ListSeparator)), nil
}

// pluginSkillDirList are the skill folders of the plugins enabled for
// profile prof, by plugin name; warn logs an entry that is unavailable
// (a launch does, the 「/」 menu reading them each time it opens does not).
// A coding task's executor also gets pstack's whatever the profile (ADR
// 0011 决定 7): Mason's brief starts with its /poteto-mode, in an
// organisation workspace too, while the organisation's other tasks keep
// their own list. So does the brain of a bot that gives out coding work.
func (a *App) pluginSkillDirList(prof string, warn, coding bool) ([]string, error) {
	recs, err := a.Plugins.List() // sorted by plugin name
	if err != nil {
		return nil, err
	}
	kind, err := a.pluginWorkspaceKind(prof)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, rec := range recs {
		if !pluginEnabled(rec, kind) && !(coding && rec.Name == pstackPlugin && !rec.Incomplete) {
			continue
		}
		root := a.Plugins.PackageDir(rec)
		if root == "" {
			continue
		}
		for _, rel := range rec.SkillDirs {
			dir, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(rel, `\`, "/"))))
			if err == nil {
				var fi os.FileInfo
				fi, err = os.Stat(dir)
				if err == nil && !fi.IsDir() {
					err = errors.New("not a directory")
				}
			}
			if err != nil {
				if warn {
					a.pluginLog(rec.Name, "warn", fmt.Sprintf("profile %s: skillDirs entry %q unavailable: %v", prof, rel, err))
				}
				continue
			}
			dir, err = a.pluginSkillDirOn(rec.Name, dir)
			if err != nil {
				if warn {
					a.pluginLog(rec.Name, "warn", fmt.Sprintf("profile %s: skills of %q: %v", prof, rel, err))
				}
				continue
			}
			if dir == "" {
				continue // every skill of it is turned off
			}
			dirs = append(dirs, dir)
		}
	}
	// Alcove's own come last: a plugin's or the user's skill of the same
	// name is the one loaded. A conversation does without them sooner than
	// it does not start.
	own, err := a.builtinSkillDir(prof)
	if err != nil && warn {
		a.pluginLog("host", "warn", fmt.Sprintf("profile %s: built-in skills: %v", prof, err))
	}
	if err == nil && own != "" {
		dirs = append(dirs, own)
	}
	return dirs, nil
}

// ensure starts (or returns) the runtime spec describes. The user switched
// model or credential, retuned it, or a plugin changed its skill folders, since a runtime of the same owner
// started: an idle one restarts on the new spec (sessions resume from
// disk); a busy one keeps it until its sessions are done, and so does one
// held for a page the pane shows (PaneShows), until the page goes.
func (a *App) ensure(ctx context.Context, spec alrt.LaunchSpec) (*alrt.Process, error) {
	// The key carries the tier: a task at a tier of its own runs a process
	// of its own (ADR 0018), and looking the runtime up without it missed
	// exactly those, so the comparisons below never ran for them and a
	// switch of model or credential kept the old process (and the old
	// model) running.
	spec.Session = autoLane(ctx)
	k := spec.Key()
	if p := a.Runtimes.Get(k); p != nil && p.Spec.Owner == spec.Owner &&
		p.Spec.RouteGeneration == spec.RouteGeneration && p.Spec.ReadOnly == spec.ReadOnly &&
		(p.Spec.Credential != spec.Credential || p.Spec.Provider != spec.Provider || p.Spec.Model != spec.Model || p.Spec.Tuning != spec.Tuning ||
			envValue(p.Spec.Env, "ALCOVE_PLUGIN_SKILL_DIRS") != envValue(spec.Env, "ALCOVE_PLUGIN_SKILL_DIRS") ||
			envValue(p.Spec.HostEnv, "ALCOVE_PLUGIN_SKILL_DIRS") != envValue(spec.HostEnv, "ALCOVE_PLUGIN_SKILL_DIRS") ||
			envValue(p.Spec.HostEnv, "ALCOVE_PLUGIN_PACKAGES") != envValue(spec.HostEnv, "ALCOVE_PLUGIN_PACKAGES") ||
			envValue(p.Spec.Env, MCPConfigEnv) != envValue(spec.Env, MCPConfigEnv)) && !p.Busy() && !p.Held() {
		p.Stop(0)
	} else if p != nil && p.Spec.Owner != spec.Owner {
		// Whose route it runs on changed (a plugin claimed or gave back a
		// runtime it starts): busy or not, it may not go on on the old one.
		p.Stop(0)
	}
	if spec.BotMemory.TaskHome == "" {
		a.chatLaunch(ctx, &spec)
		spec.HostEnv = append(spec.HostEnv[:len(spec.HostEnv):len(spec.HostEnv)], a.CLIEnv()...)
	}
	return a.Runtimes.Ensure(ctx, spec)
}

// toolRoute is the tool model a runtime on main runs, and the variables of
// its credential when that is another one; nil when there is none to run:
// none chosen, its credential deleted, or one of main's service
// (ToolConflict), as after the default credential changed.
func (a *App) toolRoute(s Settings, main credentials.Credential) (*toolRoute, []string) {
	id := s.ToolModel.Credential
	if id == "" {
		return nil, nil
	}
	tc, err := a.Creds.Get(id)
	if err != nil || ToolConflict(main, tc) {
		return nil, nil
	}
	model := s.ToolModel.Model
	// A custom service serves the one model it is set to (ALCOVE_CUSTOM_MODEL).
	if model == "" || tc.Provider == credentials.Custom {
		model = credentials.ModelOf(tc)
	}
	if tc.ID == main.ID {
		return &toolRoute{cred: tc, model: model}, nil
	}
	_, _, env, err := a.Creds.LaunchEnv(id)
	if err != nil {
		return nil, nil
	}
	return &toolRoute{cred: tc, model: model}, env
}

// toolRoute is the credential (whose Provider is the route) and model of a
// runtime's tool model.
type toolRoute struct {
	cred  credentials.Credential
	model string
}

// fingerprint is the tool credential's id for LaunchSpec.Tuning, which
// ALCOVE_TOOL_MODEL alone leaves out: two credentials of one service and
// model differ only in their key. "" without a tool model.
func (t *toolRoute) fingerprint() string {
	if t == nil {
		return ""
	}
	return "\ntool-credential:" + t.cred.ID
}

// ModelInfo is what a runtime on cr's route knows of model: the bundled
// catalog's facts, overlaid with the window and reasoning efforts cr's
// service advertised (ReportedContext / ReportedEfforts) and any per-model
// user override (Efforts).
func (a *App) ModelInfo(cr credentials.Credential, model string) catalog.Model {
	m, _ := a.Catalog.Lookup(cr.Provider, model)
	if n := cr.ReportedContext[model]; n > 0 {
		m.Context, m.Max = n, n
	}
	if eff, ok := cr.ReportedEfforts[model]; ok {
		m.Efforts = catalog.NormalizeEfforts(eff)
	}
	if eff, ok := cr.Efforts[model]; ok {
		m.Efforts = catalog.NormalizeEfforts(eff)
	}
	return m
}

func modelEffortKey(credID, model string) string {
	if credID == "" {
		return model
	}
	return credID + "/" + model
}

// EffortFor returns the remembered reasoning effort for (credID, model),
// falling back to the legacy global ReasoningEffort when none is stored.
func (s Settings) EffortFor(credID, model string) string {
	if s.ModelEfforts != nil {
		if v, ok := s.ModelEfforts[modelEffortKey(credID, model)]; ok {
			return v
		}
	}
	return s.ReasoningEffort
}

// SetEffortFor records effort for (credID, model) and updates the global
// ReasoningEffort field for compatibility with older clients.
func (s *Settings) SetEffortFor(credID, model, effort string) {
	s.ReasoningEffort = effort
	if model == "" {
		return
	}
	next := make(map[string]string, len(s.ModelEfforts)+1)
	for k, v := range s.ModelEfforts {
		next[k] = v
	}
	next[modelEffortKey(credID, model)] = effort
	s.ModelEfforts = next
}

// ContextCaps are the context sizes offered besides a model's own
// windows, in tokens: a few, each about twice the one before, so that the
// menu stays short.
var ContextCaps = []int{64000, 128000, 256000, 500000}

// ContextSizes are the sizes offered for m's context on cr, smallest
// first: 0 follows the runtime's window (ModelInfo: the one the service
// states, else the catalog's), then the caps below the widest a catalog
// states, and that widest when it is past the window. A cap within a
// quarter of the window or the widest is left out, as is the window
// itself: 自动 already is it. The cap chosen on cr stays in the list even
// when it is not offered (any more), so a menu shows what was chosen.
func ContextSizes(cr credentials.Credential, m catalog.Model) (sizes []int, cur int) {
	sizes = []int{0}
	if m.Max > m.Context {
		sizes = append(sizes, m.Max)
	}
	for _, n := range ContextCaps {
		if n < m.Max && !near(n, m.Context) && !near(n, m.Max) {
			sizes = append(sizes, n)
		}
	}
	cur = max(0, cr.Context[m.ID])
	sizes = append(sizes, cur)
	slices.Sort(sizes)
	return slices.Compact(sizes), cur
}

// near reports whether n is within a quarter of w either way.
func near(n, w int) bool { return w > 0 && n*5 > w*4 && n*4 < w*5 }

// served is model as a runtime on cr's route runs it, in its window
// (ModelInfo) until a cap changes it.
func (a *App) served(cr credentials.Credential, model string) servedModel {
	base, _ := a.Catalog.Lookup(cr.Provider, model)
	m := a.ModelInfo(cr, model)
	return servedModel{route: cr.Provider, model: m, base: base.Context, window: m.Context}
}

// tuning is how the settings reach a runtime of model on cr's route (cr's
// Provider): the reasoning effort it takes (none when the model takes no
// such effort), and the variables the runtime reads (the compaction
// settings, a route patch, the default model) and the tool model (tool, if
// any) a plugin's engine reads. cr's Context is the cap chosen for the
// model, its ReportedContext the window its service states (ModelInfo); an
// org route passes a bare Credential, with neither.
func (a *App) tuning(s Settings, cr credentials.Credential, model string, tool *toolRoute) (effort string, env []string) {
	route := cr.Provider
	main := a.served(cr, model)
	if want := s.EffortFor(cr.ID, model); main.model.Supports(want) {
		effort = want
	}
	// A cap past the runtime's window, up to the widest a catalog states,
	// widens it; one below scales the compaction ratios, so a conversation
	// is compacted before it outgrows the cap.
	scale := 1.0
	switch limit := cr.Context[model]; {
	case limit > main.window && limit <= main.model.Max:
		main.window = limit
	case limit > 0 && main.window > 0 && limit < main.window:
		scale = float64(limit) / float64(main.window)
	}
	served := []servedModel{main}
	if tool != nil {
		served = append(served, a.served(tool.cred, tool.model))
		b, _ := json.Marshal(map[string]string{"provider": tool.cred.Provider, "model": tool.model})
		env = append(env, "ALCOVE_TOOL_MODEL="+string(b))
	}
	if patches := a.routePatches(served); len(patches) > 0 {
		b, _ := json.Marshal(patches)
		env = append(env, "ALCOVE_ROUTE_PATCH="+string(b))
	}
	pct := s.Compaction.Threshold
	if pct <= 0 || pct >= 100 {
		pct = DefaultThreshold
	}
	cfg, _ := json.Marshal(map[string]any{
		"auto":           !s.Compaction.Off,
		"thresholdRatio": float64(pct) / 100 * scale,
		// compaction-basic's default verbatim tail, kept under the cap.
		"retainRatio": 0.16 * scale,
	})
	// Agents the runtime makes on its own (a plugin's engine, subagents)
	// take dsh's default model; the bridge sets it to this route.
	def := map[string]string{"provider": route, "model": model}
	if effort != "" {
		def["reasoningEffort"] = effort
	}
	b, _ := json.Marshal(def)
	return effort, append(env, "ALCOVE_COMPACTION="+string(cfg), "ALCOVE_DEFAULT_MODEL="+string(b))
}

// servedModel is a model a runtime runs on route, in a window of window
// tokens; base is the window the runtime gives it unless told (the bundled
// catalog's).
type servedModel struct {
	route  string
	model  catalog.Model
	base   int
	window int
}

// routePatches is what each route needs to serve its models (the
// conversation's, and the tool model's). pi-ai serves only the models its
// catalog lists: a route with another one the service offers gets a models
// list, which replaces the served catalog, so it names every model the
// runtime runs there (an entry takes its catalog's facts, by id) with any
// widened window on its entry; otherwise a widened window is a
// modelOverrides entry. dsh-llm-pi-ai takes one or the other, not both.
func (a *App) routePatches(served []servedModel) map[string]map[string]any {
	patches := map[string]map[string]any{}
	for _, sm := range served {
		route := sm.route
		if patches[route] != nil {
			continue
		}
		var on []servedModel
		declare := false
		for _, o := range served {
			if o.route == route && !slices.ContainsFunc(on, func(x servedModel) bool { return x.model.ID == o.model.ID }) {
				on = append(on, o)
				declare = declare || (!o.model.Listed && a.Catalog.Routes(route))
			}
		}
		if declare {
			var models []any
			for _, o := range on {
				entry := map[string]any{"id": o.model.ID}
				if o.window != o.base {
					entry["contextWindow"] = o.window
				}
				models = append(models, entry)
			}
			patches[route] = map[string]any{"models": models}
			continue
		}
		overrides := map[string]any{}
		for _, o := range on {
			if o.window != o.base {
				overrides[o.model.ID] = map[string]any{"contextWindow": o.window}
			}
		}
		if len(overrides) > 0 {
			patches[route] = map[string]any{"modelOverrides": overrides}
		}
	}
	return patches
}

// ensureForPlugin is runtime.ensure for sidecars with the background
// capability. A plugin may only run profiles it was installed into that are
// not workspace profiles, e.g. "daily".
func (a *App) ensureForPlugin(ctx context.Context, plugin, prof, cwd, kind, generation string, env []string, personalCtx bool) (sidecar.RuntimeHandle, error) {
	var handle sidecar.RuntimeHandle
	recs, err := a.Plugins.List()
	if err != nil {
		return handle, err
	}
	allowed := false
	for _, r := range recs {
		if r.Name != plugin || r.Incomplete {
			continue
		}
		for _, p := range r.Targets {
			if p == prof && p != workspace.Personal && !strings.HasPrefix(p, "ws-") {
				allowed = true
			}
		}
	}
	if !allowed {
		return handle, fmt.Errorf("%w: %s may not run profile %q", sidecar.ErrNotPermitted, plugin, prof)
	}
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() || !filepath.IsAbs(cwd) {
		return handle, fmt.Errorf("runtime.ensure: %q is not an existing absolute directory", cwd)
	}
	rc := runtimeCmd{kind: kind, routeGeneration: generation, botBrain: true}
	handle.Kind = kind
	switch kind {
	case alrt.KindIndex:
		if a.cfg.IndexBin == "" || a.cfg.Node == "" {
			return handle, &jsonrpc.Error{Code: -32021, Message: "内置执行者运行时未配置"}
		}
		handle.Home = filepath.Join(cwd, ".alcove-index")
		rc.command = a.cfg.Node
		rc.args = []string{a.cfg.IndexBin, "--home", handle.Home}
	case "dsh":
		provider, ok := a.Runtimes.Provider(kind)
		if !ok {
			return handle, &jsonrpc.Error{Code: -32021, Message: "内置执行者未安装或尚未就绪"}
		}
		rc.command, rc.args = provider.Command, slices.Clone(provider.Args)
		env = append(slices.Clone(provider.Env), env...)
	default:
		return handle, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unsupported runtime kind"}
	}
	// Another plugin may hold this runtime: an organisation's, say, for the
	// daily bot of a member. It then runs on that plugin's route or not at
	// all (claims.go).
	hooks := a.Sidecars.LaunchHooks(ctx, sidecar.LaunchContext{Plugin: plugin, Profile: prof, Cwd: cwd})
	owner, err := a.runtimeOwner(prof, cwd, hooks)
	if err != nil {
		return handle, err
	}
	var route *sidecar.Provider
	if owner != "" {
		pr := hooks.Providers[owner]
		env = append(hooks.EnvFor(owner), env...)
		ownerEnv := hooks.EnvBy[owner]
		if envValue(ownerEnv, "PRECINCT_GATEWAY_URL") != "" {
			env = append(env, orgCustomEnv(ownerEnv, pr.Model)...)
			pr.Route = "custom"
		}
		rc.readOnly = envValue(ownerEnv, "PRECINCT_READ_ONLY") == "1"
		if rc.readOnly {
			if kind != alrt.KindIndex {
				// Only the legacy executor gets here: Index keeps to
				// read-only, it does not.
				return handle, orgRefusal(readOnlyRefusal(executorTitle(kind, "", "")))
			}
			env = append(env, "ALCOVE_READ_ONLY=1")
		}
		route = &pr
	} else if personalCtx {
		// The assistant's personal bot reads 关于我 like a personal
		// workspace (ADR 0010 decision 4); a runtime an organisation holds
		// never does, whatever the plugin asked.
		env = append(env, PersonalHomeEnv+"="+a.Layout.PersonalHome())
	}
	if owner == "" {
		// A bot's brain runs on the model its owner picked for it.
		rc.botModel = a.pluginBotModel(plugin, prof, cwd)
	}
	if a.givesOutCode(cwd) {
		ctx = withCodingTask(ctx)
	}
	if w, werr := a.Workspaces.ByDir(cwd); werr == nil && w != nil {
		if w.Isolation != nil {
			return handle, sidecar.ErrNotPermitted
		}
		projectEnv, tuning, serr := a.projectSecretLaunch(ctx, w.ID)
		if serr != nil {
			if env, oldTuning, ok := a.runningProjectLaunch(w, kind, nil); ok {
				projectEnv, tuning, serr = env, oldTuning, nil
			} else {
				return handle, serr
			}
		}
		rc.projectEnv, rc.projectTuning = projectEnv, tuning
	}
	if plugin == dailyBrain && filepath.Clean(cwd) == filepath.Join(a.Layout.Root, "bot") {
		// The daily assistant's main session is Index herself; bot brains in
		// their own folders keep their own personas.
		ctx = withStewardSoul(ctx)
	}
	p, err := a.launchWith(ctx, rc, prof, cwd, env, route, owner, owner == "", "", "", false)
	if err != nil {
		return handle, err
	}
	a.sessions.mu.Lock()
	defer a.sessions.mu.Unlock()
	if p.Spec.Owner != owner || !a.livePluginRuntime(p) {
		return handle, sidecar.ErrNotPermitted
	}
	if a.sessions.handles == nil {
		a.sessions.handles = make(map[runtimeGrant]*alrt.Process)
	}
	a.sessions.handles[runtimeGrant{plugin, p.ID}] = p
	handle.ID = p.ID
	return handle, nil
}

func (a *App) workspaceEpoch(id string) uint64 {
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	return a.wsEpoch[id]
}

func (a *App) bumpWorkspaceEpochLocked(id string) {
	if a.wsEpoch == nil {
		a.wsEpoch = map[string]uint64{}
	}
	a.wsEpoch[id]++
}

// attachWorkspace is workspace.attach: plugin becomes the workspace's owner
// and its package joins the workspace profile. A runtime already open is
// stopped, so the next open uses the owner's route.
func (a *App) attachWorkspace(ctx context.Context, plugin, id string) error {
	if plugin == workspace.Personal {
		// The owner "personal" means unowned; a plugin by that name could
		// otherwise attach and run on the personal credential.
		return fmt.Errorf("%w: a plugin named %q cannot own workspaces", sidecar.ErrNotPermitted, plugin)
	}
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	w, err := a.Workspaces.Find(id)
	if err != nil {
		return err
	}
	if w.Isolation != nil {
		return sidecar.ErrNotPermitted
	}
	if o := w.OwnerName(); o != workspace.Personal && o != plugin {
		return fmt.Errorf("%w: workspace %s belongs to %s", sidecar.ErrNotPermitted, w.ID, o)
	}
	a.bumpWorkspaceEpochLocked(id)
	a.Runtimes.StopWorkspace(w.Profile, w.Dir)
	return a.Workspaces.SetOwner(id, plugin)
}

// detachWorkspace is workspace.detach: the workspace goes back to personal
// and the package leaves its profile (unless the plugin is installed into
// every personal workspace anyway). Unknown workspaces are fine.
func (a *App) detachWorkspace(ctx context.Context, plugin, id string) error {
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	w, err := a.Workspaces.Find(id)
	if errors.Is(err, workspace.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if o := w.OwnerName(); o != plugin {
		if o == workspace.Personal {
			return nil
		}
		return fmt.Errorf("%w: workspace %s belongs to %s", sidecar.ErrNotPermitted, w.ID, o)
	}
	a.bumpWorkspaceEpochLocked(id)
	if a.Layers.Leftover(id) {
		// The plugin's purge did not finish (it crashed while deleting
		// the folder): the org's session layers go now (ADR 0015 决定 8).
		if err := a.purgeLayers(ctx, w); err != nil {
			a.pluginLog("layers", "error", fmt.Sprintf("purging the session layers of %s on detach: %v", id, err))
		}
	}
	a.Runtimes.StopWorkspace(w.Profile, w.Dir)
	if err := a.Workspaces.SetOwner(id, workspace.Personal); err != nil {
		return err
	}
	a.exportRemove(id)
	return nil
}

// InstallPlugin installs a checked plan and starts its sidecar.
func (a *App) InstallPlugin(ctx context.Context, plan *host.Plan) (*host.Installed, error) {
	defer a.prunePluginVersions()
	if plan.Replaces != nil {
		// An update: the old sidecar and the runtimes of the plugin's own
		// profiles stop while the versions are swapped.
		name := plan.Replaces.Name
		a.Sidecars.Stop(ctx, name)
		a.stopOwnRuntimes(name)
		rec, err := a.Plugins.Install(ctx, plan)
		// Whatever is installed now, new or put back, runs again.
		if recs, lerr := a.Plugins.List(); lerr == nil {
			for _, r := range recs {
				if r.Name == name && !r.Incomplete && r.Sidecar != "" {
					a.Sidecars.Start(context.WithoutCancel(ctx), a.sidecarSpec(r))
				}
			}
		}
		return rec, err
	}
	rec, err := a.Plugins.Install(ctx, plan)
	if err != nil {
		return nil, err
	}
	a.markRuntimeAutoInstall(*rec)
	if rec.Sidecar != "" {
		a.Sidecars.Start(ctx, a.sidecarSpec(*rec))
	}
	return rec, nil
}

// UninstallPlugin stops its sidecar, then removes the package everywhere.
func (a *App) UninstallPlugin(ctx context.Context, name string) error {
	a.clearRuntimeAutoInstall(name)
	a.Sidecars.Stop(ctx, name)
	a.stopOwnRuntimes(name)
	// Secrets go first: if the credential store refuses, the plugin stays
	// installed and uninstalling again retries the cleanup.
	if err := a.forgetPluginSecrets(name); err != nil {
		return fmt.Errorf("remove %s's secrets: %w", name, err)
	}
	a.pluginChan.forget(name)
	if err := a.Plugins.Uninstall(ctx, name); err != nil {
		return err
	}
	a.prunePluginVersions()
	return nil
}

// stopOwnRuntimes stops the runtimes plugin name ran in its own profiles
// (e.g. daily), not workspace ones.
func (a *App) stopOwnRuntimes(name string) {
	recs, _ := a.Plugins.List()
	own := map[string]bool{}
	for _, r := range recs {
		if r.Name == name {
			for _, p := range r.Targets {
				if !strings.HasPrefix(p, "ws-") {
					own[p] = true
				}
			}
		}
	}
	// Keys includes starts still in progress (Stop waits for them).
	for _, k := range a.Runtimes.Keys() {
		if own[k.Profile] {
			a.Runtimes.Stop(k)
		}
	}
}

// Settings reads settings.json.
func (a *App) Settings() (Settings, error) {
	var s Settings
	err := fsutil.ReadJSON(a.Layout.Settings(), &s)
	return s, err
}

// migrateModel moves the model versions before 0.1 kept in settings.json
// onto the credential they ran it with (the default one, else the first):
// credentials now carry their own model.
func (a *App) migrateModel() error {
	var legacy struct {
		Model string `json:"model"`
	}
	if err := fsutil.ReadJSON(a.Layout.Settings(), &legacy); err != nil || legacy.Model == "" {
		return err
	}
	s, err := a.Settings()
	if err != nil {
		return err
	}
	id := s.DefaultCredential
	if id == "" {
		list, err := a.Creds.List()
		if err != nil || len(list) == 0 {
			return err // no credential yet: keep the model for when one exists
		}
		id = list[0].ID
	}
	cr, err := a.Creds.Get(id)
	if err != nil {
		return err
	}
	if cr.Model == "" {
		if err := a.Creds.SetModel(id, legacy.Model); err != nil {
			return err
		}
	}
	return a.SaveSettings(s) // Settings has no model field: this drops it
}

// SaveSettings writes settings.json.
func (a *App) SaveSettings(s Settings) error {
	if err := s.NetworkProxy.Validate(); err != nil {
		return err
	}
	a.botMemoryMu.Lock()
	a.mu.Lock()
	err := fsutil.WriteJSON(a.Layout.Settings(), s, 0o600)
	a.mu.Unlock()
	if err == nil && a.Runtimes != nil {
		shared := s.Bots.Memory == BotMemoryShared
		var stopping sync.WaitGroup
		for _, runtime := range a.Runtimes.List() {
			if process := a.Runtimes.Get(runtime.Key); process != nil && process.Spec.BotMemory.Enabled() && process.Spec.BotMemory.Shared != shared {
				stopping.Go(func() { _ = process.Stop(0) })
			}
		}
		stopping.Wait()
		a.applyIdleStop(s.Chat)
	}
	a.botMemoryMu.Unlock()
	if err == nil && s.Bots.ManualReview {
		a.grantsMu.Lock()
		a.choices = nil
		a.grantsMu.Unlock()
	}
	if err == nil {
		a.applyMore(s.More)
		if v := s.Voice.Normalized(); !v.Enabled || v.Engine != speech.EngineLocal || v.KeepModelMinutes == 0 {
			speech.UnloadModel()
		}
	}
	if err == nil && a.Mesh != nil {
		if s.Remote.Disabled {
			a.StopWebClient()
		}
		a.Mesh.Configure(context.Background(), !s.Remote.Disabled, s.Remote.RelayAddr)
		a.Mesh.ConfigureNetwork(s.Remote.Punch, s.Remote.AccountLocalOnly, s.Remote.SignalURL)
	}
	return err
}

func (a *App) pluginLog(plugin, level, msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(filepath.Join(a.Layout.Logs(), "plugins.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(map[string]string{"plugin": plugin, "level": level, "msg": netproxy.Redact(a.RedactProjectSecrets(msg))})
	f.Write(append(b, '\n'))
}

// runtimeProviders reports the runtimes a task may select (sidecar
// runtime.providers): all registered providers with their readiness, and
// whether local execution is enabled.
func (a *App) runtimeProviders() sidecar.RuntimeProvidersResult {
	localEnabled := true
	if a.Runtimes.LocalEnabled != nil {
		localEnabled = a.Runtimes.LocalEnabled()
	}
	providers := a.Runtimes.Providers()
	out := make([]sidecar.RuntimeProviderInfo, 0, len(providers))
	for _, info := range providers {
		out = append(out, sidecar.RuntimeProviderInfo{
			Kind: info.Kind, Title: info.Title, Mode: info.Mode,
			ReadOnly: info.ReadOnly, Ready: info.Ready, Builtin: info.Builtin,
		})
	}
	return sidecar.RuntimeProvidersResult{LocalEnabled: localEnabled, Providers: out}
}

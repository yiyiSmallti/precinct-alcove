package mesh

import (
	"encoding/json"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/review"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termmarks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// RPC method names for alcove-remote/1 (over alcove-e2ee/1).
const (
	MethodPushRegister       = "remote.push.register"
	MethodSnapshot           = "remote.snapshot"
	MethodPing               = "remote.ping"
	MethodTranscriptGet      = "remote.transcript.get"
	MethodWorkspaceCreate    = "remote.workspace.create"
	MethodWorkspaceRemove    = "remote.workspace.remove"
	MethodWorkspaceRename    = "remote.workspace.rename"
	MethodDirs               = "remote.fs.dirs"
	MethodTaskSend           = "remote.task.send"
	MethodTaskGTD            = "remote.task.gtd"
	MethodTaskCancel         = "remote.task.cancel"
	MethodApprovalAnswer     = "remote.approval.answer"
	MethodQuestionAnswer     = "remote.question.answer"
	MethodTaskAskAnswer      = "remote.taskAsk.answer"
	MethodRuntimeStop        = "remote.runtime.stop"
	MethodRuntimePin         = "remote.runtime.pin"
	MethodSettingsSave       = "remote.settings.save"
	MethodCredentialAdd      = "remote.credential.add"
	MethodCredentialRemove   = "remote.credential.remove"
	MethodCredentialDefault  = "remote.credential.setDefault"
	MethodCredentialSetModel = "remote.credential.setModel"
	// MethodCredentialSetContext sets how much context a model of a
	// credential gets before conversations are compacted.
	MethodCredentialSetContext = "remote.credential.setContext"
	MethodSoulSave             = "remote.soul.save"
	MethodPluginRestart        = "remote.plugin.restart"
	MethodPluginUninstall      = "remote.plugin.uninstall"
	// Bots and the board (ADR 0012): a message to a bot whose home is the
	// called device, its conversation history, and cards made or changed there.
	MethodBotSend    = "remote.bot.send"
	MethodBotHistory = "remote.bot.history"
	MethodCardCreate = "remote.card.create"
	MethodCardUpdate = "remote.card.update"
	// MethodBotAction is a click on a card in a bot's conversation (the
	// coding bot's 开工 / 退回) made on another device than the bot's home.
	MethodBotAction = "remote.bot.action"
	// Group chats (rooms) as a phone sees them: the list, one room's recent
	// messages, a message to its members, and the owner's controls over its
	// replies and pauses. Every field is omitempty so a phone written before
	// a later addition still decodes the answer.
	MethodRoomList         = "remote.room.list"
	MethodRoomHistory      = "remote.room.history"
	MethodRoomSend         = "remote.room.send"
	MethodRoomStop         = "remote.room.stop"
	MethodRoomSetPaused    = "remote.room.setPaused"
	MethodRoomConfirmPoint = "remote.room.confirmPoint"
	// A card's hands on the called device (ADR 0012 design 4): a sandbox
	// for a bot whose home is the caller, the executors it starts there,
	// and what the called device holds for the caller's cards. The
	// executors of a card stop through remote.task.cancel with cardId.
	MethodSandboxOpen  = "remote.sandbox.open"
	MethodSandboxExec  = "remote.sandbox.exec"
	MethodSandboxRead  = "remote.sandbox.fs.read"
	MethodSandboxWrite = "remote.sandbox.fs.write"
	MethodSandboxList  = "remote.sandbox.fs.list"
	MethodSandboxClose = "remote.sandbox.close"
	MethodTaskStart    = "remote.task.start"
	MethodHandsList    = "remote.hands.list"
	MethodHandEnded    = "remote.hand.ended"
	// Terminal sessions (ADR 0014 phase 3): read-only raw terminal mirror.
	MethodTerminalWatch = "remote.terminal.watch"
	// MethodTerminalStart opens a terminal session on a host that runs them
	// itself (alcove --host, ADR 0017 第 2 期).
	MethodTerminalStart = "remote.terminal.start"
	// MethodTerminalResume opens again a session the resident host ran.
	MethodTerminalResume = "remote.terminal.resume"
	// MethodTerminalInput is keys typed into a window's view of it.
	MethodTerminalInput = "remote.terminal.input"
	// A coding card's executors on the called device (ADR 0012 B6, ADR 0011
	// 设计 3 "同名远端调用"): the brain's next turn or cancel for one of
	// them, and the worktree delivery (commit, restore, publish, pr.status)
	// done there with that device's git credentials. remote.hand.idle goes
	// the other way: the device tells the card's home that an executor's
	// turn ended, with its last answer.
	MethodTaskInput = "remote.task.input"
	MethodWorktree  = "remote.worktree"
	MethodHandIdle  = "remote.hand.idle"

	// ADR 0019 第 1 期: what the window can do with panel tasks and diffs.
	MethodTaskAction        = "remote.task.action"
	MethodDiffGet           = "remote.diff.get"
	MethodReviewList        = "remote.review.list"
	MethodReviewSend        = "remote.review.send"
	MethodTaskPermissionSet = "remote.task.permission.set"
	// MethodDeepLink hands an alcove:// link a window got to the plugins
	// of the resident host it is attached to.
	MethodDeepLink = "remote.deeplink"
	// MethodPluginUIAction and MethodPluginInbox carry a window's plugin
	// clicks and messages to the resident host's plugins.
	MethodPluginUIAction = "remote.plugin.uiAction"
	MethodPluginInbox    = "remote.plugin.inbox"
	// MethodUIList is the resident host's plugin UI, for a window that
	// attaches; NotifyUI pushes each change after.
	MethodUIList = "remote.ui.list"
	// MethodPluginInstallFile installs a plugin package at a path on this
	// computer in the resident host (its window picked and showed it).
	MethodPluginInstallFile = "remote.plugin.installFile"
	// MethodPluginPrepareFile checks the package at a path in the resident
	// host and keeps that snapshot for installFile, named by its digest.
	MethodPluginPrepareFile = "remote.plugin.prepareFile"
	// MethodPluginDiscard lets go of a snapshot prepareFile kept.
	MethodPluginDiscard = "remote.plugin.discard"
	// MethodPluginSecretSet keeps a plugin form's secret in the resident
	// host's store, where its plugin reads it.
	MethodPluginSecretSet = "remote.plugin.secret.set"
	NotifyUI              = "remote.ui"
	// MethodPluginSaveHook asks the resident host's plugins about a file a
	// window's editor is about to save.
	MethodPluginSaveHook = "remote.plugin.saveHook"
	// ADR 0019 决定 3: a plugin's task handed to another device.
	MethodDispatchStart = "remote.dispatch.start"
	MethodDispatchWait  = "remote.dispatch.wait"
	// MethodDispatchPrompt and MethodDispatchCancel are the sending
	// plugin's follow-ups and stop for a task it handed over.
	MethodDispatchPrompt = "remote.dispatch.prompt"
	MethodDispatchCancel = "remote.dispatch.cancel"

	// MethodRuntimeCommands lists the 「/」 commands a task's composer on
	// the called device offers: its runtime's own and the skills a
	// `/name` loads there.
	MethodRuntimeCommands = "remote.runtime.commands"

	// Remote Desktop (screen sharing + synced audio + mouse/keyboard control).
	// Direct and P2P remain preferred, while relay is available for testing.
	MethodScreenList     = "remote.screen.list"
	MethodScreenStart    = "remote.screen.start"
	MethodScreenStop     = "remote.screen.stop"
	MethodScreenKeyframe = "remote.screen.keyframe"
	MethodScreenInput    = "remote.screen.input"
	// The windows a viewer can choose to see alone.
	MethodScreenWindows = "remote.screen.windows"
	MethodScreenFocus   = "remote.screen.focus"
	// The clipboard of the computer being viewed, for its viewer.
	MethodScreenClipboardGet = "remote.screen.clipboard.get"
	MethodScreenClipboardSet = "remote.screen.clipboard.set"

	// Server -> Controller push notifications.
	NotifyEvent            = "remote.event"
	NotifyRuntimeExit      = "remote.runtimeExit"
	NotifyApprovalNew      = "remote.approval.new"
	NotifyApprovalResolved = "remote.approval.resolved"
	NotifyQuestionNew      = "remote.question.new"
	NotifyQuestionResolved = "remote.question.resolved"
	NotifyTaskAlert        = "remote.taskAlert"
	NotifyStateChanged     = "remote.stateChanged"
	NotifyTerminalUpdate   = "remote.terminal.update"
	NotifyTerminalFrame    = "remote.terminal.frame"
	NotifyScreenVideo      = "remote.screen.video"
	NotifyScreenAudio      = "remote.screen.audio"
	NotifyScreenState      = "remote.screen.state"
	NotifyScreenPulse      = "remote.screen.pulse"
)

// Screen discovery can negotiate a dedicated connection over the control
// channel. Only that connection, LAN and P2P may carry media or input.
func requiresScreenTransport(method string) bool {
	switch method {
	case MethodScreenStart, MethodScreenStop, MethodScreenKeyframe, MethodScreenInput, MethodScreenWindows, MethodScreenFocus,
		MethodScreenClipboardGet, MethodScreenClipboardSet:
		return true
	}
	return false
}

// IsReadOnlyMethod reports whether method is safe for RoleReadOnly peers.
func IsReadOnlyMethod(method string) bool {
	switch method {
	case MethodFilesList, MethodFilesRead, MethodFilesSearch, MethodGitStatus, MethodPRList, MethodAutomationList, MethodUsage,
		MethodSnapshot, MethodTranscriptGet, MethodTerminalWatch, MethodDiffGet, MethodReviewList, MethodBotHistory,
		MethodTreeRead, MethodActivityList, MethodRoomList, MethodRoomHistory:
		return true
	default:
		return false
	}
}

// DeviceInfo describes a remote Alcove instance.
type DeviceInfo struct {
	DeviceID      string `json:"deviceId"`
	DeviceName    string `json:"deviceName"`
	AlcoveVersion string `json:"alcoveVersion"`
	GOOS          string `json:"goos"`
	GOARCH        string `json:"goarch"`
	Fingerprint   string `json:"fingerprint"`
	// Placement is what the device can do for bots (ADR 0012 design 4).
	Placement *Placement `json:"placement,omitempty"`
}

// Placement are the facts a bot's home chooses a device by.
type Placement struct {
	// Switch is the device's own "允许 bot 在这台设备上运行": "on", "off",
	// or "" (the default: on for same-account desktops and the device
	// itself, off for devices only paired).
	Switch     string          `json:"botsSwitch,omitempty"`
	Sandbox    string          `json:"sandbox"` // seatbelt, bwrap or none
	Executors  []ExecutorFact  `json:"executors,omitempty"`
	Workspaces []WorkspaceFact `json:"workspaces,omitempty"`
	// Secrets are the names of the bot secrets on the device.
	Secrets  []string `json:"secrets,omitempty"`
	Power    string   `json:"power,omitempty"` // ac, battery or unknown
	Load     float64  `json:"load"`            // 1-minute load per CPU
	FreeDisk int64    `json:"freeDisk,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	// Work is how busy its scheduler is; nil on an older Alcove.
	Work *WorkFact `json:"work,omitempty"`
}

// ExecutorFact is one executor installed on a device.
type ExecutorFact struct {
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	Ready bool   `json:"ready"` // installed and signed in
}

// WorkspaceFact is one workspace of a device.
type WorkspaceFact struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
}

// HandRef names the card a hand works for: every hand call carries the
// bot and the card, and the called device logs them.
type HandRef struct {
	BotID  string `json:"botId"`
	CardID string `json:"cardId"`
}

// SandboxOpenRequest opens a sandbox on the called device for a bot whose
// home is the caller. Secrets are names: their values are this device's.
type SandboxOpenRequest struct {
	HandRef
	BotName   string   `json:"botName"`
	CardTitle string   `json:"cardTitle"`
	HomeName  string   `json:"homeName"`
	Reason    string   `json:"reason"`
	Sandbox   bool     `json:"sandbox"` // false: executors only, no bot sandbox
	Network   []string `json:"network,omitempty"`
	Secrets   []string `json:"secrets,omitempty"`
	WallTime  string   `json:"wallTime,omitempty"`
	Executors []string `json:"executors,omitempty"` // what the work needs
	Workspace string   `json:"workspaceId,omitempty"`
}

// SandboxOpenResponse is the opened hand.
type SandboxOpenResponse struct {
	SandboxID string `json:"sandboxId,omitempty"`
	Platform  string `json:"platform,omitempty"`
}

// SandboxExecRequest runs a command in a card's sandbox.
type SandboxExecRequest struct {
	HandRef
	Argv      []string          `json:"argv"`
	Cwd       string            `json:"cwd,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	TimeoutMs int64             `json:"timeoutMs,omitempty"`
}

// SandboxFSRequest reads, writes or lists a path the sandbox sees.
type SandboxFSRequest struct {
	HandRef
	Path string `json:"path"`
	Data string `json:"data,omitempty"`
}

// TaskStartRequest starts an executor on the called device for a card.
type TaskStartRequest struct {
	HandRef
	WorkspaceID string `json:"workspaceId"`
	Executor    string `json:"executor"`
	Worktree    string `json:"worktree,omitempty"`
	Title       string `json:"title,omitempty"`
	Brief       string `json:"brief"`
	// TaskID, set for a coding task of the card's brain (task.start with
	// cardId), makes the executor a task the called device keeps for the
	// caller's bot: its worktree named Worktree from Base ("head" or
	// "remote-default"), its turns reported back with remote.hand.idle,
	// its delivery done there through remote.worktree.
	TaskID string `json:"taskId,omitempty"`
	Base   string `json:"base,omitempty"`
	// Permission is the tier the card's home asks for (ADR 0018): its
	// user's default for new tasks, or one stricter. The called device
	// narrows it to its own default and the project's tier; "" (a home
	// from before this was sent) is permission.Workspace.
	Permission string `json:"permission,omitempty"`
}

// TaskStartResponse is the executor started.
type TaskStartResponse struct {
	WorkspaceID  string `json:"workspaceId"`
	SessionID    string `json:"sessionId"`
	RuntimeID    string `json:"runtimeId,omitempty"`
	WorktreePath string `json:"worktreePath,omitempty"`
	Branch       string `json:"branch,omitempty"`
	BaseSHA      string `json:"baseSha,omitempty"`
}

// TaskInputRequest is the next turn (or, with Cancel, the cancel of the
// running turn) of a card's executor on the called device.
type TaskInputRequest struct {
	HandRef
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Text        string `json:"text,omitempty"`
	Cancel      bool   `json:"cancel,omitempty"`
}

// WorktreeRequest is a worktree delivery call (Op: worktree.commit,
// worktree.restore, worktree.publish, pr.status) for a card's worktree on
// the called device; Params are the call's own.
type WorktreeRequest struct {
	HandRef
	Op     string          `json:"op"`
	Params json.RawMessage `json:"params"`
}

// HandIdleRequest tells a card's home that one of its executors on the
// calling device finished a turn.
type HandIdleRequest struct {
	HandRef
	// ID names this report, so one sent again (its answer lost) is taken
	// once.
	ID          string `json:"id,omitempty"`
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Text        string `json:"text"`
	Error       string `json:"error,omitempty"`
	// Tokens is all the session used so far (HostExec.Tokens).
	Tokens int `json:"tokens,omitempty"`
}

// ExecutorStopped is how one executor of a card stopped.
type ExecutorStopped struct {
	Tokens    int    `json:"tokens,omitempty"` // as HostExec.Tokens
	SessionID string `json:"sessionId"`
	Stopped   bool   `json:"stopped"`
	Detail    string `json:"detail,omitempty"`
}

// TaskCancelResponse answers remote.task.cancel; Executors are set when
// the request named a card.
type TaskCancelResponse struct {
	Cancelled     bool              `json:"cancelled"`
	Executors     []ExecutorStopped `json:"executors,omitempty"`
	SandboxClosed bool              `json:"sandboxClosed,omitempty"`
}

// HostedHand is what the called device runs for one card of the caller.
type HostedHand struct {
	HandRef
	Home      string     `json:"home"`
	HomeName  string     `json:"homeName"`
	BotName   string     `json:"botName"`
	CardTitle string     `json:"cardTitle"`
	SandboxID string     `json:"sandboxId,omitempty"`
	Executors []HostExec `json:"executors,omitempty"`
	Since     time.Time  `json:"since"`
	LastUse   time.Time  `json:"lastUse"`
}

// HostExec is one executor a device runs for a card.
type HostExec struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Executor    string `json:"executor"`
	Worktree    string `json:"worktree,omitempty"`
	Profile     string `json:"profile,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Permission  string `json:"permission,omitempty"`
	BotMemory   bool   `json:"botMemory,omitempty"`
	// Tokens is all the session used so far, for the card's budget at its
	// home; UsageSeq is the last reply counted.
	Tokens   int   `json:"tokens,omitempty"`
	UsageSeq int64 `json:"usageSeq,omitempty"`
}

// HandEndedRequest tells a card's home that its hand on the calling device
// ended by itself (the sandbox's wall-clock limit).
type HandEndedRequest struct {
	HandRef
	Reason string `json:"reason"`
}

// PendingApproval is an active approval request waiting on the remote host.
type PendingApproval struct {
	WorkspaceID string               `json:"workspaceId"`
	RuntimeID   string               `json:"runtimeId"`
	Request     alrt.ApprovalRequest `json:"request"`
}

// PendingQuestion is an active question form waiting on the remote host.
type PendingQuestion struct {
	WorkspaceID string               `json:"workspaceId"`
	RuntimeID   string               `json:"runtimeId"`
	Request     alrt.QuestionRequest `json:"request"`
}

// PluginSnapshot captures an installed plugin and its sidecar status on the remote host.
type PluginSnapshot struct {
	Installed host.Installed `json:"installed"`
	Status    sidecar.Status `json:"status"`
}

// Snapshot is the full state of a remote Alcove instance for mirrored UI control.
// Sensitive secrets (API keys, private keys) are NEVER included.
type Snapshot struct {
	// DesktopEpoch advertises desktop RPCs and scopes prompt retries to this host process.
	DesktopEpoch string     `json:"desktopEpoch,omitempty"`
	Device       DeviceInfo `json:"device"`
	Role         string     `json:"role"` // RoleFull or RoleReadOnly
	// Trees says the device answers MethodTreeRead and MethodTreeWrite.
	Trees bool `json:"trees,omitempty"`
	// SendOnce says a message sent again with its messageId goes in once.
	SendOnce   bool                    `json:"sendOnce,omitempty"`
	ScratchID  string                  `json:"scratchId"`
	Workspaces []workspace.Workspace   `json:"workspaces"`
	Tasks      map[string][]tasks.Task `json:"tasks"` // workspaceID -> tasks
	// WorkspacesUnreadable says Workspaces could not be read; its emptiness
	// does not mean the workspaces are gone.
	WorkspacesUnreadable bool `json:"workspacesUnreadable,omitempty"`
	// UnreadableTasks lists workspaces whose task list could not be read. A
	// new host always sends a non-nil slice; a missing field is an old host
	// and callers must not prune tasks or watches from it.
	UnreadableTasks   []string                 `json:"unreadableTasks"`
	PendingApprovals  []PendingApproval        `json:"pendingApprovals,omitempty"`
	PendingQuestions  []PendingQuestion        `json:"pendingQuestions,omitempty"`
	RunningRuntimes   []alrt.Info              `json:"runningRuntimes,omitempty"`
	AvailableRuntimes []alrt.ProviderInfo      `json:"availableRuntimes,omitempty"`
	Credentials       []credentials.Credential `json:"credentials,omitempty"` // metadata only, never keys
	Settings          json.RawMessage          `json:"settings"`              // app.Settings JSON
	Plugins           []PluginSnapshot         `json:"plugins,omitempty"`
	Soul              personal.Soul            `json:"soul"`
	// Models are the models each credential switches between and the
	// reasoning efforts each takes, so a controller can offer them.
	Models []ModelChoice `json:"models,omitempty"`
	// Bots are the bots whose home is this device, Index first (ADR 0012
	// design 2); Cards are the cards kept here (design 3).
	Bots  []BotSummary `json:"bots,omitempty"`
	Cards []board.Card `json:"cards,omitempty"`
	// Assistant reports that this device has Index's assistant conversation
	// (the daily assistant plugin): a phone may open it as bot "index" with
	// remote.bot.history, remote.bot.send and remote.bot.action. Older
	// hosts omit it, and older phones ignore it.
	Assistant bool `json:"assistant,omitempty"`
	// AssistantSessions are the runtime sessions of the assistant, so a
	// phone can show her approvals and questions in her conversation.
	AssistantSessions []string `json:"assistantSessions,omitempty"`
	// PanelTasks are the task panel's plugin-pushed rows (Index's tickets,
	// their runs and questions, the start confirmation), as the window
	// shows them (ADR 0019 决定 1); their buttons are task.action.
	PanelTasks []PanelTask `json:"panelTasks,omitempty"`
	// TerminalSessions are the live states of terminal sessions (ADR 0014 phase 3).
	TerminalSessions []TerminalSessionInfo `json:"terminalSessions,omitempty"`
	// OrgID is set when the requester said it is a member of this device's
	// organisation (SnapshotRequest): Bots and Cards then hold the
	// organisation's too (ADR 0012 design 8), ids org:<id>.
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is this device's member claim, with OrgID: the requester
	// keeps the organisation's bots and cards only when it checks out.
	OrgClaim      string      `json:"orgClaim,omitempty"`
	PushAvailable bool        `json:"pushAvailable,omitempty"`
	TaskAlerts    []TaskAlert `json:"taskAlerts,omitempty"`
	CapturedAt    time.Time   `json:"capturedAt"`
}

// SnapshotRequest holds optional scope and cache validators for remote.snapshot.
type SnapshotRequest struct {
	// A non-nil map requests uploaded contact thumbnails. The keys are
	// local bot IDs already seen on this desktop, never file paths.
	AvatarTags map[string]string `json:"avatarTags,omitzero"`
	OrgID      string            `json:"orgId,omitempty"`
	// OrgClaim is the calling device's member claim (Cloister-signed,
	// Charter ADR 0012 design 8): the organisation's bots take requests
	// only from a device whose claim checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// BotActionRequest is a click on a card in a bot's conversation, for the
// bot's home (remote.bot.action).
type BotActionRequest struct {
	BotID     string `json:"botId"`
	MessageID string `json:"messageId"`
	Action    string `json:"action"`
	// OrgID is the calling device's organisation (see BotSendRequest).
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the calling device's member claim (Cloister-signed,
	// Charter ADR 0012 design 8): the organisation's bots take requests
	// only from a device whose claim checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// TerminalSessionInfo describes a terminal session's live state on the host
// (ADR 0014 phase 3).
type TerminalSessionInfo struct {
	WorkspaceID   string `json:"workspaceId"`
	SessionID     string `json:"sessionId"`
	Program       string `json:"program"` // claude | codex | shell
	Status        string `json:"status"`  // running | idle | waiting | launching | exited
	Alive         bool   `json:"alive"`
	Ready         bool   `json:"ready"`
	NeedsTerminal bool   `json:"needsTerminal,omitempty"`
	Draft         bool   `json:"draft,omitempty"` // text typed into it waits for its Enter
	Why           string `json:"why,omitempty"`
	Unreadable    string `json:"unreadable,omitempty"`
	Cols          int    `json:"cols,omitempty"`
	Rows          int    `json:"rows,omitempty"`
	HasHistory    bool   `json:"hasHistory,omitempty"`
}

// TerminalWatchRequest subscribes or unsubscribes to read-only raw terminal
// VT frames (Mirror) for a terminal session (ADR 0014 phase 3).
type TerminalWatchRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Watch       bool   `json:"watch"`
	// Gen, with Watch false, cancels only that watch (its Watch number):
	// a newer one of the same device stays.
	Gen uint64 `json:"gen,omitempty"`
}

// TerminalWatchResponse returns the initial terminal screen state (first Mirror
// frame for a live terminal, or saved history.vt for an exited one).
type TerminalWatchResponse struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Alive       bool   `json:"alive"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	Data        []byte `json:"data,omitempty"`
	Seq         uint64 `json:"seq"`
	// Watch numbers this watch among the peer's watches of the session;
	// its frames carry the same number, and Seq counts within it.
	Watch uint64 `json:"watch,omitempty"`
	// Commands marks the rows that are commands the shell ran (digests,
	// never their text).
	Commands *termmarks.Set `json:"commands,omitempty"`
}

// TerminalUpdatePush pushes a terminal session's live state and optional
// updated conversation snapshot (ADR 0014 phase 3).
type TerminalUpdatePush struct {
	WorkspaceID string              `json:"workspaceId"`
	SessionID   string              `json:"sessionId"`
	Info        TerminalSessionInfo `json:"info"`
	Snapshot    *events.Snapshot    `json:"snapshot,omitempty"`
}

// TerminalFramePush pushes an incremental VT frame from Mirror to a watching
// controller over the encrypted mesh channel (ADR 0014 phase 3).
type TerminalFramePush struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	Data        []byte `json:"data,omitempty"`
	Seq         uint64 `json:"seq"`
	Exited      bool   `json:"exited,omitempty"`
	// Watch is the number of the watch this frame belongs to (see
	// TerminalWatchResponse.Watch): a frame of another is stale.
	Watch uint64 `json:"watch,omitempty"`
	// Commands replaces the watch's command marks when they changed.
	Commands *termmarks.Set `json:"commands,omitempty"`
}

// PanelTask is one row of the task panel a plugin pushed.
type PanelTask struct {
	sidecar.PanelTask
	Plugin  string `json:"plugin"`
	Offline bool   `json:"offline,omitempty"`
}

type TaskGTDRequest struct {
	WorkspaceID string          `json:"workspaceId"`
	TaskID      string          `json:"taskId"`
	Status      tasks.GTDStatus `json:"status"`
}

// MethodTaskChat rewinds or forks a task's conversation on the called
// device (回到这里, 从这条回复分叉): it runs the task, so it does the cut.
const MethodTaskChat = "remote.task.chat"

// TaskChatRequest names the row of a task's conversation to rewind to
// (a message of the user's) or fork from (a reply): its kind and text, and
// how many rows of the same kind and text come before it.
type TaskChatRequest struct {
	WorkspaceID string      `json:"workspaceId"`
	SessionID   string      `json:"sessionId"`
	Kind        events.Kind `json:"kind"`
	Text        string      `json:"text"`
	Nth         int         `json:"nth,omitempty"`
}

// TaskChatResponse is the task that took the conversation on: in place of
// the old one for a rewind. Rebuilt says its executor could not fork its
// session, and it was started anew with the conversation in its first
// message.
type TaskChatResponse struct {
	SessionID string `json:"sessionId"`
	Rewind    bool   `json:"rewind,omitempty"`
	Rebuilt   bool   `json:"rebuilt,omitempty"`
}

// TaskActionRequest is a button of a panel task, or an edit, as the panel
// sends it to the plugin that pushed it (onTaskEdit).
type TaskActionRequest struct {
	Plugin string         `json:"plugin"`
	ID     string         `json:"id"`
	Action string         `json:"action,omitempty"`
	Change map[string]any `json:"change,omitempty"`
}

// DiffRequest names a task whose changes to read: a workspace task (its
// worktree or session layer), or a plugin's panel task.
type DiffRequest struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	TaskID      string `json:"taskId,omitempty"`
	Plugin      string `json:"plugin,omitempty"`
	PanelID     string `json:"panelId,omitempty"`
}

// ReviewSendRequest sends the task's unsent comments, with any new ones.
type ReviewSendRequest struct {
	DiffRequest
	Add []review.Comment `json:"add,omitempty"`
}

// DispatchStartRequest hands a plugin's task.start to this device: it runs
// in its workspace whose git remote is Repo.
type DispatchStartRequest struct {
	Plugin  string              `json:"plugin"`
	Request sidecar.TaskRequest `json:"request"`
	Repo    string              `json:"repo"`
}

// DispatchPromptRequest is a follow-up (Text) or a stop for a handed-over
// task, by the plugin that handed it over.
type DispatchPromptRequest struct {
	Plugin      string `json:"plugin"`
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Text        string `json:"text,omitempty"`
}

// DispatchWaitRequest waits for a handed-over task's turn to end.
type DispatchWaitRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
}

// DispatchWaitResponse is the turn's last reply, or why it failed.
type DispatchWaitResponse struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

// UIContribution is a plugin's UI element as the host keeps it
// (sidecar.Contribution, its object replaced by each update).
type UIContribution struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Raw  json.RawMessage `json:"raw"`
}

// UIPush is one change of a host plugin's UI: register (Contribution),
// update (ID, Data) or unregister (ID).
type UIPush struct {
	Op           string          `json:"op"`
	Plugin       string          `json:"plugin"`
	Contribution *UIContribution `json:"contribution,omitempty"`
	ID           string          `json:"id,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
	// Seq orders the host's UI changes: a window keeps, per element, the
	// newest it applied, so a list read before a push cannot undo it.
	Seq int64 `json:"seq"`
	// Epoch names the host's run: a restarted host counts Seq afresh.
	Epoch string `json:"epoch,omitempty"`
}

// UIList is remote.ui.list's answer: every element, and the Seq of the
// last change it includes.
type UIList struct {
	Epoch string   `json:"epoch"`
	Seq   int64    `json:"seq"`
	Items []UIPush `json:"items"`
}

// PluginPrepared is prepareFile's answer: the host's check of the package
// and the token of the snapshot it keeps for installFile or discard.
type PluginPrepared struct {
	Plan  host.Plan `json:"plan"`
	Token string    `json:"token"`
}

// PluginSecretRequest is a secret a plugin's form stores.
type PluginSecretRequest struct {
	Plugin string `json:"plugin"`
	Name   string `json:"name"`
	Value  []byte `json:"value"`
}

// PluginPrepareRequest names the package to check: the file at Path, or
// with Source a folder or a Git repository.
type PluginPrepareRequest struct {
	Path   string `json:"path"`
	Source string `json:"source,omitempty"` // "", folder or git
}

// PluginSaveHookRequest is the text an editor is about to save over Path,
// relative to the workspace when inside it.
type PluginSaveHookRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Path        string `json:"path"`
	Text        string `json:"text"`
}

// PluginSaveHookResponse is the text to save, or why not to.
type PluginSaveHookResponse struct {
	Text   string `json:"text"`
	Denied string `json:"denied,omitempty"`
}

// PluginUIActionRequest is a click in a plugin's page.
type PluginUIActionRequest struct {
	Plugin       string          `json:"plugin"`
	Contribution string          `json:"contribution"`
	Action       string          `json:"action"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// PluginInboxRequest is a message to a plugin's conversation; the files are
// paths on this computer, which the host shares with the window.
type PluginInboxRequest struct {
	Plugin string              `json:"plugin"`
	ID     string              `json:"id"`
	Text   string              `json:"text"`
	At     time.Time           `json:"at"`
	Files  []sidecar.InboxFile `json:"files,omitempty"`
}

// TerminalInputRequest is keys typed into a window's view of a session the
// resident host runs.
type TerminalInputRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Data        []byte `json:"data"`
	// Clear clears the resident host's terminal instead of typing Data.
	Clear bool `json:"clear,omitempty"`
}

// TerminalStartRequest opens a terminal session running Program (claude,
// codex, shell) in a workspace.
type TerminalStartRequest struct {
	First string `json:"first,omitempty"`
	// WorktreeTaskID names a task in WorkspaceID, never a client-provided path.
	WorktreeTaskID string           `json:"worktreeTaskId,omitempty"`
	Options        termsess.Options `json:"options,omitzero"`
	WorkspaceID    string           `json:"workspaceId"`
	Program        string           `json:"program"`
}

// TaskPermissionRequest sets a task's tier (ADR 0018).
type TaskPermissionRequest struct {
	WorkspaceID string `json:"workspaceId"`
	TaskID      string `json:"taskId"`
	Permission  string `json:"permission"`
}

// BotSummary is a contact as other devices see it.
type BotSummary struct {
	// Set only when the caller requests contact thumbnails. A matching
	// tag omits the PNG. No tag means there's no longer an upload.
	AvatarTag string `json:"avatarTag,omitempty"`
	AvatarPNG []byte `json:"avatarPNG,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	Source    string `json:"source"`
	Home      string `json:"home"`
	HomeName  string `json:"homeName,omitempty"`
	// Status is "online" or "busy" (a device that answers is not offline);
	// Busy counts its cards in progress, on the devices in BusyOn.
	Status string   `json:"status"`
	Busy   int      `json:"busy,omitempty"`
	BusyOn []string `json:"busyOn,omitempty"`
	// Assign is who it may propose cards for.
	Assign []string `json:"assign,omitempty"`
}

// BotHistoryRequest fetches the conversation with a bot whose home is the
// called device (remote.bot.history).
type BotHistoryRequest struct {
	Before   string `json:"before,omitempty"` // exclusive message ID
	Limit    int    `json:"limit,omitempty"`
	BotID    string `json:"botId"`
	OrgID    string `json:"orgId,omitempty"`
	OrgClaim string `json:"orgClaim,omitempty"`
}

// BotHistoryResponse is the bot's conversation messages, oldest first.
type BotHistoryResponse struct {
	HasMore  bool           `json:"hasMore,omitempty"`
	BotID    string         `json:"botId"`
	Messages []bots.Message `json:"messages"`
}

// BotSendRequest is the owner's message to a bot whose home is the called
// device; ID is the sender's, so a resend is the same message.
type BotSendRequest struct {
	BotID string    `json:"botId"`
	ID    string    `json:"id"`
	Text  string    `json:"text"`
	TS    time.Time `json:"ts"`
	// OrgID is the organisation the sending device is a member of: the
	// organisation's bots (org:<id>) take messages from its member
	// devices only.
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the calling device's member claim (Cloister-signed,
	// Charter ADR 0012 design 8): the organisation's bots take requests
	// only from a device whose claim checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// RoomMember is who is in a group chat, as a phone shows it: the bot's id,
// its name in the room, and the picture the desktop draws for it (the same
// avatar string a BotSummary carries, or "index" for the built-in
// assistant). Uploaded pictures come from the matching BotSummary.
type RoomMember struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
}

// RoomSummary is one group chat in remote.room.list: what a phone needs to
// show the row and its header without another round trip. Posts are left
// out; Last is the newest one, clipped.
type RoomSummary struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Members []RoomMember `json:"members,omitempty"`
	Goal    string       `json:"goal,omitempty"`
	// Last is the newest message: who, what and when.
	Last *RoomPost `json:"last,omitempty"`
	// Replying is true while a member is writing an answer to the owner's
	// last message.
	Replying bool `json:"replying,omitempty"`
	// Paused and PauseReason mirror the desktop's pause and its causes.
	Paused      bool   `json:"paused,omitempty"`
	PauseReason string `json:"pauseReason,omitempty"`
	// WaitingPoint is the key point that waits for the owner to confirm,
	// and WaitingPointID its id: the phone sends that back to confirm the
	// one it showed, not whichever waits by then.
	WaitingPoint   string `json:"waitingPoint,omitempty"`
	WaitingPointID string `json:"waitingPointId,omitempty"`
	// Counts of the group's cards, as the desktop's group page shows them.
	ActiveCards int `json:"activeCards,omitempty"`
	QueuedCards int `json:"queuedCards,omitempty"`
	DoneCards   int `json:"doneCards,omitempty"`
	TotalCards  int `json:"totalCards,omitempty"`
}

// RoomPost is one message of a group chat: the owner ("我") or a member.
type RoomPost struct {
	Sender string    `json:"sender"`
	Text   string    `json:"text"`
	At     time.Time `json:"at,omitzero"`
	Failed bool      `json:"failed,omitempty"`
}

// RoomListResponse is remote.room.list's answer. Rooms is never nil so an
// older phone reads an empty list, not null.
type RoomListResponse struct {
	Rooms []RoomSummary `json:"rooms"`
}

// RoomRequest names a room; Limit bounds remote.room.history to the newest
// Limit messages (0: the desktop's default).
type RoomRequest struct {
	RoomID string `json:"roomId"`
	Limit  int    `json:"limit,omitempty"`
}

// RoomHistoryResponse is one room's messages, oldest first, with the room
// as it was when they were read so a page can show its header.
type RoomHistoryResponse struct {
	RoomID string      `json:"roomId"`
	Room   RoomSummary `json:"room"`
	Posts  []RoomPost  `json:"posts"`
	// Before is how many older messages the desktop still keeps.
	Before int `json:"before,omitempty"`
}

// RoomSendRequest is the owner's message to a group; ID is the sender's, so
// a resend after a cut connection is the same message and not two.
type RoomSendRequest struct {
	RoomID string    `json:"roomId"`
	ID     string    `json:"id"`
	Text   string    `json:"text"`
	TS     time.Time `json:"ts,omitzero"`
}

// RoomPointRequest is remote.room.confirmPoint: the key point the owner
// looked at and confirmed ("看过了，继续"). An empty MilestoneID confirms
// whichever point waits.
type RoomPointRequest struct {
	RoomID      string `json:"roomId"`
	MilestoneID string `json:"milestoneId,omitempty"`
}

// RoomPausedRequest is remote.room.setPaused: Paused false resumes.
type RoomPausedRequest struct {
	RoomID string `json:"roomId"`
	Paused bool   `json:"paused"`
}

// CardCreateRequest makes a card on the called device, the home of its
// assignee. ID is the caller's, so a resend makes no second card.
type CardCreateRequest struct {
	// At is when the owner made the card: one that waited in an outbox while
	// its bot was deleted is refused.
	At        time.Time `json:"at,omitzero"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	UserWords string    `json:"userWords,omitempty"`
	// Needs is refused across devices for now, but parsed so the refusal
	// can say why rather than silently dropping it.
	Needs       []string   `json:"needs,omitempty"`
	Assignee    string     `json:"assignee"`
	Origin      string     `json:"origin"`
	ParentID    string     `json:"parentId,omitempty"`
	Depth       int        `json:"depth,omitempty"`
	WorkspaceID string     `json:"workspaceId,omitempty"`
	Device      string     `json:"device,omitempty"`
	Due         *time.Time `json:"due,omitempty"`
	// OrgID is the calling device's organisation (see BotSendRequest).
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the calling device's member claim (Cloister-signed,
	// Charter ADR 0012 design 8): the organisation's bots take requests
	// only from a device whose claim checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// CardUpdateRequest is one owner action on a card kept on the called
// device: "assign" (to Assignee; Force stops a running card first),
// "dispatch" (a proposal goes out), "answer" (Text answers its question,
// AnswerID the sender's id), "cancel", "stop" (the card's hands stop; it
// returns to 等你 once the device confirmed) or "switch" (换一台: stop, then
// reopen on another device, Device if the owner names one), or "workspace"
// (换项目: bind WorkspaceID while no executor runs).
type CardUpdateRequest struct {
	ID          string `json:"id"`
	Action      string `json:"action"`
	Assignee    string `json:"assignee,omitempty"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Force       bool   `json:"force,omitempty"`
	Text        string `json:"text,omitempty"`
	AnswerID    string `json:"answerId,omitempty"`
	Device      string `json:"device,omitempty"`
	// OrgID is the calling device's organisation (see BotSendRequest).
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the calling device's member claim (Cloister-signed,
	// Charter ADR 0012 design 8): the organisation's bots take requests
	// only from a device whose claim checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// ModelChoice is one model a credential can run tasks on.
type ModelChoice struct {
	Credential string   `json:"credential"`
	Model      string   `json:"model"`
	Efforts    []string `json:"efforts,omitempty"` // catalog.Efforts it takes; none takes no effort
	// Window is the context the runtime gives the model (size 0), Max the
	// widest a catalog states, Context the size chosen (0: Window), and
	// Sizes the ones offered (app.ContextSizes), all in tokens.
	Window  int   `json:"window,omitempty"`
	Max     int   `json:"max,omitempty"`
	Context int   `json:"context,omitempty"`
	Sizes   []int `json:"sizes,omitempty"`
	// Current marks the model the credential runs (credentials.ModelOf:
	// its provider's default when it names none).
	Current bool `json:"current,omitempty"`
}

// TranscriptRequest fetches one task's saved transcript snapshot.
type TranscriptRequest struct {
	WorkspaceID string `json:"workspaceId"`
	TaskID      string `json:"taskId"`
	// Live asks for the conversation as it is now, in the middle of a turn
	// too. Controllers that do not know it get the saved transcript, as
	// they show a call without a result as one cut off.
	Live bool `json:"live,omitempty"`
	// Limit asks for the newest Limit entries only, or with Before for the
	// Limit entries that end just before that place in the conversation. 0:
	// all of it.
	Limit  int `json:"limit,omitempty"`
	Before int `json:"before,omitempty"`
	// Etag is the one of the last answer to the same Limit and Before: when
	// it still holds, the content is not sent again.
	Etag string `json:"etag,omitempty"`
}

// TranscriptResponse returns the restored events snapshot.
type TranscriptResponse struct {
	Snapshot events.Snapshot `json:"snapshot"`
	Found    bool            `json:"found"`
	// Status answers a Live request: "running" or "idle". Empty: the host
	// is an older one (or the task is a terminal session), and Snapshot may
	// be behind the events it sent.
	Status string `json:"status,omitempty"`
	// Through is the last EventPush.N Snapshot has: the events of the task
	// up to it are in, the later ones are not.
	Through uint64 `json:"through,omitempty"`
	// RuntimeID is the runtime the last of them came from.
	RuntimeID string `json:"runtimeId,omitempty"`
	// Paged says the host took Limit: Snapshot has the entries from place
	// Start (of Total) on, without the usage log. Places move when the
	// conversation is cut back; Entry.UID does not.
	Paged bool `json:"paged,omitempty"`
	Start *int `json:"start,omitempty"`
	Total *int `json:"total,omitempty"`
	// Etag names what was answered, Through aside. Unchanged: the
	// request's still holds, and Snapshot is empty.
	Etag      string `json:"etag,omitempty"`
	Unchanged bool   `json:"unchanged,omitempty"`
}

// WorkspaceCreateRequest creates a workspace on the remote host.
type WorkspaceCreateRequest struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// NewFolder, when set, is the name of a folder made in Dir first (Dir
	// must exist, the folder must not); the workspace goes on it. The host
	// joins the path in its own format. The new folder is removed again
	// when the workspace cannot be added.
	NewFolder string `json:"newFolder,omitempty"`
}

// DirsRequest lists the folders in Path on the remote host, for a
// controller choosing a workspace folder; "" is the home folder.
type DirsRequest struct {
	Path string `json:"path,omitempty"`
}

// DirsResponse is the folders in Path, hidden ones left out, by name.
type DirsResponse struct {
	Path   string     `json:"path"`
	Parent string     `json:"parent,omitempty"` // "" at the root
	Home   string     `json:"home"`
	Dirs   []DirEntry `json:"dirs"`
	// Crumbs are the folders from the top down to Path, Path last: the
	// home folder (named "~") when Path is in it, else the root. The host
	// builds them in its own path format (a drive letter, "\\").
	Crumbs []DirEntry `json:"crumbs"`
	// Places are the folders that hold workspaces, most first, home and
	// the root left out: where a new project likely goes (at most four).
	Places []DirEntry `json:"places"`
	// Truncated is set when Path holds more folders than one listing
	// returns (MaxDirs); the rest are left out.
	Truncated bool `json:"truncated,omitempty"`
}

// MaxDirs caps one DirsResponse.
const MaxDirs = 500

// DirEntry is one folder of a DirsResponse.
type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Workspace is the name of the workspace on this folder, if any.
	Workspace string `json:"workspace,omitempty"`
}

// WorkspaceIDRequest identifies a workspace.
type WorkspaceIDRequest struct {
	ID string `json:"id"`
}

// WorkspaceRenameRequest renames a workspace.
type WorkspaceRenameRequest struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RuntimeCommandsRequest asks for the 「/」 commands of a task (SessionID
// "": one not started yet, on RuntimeKind).
type RuntimeCommandsRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId,omitempty"`
	RuntimeKind string `json:"runtimeKind,omitempty"`
}

// RuntimeCommandsResponse are the commands, as the called device lists
// them for its own window.
type RuntimeCommandsResponse struct {
	Commands []RuntimeCommand `json:"commands"`
}

// RuntimeCommand is one 「/」 command: Name without the 「/」; Skill is set
// on a skill a `/name` loads.
type RuntimeCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Skill       bool   `json:"skill,omitempty"`
}

// TaskSendRequest starts or continues a task session on the remote host.
type TaskSendRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId,omitempty"` // empty creates a new chat-* task
	Text        string `json:"text"`
	RuntimeKind string `json:"runtimeKind,omitempty"`
	Mode        string `json:"mode,omitempty"` // "", "queue", or "steer"
	// MessageID is the same in every try to send one message: the host
	// (Snapshot.SendOnce) answers a repeat with the first try's answer, and
	// a runtime that knows it takes a repeated prompt once.
	MessageID string `json:"messageId,omitempty"`
	// Permission is a new task's permission tier or Index mode
	// (permission.Tiers); empty is the desktop's default. Ignored when
	// continuing a task: that one has its own (remote.task.permission.set).
	Permission string `json:"permission,omitempty"`
	// InputKind is "launch" for the first message of a terminal session
	// just opened; empty is a message of the user's.
	InputKind string `json:"inputKind,omitempty"`
	// Attachments are files sent with the message (mobile clients).
	Attachments []MobileAttachment `json:"attachments,omitempty"`
}

// TaskSendResponse identifies the session and runtime that accepted the message.
type TaskSendResponse struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	RuntimeID   string `json:"runtimeId"`
}

// TaskCancelRequest cancels an in-flight turn on the remote host.
type TaskCancelRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	// CardID, when set, stops every executor the called device started
	// for that card (each confirmed, killed after 30 s) and closes its
	// sandbox; WorkspaceID and SessionID are then ignored.
	CardID string `json:"cardId,omitempty"`
}

// ApprovalAnswerRequest answers a pending approval on the remote host.
type ApprovalAnswerRequest struct {
	RequestID string `json:"requestId"`
	Outcome   string `json:"outcome"` // allowed-once | rejected | cancelled
}

// QuestionAnswerRequest answers a pending question form on the remote host.
type QuestionAnswerRequest struct {
	RequestID string        `json:"requestId"`
	Answers   []alrt.Answer `json:"answers"`
}

// RuntimeStopRequest stops a running runtime.
type RuntimeStopRequest struct {
	Key alrt.Key `json:"key"`
}

// RuntimePinRequest pins or unpins a runtime.
type RuntimePinRequest struct {
	Key alrt.Key `json:"key"`
	Pin bool     `json:"pin"`
}

// CredentialAddRequest adds a model credential on the remote host.
// Transmitted strictly over the E2EE channel; stored in the remote OS keychain.
type CredentialAddRequest struct {
	Provider string `json:"provider"`
	Protocol string `json:"protocol,omitempty"`
	Label    string `json:"label"`
	BaseURL  string `json:"baseURL,omitempty"`
	Model    string `json:"model,omitempty"`
	Key      string `json:"key"`
}

// CredentialIDRequest identifies a credential.
type CredentialIDRequest struct {
	ID string `json:"id"`
}

// CredentialSetModelRequest selects a credential and its active model on the remote host.
type CredentialSetModelRequest struct {
	ID    string `json:"id"`
	Model string `json:"model"`
}

// CredentialSetContextRequest sets the context of a credential's model:
// one of its ModelChoice.Sizes, 0 for the runtime's window.
type CredentialSetContextRequest struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Context int    `json:"context"`
}

// SoulSaveRequest updates SOUL.md on the remote host.
type SoulSaveRequest struct {
	Text string `json:"text"`
}

// PluginNameRequest identifies an installed plugin.
type PluginNameRequest struct {
	Name string `json:"name"`
}

// EventPush is pushed from Host to Controller on runtime events.
type EventPush struct {
	WorkspaceID string     `json:"workspaceId"`
	RuntimeID   string     `json:"runtimeId"`
	Event       alrt.Event `json:"event"`
	// N numbers the events of one run of the host, from 1, for
	// TranscriptResponse.Through. 0: an older host.
	N uint64 `json:"n,omitempty"`
	// BotID and BotMessage carry a line of a bot's conversation instead of
	// a runtime event (ADR 0012 design 2): the bot's reply reaches every
	// device the same way runtime events do. Home is the bot's home.
	BotID      string        `json:"botId,omitempty"`
	Home       string        `json:"home,omitempty"`
	BotMessage *bots.Message `json:"botMessage,omitempty"`
	// OrgID is set on a line of an organisation's bot: a device keeps it
	// only when it is a member of that organisation too.
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the home's member claim: the line is kept only when it
	// checks out.
	OrgClaim string `json:"orgClaim,omitempty"`
}

// RuntimeExitPush is pushed when a runtime exits on the Host.
type RuntimeExitPush struct {
	Key       alrt.Key `json:"key"`
	RuntimeID string   `json:"runtimeId"`
	Error     string   `json:"error,omitempty"`
	// N numbers it among the events (EventPush.N).
	N uint64 `json:"n,omitempty"`
}

// ResolvedPush notifies controllers that an approval/question was answered.
type ResolvedPush struct {
	RequestID string `json:"requestId"`
}

type TaskAlert struct {
	ID      string `json:"id"`
	At      int64  `json:"at"`
	Message string `json:"message"`
	// Kind is what happened, one of the Alert* kinds ("" for any other), so
	// a window can give the alert its state's tone.
	Kind string `json:"kind,omitempty"`
	// Session is the task or session the alert is about, so a click on the
	// notification can open it on the device that sent the alert.
	Session string `json:"session,omitempty"`
	// Workspace is the workspace Session is in; Request the approval or
	// question it waits on. Both "" when not known.
	Workspace string `json:"workspace,omitempty"`
	Request   string `json:"request,omitempty"`
	// NeedsUser marks an alert without a kind that still waits for the
	// user, so a phone files it with approvals and questions.
	NeedsUser bool `json:"needsUser,omitempty"`
	// Title is whose alert it is and about what, when there is no task to
	// name it after; Bot the bot of the sending device whose conversation
	// it is about, for a click to open.
	Title string `json:"title,omitempty"`
	Bot   string `json:"bot,omitempty"`
	// Issue is the organisation's Issue the alert is about and IssueStep
	// the step it tells (IssueCard and the like, or the one its plugin
	// named), so no other side tells the same step again.
	Issue     string `json:"issue,omitempty"`
	IssueStep string `json:"issueStep,omitempty"`
	// Push is what the push service is told instead of Message, when that
	// has a name or words of the user's in it. It stays on this device.
	Push string `json:"-"`
}

// IssueSteps of an alert Alcove itself gives, next to those a plugin names
// (sidecar.IssueReceived, IssueAccepted).
const (
	IssueCard    = "card"     // how a bot's card went
	IssueCardAsk = "card-ask" // a bot's card waiting on the person
	IssueAsk     = "ask"      // a task on the panel waiting on the person
)

// Kinds of TaskAlert.
const (
	AlertStarted  = "started"
	AlertFollowUp = "followUp"
	AlertDone     = "done"
	AlertFailed   = "failed"
	AlertStopped  = "stopped"
	AlertApproval = "approval"
	AlertQuestion = "question"
)

// StateChangedPush notifies controllers to refresh their mirrored state.
type StateChangedPush struct {
	Reason string `json:"reason"`
}

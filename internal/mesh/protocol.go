package mesh

import (
	"encoding/json"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// RPC method names for alcove-remote/1 (over alcove-e2ee/1).
const (
	MethodSnapshot           = "remote.snapshot"
	MethodTranscriptGet      = "remote.transcript.get"
	MethodWorkspaceCreate    = "remote.workspace.create"
	MethodWorkspaceRemove    = "remote.workspace.remove"
	MethodWorkspaceRename    = "remote.workspace.rename"
	MethodDirs               = "remote.fs.dirs"
	MethodTaskSend           = "remote.task.send"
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

	// Server -> Controller push notifications.
	NotifyEvent            = "remote.event"
	NotifyRuntimeExit      = "remote.runtimeExit"
	NotifyApprovalNew      = "remote.approval.new"
	NotifyApprovalResolved = "remote.approval.resolved"
	NotifyQuestionNew      = "remote.question.new"
	NotifyQuestionResolved = "remote.question.resolved"
	NotifyStateChanged     = "remote.stateChanged"
)

// IsReadOnlyMethod reports whether method is safe for RoleReadOnly peers.
func IsReadOnlyMethod(method string) bool {
	switch method {
	case MethodSnapshot, MethodTranscriptGet:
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
	Device            DeviceInfo               `json:"device"`
	Role              string                   `json:"role"` // RoleFull or RoleReadOnly
	ScratchID         string                   `json:"scratchId"`
	Workspaces        []workspace.Workspace    `json:"workspaces"`
	Tasks             map[string][]tasks.Task  `json:"tasks"` // workspaceID -> tasks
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
	Models     []ModelChoice `json:"models,omitempty"`
	CapturedAt time.Time     `json:"capturedAt"`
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
}

// TranscriptResponse returns the restored events snapshot.
type TranscriptResponse struct {
	Snapshot events.Snapshot `json:"snapshot"`
	Found    bool            `json:"found"`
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

// TaskSendRequest starts or continues a task session on the remote host.
type TaskSendRequest struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId,omitempty"` // empty creates a new chat-* task
	Text        string `json:"text"`
	RuntimeKind string `json:"runtimeKind,omitempty"`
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
}

// RuntimeExitPush is pushed when a runtime exits on the Host.
type RuntimeExitPush struct {
	Key       alrt.Key `json:"key"`
	RuntimeID string   `json:"runtimeId"`
	Error     string   `json:"error,omitempty"`
}

// ResolvedPush notifies controllers that an approval/question was answered.
type ResolvedPush struct {
	RequestID string `json:"requestId"`
}

// StateChangedPush notifies controllers to refresh their mirrored state.
type StateChangedPush struct {
	Reason string `json:"reason"`
}

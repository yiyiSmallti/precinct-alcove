package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Error codes the host answers sidecar calls with (SPEC 3.2).
const (
	CodeNotGranted  = -32030 // the capability or namespace was not granted
	CodeUnavailable = -32031 // the host does not offer this service (yet)
	CodeRefused     = -32032 // refused for a state only a person can change: retrying the same call does not help
)

// Refused is a Services function's answer for a refusal no retry can
// change (CodeRefused), with message as the person should read it.
func Refused(message string) error {
	return &jsonrpc.Error{Code: CodeRefused, Message: message}
}

// Services are the parts of Alcove the sidecar API reaches. A nil field makes
// the matching methods answer CodeUnavailable.
type Services struct {
	Workspaces WorkspaceSource
	// CreateWorkspace makes a project folder a workspace for the
	// assistant (workspace.create, bots cap): dir is made when missing, and
	// a folder that already is one gives that workspace back.
	CreateWorkspace func(ctx context.Context, plugin, name, dir string) (*Workspace, error)
	UI              UISink
	// Inbox shows an item in the general conversation view (inbox cap).
	Inbox func(plugin string, item json.RawMessage) error
	// EnsureRuntime starts the requested runtime for profile in cwd if it is not running
	// (background cap), with env (KEY=value, already checked against the
	// reserved names) added to its environment, and returns the runtime id.
	// The host decides which profiles a plugin may run. personal asks for
	// the personal context (关于我) in the runtime, for a plugin holding
	// personal_context whose runtime no organisation holds (ADR 0010: the
	// assistant's personal main session).
	EnsureRuntime func(ctx context.Context, plugin, profile, cwd, kind, generation string, env []string, personal bool) (RuntimeHandle, error)
	PromptRuntime func(ctx context.Context, plugin, runtimeID, sessionID, text string, opts alrt.PromptOptions) (alrt.PromptResult, error)
	CancelRuntime func(ctx context.Context, plugin, runtimeID, sessionID string) (bool, error)
	// Attach makes plugin the owner of a workspace and adds the plugin's
	// package to its profile; Detach undoes that (provider_endpoint cap).
	// Detach of an unknown workspace succeeds.
	Attach, Detach func(ctx context.Context, plugin, workspaceID string) error
	// PromptSession queues text on the plugin's own session (task-<id>) in
	// a workspace it owns and returns the message id; the plugin hears
	// onSessionIdle once the session is idle. CancelSession cancels its
	// running turn (workspace_session cap).
	PromptSession func(ctx context.Context, plugin, workspaceID, sessionID, text string) (string, error)
	CancelSession func(ctx context.Context, plugin, workspaceID, sessionID string) (bool, error)
	// StartTask asks the user to run a task of the plugin's in one of
	// their own workspaces and, once they agree, prompts it there as the
	// plugin's session task-<id>, which PromptSession and CancelSession
	// then accept (workspace_task cap). It returns when the user answered.
	StartTask func(ctx context.Context, plugin string, req TaskRequest) (TaskStart, error)
	// Delivery serves worktree.commit, worktree.publish, worktree.restore
	// and pr.status (workspace_task cap).
	Delivery Delivery
	// KeychainRef returns an opaque reference to a stored credential.
	KeychainRef func(plugin, name string) (string, error)
	// Log writes a line to the plugin's log.
	Log func(plugin, level, msg string)
	// Market serves the plugin_install capability.
	Market Market
	// Browser is Alcove's browser (browser cap).
	Browser Browser
	// Personal is the personal context and the personal workspaces'
	// conversations (personal_context and personal_history caps).
	Personal Personal
	// RegisterRuntime and UnregisterRuntime serve the runtime_provider
	// capability (ADR 0007).
	RegisterRuntime   func(plugin string, reg RuntimeRegistration) error
	UnregisterRuntime func(plugin, kind string) error
	// RuntimeProviders serves runtime.providers (workspace_task cap): the
	// runtimes a task may select, and whether local execution is enabled.
	RuntimeProviders func() RuntimeProvidersResult
	// UpsertTask and RemoveTask serve the task_source capability: the
	// plugin pushes (or withdraws) tasks of the task panel. The host
	// keeps them in memory only.
	UpsertTask func(plugin string, t PanelTask) error
	RemoveTask func(plugin, id string) error
	// HostCall serves the workspace host calls (Charter protocols, "插件
	// MCP 与宿主调用"): pane.open, file.open, file.preview, pins.sync (each
	// with workspaceId) and preview.register. Results are {ok, reason?}.
	HostCall func(ctx context.Context, plugin, method string, params json.RawMessage) (any, error)
	// Layers serves the owner plugin's session-layer calls (ADR 0015):
	// layers.purge, layers.flush, layers.state and layers.snapshot (with
	// sessionId too), each with workspaceId.
	Layers func(ctx context.Context, plugin, method string, params json.RawMessage) (any, error)
	// Sessions serves the session_export capability (Charter ADR 0013):
	// sessions.configure, sessions.list and sessions.read on the
	// conversations of a workspace the plugin owns. Results are JSON
	// values; a workspace the plugin does not own is ErrNotPermitted.
	Sessions func(ctx context.Context, plugin, method string, params json.RawMessage) (any, error)
	// Bots serves the bots capability (ADR 0012): the plugin that is the
	// bots' brain lists them, posts their messages and keeps their cards.
	Bots BotService
	// Mesh serves the mesh capability: the plugin talks to itself on the
	// user's other full-trust paired devices.
	Mesh MeshService
}

// BotService is the host side of the bots capability.
type BotService interface {
	// List is the bots whose home is this device (not Index).
	List(ctx context.Context) ([]BotInfo, error)
	// Post adds or replaces a message in bot's conversation (an inbox item).
	Post(ctx context.Context, plugin, bot string, item json.RawMessage) error
	// CreateCard makes a card on behalf of by: "index" or "bot:<id>".
	CreateCard(ctx context.Context, plugin, by string, card CardInput) (any, error)
	// UpdateCard is the brain moving a card it holds.
	UpdateCard(ctx context.Context, plugin string, u CardUpdate) (any, error)
	// CheckCard is the checker accepting a card that waits for it. by is
	// "index" or "bot:<id>".
	CheckCard(ctx context.Context, plugin, id, by, verdict, note string) (any, error)
	// AdoptCard registers work a brain runs itself on its own card: by is
	// "index" or "bot:<id>", key deduplicates repeated calls.
	AdoptCard(ctx context.Context, plugin string, req AdoptCardRequest) (any, error)
	ListCards(ctx context.Context, assignee string) (any, error)
	// Hands serves a card's hands (devices.candidates, sandbox.open,
	// sandbox.exec, sandbox.read/write/list, sandbox.close,
	// card.task.start); every call names bot and cardId.
	Hands(ctx context.Context, plugin, method string, params json.RawMessage) (any, error)
	// Make is one step of the first-party 造 bot (bots.make, ADR 0012
	// design 7): bot is the calling bot, which must hold bot_make.
	Make(ctx context.Context, plugin, bot string, params json.RawMessage) (any, error)
}

// BotInfo is a bot as its brain sees it.
type BotInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	Source    string `json:"source"`
	Home      string `json:"home"`
	Dir       string `json:"dir"`
	Persona   string `json:"persona"`
	Triggers  any    `json:"triggers,omitempty"`
	// Tools is bot.json's tools whitelist; bot_make in it gives the brain
	// the botmaker capability.
	Tools []string `json:"tools,omitempty"`
	// Org marks the organisation's bots (ADR 0012 design 8): their id is
	// org:<id>, their folder is under bot-org/bots/, and the brain runs
	// them as the organisation's (its model route), never the person's.
	Org bool `json:"org,omitempty"`
	// Coding marks the coding bot (编码 and its organisation instance):
	// its cards are coding tasks (ADR 0011), the worktree on the device
	// the card's workspace is on.
	Coding bool `json:"coding,omitempty"`
	// Executors is bot.json's hands.executors: the runtimes that may drive
	// its work (picked in its box). Empty: the host starts none for it.
	Executors []string `json:"executors,omitempty"`
	// OrgIssueRepos are the repository patterns of the organisation's code
	// Issues this member's own bot may take on this device (bot.json
	// orgIssues.repos, while the policy's
	// alcove_bots.member_bots_take_code_issues is on); empty otherwise.
	OrgIssueRepos []string `json:"orgIssueRepos,omitempty"`
	Assign        []string `json:"-"`
	// Rooms are the project groups the bot is a member of and, in each,
	// the members it may hand work to (cards.create with for, while it
	// holds a card of that group). It changes nothing outside the group:
	// Permissions.Assign stays as it was.
	Rooms []RoomPeers `json:"rooms,omitempty"`
	// Permissions carries what the brain needs of them (assign).
	Permissions struct {
		Assign []string `json:"assign"`
	} `json:"permissions"`
}

// RoomPeers is one project group as a bot's brain sees it: the group's
// goal and who in it the bot may hand work to. Peers are the members it
// may give a card to (everyone but itself); Index among them takes no
// card this way, so she is left out of Peers and said in HasIndex.
type RoomPeers struct {
	RoomID   string   `json:"roomId"`
	Name     string   `json:"name"`
	Goal     string   `json:"goal,omitempty"`
	Paused   bool     `json:"paused,omitempty"`
	Members  []string `json:"members"`
	Peers    []string `json:"peers"`
	HasIndex bool     `json:"hasIndex,omitempty"`
}

// CardInput is a card a brain makes.
type CardInput struct {
	Title       string     `json:"title"`
	Body        string     `json:"body,omitempty"`
	DoneMeans   string     `json:"doneMeans,omitempty"`
	UserWords   string     `json:"userWords,omitempty"`
	Needs       []string   `json:"needs,omitempty"`
	Assignee    string     `json:"assignee"`
	ParentID    string     `json:"parentId,omitempty"`
	WorkspaceID string     `json:"workspaceId,omitempty"`
	Due         *time.Time `json:"due,omitempty"`
	// Project: the organisation's Index hands a code Issue on (ADR 0011
	// C5); the card runs in the workspace that holds its repository.
	Project *board.Project `json:"project,omitempty"`
	// Room is the project group (room id) the card is given in.
	Room string `json:"room,omitempty"`
	// For is the card the brain holds (by = bot:<id>) that asks a member
	// of its group for this one; the host reads the group from it and sets
	// the brain as this card's checker. Blocks says For waits for this
	// card before it goes on.
	For    string `json:"for,omitempty"`
	Blocks bool   `json:"blocks,omitempty"`
}

// RoomMilestoneRequest is a plugin's edit of a project group's key point
// (rooms.milestone). By must be a bot in the group; Action is add, rename
// or waiting (waiting/done milestones and confirming done are the owner's).
type RoomMilestoneRequest struct {
	RoomID      string `json:"roomId"`
	MilestoneID string `json:"milestoneId,omitempty"`
	By          string `json:"by"`
	Action      string `json:"action"`
	Title       string `json:"title,omitempty"`
}

// RoomService is the host side of a project group's room requests
// (rooms.get, rooms.milestone); by must be a member of the group.
type RoomService interface {
	RoomGet(ctx context.Context, plugin, by, id string) (any, error)
	RoomMilestone(ctx context.Context, plugin string, q RoomMilestoneRequest) (any, error)
}

// AdoptCardRequest is a card a brain adopts: work it runs on the card
// itself, with key as its stable idempotency key.
type AdoptCardRequest struct {
	By          string `json:"by"`
	Key         string `json:"key"`
	Title       string `json:"title"`
	Body        string `json:"body,omitempty"`
	DoneMeans   string `json:"doneMeans,omitempty"`
	UserWords   string `json:"userWords,omitempty"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Executor    string `json:"executor,omitempty"`
}

// CardUpdate is a brain's change of a card: the state its Ticket is in, an
// open question (nil leaves it, "" clears it) and what it delivered.
type CardUpdate struct {
	// Lease echoes onCardAssigned for workers supporting fenced updates.
	Lease string `json:"lease,omitempty"`
	// TokenDelta is charged once per UsageID. It is for model calls Alcove
	// does not see; executors' own, here or on the card's device, are counted.
	TokenDelta  int             `json:"tokenDelta,omitempty"`
	UsageID     string          `json:"usageId,omitempty"`
	ID          string          `json:"id"`
	State       string          `json:"state,omitempty"`
	Question    *string         `json:"question,omitempty"`
	Deliverable json.RawMessage `json:"deliverable,omitempty"`
	Note        string          `json:"note,omitempty"`
	// Review, with the waiting state, is an organisation's Issue card
	// waiting on the organisation's review, not on its owner (board.Card).
	Review *bool `json:"review,omitempty"`
}

type RuntimeHandle struct {
	ID   string `json:"runtimeId"`
	Kind string `json:"kind"`
	Home string `json:"home,omitempty"`
}

var runtimeSessionID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,140}$`)

// RuntimeRegistration describes a selectable personal-workspace runtime
// contributed by a plugin holding runtime_provider.
type RuntimeRegistration struct {
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	// Mode is "managed" (default) or "native"; ReadOnly declares the
	// adapter enforces read-only under ALCOVE_READ_ONLY=1.
	Mode     string `json:"mode,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// Permissions are the tiers besides workspace and read-only the
	// adapter keeps to under ALCOVE_PERMISSION (ADR 0018): ask, full.
	Permissions []string `json:"permissions,omitempty"`
	Env         []string `json:"-"`
}

// RuntimeProviderInfo is one runtime the host can start for a task, as
// runtime.providers reports it.
type RuntimeProviderInfo struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Mode     string `json:"mode,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	Ready    bool   `json:"ready"`
	Builtin  bool   `json:"builtin"`
}

// RuntimeProvidersResult is the runtime.providers answer.
type RuntimeProvidersResult struct {
	LocalEnabled bool                  `json:"localEnabled"`
	Providers    []RuntimeProviderInfo `json:"providers"`
}

// Browser is Alcove's browser: one page per workspace, shown in a pane
// beside the workspace's tasks, where the user watches what a plugin does
// with it and can take over. Op is one of navigate (URL), back, forward,
// reload, eval (Code: JavaScript, its value comes back), capture (a PNG of
// the page), state and close; every op but state and close opens the page
// and shows the pane. Results are BrowserState, except for eval and
// capture.
type Browser interface {
	Browse(ctx context.Context, plugin, workspaceID string, op BrowserOp) (any, error)
}

// BrowserOp is one call on a workspace's page.
type BrowserOp struct {
	Op   string `json:"op"`
	URL  string `json:"url,omitempty"`
	Code string `json:"code,omitempty"`
}

// BrowserState is where a workspace's page is.
type BrowserState struct {
	Open         bool   `json:"open"`
	URL          string `json:"url"`
	Title        string `json:"title"`
	Loading      bool   `json:"loading"`
	CanGoBack    bool   `json:"canGoBack"`
	CanGoForward bool   `json:"canGoForward"`
	// Error is why the last load failed, if it did.
	Error string `json:"error,omitempty"`
}

// Market is what a plugin market (plugin_install cap) asks the host for.
// The host decides: it checks every package's signature against its own
// trusted keys, and the user confirms each install or update.
type Market interface {
	// Plugins lists the installed plugins.
	Plugins() ([]InstalledPlugin, error)
	// TrustedKeys are the host's signing keys, base64, for checking an
	// index before downloading from it.
	TrustedKeys() []string
	// Install checks the package at path (with path+".sig" beside it),
	// asks the user, and installs it or updates the installed version.
	Install(ctx context.Context, plugin, path string) (InstallResult, error)
}

// InstalledPlugin is what a market sees of an installed plugin.
type InstalledPlugin struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Incomplete bool   `json:"incomplete,omitempty"`
}

// InstallResult is how plugins.install ended: Installed is false when the
// user declined.
type InstallResult struct {
	Installed bool   `json:"installed"`
	Name      string `json:"name,omitempty"`
	Version   string `json:"version,omitempty"`
}

// TaskRequest is a plugin's task.start: Prompt is the session's first
// message, Title what the user is asked about and the task is called.
type TaskRequest struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
	// Detail is what the user reads before deciding (markdown).
	Detail string `json:"detail,omitempty"`
	// Origin is "daily" or "schedule" when known, picking the matching
	// default runtime in Settings (ADR 0007).
	Origin string `json:"origin,omitempty"`
	// Executor is the runtime kind the task must run on; "" picks by
	// origin defaults. An unregistered executor is refused, never
	// downgraded.
	Executor string `json:"executor,omitempty"`
	// Worktree is the name of the git worktree the task runs in
	// ([a-z0-9][a-z0-9-]{0,63}); the host creates or reuses it.
	Worktree string `json:"worktree,omitempty"`
	// ReuseOf is the id of an earlier accepted task.start of this plugin:
	// its workspace is reused without asking the user again (ADR 0008:
	// sub-Tickets reuse the first confirmation).
	ReuseOf string `json:"reuseOf,omitempty"`
	// LayerFrom is the id of an earlier accepted task.start of this
	// plugin in the same workspace: where the workspace runs sessions in
	// session layers, the new task's layer goes on from that task's latest
	// commit with the folder as it is now brought in (ADR 0015 决定 7, a
	// file Issue redone on a new base). A conflict between them, or that
	// layer gone, starts from the folder; the session record says which.
	LayerFrom string `json:"layerFrom,omitempty"`
	// WorkspaceID is the caller's own attached workspace to run in: the
	// owner needs no confirmation (ADR 0008 决定 8). Others' workspaces
	// still go through the user.
	WorkspaceID string `json:"workspaceId,omitempty"`
	// Branch names the code Issue's branch (issue-…): the local branch is
	// alcove/<branch> instead of alcove/<plugin slug>--<worktree>.
	Branch string `json:"branch,omitempty"`
	// Base is where a new worktree starts (ADR 0011 决定 3): "head" (the
	// default) is the workspace's HEAD; "remote-default" fetches origin and
	// starts from origin/<default branch>, refusing a workspace that is not
	// a git repository and a failed fetch. A repository without origin
	// falls back to HEAD.
	Base string `json:"base,omitempty"`
	// Permission is the tier the task's executor runs at (ADR 0018):
	// read-only, ask, workspace or full; "" is the user's default for new
	// tasks. It only narrows: one looser than the default is refused.
	Permission string `json:"permission,omitempty"`
	// Device is a paired device of the user's that runs the task instead
	// of this one (ADR 0019 决定 3); "" is this device. It runs in that
	// device's workspace of the same git repository.
	Device     string `json:"device,omitempty"`
	ReviewCard string `json:"reviewCard,omitempty"` // review routing only, never a workspace grant
	// CardID and Bot name a board card the task works on, held by that bot
	// of the bots' brain (ADR 0012 B6): the card's workspace is where it
	// runs, without asking (the owner bound it), on the device the
	// workspace is on; the owner is told there in three places.
	CardID string `json:"cardId,omitempty"`
	Bot    string `json:"bot,omitempty"`
}

// Worktree delivery of coding tasks (ADR 0011 设计 3). A worktree is named
// as in task.start: (plugin, workspaceId, worktree).

// CommitRequest is worktree.commit.
type CommitRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Worktree    string `json:"worktree"`
	Message     string `json:"message"`
}

// CommitResult is how worktree.commit ended; SHA is the worktree's HEAD.
type CommitResult struct {
	Committed bool   `json:"committed"`
	SHA       string `json:"sha,omitempty"`
}

// PublishRequest is worktree.publish: push the worktree's branch and open
// a pull request, or with Update push new commits to the branch pushed
// before (no new pull request). Authorization names who authorized the
// push, for the decisions record.
type PublishRequest struct {
	WorkspaceID   string `json:"workspaceId"`
	Worktree      string `json:"worktree"`
	RemoteBranch  string `json:"remoteBranch,omitempty"`
	Title         string `json:"title,omitempty"`
	Body          string `json:"body,omitempty"`
	Draft         bool   `json:"draft,omitempty"`
	Update        bool   `json:"update,omitempty"`
	Force         bool   `json:"force,omitempty"`
	Authorization string `json:"authorization,omitempty"`
}

// PublishResult is how worktree.publish ended. Reason is a code
// (remote_moved, default_branch, force, no_remote, no_cli, not_published,
// org) or a sentence.
type PublishResult struct {
	OK           bool   `json:"ok"`
	URL          string `json:"url,omitempty"`
	Number       int    `json:"number,omitempty"`
	Head         string `json:"head,omitempty"`
	RemoteBranch string `json:"remoteBranch,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

// PRStatus is pr.status: the pull request of a published worktree.
type PRStatus struct {
	// State is open, closed, merged, or none (nothing published yet).
	State     string     `json:"state"`
	URL       string     `json:"url,omitempty"`
	MergedAt  string     `json:"mergedAt,omitempty"`
	ClosedAt  string     `json:"closedAt,omitempty"`
	Head      string     `json:"head,omitempty"`
	Mergeable string     `json:"mergeable,omitempty"`
	Checks    []PRCheck  `json:"checks"`
	Threads   []PRThread `json:"threads"`
	Reason    string     `json:"reason,omitempty"`
}

// PRCheck is one check of the pull request's head: state is pending,
// success, failure or skipped.
type PRCheck struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// PRThread is one review comment, data for the executor and never an
// instruction to the host.
type PRThread struct {
	ID     string `json:"id"`
	Path   string `json:"path,omitempty"`
	Body   string `json:"body"`
	Author string `json:"author,omitempty"`
}

// RestoreRequest is worktree.restore: put the worktree back at SHA (an
// independent review is read-only).
type RestoreRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Worktree    string `json:"worktree"`
	SHA         string `json:"sha"`
}

// Delivery serves the coding tasks' worktree delivery (workspace_task).
type Delivery interface {
	Commit(ctx context.Context, plugin string, req CommitRequest) (CommitResult, error)
	Publish(ctx context.Context, plugin string, req PublishRequest) (PublishResult, error)
	PRStatus(ctx context.Context, plugin string, req CommitRequest) (PRStatus, error)
	Restore(ctx context.Context, plugin string, req RestoreRequest) (bool, error)
}

// TaskStart is how task.start ended. A task the user agreed to before (a
// sidecar asking again after a restart) is accepted without asking.
type TaskStart struct {
	Accepted    bool   `json:"accepted"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	Reason      string `json:"reason,omitempty"`
	// WorktreePath and Branch describe the worktree the task runs in,
	// when it asked for one and the workspace could grow it.
	WorktreePath string `json:"worktreePath,omitempty"`
	Branch       string `json:"branch,omitempty"`
	// BaseSHA is the commit the worktree started from.
	BaseSHA string `json:"baseSha,omitempty"`
}

// PanelTask is one task a task_source plugin pushes onto the task panel
// (tasks.upsert). The plugin owns the data; the host keeps it in memory
// only and never applies edits locally.
type PanelTask struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
	Title    string `json:"title"`
	State    string `json:"state"`
	Origin   string `json:"origin"`
	// WorkspaceID, Worktree (a name) and Executor (a runtime kind) are
	// what the panel shows; they do not start anything.
	WorkspaceID string        `json:"workspaceId,omitempty"`
	Worktree    string        `json:"worktree,omitempty"`
	Executor    string        `json:"executor,omitempty"`
	Order       int           `json:"order,omitempty"`
	Editable    bool          `json:"editable,omitempty"`
	Deliverable *Deliverable  `json:"deliverable,omitempty"`
	Actions     []PanelAction `json:"actions,omitempty"`
	// Detail is markdown, at most 16 KiB.
	Detail string `json:"detail,omitempty"`
	// Attempts are the task's runs, oldest first, and Gates its questions
	// for the person, whose options are the gate:<id>:<option> actions
	// (ADR 0016); the panel shows them in Detail, other devices read them.
	Attempts []PanelAttempt `json:"attempts,omitempty"`
	Gates    []PanelGate    `json:"gates,omitempty"`
	// Issue is the organisation's Issue the task is, if it is one.
	Issue *IssueRef `json:"issue,omitempty"`
}

// IssueRef names the organisation's Issue a message (inbox.post, bots.post)
// or a panel task is about: several of them come at one step of it, and the
// person is notified once.
type IssueRef struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// Step is the step a message tells, when the plugin knows it.
	Step string `json:"step,omitempty"`
}

// Steps of an IssueRef.
const (
	IssueReceived = "received" // handed to the member: the receipt
	IssueAccepted = "accepted" // taken on, after the receipt said it came
)

// PanelAttempt is one run of a panel task.
type PanelAttempt struct {
	ID          string `json:"id"`
	Attempt     int    `json:"attempt"`
	RetryOf     string `json:"retryOf,omitempty"`
	State       string `json:"state"`
	Executor    string `json:"executor,omitempty"`
	StartedAt   string `json:"startedAt,omitempty"`
	EndedAt     string `json:"endedAt,omitempty"`
	EndedReason string `json:"endedReason,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// PanelGate is a question that holds a panel task until answered.
type PanelGate struct {
	ID         string   `json:"id"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Attempt    int      `json:"attempt,omitempty"`
	State      string   `json:"state"`
	Answer     string   `json:"answer,omitempty"`
	AnsweredBy string   `json:"answeredBy,omitempty"`
	AnsweredAt string   `json:"answeredAt,omitempty"`
}

// PanelTaskStates are the states a panel task may be in, with their labels.
var PanelTaskStates = map[string]string{
	"proposed":       "提议",
	"planning":       "规划中",
	"awaiting_start": "待确认",
	"queued":         "排队",
	"running":        "进行中",
	"waiting":        "待处理",
	"done":           "完成",
	"failed":         "失败",
	"cancelled":      "已取消",
}

// Deliverable is what a finished panel task produced.
type Deliverable struct {
	Kind    string   `json:"kind"` // diff | files | pr | revision | text
	Summary string   `json:"summary"`
	URL     string   `json:"url,omitempty"` // http(s) only, opened in the system browser
	Paths   []string `json:"paths,omitempty"`
}

// PanelAction is one button on a panel task.
type PanelAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"` // primary | danger
}

// TaskEditResult is what the plugin answers onTaskEdit: accepted is whether
// it forwarded the change, not whether the engine adopted it.
type TaskEditResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// ValidatePanelTask checks an upsert structurally; the host checks the
// parent and the per-plugin count on top.
func ValidatePanelTask(t PanelTask) error {
	if !panelTaskID.MatchString(t.ID) {
		return errors.New("任务 id 由字母、数字和 . _ : - 组成，不超过 128 字")
	}
	if t.Title == "" || len([]rune(t.Title)) > 200 {
		return errors.New("任务标题必填，不超过 200 字")
	}
	if _, ok := PanelTaskStates[t.State]; !ok {
		return fmt.Errorf("未知的任务状态 %q", t.State)
	}
	if t.Origin == "" {
		return errors.New("任务需要 origin")
	}
	if len(t.Detail) > 16<<10 {
		return errors.New("任务 detail 不超过 16 KiB")
	}
	if len(t.Actions) > 4 {
		return errors.New("任务最多 4 个按钮")
	}
	for _, a := range t.Actions {
		if !panelActionID.MatchString(a.ID) {
			return fmt.Errorf("按钮 id %q 由小写字母、数字、_ 和 - 组成，不超过 32 字", a.ID)
		}
		if a.Label == "" || len([]rune(a.Label)) > 20 {
			return fmt.Errorf("按钮 %s 的文案不超过 20 字", a.ID)
		}
		if a.Style != "" && a.Style != "primary" && a.Style != "danger" {
			return fmt.Errorf("按钮 %s 的 style 只能是 primary 或 danger", a.ID)
		}
	}
	if t.Deliverable != nil {
		switch t.Deliverable.Kind {
		case "diff", "files", "pr", "revision", "text":
		default:
			return fmt.Errorf("未知的 deliverable kind %q", t.Deliverable.Kind)
		}
		if u := t.Deliverable.URL; u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return errors.New("deliverable 的链接只能是 http 或 https")
		}
	}
	return nil
}

// Workspace is what sidecars see of a workspace.
type Workspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Dir     string `json:"dir"`
	Profile string `json:"profile"`
	Owner   string `json:"owner"` // "personal" or the attaching plugin
	// Worktree is the absolute root of the git worktree this process runs
	// in; "" is the workspace folder itself (lifecycle events only).
	Worktree string `json:"worktree,omitempty"`
}

// WorkspaceSource lists workspaces.
type WorkspaceSource interface {
	List(ctx context.Context) ([]Workspace, error)
	Get(ctx context.Context, id string) (*Workspace, error)
}

// UISink receives declarative UI contributions (schema v1). It renders them;
// the sidecar package only checks ownership and capabilities.
type UISink interface {
	Register(plugin string, c Contribution) error
	Update(plugin, id string, data json.RawMessage) error
	Unregister(plugin, id string)
}

// Contribution is one declarative UI element. Raw is the whole object.
type Contribution struct {
	ID   string `json:"id"`
	Type string `json:"type"` // settings_page | sidebar_item | web_page | card | inbox_intro
	Raw  json.RawMessage
}

// contributionCaps is the capability each contribution type needs.
var contributionCaps = map[string]string{
	"settings_page": "settings_page",
	"sidebar_item":  "sidebar_item",
	"web_page":      "web_page",
	"card":          "inbox",
	"inbox_intro":   "inbox",
}

var (
	panelTaskID   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	panelActionID = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// Session calls select their capability by address in Request.
var methodCaps = map[string]string{
	"runtime.registerLaunchHook": "runtime_launch_hook",
	"runtime.ensure":             "background",
	"inbox.post":                 "inbox",
	"workspace.attach":           "provider_endpoint",
	"workspace.detach":           "provider_endpoint",
	"layers.purge":               "provider_endpoint",
	"layers.flush":               "provider_endpoint",
	"layers.state":               "provider_endpoint",
	"layers.snapshot":            "provider_endpoint",
	"task.start":                 "workspace_task",
	"worktree.commit":            "workspace_task",
	"worktree.publish":           "workspace_task",
	"worktree.restore":           "workspace_task",
	"pr.status":                  "workspace_task",
	"plugins.list":               "plugin_install",
	"plugins.trustedKeys":        "plugin_install",
	"plugins.install":            "plugin_install",
	"browser.navigate":           "browser",
	"browser.back":               "browser",
	"browser.forward":            "browser",
	"browser.reload":             "browser",
	"browser.eval":               "browser",
	"browser.capture":            "browser",
	"browser.state":              "browser",
	"browser.close":              "browser",
	"personal.history":           "personal_history",
	"personal.get":               "personal_context",
	"personal.getSkill":          "personal_context",
	"personal.setProfile":        "personal_context",
	"personal.setSoul":           "personal_context",
	"personal.appendSoulHabit":   "personal_context",
	"personal.putSkill":          "personal_context",
	"personal.removeSkill":       "personal_context",
	"runtime.register":           "runtime_provider",
	"runtime.unregister":         "runtime_provider",
	"runtime.providers":          "workspace_task",
	"tasks.upsert":               "task_source",
	"tasks.remove":               "task_source",
	"sessions.configure":         "session_export",
	"sessions.list":              "session_export",
	"sessions.read":              "session_export",
	"bots.list":                  "bots",
	"bots.post":                  "bots",
	"cards.create":               "bots",
	"cards.update":               "bots",
	"cards.check":                "bots",
	"cards.adopt":                "bots",
	"cards.list":                 "bots",
	"rooms.get":                  "bots",
	"rooms.milestone":            "bots",
	"devices.candidates":         "bots",
	"sandbox.open":               "bots",
	"sandbox.exec":               "bots",
	"sandbox.read":               "bots",
	"sandbox.write":              "bots",
	"sandbox.list":               "bots",
	"sandbox.close":              "bots",
	"bots.make":                  "bots",
	"workspace.create":           "bots",
	"card.task.start":            "bots",
	"mesh.peers":                 MeshCap,
	"mesh.send":                  MeshCap,
}

type api struct {
	p  *plugin
	pr *proc
}

// ErrNotPermitted is what a Services function wraps to refuse a call; the
// sidecar gets CodeNotGranted.
var ErrNotPermitted = errors.New("not permitted")

func notGranted(format string, a ...any) error {
	return &jsonrpc.Error{Code: CodeNotGranted, Message: fmt.Sprintf(format, a...)}
}

func unavailable(method string) error {
	return &jsonrpc.Error{Code: CodeUnavailable, Message: method + " is not available in this host"}
}

func invalid(err error) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
}

func (a *api) Request(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	p := a.p
	svc := p.m.Services
	if c, ok := methodCaps[method]; ok && !p.has(c) {
		return nil, notGranted("%s needs the %s capability", method, c)
	}
	switch method {
	case "workspace.list":
		if svc.Workspaces == nil {
			return nil, unavailable(method)
		}
		ws, err := svc.Workspaces.List(ctx)
		if ws == nil {
			ws = []Workspace{}
		}
		return ws, err
	case "workspace.get":
		var q struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return nil, invalid(errors.New("workspace.get needs id"))
		}
		if svc.Workspaces == nil {
			return nil, unavailable(method)
		}
		return svc.Workspaces.Get(ctx, q.ID)
	case "workspace.create":
		var q struct {
			Name string `json:"name"`
			Dir  string `json:"dir"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || strings.TrimSpace(q.Dir) == "" {
			return nil, invalid(errors.New("workspace.create needs dir"))
		}
		if svc.CreateWorkspace == nil {
			return nil, unavailable(method)
		}
		w, err := svc.CreateWorkspace(ctx, p.name, strings.TrimSpace(q.Name), strings.TrimSpace(q.Dir))
		if err != nil {
			return nil, invalid(err)
		}
		return w, nil
	case "workspace.attach", "workspace.detach":
		var q struct {
			WorkspaceID string `json:"workspaceId"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.WorkspaceID == "" {
			return nil, invalid(fmt.Errorf("%s needs workspaceId", method))
		}
		f := svc.Attach
		if method == "workspace.detach" {
			f = svc.Detach
		}
		if f == nil {
			return nil, unavailable(method)
		}
		err := f(ctx, p.name, q.WorkspaceID)
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "session.prompt", "session.cancel":
		var q struct {
			WorkspaceID string          `json:"workspaceId"`
			RuntimeID   string          `json:"runtimeId"`
			SessionID   string          `json:"sessionId"`
			Text        string          `json:"text"`
			MessageID   *string         `json:"messageId"`
			Mode        *string         `json:"mode"`
			Agent       json.RawMessage `json:"agent"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || (q.WorkspaceID == "") == (q.RuntimeID == "") || q.SessionID == "" || (method == "session.prompt" && q.Text == "") {
			return nil, invalid(fmt.Errorf("%s needs one address, sessionId and (for prompts) text", method))
		}
		cap := "workspace_session"
		if q.RuntimeID != "" {
			cap = "background"
		}
		if !p.has(cap) {
			return nil, notGranted("%s needs the %s capability", method, cap)
		}
		runtimePrompt := q.RuntimeID != "" && method == "session.prompt"
		if !runtimePrompt && (q.Mode != nil || q.Agent != nil || q.MessageID != nil) {
			return nil, invalid(errors.New("prompt options need a runtime-addressed prompt"))
		}
		var res any
		var err error
		if q.RuntimeID != "" {
			if !runtimeSessionID.MatchString(q.SessionID) {
				return nil, invalid(errors.New("invalid runtime sessionId"))
			}
			if runtimePrompt {
				if svc.PromptRuntime == nil {
					return nil, unavailable(method)
				}
				opts := alrt.PromptOptions{Agent: q.Agent, Source: map[string]string{"kind": "plugin", "plugin": p.name}}
				if q.MessageID != nil {
					if *q.MessageID == "" {
						return nil, invalid(errors.New("messageId must be nonempty"))
					}
					opts.MessageID = *q.MessageID
				}
				if q.Mode != nil {
					switch *q.Mode {
					case "queue", "steer", "inject":
						opts.Mode = *q.Mode
					default:
						return nil, invalid(errors.New("invalid prompt mode"))
					}
				}
				res, err = svc.PromptRuntime(ctx, p.name, q.RuntimeID, q.SessionID, q.Text, opts)
			} else {
				if svc.CancelRuntime == nil {
					return nil, unavailable(method)
				}
				var ok bool
				ok, err = svc.CancelRuntime(ctx, p.name, q.RuntimeID, q.SessionID)
				res = map[string]any{"cancelled": ok}
			}
		} else if method == "session.prompt" {
			if svc.PromptSession == nil {
				return nil, unavailable(method)
			}
			var msg string
			msg, err = svc.PromptSession(ctx, p.name, q.WorkspaceID, q.SessionID, q.Text)
			res = map[string]any{"messageId": msg}
		} else {
			if svc.CancelSession == nil {
				return nil, unavailable(method)
			}
			var ok bool
			ok, err = svc.CancelSession(ctx, p.name, q.WorkspaceID, q.SessionID)
			res = map[string]any{"cancelled": ok}
		}
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return res, nil
	case "task.start":
		var q TaskRequest
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" || q.Title == "" || q.Prompt == "" {
			return nil, invalid(errors.New("task.start needs id, title and prompt"))
		}
		if svc.StartTask == nil {
			return nil, unavailable(method)
		}
		// The request waits for the user; it must not outlive the sidecar
		// that made it (exited, restarted or uninstalled), or a stale
		// confirmation could still start the task.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-a.pr.conn.Done():
				cancel()
			case <-ctx.Done():
			}
		}()
		res, err := svc.StartTask(ctx, p.name, q)
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return res, nil
	case "worktree.commit", "worktree.publish", "worktree.restore", "pr.status":
		if svc.Delivery == nil {
			return nil, unavailable(method)
		}
		var res any
		var err error
		switch method {
		case "worktree.commit", "pr.status":
			var q CommitRequest
			if json.Unmarshal(raw, &q) != nil || q.WorkspaceID == "" || q.Worktree == "" {
				return nil, invalid(fmt.Errorf("%s needs workspaceId and worktree", method))
			}
			if method == "pr.status" {
				res, err = svc.Delivery.PRStatus(ctx, p.name, q)
			} else {
				if strings.TrimSpace(q.Message) == "" {
					return nil, invalid(errors.New("worktree.commit needs a message"))
				}
				res, err = svc.Delivery.Commit(ctx, p.name, q)
			}
		case "worktree.publish":
			var q PublishRequest
			if json.Unmarshal(raw, &q) != nil || q.WorkspaceID == "" || q.Worktree == "" {
				return nil, invalid(errors.New("worktree.publish needs workspaceId and worktree"))
			}
			if !q.Update && strings.TrimSpace(q.Title) == "" {
				return nil, invalid(errors.New("worktree.publish needs a title unless update is set"))
			}
			res, err = svc.Delivery.Publish(ctx, p.name, q)
		case "worktree.restore":
			var q RestoreRequest
			if json.Unmarshal(raw, &q) != nil || q.WorkspaceID == "" || q.Worktree == "" || q.SHA == "" {
				return nil, invalid(errors.New("worktree.restore needs workspaceId, worktree and sha"))
			}
			var changed bool
			changed, err = svc.Delivery.Restore(ctx, p.name, q)
			res = map[string]bool{"changed": changed}
		}
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return res, nil
	case "tasks.upsert":
		// Tasks re-pushed right after hello must land after the
		// handshake drops the previous process's tasks.
		if err := a.awaitHandshake(ctx); err != nil {
			return nil, err
		}
		var q PanelTask
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, invalid(errors.New("tasks.upsert needs a task object"))
		}
		if err := ValidatePanelTask(q); err != nil {
			return nil, invalid(err)
		}
		if svc.UpsertTask == nil {
			return nil, unavailable(method)
		}
		if err := svc.UpsertTask(p.name, q); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "tasks.remove":
		// Tasks re-pushed right after hello must land after the
		// handshake drops the previous process's tasks.
		if err := a.awaitHandshake(ctx); err != nil {
			return nil, err
		}
		var q struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return nil, invalid(errors.New("tasks.remove needs id"))
		}
		if svc.RemoveTask == nil {
			return nil, unavailable(method)
		}
		if err := svc.RemoveTask(p.name, q.ID); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "runtime.registerLaunchHook":
		p.mu.Lock()
		p.hook = true
		p.mu.Unlock()
		return map[string]any{}, nil
	case "runtime.providers":
		if svc.RuntimeProviders == nil {
			return nil, unavailable(method)
		}
		res := svc.RuntimeProviders()
		return res, nil
	case "runtime.register":
		var q struct {
			Kind        string            `json:"kind"`
			Title       string            `json:"title"`
			Command     string            `json:"command"`
			Args        []string          `json:"args"`
			Env         map[string]string `json:"env"`
			Mode        string            `json:"mode"`
			ReadOnly    bool              `json:"readOnly"`
			Permissions []string          `json:"permissions"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Kind == "" || q.Command == "" {
			return nil, invalid(errors.New("runtime.register needs kind and command"))
		}
		for _, t := range q.Permissions {
			if t != "ask" && t != "full" {
				return nil, invalid(fmt.Errorf("runtime.register permissions take ask and full, not %q", t))
			}
		}
		if !filepath.IsAbs(q.Command) {
			return nil, invalid(errors.New("runtime.register command must be an absolute path"))
		}
		env, err := checkEnv(q.Env)
		if err != nil {
			return nil, invalid(err)
		}
		if svc.RegisterRuntime == nil {
			return nil, unavailable(method)
		}
		reg := RuntimeRegistration{Kind: q.Kind, Title: q.Title, Command: q.Command, Args: q.Args, Env: env, Mode: q.Mode, ReadOnly: q.ReadOnly, Permissions: q.Permissions}
		if err := svc.RegisterRuntime(p.name, reg); err != nil {
			if errors.Is(err, ErrNotPermitted) {
				return nil, notGranted("%v", err)
			}
			return nil, invalid(err)
		}
		return map[string]any{}, nil
	case "runtime.unregister":
		var q struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Kind == "" {
			return nil, invalid(errors.New("runtime.unregister needs kind"))
		}
		if svc.UnregisterRuntime == nil {
			return nil, unavailable(method)
		}
		if err := svc.UnregisterRuntime(p.name, q.Kind); err != nil {
			if errors.Is(err, ErrNotPermitted) {
				return nil, notGranted("%v", err)
			}
			return nil, invalid(err)
		}
		return map[string]any{}, nil
	case "runtime.ensure":
		var q struct {
			RouteGeneration string            `json:"routeGeneration"`
			Kind            *string           `json:"kind"`
			Profile         string            `json:"profile"`
			Cwd             string            `json:"cwd"`
			Env             map[string]string `json:"env"`
			Personal        bool              `json:"personal"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Profile == "" || q.Cwd == "" {
			return nil, invalid(errors.New("runtime.ensure needs profile and cwd"))
		}
		if q.Personal && !p.has("personal_context") {
			return nil, notGranted("runtime.ensure personal needs the personal_context capability")
		}
		env, err := checkEnv(q.Env)
		if err != nil {
			return nil, invalid(err)
		}
		if svc.EnsureRuntime == nil {
			return nil, unavailable(method)
		}
		kind := alrt.KindIndex
		if q.Kind != nil {
			kind = *q.Kind
		}
		if kind != alrt.KindIndex && kind != "dsh" {
			return nil, invalid(errors.New("runtime kind must be index or dsh"))
		}
		handle, err := svc.EnsureRuntime(ctx, p.name, q.Profile, q.Cwd, kind, q.RouteGeneration, env, q.Personal)
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		if err != nil {
			return nil, err
		}
		return handle, nil
	case "ui.register":
		return map[string]any{}, p.register(raw)
	case "ui.update":
		var q struct {
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return nil, invalid(errors.New("ui.update needs id"))
		}
		// A sidecar may update right after answering hello, before the
		// host has registered the contributions in its ready.
		if err := a.awaitHandshake(ctx); err != nil {
			return nil, err
		}
		p.mu.Lock()
		own := p.ui[q.ID]
		p.mu.Unlock()
		if !own {
			return nil, notGranted("ui contribution %q was not registered by this plugin", q.ID)
		}
		if svc.UI == nil {
			return nil, unavailable(method)
		}
		return map[string]any{}, svc.UI.Update(p.name, q.ID, q.Data)
	case "settings.read", "settings.write":
		var q struct {
			NS    string          `json:"ns"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.NS == "" {
			return nil, invalid(errors.New(method + " needs ns"))
		}
		write := method == "settings.write"
		if err := p.mayUse(q.NS, write); err != nil {
			return nil, err
		}
		if p.m.Settings == nil {
			return nil, unavailable(method)
		}
		if write {
			if len(q.Value) == 0 {
				return nil, invalid(errors.New("settings.write needs value"))
			}
			return map[string]any{}, p.m.Settings.Write(q.NS, q.Value)
		}
		v, err := p.m.Settings.Read(q.NS)
		if err != nil {
			return nil, err
		}
		return map[string]any{"value": v}, nil
	case "keychain.ref":
		var q struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.Name == "" {
			return nil, invalid(errors.New("keychain.ref needs name"))
		}
		if svc.KeychainRef == nil {
			return nil, unavailable(method)
		}
		ref, err := svc.KeychainRef(p.name, q.Name)
		return map[string]any{"ref": ref}, err
	case "keychain.resolveForRuntime":
		return nil, unavailable(method)
	case "inbox.post":
		if svc.Inbox == nil {
			return nil, unavailable(method)
		}
		var q struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.ID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "inbox.post: item needs an id"}
		}
		if err := svc.Inbox(p.name, raw); err != nil {
			return nil, err
		}
		// Card buttons come back through onUiAction with the item id.
		p.mu.Lock()
		if p.ui == nil {
			p.ui = map[string]bool{}
		}
		p.ui[q.ID] = true
		p.mu.Unlock()
		return map[string]any{}, nil
	case "log":
		var q struct{ Level, Msg string }
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, invalid(err)
		}
		p.log(q.Level, q.Msg)
		return map[string]any{}, nil
	case "layers.purge", "layers.flush", "layers.state", "layers.snapshot":
		if svc.Layers == nil {
			return nil, unavailable(method)
		}
		res, err := svc.Layers(ctx, p.name, method, raw)
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		return res, err
	case "sessions.configure", "sessions.list", "sessions.read":
		var q struct {
			WorkspaceID string `json:"workspaceId"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.WorkspaceID == "" {
			return nil, invalid(fmt.Errorf("%s needs workspaceId", method))
		}
		if svc.Sessions == nil {
			return nil, unavailable(method)
		}
		res, err := svc.Sessions(ctx, p.name, method, raw)
		if errors.Is(err, ErrNotPermitted) {
			return nil, notGranted("%v", err)
		}
		return res, err
	case "pane.open", "file.open", "file.preview", "pins.sync", "preview.register":
		if svc.HostCall == nil {
			return nil, unavailable(method)
		}
		return svc.HostCall(ctx, p.name, method, raw)
	case "browser.navigate", "browser.back", "browser.forward", "browser.reload",
		"browser.eval", "browser.capture", "browser.state", "browser.close":
		var q struct {
			WorkspaceID string `json:"workspaceId"`
			BrowserOp
		}
		if err := json.Unmarshal(raw, &q); err != nil || q.WorkspaceID == "" {
			return nil, invalid(fmt.Errorf("%s needs workspaceId", method))
		}
		q.Op = strings.TrimPrefix(method, "browser.")
		if (q.Op == "navigate" && q.URL == "") || (q.Op == "eval" && q.Code == "") {
			return nil, invalid(fmt.Errorf("%s needs %s", method, map[bool]string{true: "url", false: "code"}[q.Op == "navigate"]))
		}
		if svc.Browser == nil {
			return nil, unavailable(method)
		}
		return svc.Browser.Browse(ctx, p.name, q.WorkspaceID, q.BrowserOp)
	case "personal.history", "personal.get", "personal.getSkill", "personal.setProfile", "personal.setSoul", "personal.appendSoulHabit", "personal.putSkill", "personal.removeSkill":
		if svc.Personal == nil {
			return nil, unavailable(method)
		}
		return personalRequest(ctx, svc.Personal, p.name, method, raw)
	case "bots.list", "bots.post", "bots.make", "cards.create", "cards.update", "cards.check", "cards.adopt", "cards.list",
		"rooms.get", "rooms.milestone",
		"devices.candidates", "sandbox.open", "sandbox.exec", "sandbox.read", "sandbox.write", "sandbox.list", "sandbox.close", "card.task.start":
		if svc.Bots == nil {
			return nil, unavailable(method)
		}
		return botsRequest(ctx, svc.Bots, p.name, method, raw)
	case "mesh.peers", "mesh.send":
		if svc.Mesh == nil {
			return nil, unavailable(method)
		}
		return meshRequest(ctx, svc.Mesh, p.name, method, raw)
	case "plugins.list", "plugins.trustedKeys", "plugins.install":
		if svc.Market == nil {
			return nil, unavailable(method)
		}
		switch method {
		case "plugins.list":
			ps, err := svc.Market.Plugins()
			if ps == nil {
				ps = []InstalledPlugin{}
			}
			return ps, err
		case "plugins.trustedKeys":
			return map[string]any{"keys": svc.Market.TrustedKeys()}, nil
		}
		var q struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(raw, &q); err != nil || !filepath.IsAbs(q.Path) {
			return nil, invalid(errors.New("plugins.install needs an absolute path"))
		}
		return svc.Market.Install(ctx, p.name, q.Path)
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "unknown method " + method}
}

// Notify accepts log as a notification too; anything else is ignored.
func (a *api) Notify(method string, raw json.RawMessage) {
	if method == "log" {
		var q struct{ Level, Msg string }
		if json.Unmarshal(raw, &q) == nil {
			a.p.log(q.Level, q.Msg)
		}
	}
}

// PolicyNS is the protected settings namespace holding the policy snapshot.
// Every plugin may read it; only plugins with policy_write may write it.
const PolicyNS = "policy"

// mayUse decides settings access: a plugin owns the namespace named after it
// and any "<name>/..." below it.
func (p *plugin) mayUse(ns string, write bool) error {
	name := p.name
	switch {
	case ns == PolicyNS || strings.HasPrefix(ns, PolicyNS+"/"):
		// Checked first: a package named "policy" must not own it.
		if !write || p.has("policy_write") {
			return nil
		}
		return notGranted("writing the policy namespace needs the policy_write capability")
	case ns == name || strings.HasPrefix(ns, name+"/"):
		return nil
	}
	return notGranted("namespace %q belongs to another plugin", ns)
}

// register checks and forwards one contribution.
func (p *plugin) register(raw json.RawMessage) error {
	var c Contribution
	if err := json.Unmarshal(raw, &c); err != nil {
		return invalid(err)
	}
	c.Raw = raw
	if c.ID == "" {
		return invalid(errors.New("ui contribution needs id"))
	}
	need, ok := contributionCaps[c.Type]
	if !ok {
		return invalid(fmt.Errorf("unknown ui contribution type %q", c.Type))
	}
	if !p.has(need) {
		return notGranted("%s contributions need the %s capability", c.Type, need)
	}
	if p.m.Services.UI == nil {
		return unavailable("ui.register")
	}
	if err := p.m.Services.UI.Register(p.name, c); err != nil {
		return err
	}
	p.mu.Lock()
	if p.ui == nil {
		p.ui = map[string]bool{}
	}
	p.ui[c.ID] = true
	p.mu.Unlock()
	return nil
}

// LaunchContext is what plugin.launchHook receives before a runtime starts:
// a workspace's (WorkspaceID), or one a plugin starts for one of its own
// profiles with runtime.ensure (Plugin, and no WorkspaceID).
type LaunchContext struct {
	ModelLookup bool   `json:"modelLookup,omitempty"`
	WorkspaceID string `json:"workspaceId"`
	Plugin      string `json:"plugin,omitempty"`
	Profile     string `json:"profile"`
	Cwd         string `json:"cwd"`
	// Worktree is the absolute root of the task's git worktree; "" is the
	// workspace itself.
	Worktree string `json:"worktree,omitempty"`
}

// LaunchResult merges every launch hook's answer.
type LaunchResult struct {
	Env          []string          // KEY=value, sorted by plugin name
	ProfilePatch []json.RawMessage // in plugin name order
	Failed       map[string]error  // plugin name → why its hook was skipped
	// Providers holds the model routes of plugins with provider_endpoint,
	// by plugin name. The host uses only the one of the workspace's owner.
	Providers map[string]Provider
	// EnvBy is Env split by plugin name, so the host can let one plugin's
	// values win (the owner's, for an attached workspace).
	EnvBy map[string][]string
	// Answered lists the plugins whose hook answered (Failed has the rest
	// that were asked). Claims lists those that claimed a runtime another
	// plugin starts: by `claim`, or by giving a route. Only plugins with
	// provider_endpoint can claim.
	Answered map[string]bool
	Claims   map[string]bool
}

// EnvFor is Env with owner's variables taking precedence: any variable the
// owner sets drops every other plugin's value for it.
func (r LaunchResult) EnvFor(owner string) []string {
	own := r.EnvBy[owner]
	if len(own) == 0 {
		return r.Env
	}
	set := map[string]bool{}
	for _, kv := range own {
		k, _, _ := strings.Cut(kv, "=")
		set[k] = true
	}
	var out []string
	for _, kv := range r.Env {
		if k, _, _ := strings.Cut(kv, "="); !set[k] {
			out = append(out, kv)
		}
	}
	return append(out, own...)
}

// Provider is a model route a launch hook asks for: an SDK provider route
// (mounted by a bundle in the profile) and its model.
type Provider struct {
	Route string `json:"route"`
	Model string `json:"model"`
}

// reservedEnv are variables plugins may not set: the bridge's own endpoint
// and token, and dsh's home.
var reservedEnv = []string{"ALCOVE_", "DSH_HOME"}

// checkEnv validates plugin-supplied variables and returns them as sorted
// KEY=value pairs.
func checkEnv(m map[string]string) ([]string, error) {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		// Windows environment names are case-insensitive.
		uk := strings.ToUpper(k)
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("invalid environment variable %q", k)
		}
		for _, r := range reservedEnv {
			if strings.HasPrefix(uk, r) {
				return nil, fmt.Errorf("plugins may not set %q", k)
			}
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out, nil
}

// LaunchHooks asks every running sidecar that registered a launch hook for
// env and profile patches. A hook that fails or exceeds HookTimeout is
// skipped and reported; it never blocks the launch.
func (m *Manager) LaunchHooks(ctx context.Context, lc LaunchContext) LaunchResult {
	res := LaunchResult{Failed: map[string]error{}, Providers: map[string]Provider{}, EnvBy: map[string][]string{},
		Answered: map[string]bool{}, Claims: map[string]bool{}}
	for _, p := range m.running("runtime_launch_hook") {
		p.mu.Lock()
		hook := p.hook
		p.mu.Unlock()
		c := p.conn()
		if !hook || c == nil {
			continue
		}
		hctx, cancel := context.WithTimeout(ctx, m.hookTimeout())
		var out struct {
			Env          map[string]string `json:"env"`
			ProfilePatch json.RawMessage   `json:"profilePatch"`
			Provider     *Provider         `json:"provider"`
			Claim        bool              `json:"claim"`
		}
		err := c.Call(hctx, "launchHook", lc, &out)
		cancel()
		var env []string
		if err == nil {
			env, err = checkEnv(out.Env)
		}
		if err != nil {
			res.Failed[p.name] = err
			p.log("warn", "launch hook skipped: "+err.Error())
			continue
		}
		if out.Provider != nil {
			switch {
			case !p.has("provider_endpoint"):
				p.log("warn", "launch hook provider ignored: needs the provider_endpoint capability")
			case out.Provider.Route == "" || out.Provider.Model == "":
				res.Failed[p.name] = errors.New("launch hook provider needs route and model")
				p.log("warn", "launch hook skipped: provider needs route and model")
				continue
			default:
				res.Providers[p.name] = *out.Provider
			}
		}
		res.Answered[p.name] = true
		if p.has("provider_endpoint") && (out.Claim || out.Provider != nil) {
			res.Claims[p.name] = true
		}
		res.Env = append(res.Env, env...)
		res.EnvBy[p.name] = env
		if len(out.ProfilePatch) > 0 && string(out.ProfilePatch) != "null" {
			res.ProfilePatch = append(res.ProfilePatch, out.ProfilePatch)
		}
	}
	return res
}

// WorkspaceEvent tells sidecars with workspace_hook that a workspace was
// opened, closed, created or removed. It does not wait for them, and each
// sidecar gets the events in the order WorkspaceEvent was called.
func (m *Manager) WorkspaceEvent(ctx context.Context, kind string, ws Workspace) {
	// Deliveries run off the caller: a sidecar that stops reading its pipe
	// must not hold up the workspace operation. A stuck write ends when the
	// sidecar is stopped and its pipe closes.
	ctx = context.WithoutCancel(ctx)
	for _, p := range m.running("workspace_hook") {
		if c := p.conn(); c != nil {
			p.enqueue(func() { c.Notify(ctx, "onWorkspaceEvent", map[string]any{"kind": kind, "workspace": ws}) })
		}
	}
}

// ProvidersChanged pushes onProvidersChanged with the full provider list
// to every running sidecar holding workspace_task. It does not wait; each
// sidecar gets the notifications in order.
func (m *Manager) ProvidersChanged(result RuntimeProvidersResult) {
	for _, p := range m.running("workspace_task") {
		if c := p.conn(); c != nil {
			p.enqueue(func() { c.Notify(context.Background(), "onProvidersChanged", result) })
		}
	}
}

// Notify sends one plugin a notification (e.g. onSessionIdle), in order
// with its other notifications. A plugin that is not running misses it.
func (m *Manager) Notify(plugin, method string, params any) {
	m.NotifyGranted(plugin, "", method, params)
}

// NotifyGranted checks the receiving sidecar's current capability because a
// runtime may finish after the plugin has been updated.
func (m *Manager) NotifyGranted(plugin, capability, method string, params any) {
	p := m.get(plugin)
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proc == nil || (capability != "" && !p.caps[capability]) {
		return
	}
	c := p.proc.conn
	if c != nil {
		p.enqueue(func() { c.Notify(context.Background(), method, params) })
	}
}

// enqueue runs fn after the notifications queued before it, off the
// caller's goroutine.
func (p *plugin) enqueue(fn func()) {
	p.evMu.Lock()
	p.evq = append(p.evq, fn)
	if p.evBusy {
		p.evMu.Unlock()
		return
	}
	p.evBusy = true
	p.evMu.Unlock()
	go func() {
		for {
			p.evMu.Lock()
			if len(p.evq) == 0 {
				p.evBusy = false
				p.evMu.Unlock()
				return
			}
			next := p.evq[0]
			p.evq = p.evq[1:]
			p.evMu.Unlock()
			next()
		}
	}()
}

// CodeDelivery calls the onCodeDelivery of the plugin that owns an
// organisation workspace (code_delivery capability, ADR 0011 C5): it pushes
// a coding task's worktree to the Issue's generation branch with the
// member's own git credentials, or reads the Issue's delivery.
func (m *Manager) CodeDelivery(ctx context.Context, plugin string, params, out any) error {
	p := m.get(plugin)
	if p == nil {
		return ErrNotRunning
	}
	p.mu.Lock()
	granted := p.caps["code_delivery"]
	p.mu.Unlock()
	if !granted {
		return fmt.Errorf("%w: %s did not declare code_delivery", ErrNotPermitted, plugin)
	}
	c := p.conn()
	if c == nil {
		return ErrNotRunning
	}
	return c.Call(ctx, "onCodeDelivery", params, out)
}

// UIAction forwards a click or form submit on a contribution to its owner.
func (m *Manager) UIAction(ctx context.Context, plugin, contributionID, action string, payload json.RawMessage) error {
	p := m.get(plugin)
	if p == nil {
		return ErrNotRunning
	}
	p.mu.Lock()
	own := p.ui[contributionID]
	p.mu.Unlock()
	c := p.conn()
	if c == nil {
		return ErrNotRunning
	}
	if !own {
		return fmt.Errorf("%s has no ui contribution %q", plugin, contributionID)
	}
	return c.Call(ctx, "onUiAction", map[string]any{"contributionId": contributionID, "action": action, "payload": payload}, nil)
}

// TaskEdit calls the plugin's onTaskEdit: the user acted on a task it
// pushed. It is a request so the panel can show whether the plugin
// forwarded the change.
func (m *Manager) TaskEdit(ctx context.Context, plugin, id string, change map[string]any) (TaskEditResult, error) {
	p := m.get(plugin)
	if p == nil {
		return TaskEditResult{}, ErrNotRunning
	}
	c := p.conn()
	if c == nil {
		return TaskEditResult{}, ErrNotRunning
	}
	var out TaskEditResult
	err := c.Call(ctx, "onTaskEdit", map[string]any{"id": id, "change": change}, &out)
	return out, err
}

// InboxInput delivers what the user typed in a plugin's conversation view
// (inbox capability). The plugin answers once it has stored the input; the
// host resends the same id until then, so the plugin must treat a repeated
// id as already handled.
func (m *Manager) InboxInput(ctx context.Context, plugin, id, text string, ts time.Time) error {
	return m.InboxInputFiles(ctx, plugin, id, text, ts, nil)
}

// InboxFile is a file the user attached to an input, by its path on this
// machine; the plugin copies what it keeps.
type InboxFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// InboxInputFiles is InboxInput with attached files (onInboxInput's
// attachments).
func (m *Manager) InboxInputFiles(ctx context.Context, plugin, id, text string, ts time.Time, files []InboxFile) error {
	params := map[string]any{"id": id, "text": text, "ts": ts.UTC().Format(time.RFC3339Nano)}
	if len(files) > 0 {
		params["attachments"] = files
	}
	for _, p := range m.running("inbox") {
		if c := p.conn(); p.name == plugin && c != nil {
			return c.Call(ctx, "onInboxInput", params, nil)
		}
	}
	return fmt.Errorf("%w: %s (with inbox)", ErrNotRunning, plugin)
}

// LinkPlugin is the plugin an alcove://plugin/<name>/... link is for, or
// "" for another link.
func LinkPlugin(url string) string {
	rest, ok := strings.CutPrefix(url, "alcove://plugin/")
	if !ok {
		return ""
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	// Scoped names keep their slash: @scope/name/...
	parts := strings.SplitN(rest, "/", 3)
	name := parts[0]
	if strings.HasPrefix(name, "@") && len(parts) > 1 {
		name += "/" + parts[1]
	}
	return name
}

// DeepLink routes alcove://plugin/<name>/... to that plugin if it holds
// deep_link.
func (m *Manager) DeepLink(ctx context.Context, url string) error {
	name := LinkPlugin(url)
	if name == "" {
		return fmt.Errorf("not a plugin link: %s", url)
	}
	for _, p := range m.running("deep_link") {
		if c := p.conn(); p.name == name && c != nil {
			return c.Call(ctx, "onDeepLink", map[string]any{"url": url}, nil)
		}
	}
	return fmt.Errorf("no running plugin %s holds deep_link", name)
}

// awaitHandshake waits until the host has finished the handshake of the
// calling process.
func (a *api) awaitHandshake(ctx context.Context) error {
	if a.pr == nil {
		return nil
	}
	select {
	case <-a.pr.shook:
		return nil
	case <-a.pr.exited:
		return ErrNotRunning
	case <-ctx.Done():
		return ctx.Err()
	}
}

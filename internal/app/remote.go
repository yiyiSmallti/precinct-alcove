package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/termimage"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// RemoteSettings controls this device's built-in multi-device E2EE mesh.
type RemoteSettings struct {
	// Disabled turns off inbound remote control when true. By default
	// multi-device E2EE listening is enabled, but only explicitly paired or
	// same-account trusted devices may connect.
	Disabled bool `json:"disabled,omitempty"`
	// ListenAddr overrides the direct TCP listen address (default ":0").
	ListenAddr string `json:"listenAddr,omitempty"`
	// RelayAddr is an optional blind-forwarding relay address (e.g. "relay.example.com:9443").
	RelayAddr string `json:"relayAddr,omitempty"`
	// Punch is an explicit opt-in even without signing in. Signed-in
	// devices discover each other outside the LAN unless opted out.
	Punch            bool `json:"punch,omitempty"`
	AccountLocalOnly bool `json:"accountLocalOnly,omitempty"`
	// SignalURL is the signaling service; "" is mesh.DefaultSignalURL.
	SignalURL string `json:"signalUrl,omitempty"`
}

// remoteBroker wraps the local UI Answerer so pending approvals and questions
// are mirrored to connected E2EE remote controllers and can be answered from
// either the local window or any authorized remote device (first answer wins).
type remoteBroker struct {
	a     *App
	local alrt.Answerer

	mu        sync.Mutex
	approvals map[string]*pendingApprovalEntry
	questions map[string]*pendingQuestionEntry
}

// The answered flags are guarded by remoteBroker.mu. Exactly one party
// (a remote controller, the local window, or cancellation) claims an entry;
// a remote answer is only accepted, and only reported as accepted, if it
// claims the entry first.
// RemoteApprovalAnswer carries a remote controller's decision on a pending
// approval along with the device name that answered it.
type RemoteApprovalAnswer struct {
	Outcome    string
	DeviceName string
}

type pendingApprovalEntry struct {
	info      mesh.PendingApproval
	answer    chan string
	remote    chan RemoteApprovalAnswer
	remoteVal RemoteApprovalAnswer
	answered  bool
	by        string // the device whose answer came on answer
}

type pendingQuestionEntry struct {
	info            mesh.PendingQuestion
	answer          chan []alrt.Answer
	questionVal     []alrt.Answer
	answered        bool
	requireNonEmpty bool
}

// hasPendingApproval reports whether session waits on an approval card.
func (b *remoteBroker) hasPendingApproval(session string) bool {
	if b == nil || session == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.approvals {
		if e != nil && !e.answered && e.info.Request.SessionID == session {
			return true
		}
	}
	return false
}

// claimApproval marks entry as resolved by the local side (local window or
// cancellation). If a remote answer already claimed it, that answer is
// returned instead and must be used.
func (b *remoteBroker) claimApproval(entry *pendingApprovalEntry) (remote string, remoteWon bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry.answered {
		return <-entry.answer, true // sent under b.mu by the claiming AnswerApproval
	}
	entry.answered = true
	return "", false
}

func (b *remoteBroker) claimQuestion(entry *pendingQuestionEntry) (remote []alrt.Answer, remoteWon bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry.answered {
		return <-entry.answer, true
	}
	entry.answered = true
	return nil, false
}

func newRemoteBroker(a *App, local alrt.Answerer) *remoteBroker {
	return &remoteBroker{
		a:         a,
		local:     local,
		approvals: map[string]*pendingApprovalEntry{},
		questions: map[string]*pendingQuestionEntry{},
	}
}

func (b *remoteBroker) Approve(ctx context.Context, runtimeID string, req alrt.ApprovalRequest) (string, error) {
	out, _, err := b.ApproveBy(ctx, runtimeID, req)
	return out, err
}

// ApproveBy is Approve that also names the device whose window or phone
// answered: "" when the answer came from this host's own side (its local
// answerer) or there was none.
func (b *remoteBroker) ApproveBy(ctx context.Context, runtimeID string, req alrt.ApprovalRequest) (out, device string, err error) {
	out, err = b.approve(ctx, runtimeID, req, &device)
	return out, device, err
}

// approve asks; by gets the device whose answer won, once it returns.
func (b *remoteBroker) approve(ctx context.Context, runtimeID string, req alrt.ApprovalRequest, by *string) (string, error) {
	wsID := b.a.RuntimeWorkspace(runtimeID)
	entry := &pendingApprovalEntry{
		info:   mesh.PendingApproval{WorkspaceID: wsID, RuntimeID: runtimeID, Request: req},
		answer: make(chan string, 1),
	}
	b.mu.Lock()
	b.approvals[req.RequestID] = entry
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.approvals, req.RequestID)
		*by = entry.by
		b.mu.Unlock()
		if b.a.Mesh != nil {
			b.a.Mesh.BroadcastNotification(mesh.NotifyApprovalResolved, mesh.ResolvedPush{RequestID: req.RequestID})
		}
	}()

	if b.a.Mesh != nil {
		b.a.Mesh.BroadcastNotification(mesh.NotifyApprovalNew, entry.info)
	}
	b.a.alertAsk(wsID, mesh.AlertApproval, req.SessionID, req.RequestID, "有操作等你审批")

	if b.local == nil {
		select {
		case out := <-entry.answer:
			return out, nil
		case <-ctx.Done():
			if out, ok := b.claimApproval(entry); ok {
				return out, nil
			}
			return alrt.Cancelled, ctx.Err()
		}
	}

	localCtx, cancelLocal := context.WithCancel(ctx)
	defer cancelLocal()

	type localRes struct {
		out string
		err error
	}
	localCh := make(chan localRes, 1)
	go func() {
		out, err := b.local.Approve(localCtx, runtimeID, req)
		localCh <- localRes{out: out, err: err}
	}()

	select {
	case out := <-entry.answer:
		cancelLocal()
		return out, nil
	case res := <-localCh:
		if out, ok := b.claimApproval(entry); ok {
			return out, nil
		}
		return res.out, res.err
	case <-ctx.Done():
		cancelLocal()
		if out, ok := b.claimApproval(entry); ok {
			return out, nil
		}
		return alrt.Cancelled, ctx.Err()
	}
}

func (b *remoteBroker) AnswerQuestions(ctx context.Context, runtimeID string, req alrt.QuestionRequest) ([]alrt.Answer, error) {
	wsID := b.a.RuntimeWorkspace(runtimeID)
	entry := &pendingQuestionEntry{
		info:   mesh.PendingQuestion{WorkspaceID: wsID, RuntimeID: runtimeID, Request: req},
		answer: make(chan []alrt.Answer, 1),
	}
	b.mu.Lock()
	b.questions[req.RequestID] = entry
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.questions, req.RequestID)
		b.mu.Unlock()
		if b.a.Mesh != nil {
			b.a.Mesh.BroadcastNotification(mesh.NotifyQuestionResolved, mesh.ResolvedPush{RequestID: req.RequestID})
		}
	}()

	if b.a.Mesh != nil {
		b.a.Mesh.BroadcastNotification(mesh.NotifyQuestionNew, entry.info)
	}
	b.a.alertAsk(wsID, mesh.AlertQuestion, req.SessionID, req.RequestID, "有问题等你回复")

	if b.local == nil {
		select {
		case ans := <-entry.answer:
			return ans, nil
		case <-ctx.Done():
			if ans, ok := b.claimQuestion(entry); ok {
				return ans, nil
			}
			return nil, ctx.Err()
		}
	}

	localCtx, cancelLocal := context.WithCancel(ctx)
	defer cancelLocal()

	type localRes struct {
		ans []alrt.Answer
		err error
	}
	localCh := make(chan localRes, 1)
	go func() {
		ans, err := b.local.AnswerQuestions(localCtx, runtimeID, req)
		localCh <- localRes{ans: ans, err: err}
	}()

	select {
	case ans := <-entry.answer:
		cancelLocal()
		return ans, nil
	case res := <-localCh:
		if ans, ok := b.claimQuestion(entry); ok {
			return ans, nil
		}
		return res.ans, res.err
	case <-ctx.Done():
		cancelLocal()
		if ans, ok := b.claimQuestion(entry); ok {
			return ans, nil
		}
		return nil, ctx.Err()
	}
}

func (b *remoteBroker) AnswerApproval(requestID, outcome string) error {
	return b.AnswerApprovalAs(requestID, outcome, "")
}

func (b *remoteBroker) AnswerApprovalAs(requestID, outcome, deviceName string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.approvals[requestID]
	if !ok {
		return errors.New("审批请求已结束或不存在")
	}
	if entry.answered {
		return errors.New("审批请求已被处理")
	}
	entry.answered = true
	if entry.remote != nil {
		entry.remoteVal = RemoteApprovalAnswer{Outcome: outcome, DeviceName: deviceName}
		entry.remote <- entry.remoteVal
	} else {
		entry.by = deviceName
		entry.answer <- outcome // buffered (cap 1) and only the claimant sends
	}
	return nil
}

func (b *remoteBroker) AnswerQuestion(requestID string, answers []alrt.Answer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.questions[requestID]
	if !ok {
		return errors.New("提问请求已结束或不存在")
	}
	if entry.answered {
		return errors.New("提问请求已被处理")
	}
	if entry.requireNonEmpty {
		if len(answers) == 0 {
			return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "请先选择或填写回答"}
		}
		for i := range entry.info.Request.Questions {
			if i >= len(answers) {
				return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "请回答所有问题"}
			}
			a := answers[i]
			if len(a.Selected) == 0 && strings.TrimSpace(a.Custom) == "" {
				return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "请先选择或填写回答"}
			}
		}
	}
	entry.answered = true
	entry.questionVal = answers
	entry.answer <- answers // buffered (cap 1) and only the claimant sends
	return nil
}

// TrackExternalApproval exposes a host-owned approval (such as a terminal
// session's PermissionRequest hook) to remote controllers over the same
// approval channel. Calling finish atomically claims the entry for the local
// side (returning the remote answer if a remote peer won first), removes it
// from pending approvals, and broadcasts remote.approval.resolved.
func (a *App) TrackExternalApproval(wsID, runtimeID string, req alrt.ApprovalRequest) (<-chan RemoteApprovalAnswer, func() (RemoteApprovalAnswer, bool)) {
	if a.remote == nil {
		return nil, func() (RemoteApprovalAnswer, bool) { return RemoteApprovalAnswer{}, false }
	}
	b := a.remote
	entry := &pendingApprovalEntry{
		info:   mesh.PendingApproval{WorkspaceID: wsID, RuntimeID: runtimeID, Request: req},
		remote: make(chan RemoteApprovalAnswer, 1),
	}
	b.mu.Lock()
	b.approvals[req.RequestID] = entry
	b.mu.Unlock()
	if b.a.Mesh != nil {
		b.a.Mesh.BroadcastNotification(mesh.NotifyApprovalNew, entry.info)
	}
	b.a.alertAsk(wsID, mesh.AlertApproval, req.SessionID, req.RequestID, "有操作等你审批")
	var once sync.Once
	var won RemoteApprovalAnswer
	var remoteWon bool
	finish := func() (RemoteApprovalAnswer, bool) {
		once.Do(func() {
			b.mu.Lock()
			if entry.answered {
				won = entry.remoteVal
				remoteWon = true
			} else {
				entry.answered = true
			}
			delete(b.approvals, req.RequestID)
			b.mu.Unlock()
			if b.a.Mesh != nil {
				b.a.Mesh.BroadcastNotification(mesh.NotifyApprovalResolved, mesh.ResolvedPush{RequestID: req.RequestID})
			}
		})
		return won, remoteWon
	}
	return entry.remote, finish
}

// TrackExternalQuestion exposes a host-owned question (such as a terminal
// session's AskUserQuestion hook) to remote controllers. Calling finish
// atomically claims the entry for the local side, removes it from pending
// questions, and broadcasts remote.question.resolved.
func (a *App) TrackExternalQuestion(wsID, runtimeID string, req alrt.QuestionRequest) (<-chan []alrt.Answer, func() ([]alrt.Answer, bool)) {
	if a.remote == nil {
		return nil, func() ([]alrt.Answer, bool) { return nil, false }
	}
	b := a.remote
	entry := &pendingQuestionEntry{
		info:            mesh.PendingQuestion{WorkspaceID: wsID, RuntimeID: runtimeID, Request: req},
		answer:          make(chan []alrt.Answer, 1),
		requireNonEmpty: true,
	}
	b.mu.Lock()
	b.questions[req.RequestID] = entry
	b.mu.Unlock()
	if b.a.Mesh != nil {
		b.a.Mesh.BroadcastNotification(mesh.NotifyQuestionNew, entry.info)
	}
	b.a.alertAsk(wsID, mesh.AlertQuestion, req.SessionID, req.RequestID, "有问题等你回复")
	var once sync.Once
	var won []alrt.Answer
	var remoteWon bool
	finish := func() ([]alrt.Answer, bool) {
		once.Do(func() {
			b.mu.Lock()
			if entry.answered {
				won = entry.questionVal
				remoteWon = true
			} else {
				entry.answered = true
			}
			delete(b.questions, req.RequestID)
			b.mu.Unlock()
			if b.a.Mesh != nil {
				b.a.Mesh.BroadcastNotification(mesh.NotifyQuestionResolved, mesh.ResolvedPush{RequestID: req.RequestID})
			}
		})
		return won, remoteWon
	}
	return entry.answer, finish
}

func (b *remoteBroker) pending() ([]mesh.PendingApproval, []mesh.PendingQuestion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var apps []mesh.PendingApproval
	for _, e := range b.approvals {
		apps = append(apps, e.info)
	}
	var qs []mesh.PendingQuestion
	for _, e := range b.questions {
		qs = append(qs, e.info)
	}
	return apps, qs
}

// BuildSnapshot returns the full mirrored state of this local Alcove instance.
// Secrets (API keys, device private keys) are never included.
func (a *App) BuildSnapshot(role string) (*mesh.Snapshot, error) {
	wss, wsErr := a.Workspaces.All()
	scratchID := ""
	if sw, err := a.ScratchWorkspace(); err == nil && sw != nil {
		scratchID = sw.ID
	}
	taskMap := map[string][]tasks.Task{}
	unreadableTasks := make([]string, 0)
	if wsErr == nil {
		for _, w := range wss {
			if a.Tasks == nil {
				unreadableTasks = append(unreadableTasks, w.ID)
				continue
			}
			if list, err := a.Tasks.List(w.ID); err == nil {
				taskMap[w.ID] = list
			} else {
				unreadableTasks = append(unreadableTasks, w.ID)
			}
		}
	}
	// Include older conversations too. Match the host grant on workspace
	// and session, never by title or by the most recently opened bot.
	a.loadGrants()
	type taskKey struct{ workspace, session string }
	botFor := make(map[taskKey]string)
	a.grantsMu.Lock()
	for _, g := range a.grants {
		if g.Plugin == dailyBrain && g.Bot != "" && !isOrgBot(g.Bot) {
			botFor[taskKey{g.Workspace, g.Session}] = g.Bot
		}
	}
	a.grantsMu.Unlock()
	for ws, list := range taskMap {
		for i, t := range list {
			list[i].BotID = ""
			if t.Source == dailyBrain {
				list[i].BotID = botFor[taskKey{ws, t.ID}]
			}
		}
	}
	creds, _ := a.Creds.List()
	var models []mesh.ModelChoice
	for _, cr := range creds {
		runs := credentials.ModelOf(cr)
		for _, m := range credentials.EnabledModels(cr) {
			info := a.ModelInfo(cr, m)
			sizes, cur := ContextSizes(cr, info)
			window := info.Context
			if window <= 0 {
				window = catalog.DefaultContext
			}
			models = append(models, mesh.ModelChoice{
				Credential: cr.ID, Model: m, Efforts: info.Efforts,
				Window: window, Max: info.Max, Context: cur, Sizes: sizes, Current: m == runs,
			})
		}
	}
	settings, _ := a.Settings()
	settingsJSON, _ := json.Marshal(redactSettingsSecrets(settings))
	soul, _ := a.Personal.Soul()

	var plugins []mesh.PluginSnapshot
	if installed, err := a.Plugins.List(); err == nil {
		for _, r := range installed {
			st, _ := a.Sidecars.Status(r.Name)
			plugins = append(plugins, mesh.PluginSnapshot{Installed: r, Status: st})
		}
	}

	var apps []mesh.PendingApproval
	var qs []mesh.PendingQuestion
	if a.remote != nil {
		apps, qs = a.remote.pending()
	}

	fp := ""
	if a.Mesh != nil {
		fp = a.Mesh.Fingerprint()
	}
	var termSessions []mesh.TerminalSessionInfo
	if a.Terminals != nil {
		termSessions = a.Terminals.RemoteTerminalInfos()
	}
	// Listed once for both fields: each call reads the install records.
	assistant := a.assistantPlugin()
	return &mesh.Snapshot{
		DesktopEpoch: a.desktop.generation(),
		Device: mesh.DeviceInfo{
			DeviceID:      a.Identity.ID,
			DeviceName:    a.Identity.Device,
			AlcoveVersion: a.cfg.AlcoveVersion,
			GOOS:          runtime.GOOS,
			GOARCH:        runtime.GOARCH,
			Fingerprint:   fp,
			Placement:     a.placementFacts(),
		},
		Role:                 role,
		Trees:                true,
		SendOnce:             true,
		ScratchID:            scratchID,
		Workspaces:           wss,
		Tasks:                taskMap,
		WorkspacesUnreadable: wsErr != nil,
		UnreadableTasks:      unreadableTasks,
		PendingApprovals:     apps,
		PendingQuestions:     qs,
		RunningRuntimes:      a.RunningRuntimes(),
		AvailableRuntimes:    a.AvailableRuntimes(),
		Credentials:          creds,
		Settings:             settingsJSON,
		Plugins:              plugins,
		Soul:                 soul,
		Models:               models,
		Bots:                 a.localSummaries(),
		Cards:                a.localCards(),
		Assistant:            assistant != "",
		AssistantSessions:    a.assistantSessions(assistant),
		PanelTasks:           a.remotePanelTasks(),
		TerminalSessions:     termSessions,
		PushAvailable:        role != mesh.RoleReadOnly && a.pushProvider().URL != "",
		TaskAlerts:           a.RecentAlerts(),
		CapturedAt:           time.Now().UTC(),
	}, nil
}

// HandleRemoteRequest serves full-mirror remote control RPCs over E2EE.
func (a *App) HandleRemoteRequest(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, error) {
	if out, ok, err := a.handleMobileRequest(ctx, peer, method, params); ok {
		return out, err
	}
	if peer.Role != mesh.RoleFull && !mesh.IsReadOnlyMethod(method) {
		return nil, errors.New("当前设备只有只读权限")
	}
	if out, ok, err := a.desktopRequest(ctx, peer, method, params); ok {
		return out, err
	}
	if out, ok, err := a.handleADERequest(ctx, peer, method, params); ok {
		return out, err
	}
	if out, ok, err := a.handleTree(ctx, peer, method, params); ok {
		return out, err
	}
	if out, ok, err := a.handleDispatch(ctx, peer, method, params); ok {
		return out, err
	}
	if out, ok, err := a.handleMail(peer, method, params); ok {
		return out, err
	}
	switch method {
	case mesh.MethodPushRegister:
		return a.registerPush(peer, params)
	case mesh.MethodSnapshot:
		snap, err := a.BuildSnapshot(peer.Role)
		if err == nil && snap != nil {
			var req mesh.SnapshotRequest
			if len(params) > 0 {
				_ = json.Unmarshal(params, &req)
			}
			// Only the local contacts in this snapshot may supply photos.
			if req.AvatarTags != nil {
				a.contactThumbnails(snap.Bots, req.AvatarTags)
			}
			a.withOrg(snap, peer, req)
		}
		return snap, err

	case mesh.MethodTranscriptGet:
		var req mesh.TranscriptRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		return a.remoteTranscript(req), nil

	case mesh.MethodWorkspaceCreate:
		var req mesh.WorkspaceCreateRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		dir := req.Dir
		if req.NewFolder != "" {
			made, err := makeWorkspaceDir(req.Dir, req.NewFolder)
			if err != nil {
				return nil, err
			}
			dir = made
		}
		w, err := a.CreateWorkspace(ctx, req.Name, dir)
		if err != nil {
			if req.NewFolder != "" {
				os.Remove(dir) // only if still empty
			}
			return nil, err
		}
		a.broadcastStateChanged("workspace.created")
		return w, nil

	case mesh.MethodDirs:
		var req mesh.DirsRequest
		if len(params) > 0 {
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
			}
		}
		return a.listDirs(req.Path)

	case mesh.MethodRuntimeCommands:
		var req mesh.RuntimeCommandsRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if _, err := a.Workspaces.Find(req.WorkspaceID); err != nil {
			return nil, err
		}
		out := mesh.RuntimeCommandsResponse{Commands: []mesh.RuntimeCommand{}}
		for _, c := range a.RuntimeCommands(req.WorkspaceID, req.SessionID, req.RuntimeKind) {
			out.Commands = append(out.Commands, mesh.RuntimeCommand{Name: c.Name, Description: c.Description, Skill: c.Skill})
		}
		return out, nil

	case mesh.MethodWorkspaceRemove:
		var req mesh.WorkspaceIDRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.RemoveWorkspace(ctx, req.ID); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("workspace.removed")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodWorkspaceRename:
		var req mesh.WorkspaceRenameRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.RenameWorkspace(req.ID, req.Name); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodTaskSend:
		var req mesh.TaskSendRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		return a.sendTaskOnce(ctx, peer, req)

	case mesh.MethodTaskGTD:
		if peer.Role != mesh.RoleFull {
			return nil, errors.New("需要设备控制权限")
		}
		var req mesh.TaskGTDRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.Tasks.SetGTD(req.WorkspaceID, req.TaskID, req.Status); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case mesh.MethodTaskChat:
		return a.serveChat(ctx, peer.Role, params)
	case mesh.MethodTaskCancel:
		var req mesh.TaskCancelRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if req.CardID != "" {
			// Every executor started here for the caller's card (ADR 0012
			// design 4), each confirmed stopped, then its sandbox.
			return a.hostStop(ctx, peer.DeviceID, req.CardID)
		}
		saved, hasSaved := a.Tasks.Get(req.WorkspaceID, req.SessionID)
		if hasSaved && saved.IsTerminal() {
			if a.Terminals == nil {
				return map[string]bool{"cancelled": false}, nil
			}
			stopped, err := a.Terminals.RemoteTerminalStop(ctx, req.WorkspaceID, req.SessionID)
			if err != nil {
				return nil, err
			}
			return map[string]bool{"cancelled": stopped}, nil
		}
		ws, wsErr := a.Workspaces.Find(req.WorkspaceID)
		wantDir := ""
		wantKind := ""
		if hasSaved {
			wantKind = saved.RuntimeKind()
			if saved.Worktree != nil && saved.Worktree.Dir() != "" {
				wantDir = saved.Worktree.Dir()
			} else if wsErr == nil && ws != nil {
				wantDir = ws.Dir
			}
		}
		// Match the exact runtime owning this task (worktree dir + runtime kind)
		// first so we never stop early on a shared runtime that doesn't own it.
		for _, info := range a.RunningRuntimes() {
			if a.RuntimeWorkspace(info.ID) != req.WorkspaceID {
				continue
			}
			if wantDir != "" && info.Cwd != wantDir {
				continue
			}
			if wantKind != "" && alrt.NormalizeKind(info.Kind) != wantKind {
				continue
			}
			if err := a.CancelSession(ctx, info.ID, req.SessionID); err == nil {
				return map[string]bool{"cancelled": true}, nil
			}
		}
		// Fallback if task metadata was not saved yet: try workspace runtimes.
		if !hasSaved {
			for _, info := range a.RunningRuntimes() {
				if a.RuntimeWorkspace(info.ID) == req.WorkspaceID {
					if err := a.CancelSession(ctx, info.ID, req.SessionID); err == nil {
						return map[string]bool{"cancelled": true}, nil
					}
				}
			}
		}
		return map[string]bool{"cancelled": false}, nil

	case mesh.MethodApprovalAnswer:
		var req mesh.ApprovalAnswerRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if a.remote == nil {
			return nil, errors.New("remote approval broker unavailable")
		}
		if err := a.remote.AnswerApprovalAs(req.RequestID, req.Outcome, peer.DeviceName); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodScreenList:
		if a.Screen == nil {
			return mesh.ScreenListResponse{Supported: false, Reason: "屏幕共享未初始化"}, nil
		}
		list, err := a.Screen.List(ctx)
		if peer.Role != mesh.RoleFull {
			list.Windows, list.FocusWindow, list.PhoneDisplay, list.CanPreview = false, false, false, false
		}
		return list, err

	case mesh.MethodScreenStart:
		if a.Screen == nil {
			return nil, errors.New("屏幕共享未初始化")
		}
		var req mesh.ScreenStartRequest
		if len(params) > 0 {
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
			}
		}
		if peer.Role != mesh.RoleFull {
			// Only watching: nothing on the Mac is moved for it.
			req.WindowID, req.FitWidth, req.FitHeight = 0, 0, 0
		}
		order := jsonrpc.RequestOrder(ctx)
		return a.Screen.Start(ctx, peer.DeviceID, order.Conn(), req)

	case mesh.MethodScreenStop:
		if a.Screen != nil {
			a.Screen.StopSession(peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn())
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodScreenFocus:
		if peer.Role != mesh.RoleFull || a.Screen == nil {
			return nil, errMobileRole
		}
		var req mesh.ScreenFocusRequest
		if err := json.Unmarshal(params, &req); err != nil || req.Previous == (req.WindowID != 0) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid window selection"}
		}
		err := a.Screen.FocusWindow(ctx, peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn(), req)
		return map[string]bool{"ok": err == nil}, err

	case mesh.MethodScreenWindows:
		if a.Screen == nil {
			return nil, errors.New("屏幕共享未初始化")
		}
		if peer.Role != mesh.RoleFull {
			return nil, errMobileRole
		}
		var req mesh.ScreenWindowsRequest
		if len(params) != 0 {
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
			}
		}
		return a.Screen.ViewerWindows(ctx, peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn(), req)

	case mesh.MethodScreenKeyframe:
		if a.Screen == nil {
			return nil, errors.New("屏幕共享未初始化")
		}
		if err := a.Screen.Keyframe(peer.DeviceID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodScreenInput:
		if a.Screen == nil {
			return nil, errors.New("屏幕共享未初始化")
		}
		var req mesh.ScreenInputRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.Screen.ViewerInput(peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn(), req); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodScreenClipboardGet, mesh.MethodScreenClipboardSet:
		if a.Screen == nil {
			return nil, errors.New("屏幕共享未初始化")
		}
		if peer.Role != mesh.RoleFull {
			return nil, errMobileRole
		}
		if method == mesh.MethodScreenClipboardGet {
			return a.Screen.ViewerClipboard(ctx, peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn())
		}
		var req mesh.ScreenClipboard
		if err := json.Unmarshal(params, &req); err != nil {
			// Not err: it may quote the text.
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "剪贴板内容无效"}
		}
		return struct{}{}, a.Screen.SetViewerClipboard(ctx, peer.DeviceID, jsonrpc.RequestOrder(ctx).Conn(), req.Text)

	case mesh.MethodTerminalWatch:
		var req mesh.TerminalWatchRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if req.WorkspaceID == "" || req.SessionID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.terminal.watch needs workspaceId and sessionId"}
		}
		if ht, ok := a.Terminals.(*HostTerminals); ok && !req.Watch && req.Gen != 0 {
			return ht.Unwatch(peer.DeviceID, req.WorkspaceID, req.SessionID, req.Gen), nil
		}
		if a.Terminals != nil {
			resp, err := a.Terminals.RemoteTerminalWatch(ctx, peer.DeviceID, req.WorkspaceID, req.SessionID, req.Watch)
			resp.Data = termimage.StripKitty(resp.Data) // as NotifyTerminalFrame
			return resp, err
		}
		if !req.Watch {
			return mesh.TerminalWatchResponse{WorkspaceID: req.WorkspaceID, SessionID: req.SessionID}, nil
		}
		if data, ok := a.LoadTerminalHistory(req.SessionID); ok {
			return mesh.TerminalWatchResponse{
				WorkspaceID: req.WorkspaceID,
				SessionID:   req.SessionID,
				Alive:       false,
				Cols:        80,
				Rows:        24,
				Data:        data,
				Seq:         1,
			}, nil
		}
		return nil, errors.New("终端会话未运行且没有保存的终端画面")

	case mesh.MethodQuestionAnswer:
		var req mesh.QuestionAnswerRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if a.remote == nil {
			return nil, errors.New("remote question broker unavailable")
		}
		if err := a.remote.AnswerQuestion(req.RequestID, req.Answers); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case mesh.MethodRuntimeStop:
		var req mesh.RuntimeStopRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.StopRuntime(req.Key); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("runtime.stopped")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodRuntimePin:
		var req mesh.RuntimePinRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		a.PinRuntime(req.Key, req.Pin)
		a.broadcastStateChanged("runtime.pinned")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodSettingsSave:
		var s Settings
		if err := json.Unmarshal(params, &s); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if cur, err := a.Settings(); err == nil {
			s = restoreSettingsSecrets(s, cur)
			// 「允许 bot 在这台设备上运行」 is set on the device itself only.
			s.Bots = cur.Bots
			// A device from before projects had settings sends none.
			if s.Projects == nil {
				s.Projects = cur.Projects
			}
			// So is where this device's microphone recordings go.
			s.Voice = cur.Voice
			// What conversations send to a model service, and the shell's
			// variables, are the device's own choice; only the idle limit is
			// set from afar.
			idle := s.Chat.IdleStopMinutes
			s.Chat = cur.Chat
			s.Chat.IdleStopMinutes = idle
			// What the device's own window shows and asks is its user's.
			s.Interface = cur.Interface
			// And this device's browser, which its own window sets.
			s.Browser = cur.Browser
			// Who may approve for the user, what may be published and where
			// pairing codes point are set on the device itself only.
			s.More = cur.More
			s.Orchestration = cur.Orchestration
			// Only the local user changes outside discovery.
			s.Remote.AccountLocalOnly = cur.Remote.AccountLocalOnly
			s.Remote.Punch, s.Remote.SignalURL = cur.Remote.Punch, cur.Remote.SignalURL
		}
		if err := a.SaveSettings(s); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("settings.saved")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodCredentialAdd:
		var req mesh.CredentialAddRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		var cr *credentials.Credential
		var err error
		if req.Provider == credentials.Custom {
			cr, err = a.Creds.AddCustom(req.Label, req.BaseURL, req.Protocol, req.Key, req.Model)
		} else {
			cr, err = a.Creds.Add(req.Label, req.Provider, req.BaseURL, req.Key, req.Model)
		}
		if err != nil {
			return nil, err
		}
		a.broadcastStateChanged("credentials.added")
		return cr, nil

	case mesh.MethodCredentialRemove:
		var req mesh.CredentialIDRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.Creds.Remove(req.ID); err != nil {
			return nil, err
		}
		st, _ := a.Settings()
		changed := false
		if st.DefaultCredential == req.ID {
			st.DefaultCredential = ""
			changed = true
		}
		if st.WebSearch.Credential == req.ID {
			delete(st.WebSearchEarlier, st.WebSearch.Key())
			st.WebSearch = WebSearch{}
			changed = true
		}
		if changed {
			if err := a.SaveSettings(st); err != nil {
				return nil, err
			}
		}
		a.broadcastStateChanged("credentials.removed")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodCredentialDefault:
		var req mesh.CredentialIDRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		s, _ := a.Settings()
		s.DefaultCredential = req.ID
		if err := a.SaveSettings(s); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("credentials.default")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodCredentialSetModel:
		var req mesh.CredentialSetModelRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.Creds.SetModel(req.ID, req.Model); err != nil {
			return nil, err
		}
		s, _ := a.Settings()
		s.DefaultCredential = req.ID
		if err := a.SaveSettings(s); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("credentials.model")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodCredentialSetContext:
		var req mesh.CredentialSetContextRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		cr, err := a.Creds.Get(req.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(credentials.EnabledModels(cr), req.Model) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("no model %q on credential %s", req.Model, req.ID)}
		}
		// Only the sizes a menu offers: anything else would be a window
		// no runtime was asked to keep to.
		if sizes, _ := ContextSizes(cr, a.ModelInfo(cr, req.Model)); !slices.Contains(sizes, req.Context) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("context size not offered: %d", req.Context)}
		}
		if err := a.Creds.SetContext(req.ID, req.Model, req.Context); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("credentials.context")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodSoulSave:
		var req mesh.SoulSaveRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.Personal.SetSoul(req.Text); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("soul.saved")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodPluginRestart:
		var req mesh.PluginNameRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.RestartPlugin(ctx, req.Name); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("plugin.restarted")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodPluginUninstall:
		var req mesh.PluginNameRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}
		if err := a.UninstallPlugin(ctx, req.Name); err != nil {
			return nil, err
		}
		a.broadcastStateChanged("plugin.uninstalled")
		return map[string]bool{"ok": true}, nil

	case mesh.MethodBotHistory:
		var req mesh.BotHistoryRequest
		if err := json.Unmarshal(params, &req); err != nil || req.BotID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.bot.history needs botId"}
		}
		if req.BotID == bots.IndexID {
			return a.remoteAssistantHistory(req)
		}
		return a.remoteBotHistory(peer.DeviceID, req)

	case mesh.MethodBotSend:
		var req mesh.BotSendRequest
		if err := json.Unmarshal(params, &req); err != nil || req.BotID == "" || req.ID == "" || strings.TrimSpace(req.Text) == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.bot.send needs botId, id and text"}
		}
		if req.BotID == bots.IndexID {
			return a.remoteAssistantSend(ctx, req)
		}
		return a.remoteBotSend(ctx, peer.DeviceID, req)

	case mesh.MethodBotAction:
		var req mesh.BotActionRequest
		if err := json.Unmarshal(params, &req); err != nil || req.BotID == "" || req.MessageID == "" || req.Action == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.bot.action needs botId, messageId and action"}
		}
		if req.BotID == bots.IndexID {
			return a.remoteAssistantAction(ctx, req)
		}
		return a.remoteBotAction(ctx, peer.DeviceID, req)

	case mesh.MethodRoomList:
		return a.remoteRoomList()

	case mesh.MethodRoomHistory:
		var req mesh.RoomRequest
		if err := json.Unmarshal(params, &req); err != nil || req.RoomID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.room.history needs roomId"}
		}
		return a.remoteRoomHistory(req)

	case mesh.MethodRoomSend:
		var req mesh.RoomSendRequest
		if err := json.Unmarshal(params, &req); err != nil || req.RoomID == "" || req.ID == "" || strings.TrimSpace(req.Text) == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.room.send needs roomId, id and text"}
		}
		return a.remoteRoomSend(peer, req)

	case mesh.MethodRoomStop:
		var req mesh.RoomRequest
		if err := json.Unmarshal(params, &req); err != nil || req.RoomID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.room.stop needs roomId"}
		}
		return a.remoteRoomStop(req)

	case mesh.MethodRoomSetPaused:
		var req mesh.RoomPausedRequest
		if err := json.Unmarshal(params, &req); err != nil || req.RoomID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.room.setPaused needs roomId and paused"}
		}
		return a.remoteRoomSetPaused(req)

	case mesh.MethodRoomConfirmPoint:
		var req mesh.RoomPointRequest
		if err := json.Unmarshal(params, &req); err != nil || req.RoomID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.room.confirmPoint needs roomId"}
		}
		return a.remoteRoomConfirm(req)

	case mesh.MethodCardCreate:
		var req mesh.CardCreateRequest
		if err := json.Unmarshal(params, &req); err != nil || req.ID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.card.create needs id"}
		}
		return a.remoteCardCreate(ctx, peer.DeviceID, req)

	case mesh.MethodCardUpdate:
		var req mesh.CardUpdateRequest
		if err := json.Unmarshal(params, &req); err != nil || req.ID == "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote.card.update needs id"}
		}
		store, c, ok := a.cardStore(req.ID)
		if !ok || ((store == a.OrgBoard || isOrgBot(c.Assignee)) && !a.orgCaller(peer.DeviceID, req.OrgClaim)) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "卡片不在这台设备上"}
		}
		return a.applyCardAction(ctx, req)

	case mesh.MethodSandboxOpen, mesh.MethodSandboxExec, mesh.MethodSandboxRead, mesh.MethodSandboxWrite,
		mesh.MethodSandboxList, mesh.MethodSandboxClose, mesh.MethodTaskStart, mesh.MethodHandsList, mesh.MethodHandEnded,
		mesh.MethodTaskInput, mesh.MethodWorktree, mesh.MethodHandIdle:
		return a.remoteHand(ctx, peer, method, params)

	default:
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: fmt.Sprintf("unknown remote method %q", method)}
	}
}

// errFolderExists is a new workspace folder's name already taken in its
// parent.
var errFolderExists = errors.New("folder already exists")

// makeWorkspaceDir creates the folder of a workspace a controller adds
// with a new folder: one new folder, not hidden, in a parent that exists.
// The controller sends the name alone, so the path is joined in this
// host's format; it returns the folder's path.
func makeWorkspaceDir(parent, name string) (string, error) {
	if !filepath.IsAbs(parent) || filepath.Clean(parent) != parent {
		return "", &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("not an absolute folder path: %q", parent)}
	}
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) ||
		filepath.Base(name) != name || filepath.VolumeName(name) != "" {
		return "", &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("not a folder name: %q", name)}
	}
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("%w: %s", errFolderExists, name)
		}
		return "", err
	}
	return dir, nil
}

// listDirs lists the folders in dir ("" is the home folder) for a
// controller choosing a workspace folder: hidden ones left out, by name
// ignoring case, each with the workspace already on it.
func (a *App) listDirs(dir string) (*mesh.DirsResponse, error) {
	home, _ := os.UserHomeDir()
	if dir == "" {
		dir = home
	}
	if !filepath.IsAbs(dir) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("not an absolute path: %q", dir)}
	}
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	wss, _ := a.Workspaces.All()
	onDir := func(p string) string {
		for _, w := range wss {
			if workspace.SamePath(w.Dir, p) {
				return w.Name
			}
		}
		return ""
	}
	out := &mesh.DirsResponse{Path: dir, Home: home, Dirs: []mesh.DirEntry{}, Crumbs: dirCrumbs(dir, home), Places: workspaceParents(wss, home)}
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = parent
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			fi, err := os.Stat(p)
			isDir = err == nil && fi.IsDir()
		}
		if isDir {
			out.Dirs = append(out.Dirs, mesh.DirEntry{Name: name, Path: p, Workspace: onDir(p)})
		}
	}
	sort.SliceStable(out.Dirs, func(i, j int) bool {
		return strings.ToLower(out.Dirs[i].Name) < strings.ToLower(out.Dirs[j].Name)
	})
	if len(out.Dirs) > mesh.MaxDirs {
		out.Dirs, out.Truncated = out.Dirs[:mesh.MaxDirs], true
	}
	return out, nil
}

// workspaceParents lists the folders that hold workspaces, most first
// (then by path), leaving out home and the root, at most four: in this
// host's path format, which a controller cannot take apart itself.
func workspaceParents(wss []workspace.Workspace, home string) []mesh.DirEntry {
	count := map[string]int{}
	for _, w := range wss {
		parent := filepath.Dir(w.Dir)
		if parent == w.Dir || filepath.Dir(parent) == parent || home != "" && workspace.SamePath(parent, home) {
			continue
		}
		count[parent]++
	}
	out := make([]mesh.DirEntry, 0, len(count))
	for p := range count {
		out = append(out, mesh.DirEntry{Name: filepath.Base(p), Path: p})
	}
	sort.Slice(out, func(i, j int) bool {
		if count[out[i].Path] != count[out[j].Path] {
			return count[out[i].Path] > count[out[j].Path]
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

// dirCrumbs lists the folders from the top down to dir: the home folder
// ("~") when dir is in it, else the root (a drive's on Windows), each
// with its path in this host's format.
func dirCrumbs(dir, home string) []mesh.DirEntry {
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	var out []mesh.DirEntry
	for d := dir; ; {
		if home != "" && workspace.SamePath(d, home) {
			out = append(out, mesh.DirEntry{Name: "~", Path: d})
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			out = append(out, mesh.DirEntry{Name: d, Path: d})
			break
		}
		out = append(out, mesh.DirEntry{Name: filepath.Base(d), Path: d})
		d = parent
	}
	slices.Reverse(out)
	return out
}

func (a *App) broadcastEvent(runtimeID string, e alrt.Event) {
	wsID := a.RuntimeWorkspace(runtimeID)
	n := a.live.fold(a, wsID, runtimeID, e)
	if a.Mesh == nil {
		return
	}
	a.Mesh.BroadcastNotification(mesh.NotifyEvent, mesh.EventPush{
		WorkspaceID: wsID,
		RuntimeID:   runtimeID,
		Event:       e,
		N:           n,
	})
}

func (a *App) broadcastRuntimeExit(k alrt.Key, runtimeID string, err error) {
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	n := a.live.exited(a, runtimeID, errStr)
	if a.Mesh == nil {
		return
	}
	a.Mesh.BroadcastNotification(mesh.NotifyRuntimeExit, mesh.RuntimeExitPush{
		Key:       k,
		RuntimeID: runtimeID,
		Error:     errStr,
		N:         n,
	})
}

// TasksChanged tells the paired devices a task's record changed here (its
// permission mode, say), so they read it again.
func (a *App) TasksChanged(reason string) { a.broadcastStateChanged(reason) }

func (a *App) broadcastStateChanged(reason string) {
	if a.Mesh == nil {
		return
	}
	a.Mesh.BroadcastNotification(mesh.NotifyStateChanged, mesh.StateChangedPush{Reason: reason})
}

// sendTask puts a message into a task, or a new one, for a controller.
func (a *App) sendTask(ctx context.Context, peer mesh.TrustedPeer, req mesh.TaskSendRequest) (any, error) {
	if len(req.Attachments) == 0 && strings.TrimSpace(req.Text) == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "message text is required"}
	}
	ws, err := a.Workspaces.Find(req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	sid := req.SessionID
	isNew := false
	if sid == "" {
		sid, isNew = "chat-"+shortRandHex(6), true
		if once := onceKey(peer, req.MessageID); once != "" {
			// A try that failed halfway may have made the conversation.
			sid = "chat-" + once[:12]
			_, made := a.Tasks.Get(ws.ID, sid)
			isNew = !made
		}
	}
	taskDir := ws.Dir
	if saved, ok := a.Tasks.Get(ws.ID, sid); ok && saved.Worktree != nil && saved.Worktree.Dir() != "" {
		taskDir = saved.Worktree.Dir()
	}
	if a.RestoringFiles(taskDir) {
		return nil, ErrRestoring
	}
	if sid != "" {
		if err := a.heldError(ws.ID, sid); err != nil {
			// In the user's hands in a terminal on this device: nothing
			// goes in from another either (ADR 0011).
			return nil, err
		} else if err := a.handedError(ws.ID, sid); err != nil {
			// Another agent goes on with it in the same folder.
			return nil, err
		}
	}
	if sid != "" {
		if saved, ok := a.Tasks.Get(ws.ID, sid); ok && saved.IsTerminal() {
			if len(req.Attachments) > 0 {
				return nil, errors.New("终端不接受聊天附件")
			}
			if a.Terminals == nil {
				return nil, errors.New("桌面端终端会话服务不可用")
			}
			if err := a.sendTerminal(ctx, ws, saved, req); err != nil {
				return nil, err
			}
			return mesh.TaskSendResponse{
				WorkspaceID: ws.ID,
				SessionID:   sid,
				RuntimeID:   "terminal:" + sid,
			}, nil
		}
	}
	if len(req.Attachments) > 0 {
		if peer.Role != mesh.RoleFull {
			return nil, errMobileRole
		}
		req.Text, err = a.mobileAttachments(req.Text, req.Attachments)
		if err != nil {
			return nil, err
		}
	}
	rtKind := req.RuntimeKind
	if rtKind == "" {
		rtKind = a.DefaultRuntimeIn(ws.ID)
	}
	// A new task gets the mode the phone picked, else this device's
	// default, as one started in the window does (ADR 0018 决定 1); an
	// executor other than Index takes it at launch.
	perm := a.DefaultPermissionIn(ws.ID)
	if req.Permission != "" {
		if req.Permission != permission.Norm(req.Permission) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "permission 只能是 " + strings.Join(permission.Tiers, "、") + " 之一"}
		}
		perm = req.Permission
	}
	if perm == permission.Workspace {
		perm = ""
	}
	var proc *alrt.Process
	if saved, ok := a.Tasks.Get(ws.ID, sid); !isNew && ok {
		proc, err = a.OpenTaskRuntime(ctx, ws.ID, &saved)
	} else {
		proc, err = a.OpenSessionRuntime(withPermission(ctx, perm), ws.ID, sid, rtKind)
	}
	if err != nil {
		return nil, err
	}
	if isNew {
		now := time.Now().UTC()
		_ = a.Tasks.Put(ws.ID, tasks.Task{
			ID:         sid,
			Title:      truncateTitle(req.Text),
			Runtime:    rtKind,
			Permission: perm,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
		a.broadcastStateChanged("task.created")
	} else {
		// Restore persisted conversation history when the runtime process was
		// freshly launched after idle exit, stop, or restart.
		_ = proc.Resume(ctx, sid)
	}
	// An Index session takes the task's mode with the prompt.
	promptOpts := alrt.PromptOptions{PermissionMode: a.taskMode(proc, ws.ID, sid), MessageID: req.MessageID}
	if req.Mode == "steer" || req.Mode == "queue" {
		promptOpts.Mode = req.Mode
	}
	prompt, rebuiltSent := a.RebuiltPrompt(ws.ID, sid, req.Text)
	if _, err := proc.PromptWith(ctx, sid, []any{map[string]string{"type": "text", "text": prompt}}, promptOpts); err != nil {
		return nil, err
	}
	rebuiltSent()
	return mesh.TaskSendResponse{
		WorkspaceID: ws.ID,
		SessionID:   sid,
		RuntimeID:   proc.ID,
	}, nil
}

func shortRandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncateTitle(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// redactedSecret replaces passwords embedded in URLs of the settings that
// are mirrored to remote devices (snapshots never carry secrets).
const redactedSecret = "redacted"

// redactURLSecret replaces the password of a URL's userinfo
// (http://user:pass@host) with redactedSecret.
func redactURLSecret(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, has := u.User.Password(); !has {
		return raw
	}
	u.User = url.UserPassword(u.User.Username(), redactedSecret)
	return u.String()
}

// restoreURLSecret undoes redactURLSecret when a remote device saves back a
// URL it received redacted and did not change, so the password is kept.
func restoreURLSecret(incoming, current string) string {
	if incoming != current && redactURLSecret(current) == incoming {
		return current
	}
	return incoming
}

func redactSettingsSecrets(s Settings) Settings {
	s.Notifications = NotificationSettings{} // Desktop preferences and file paths stay local.
	s.NetworkProxy.URL = redactURLSecret(s.NetworkProxy.URL)
	s.UpdateSource = redactURLSecret(s.UpdateSource)
	s.WebSearch.BaseURL = redactURLSecret(s.WebSearch.BaseURL)
	if len(s.WebSearchEarlier) > 0 {
		earlier := make(map[string]WebSearch, len(s.WebSearchEarlier))
		for k, w := range s.WebSearchEarlier {
			w.BaseURL = redactURLSecret(w.BaseURL)
			earlier[k] = w
		}
		s.WebSearchEarlier = earlier
	}
	return s
}

func restoreSettingsSecrets(s, cur Settings) Settings {
	s.Notifications = cur.Notifications
	s.NetworkProxy.URL = restoreURLSecret(s.NetworkProxy.URL, cur.NetworkProxy.URL)
	s.UpdateSource = restoreURLSecret(s.UpdateSource, cur.UpdateSource)
	s.WebSearch.BaseURL = restoreURLSecret(s.WebSearch.BaseURL, cur.WebSearch.BaseURL)
	for k, w := range s.WebSearchEarlier {
		if c, ok := cur.WebSearchEarlier[k]; ok {
			w.BaseURL = restoreURLSecret(w.BaseURL, c.BaseURL)
			s.WebSearchEarlier[k] = w
		}
	}
	return s
}

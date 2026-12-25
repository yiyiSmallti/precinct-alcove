package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/sandbox"
)

// Hands (ADR 0012 design 4, phase B4): the brain lives on a bot's home, the
// hands — a sandbox and the executors a card starts — on the device the
// bot picked. The home keeps where each card's hands are (board.Hand); the
// device keeps what it runs for which card (hosted) and shows a banner for
// each. Local hands go through the same code without the network, so a bot
// does not tell its home from another device.

// DefaultHandStopWait is how long an executor gets to stop before its
// process is ended.
const DefaultHandStopWait = 30 * time.Second

// DefaultRemoteSandboxIdle is how long a sandbox opened for another
// device's card may sit idle while that home is offline before it is
// closed; idle counts from the end of its last command or file call.
const DefaultRemoteSandboxIdle = 10 * time.Minute

// DefaultPromptAckWait is how long a runtime gets to accept a prompt. The
// answer to session/prompt is only the acceptance, not the turn; one that
// never comes must not hold a card's locks, so 停止 and the wall-clock
// limit still reach the executor.
const DefaultPromptAckWait = 2 * time.Minute

func (a *App) promptAckWait() time.Duration {
	if a.cfg.PromptAckWait > 0 {
		return a.cfg.PromptAckWait
	}
	return DefaultPromptAckWait
}

func (a *App) remoteSandboxIdle() time.Duration {
	if a.cfg.RemoteSandboxIdle > 0 {
		return a.cfg.RemoteSandboxIdle
	}
	return DefaultRemoteSandboxIdle
}

type handsState struct {
	mu sync.Mutex
	// hosted is what this device runs, by card id; it lives as long as
	// the processes do, so it is not kept on disk.
	hosted map[string]*mesh.HostedHand
	// cardMu serializes open, stop and switch of one card.
	cardMu map[string]*sync.Mutex
	// hostMu serializes starting and stopping what this device runs for
	// one card, so a stop never misses an executor being started.
	hostMu map[string]*sync.Mutex
	// policies are the sandbox policies of hosted cards, so a sandbox
	// closed while idle opens again on the next use.
	policies map[string]sandbox.Policy
	// inFlight counts the sandbox calls (exec, file) under way for each
	// hosted card: a sandbox in use is never idle.
	inFlight map[string]int
	// lastOwner is the device the owner last named for each bot's card.
	lastOwner map[string]string
	loaded    bool
}

func (a *App) handStopWait() time.Duration {
	if a.cfg.HandStopWait > 0 {
		return a.cfg.HandStopWait
	}
	return DefaultHandStopWait
}

func (a *App) placementFile() string { return filepath.Join(a.Layout.Root, "board", "placement.json") }

func (a *App) handsLoad() {
	if a.hands.loaded {
		return
	}
	a.hands.loaded = true
	a.hands.hosted = map[string]*mesh.HostedHand{}
	a.hands.cardMu = map[string]*sync.Mutex{}
	a.hands.hostMu = map[string]*sync.Mutex{}
	a.hands.policies = map[string]sandbox.Policy{}
	a.hands.inFlight = map[string]int{}
	a.hands.lastOwner = map[string]string{}
	_ = fsutil.ReadJSON(a.placementFile(), &a.hands.lastOwner)
	if a.hands.lastOwner == nil {
		a.hands.lastOwner = map[string]string{}
	}
}

func (a *App) lockCard(id string) func() {
	return a.lockIn(func() map[string]*sync.Mutex { return a.hands.cardMu }, id)
}

// lockHosted serializes this device's own work for a card (the device
// side; lockCard is the home's).
func (a *App) lockHosted(id string) func() {
	return a.lockIn(func() map[string]*sync.Mutex { return a.hands.hostMu }, id)
}

func (a *App) lockIn(set func() map[string]*sync.Mutex, id string) func() {
	a.hands.mu.Lock()
	a.handsLoad()
	locks := set()
	m := locks[id]
	if m == nil {
		m = &sync.Mutex{}
		locks[id] = m
	}
	a.hands.mu.Unlock()
	m.Lock()
	return m.Unlock
}

func (a *App) lastOwnerDevice(bot string) string {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	return a.hands.lastOwner[bot]
}

func (a *App) setLastOwner(bot, device string) {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	if a.hands.lastOwner[bot] == device {
		return
	}
	a.hands.lastOwner[bot] = device
	_ = os.MkdirAll(filepath.Dir(a.placementFile()), 0o700)
	_ = fsutil.WriteJSON(a.placementFile(), a.hands.lastOwner, 0o600)
}

// handLog records a hand call on the device that serves it (design 4: the
// target device logs every call with its bot and card).
func (a *App) handLog(from, method string, ref mesh.HandRef, detail string) {
	path := filepath.Join(a.Layout.Root, "logs", "bot-hands.jsonl")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	line, _ := json.Marshal(map[string]any{"at": time.Now().UTC(), "from": from, "method": method, "botId": ref.BotID, "cardId": ref.CardID, "detail": detail})
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// ---- the device side: what this device runs for a card

// sandboxBotID is the folder a bot's sandbox uses here: its own id for a
// bot at home here, apart from it for another device's bot.
func (a *App) sandboxBotID(home, bot string) string {
	if home == a.Identity.ID {
		return bot
	}
	short := home
	if len(short) > 8 {
		short = short[:8]
	}
	return "r." + short + "." + bot
}

func hostedCopy(h *mesh.HostedHand) mesh.HostedHand {
	c := *h
	c.Executors = append([]mesh.HostExec(nil), h.Executors...)
	return c
}

// hostOpen opens a card's hands on this device for a bot whose home is
// home: the sandbox (unless the bot's work needs executors only) and the
// banner.
func (a *App) hostOpen(ctx context.Context, home, homeName string, req mesh.SandboxOpenRequest) (mesh.SandboxOpenResponse, error) {
	if req.BotID == "" || req.CardID == "" {
		return mesh.SandboxOpenResponse{}, errCard("botId 和 cardId 都要有")
	}
	unlock := a.lockHosted(req.CardID)
	defer unlock()
	a.hands.mu.Lock()
	a.handsLoad()
	if h := a.hands.hosted[req.CardID]; h != nil {
		a.hands.mu.Unlock()
		if h.Home != home || h.BotID != req.BotID {
			return mesh.SandboxOpenResponse{}, errCard("这张卡片在这台设备上已经有别人的手")
		}
		return mesh.SandboxOpenResponse{SandboxID: h.SandboxID, Platform: a.Sandboxes.Kind()}, nil // a resend
	}
	a.hands.mu.Unlock()
	for _, ex := range req.Executors {
		if !a.executorReady(home, req.BotID, ex) {
			return mesh.SandboxOpenResponse{}, errCard("这台设备没有可用的执行者 %s", ex)
		}
	}
	if req.Workspace != "" {
		if w, err := a.Workspaces.Find(req.Workspace); err != nil || !a.handWorkspace(w, home, req.BotID, req.CardID) {
			return mesh.SandboxOpenResponse{}, errCard("工作区 %s 不在这台设备上", req.Workspace)
		}
	}
	h := &mesh.HostedHand{HandRef: req.HandRef, Home: home, HomeName: homeName, BotName: req.BotName, CardTitle: req.CardTitle, Since: time.Now().UTC(), LastUse: time.Now().UTC()}
	if req.Sandbox {
		have, _ := a.BotSecrets()
		for _, s := range req.Secrets {
			if !slices.Contains(have, s) {
				return mesh.SandboxOpenResponse{}, errCard("这台设备上没有密钥「%s」", s)
			}
		}
		wall, _ := parseWallTime(req.WallTime)
		pol := sandbox.Policy{BotID: a.sandboxBotID(home, req.BotID), CardID: req.CardID, Network: req.Network, Secrets: req.Secrets, WallTime: wall}
		id, err := a.openHostedSandbox(ctx, pol)
		if err != nil {
			return mesh.SandboxOpenResponse{}, errCard("开沙盒失败：%v", err)
		}
		h.SandboxID = id
		a.hands.mu.Lock()
		a.hands.policies[req.CardID] = pol
		a.hands.mu.Unlock()
	}
	a.hands.mu.Lock()
	a.hands.hosted[req.CardID] = h
	a.hands.mu.Unlock()
	if wall, _ := parseWallTime(req.WallTime); wall > 0 {
		// The hand keeps the limit itself: there may be no sandbox, or it
		// may be closed while the executors go on.
		card := req.CardID
		time.AfterFunc(wall, func() {
			a.hands.mu.Lock()
			same := a.hands.hosted[card] == h
			a.hands.mu.Unlock()
			if same {
				a.hostedEnded(card, "到了墙钟上限 "+req.WallTime)
			}
		})
	}
	a.handLog(home, mesh.MethodSandboxOpen, req.HandRef, req.Reason)
	a.botsChanged() // the banner
	if home != a.Identity.ID && a.cfg.Notify != nil {
		a.cfg.Notify("「"+req.BotName+"」在这台设备上干活", fmt.Sprintf("「%s」正在这台设备上做「%s」（设备：%s）", req.BotName, req.CardTitle, homeName))
	}
	return mesh.SandboxOpenResponse{SandboxID: h.SandboxID, Platform: a.Sandboxes.Kind()}, nil
}

// openHostedSandbox opens a card's sandbox; one that ends by itself (its
// wall-clock limit) ends the card's hands here.
func (a *App) openHostedSandbox(ctx context.Context, pol sandbox.Policy) (string, error) {
	card := pol.CardID
	sb, err := a.Sandboxes.Open(context.WithoutCancel(ctx), pol, func(st sandbox.Status) {
		if st.State == "failed" {
			go a.hostedEnded(card, st.Reason)
		}
	})
	if err != nil {
		return "", err
	}
	return sb.ID(), nil
}

func parseWallTime(s string) (time.Duration, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return time.ParseDuration(s)
}

// Index runs only for a local personal bot explicitly given that runtime.
// An omitted executor must never select it through NormalizeKind.
func (a *App) executorReady(home, botID, kind string) bool {
	if kind == alrt.KindIndex {
		if home != a.Identity.ID || isOrgBot(botID) {
			return false
		}
		if b, ok := a.localBot(botID); !ok || b.Home != home || b.Source == bots.SourceOrg || !slices.Contains(b.Hands.Executors, kind) {
			return false
		}
	}
	for _, p := range a.AvailableRuntimes() {
		if p.Kind == kind {
			return p.Ready
		}
	}
	return false
}

// hosted returns what this device runs for card, checked against the home
// that asks ("" skips the check).
func (a *App) hostedFor(card, home string) (*mesh.HostedHand, error) {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	h := a.hands.hosted[card]
	if h == nil {
		return nil, errCard("这台设备上没有卡片 %s 的手", card)
	}
	if home != "" && h.Home != home {
		return nil, errCard("卡片 %s 的手不是你开的", card)
	}
	h.LastUse = time.Now().UTC()
	return h, nil
}

func (a *App) hostSandbox(card, home string) (*sandbox.Sandbox, error) {
	h, err := a.hostedFor(card, home)
	if err != nil {
		return nil, err
	}
	a.hands.mu.Lock()
	id := h.SandboxID
	pol, reopen := a.hands.policies[card]
	a.hands.mu.Unlock()
	if sb := a.Sandboxes.Get(id); id != "" && sb != nil {
		return sb, nil
	}
	if !reopen {
		if id == "" {
			return nil, errCard("这张卡片只开了执行者，没有沙盒")
		}
		return nil, errCard("卡片 %s 的沙盒已经关了", card)
	}
	// Closed while idle (its home was away): it opens again, unless a
	// stop came in meanwhile.
	unlock := a.lockHosted(card)
	defer unlock()
	a.hands.mu.Lock()
	cur := a.hands.hosted[card]
	pol, reopen = a.hands.policies[card]
	id = h.SandboxID
	a.hands.mu.Unlock()
	if cur != h || !reopen {
		return nil, errCard("卡片 %s 的手已经停了", card)
	}
	if sb := a.Sandboxes.Get(id); id != "" && sb != nil {
		return sb, nil
	}
	nid, err := a.openHostedSandbox(context.Background(), pol)
	if err != nil {
		return nil, errCard("重新开沙盒失败：%v", err)
	}
	a.hands.mu.Lock()
	h.SandboxID = nid
	a.hands.mu.Unlock()
	return a.Sandboxes.Get(nid), nil
}

// sandboxBusy marks a sandbox call for card under way; the returned func
// ends it, and the idle time counts from then.
func (a *App) sandboxBusy(card string) func() {
	a.hands.mu.Lock()
	a.handsLoad()
	a.hands.inFlight[card]++
	a.hands.mu.Unlock()
	return func() {
		a.hands.mu.Lock()
		if a.hands.inFlight[card]--; a.hands.inFlight[card] <= 0 {
			delete(a.hands.inFlight, card)
		}
		if h := a.hands.hosted[card]; h != nil {
			h.LastUse = time.Now().UTC()
		}
		a.hands.mu.Unlock()
	}
}

func (a *App) hostExec(ctx context.Context, home string, req mesh.SandboxExecRequest) (sandbox.Result, error) {
	defer a.sandboxBusy(req.CardID)()
	sb, err := a.hostSandbox(req.CardID, home)
	if err != nil {
		return sandbox.Result{}, err
	}
	a.handLog(home, mesh.MethodSandboxExec, req.HandRef, strings.Join(req.Argv, " "))
	return sb.Exec(ctx, sandbox.ExecRequest{Argv: req.Argv, Cwd: req.Cwd, Env: req.Env, Timeout: time.Duration(req.TimeoutMs) * time.Millisecond})
}

func (a *App) hostFS(ctx context.Context, home, method string, req mesh.SandboxFSRequest) (any, error) {
	defer a.sandboxBusy(req.CardID)()
	sb, err := a.hostSandbox(req.CardID, home)
	if err != nil {
		return nil, err
	}
	a.handLog(home, method, req.HandRef, req.Path)
	switch method {
	case mesh.MethodSandboxRead:
		s, err := sb.ReadFile(ctx, req.Path)
		return map[string]string{"data": s}, err
	case mesh.MethodSandboxWrite:
		return map[string]bool{"ok": true}, sb.WriteFile(ctx, req.Path, []byte(req.Data))
	default:
		names, err := sb.List(ctx, req.Path)
		return map[string]any{"names": names}, err
	}
}

// hostClose closes the card's sandbox here; its executors keep running.
func (a *App) hostClose(home string, ref mesh.HandRef) error {
	h, err := a.hostedFor(ref.CardID, home)
	if err != nil {
		return err
	}
	a.hands.mu.Lock()
	delete(a.hands.policies, ref.CardID)
	id := h.SandboxID
	a.hands.mu.Unlock()
	if sb := a.Sandboxes.Get(id); sb != nil {
		_ = sb.Close()
	}
	a.handLog(home, mesh.MethodSandboxClose, ref, "")
	return nil
}

// hostTaskStart starts an executor for a card whose hands are open here:
// in a worktree of its own when the workspace is a git repository, so the
// executor is a process of its own that stopping the card ends.
func (a *App) hostTaskStart(ctx context.Context, home string, req mesh.TaskStartRequest) (mesh.TaskStartResponse, error) {
	unlock := a.lockHosted(req.CardID)
	defer unlock()
	h, err := a.hostedFor(req.CardID, home)
	if err != nil {
		return mesh.TaskStartResponse{}, err
	}
	if strings.TrimSpace(req.Brief) == "" {
		return mesh.TaskStartResponse{}, errCard("执行者要一段说明（brief）")
	}
	kind := req.Executor
	if !a.executorReady(home, req.BotID, kind) {
		return mesh.TaskStartResponse{}, errCard("这台设备没有可用的执行者 %s", req.Executor)
	}
	w, err := a.Workspaces.Find(req.WorkspaceID)
	if err != nil || !a.handWorkspace(w, home, h.BotID, req.CardID) {
		return mesh.TaskStartResponse{}, errCard("工作区 %s 不在这台设备上", req.WorkspaceID)
	}
	if req.Worktree != "" && !worktreeName.MatchString(req.Worktree) {
		return mesh.TaskStartResponse{}, errCard("分支名由小写字母、数字和连字符组成，不超过 64 字")
	}
	tier := a.handTier(w.ID, req.Permission)
	if req.TaskID != "" {
		return a.hostCodeTaskStart(ctx, home, h, w, kind, tier, req)
	}
	a.hands.mu.Lock()
	n := len(h.Executors) + 1
	a.hands.mu.Unlock()
	// Unique across opens of the same card: a stopped card keeps its
	// worktree and branch, and a new executor must not land on them.
	sid := fmt.Sprintf("bot-%s-%d-%s", strings.TrimPrefix(req.CardID, "card-"), n, shortRandHex(2))
	name := req.Worktree
	if name == "" {
		name = sid
	}
	wt, werr := a.PrepareWorktree(w, name)
	if werr != nil {
		if _, aerr := worktree.Available(w.Dir); aerr == nil {
			return mesh.TaskStartResponse{}, errCard("建分支失败：%v", werr)
		}
		wt = nil // not a repository: the executor runs in the workspace itself
	}
	now := time.Now().UTC()
	title := req.Title
	if title == "" {
		title = h.CardTitle
	}
	t := tasks.Task{ID: sid, Title: truncateTitle(title), Source: "bot:" + req.BotID, Runtime: kind, Worktree: wt, Permission: tier, CreatedAt: now, UpdatedAt: now}
	if err := a.Tasks.Put(w.ID, t); err != nil {
		return mesh.TaskStartResponse{}, err
	}
	proc, err := a.OpenTaskRuntime(ctx, w.ID, &t)
	if err != nil {
		return mesh.TaskStartResponse{}, err
	}
	ex := mesh.HostExec{WorkspaceID: w.ID, SessionID: sid, Executor: proc.Spec.Kind, Profile: proc.Spec.Profile, Cwd: proc.Spec.Cwd, Worktree: proc.Spec.Worktree, Permission: proc.Spec.Key().Permission, BotMemory: proc.Spec.BotMemory.Enabled()}
	a.hands.mu.Lock()
	h.Executors = append(h.Executors, ex)
	a.hands.mu.Unlock()
	// Bounded: this holds the card's locks, which 停止 and the wall-clock
	// limit need; the executor is listed above, so a stop still ends it.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.promptAckWait())
	_, err = a.promptTaskFrom(pctx, proc, w.ID, sid, req.Brief, handPlugin(home, req.BotID))
	timedOut := err != nil && errors.Is(pctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil {
		if timedOut {
			return mesh.TaskStartResponse{}, errCard("执行者 %s 在 %s 内没有接下说明", kind, humanWait(a.promptAckWait()))
		}
		return mesh.TaskStartResponse{}, err
	}
	a.broadcastStateChanged("task.created")
	a.handLog(home, mesh.MethodTaskStart, req.HandRef, kind+" "+sid)
	out := mesh.TaskStartResponse{WorkspaceID: w.ID, SessionID: sid, RuntimeID: proc.ID}
	if wt != nil {
		out.WorktreePath = wt.Path
	}
	return out, nil
}

// handWorkspace reports whether the hand of bot, whose home is home, may
// work in w for card: a personal bot in personal workspaces (design 8), the
// coding bot's organisation instance only in a workspace an organisation's
// plugin owns (an Issue's repository, ADR 0011 C5), and a member's own bot
// there only for the live code Issue card the organisation's Index gave it
// in that workspace (orgissues.go), not for its other cards; in an
// organisation workspace only for this device itself: no other device's
// bot reaches one.
func (a *App) handWorkspace(w *workspace.Workspace, home, bot, card string) bool {
	switch {
	case w.OwnerName() == workspace.Personal:
		return bot != OrgCodeID
	case home != a.Identity.ID:
		return false
	case bot == OrgCodeID:
		return true
	}
	c, err := a.Board.Get(card)
	return err == nil && c.Assignee == bot && c.WorkspaceID == w.ID && a.memberIssueCard(c)
}

// handTier is the tier a card's executor runs at here: the one its home
// asked for, within this device's own default and the project's tier, as
// for a task another device hands over (dispatch.go). The organisation's
// cap bounds the launch itself (effectivePermission).
func (a *App) handTier(wsID, want string) string {
	if want == "" {
		want = permission.Workspace
	}
	return a.projectTier(wsID, permission.Min(permission.Norm(want), a.DefaultPermission()))
}

func (a *App) runtimeOf(k alrt.Key) (alrt.Info, bool) {
	for _, info := range a.RunningRuntimes() {
		if info.Key == k {
			return info, true
		}
	}
	return alrt.Info{}, false
}

// hostStop stops everything this device runs for card: each executor is
// asked to stop and, if it has not within the stop wait, its process is
// ended; then the sandbox closes and the banner goes. home "" skips the
// check of who asks. It answers each executor's outcome.
func (a *App) hostStop(ctx context.Context, home, card string) (mesh.TaskCancelResponse, error) {
	unlock := a.lockHosted(card)
	defer unlock()
	a.hands.mu.Lock()
	a.handsLoad()
	h := a.hands.hosted[card]
	a.hands.mu.Unlock()
	out := mesh.TaskCancelResponse{Cancelled: true, SandboxClosed: true}
	if h == nil {
		return out, nil // nothing (left) here
	}
	if home != "" && h.Home != home {
		return out, errCard("卡片 %s 的手不是你开的", card)
	}
	wait := a.handStopWait()
	allStopped := true
	for _, ex := range hostedCopy(h).Executors {
		ex, starting := a.stopStarting(card, ex, wait)
		k := alrt.Key{Profile: ex.Profile, Cwd: ex.Cwd, Kind: alrt.NormalizeKind(ex.Executor), Worktree: ex.Worktree, Permission: ex.Permission, BotMemory: ex.BotMemory}
		a.sessions.mu.Lock()
		var runtimeID string
		if session := a.sessions.get(ex.WorkspaceID, ex.SessionID); session != nil {
			runtimeID = session.runtime
		}
		a.sessions.mu.Unlock()
		if process := a.Runtimes.ByID(runtimeID); process != nil && process.Spec.BotMemory.Enabled() {
			k = process.Spec.Key()
		}
		st := mesh.ExecutorStopped{SessionID: ex.SessionID, Tokens: ex.Tokens}
		info, running := a.runtimeOf(k)
		if running {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = a.CancelSession(cctx, info.ID, ex.SessionID)
			cancel()
		}
		if running && k.Worktree == "" {
			// A runtime shared with the owner's own sessions: wait for this
			// session's turn to end before ending the process.
			deadline := time.Now().Add(wait)
			for time.Now().Before(deadline) {
				info, running = a.runtimeOf(k)
				if !running || !slices.Contains(info.Running, ex.SessionID) {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if running && slices.Contains(info.Running, ex.SessionID) {
				_ = a.StopRuntime(k)
				st.Detail = fmt.Sprintf("%s 内没停下，已结束进程", humanWait(wait))
			}
		} else if running {
			done := make(chan error, 1)
			go func() { done <- a.StopRuntime(k) }()
			select {
			case <-done:
			case <-time.After(wait + 10*time.Second):
			}
		}
		info, still := a.runtimeOf(k)
		// Its own process must be gone; in a shared one, its turn must be.
		st.Stopped = !starting && (!still || (k.Worktree == "" && !slices.Contains(info.Running, ex.SessionID)))
		if st.Detail == "" {
			if st.Stopped {
				st.Detail = "已退出"
			} else {
				st.Detail = "没能停下"
			}
		}
		allStopped = allStopped && st.Stopped
		out.Executors = append(out.Executors, st)
	}
	a.hands.mu.Lock()
	delete(a.hands.policies, card) // stopped: it does not open again
	sbID := h.SandboxID
	a.hands.mu.Unlock()
	if sbID != "" {
		if sb := a.Sandboxes.Get(sbID); sb != nil {
			_ = sb.Close()
		}
		out.SandboxClosed = a.Sandboxes.Get(sbID) == nil
	}
	if allStopped && out.SandboxClosed {
		a.hands.mu.Lock()
		if a.hands.hosted[card] == h {
			delete(a.hands.hosted, card)
		}
		a.hands.mu.Unlock()
		a.botsChanged() // the banner goes
	}
	a.handLog(h.Home, mesh.MethodTaskCancel, h.HandRef, fmt.Sprintf("%+v", out.Executors))
	return out, nil
}

func humanWait(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return d.String()
}

// hostedEnded is a sandbox that ended by itself (its wall-clock limit):
// the card's executors here are stopped too, then its home hears it.
func (a *App) hostedEnded(card, reason string) {
	a.hands.mu.Lock()
	a.handsLoad()
	h := a.hands.hosted[card]
	var ref mesh.HandRef
	home := ""
	if h != nil {
		ref, home = h.HandRef, h.Home
	}
	a.hands.mu.Unlock()
	if h == nil {
		return
	}
	if res, err := a.hostStop(context.Background(), "", card); err == nil {
		for _, e := range res.Executors {
			if !e.Stopped {
				reason += "；执行者 " + e.SessionID + " " + e.Detail
			}
		}
	}
	if home == a.Identity.ID {
		a.handEnded(ref.CardID, home, reason)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if rc, err := a.Mesh.Connect(ctx, home); err == nil {
		_ = rc.Call(ctx, mesh.MethodHandEnded, mesh.HandEndedRequest{HandRef: ref, Reason: reason}, nil)
	}
}

// handEnded is the home hearing that a card's hand on device ended.
func (a *App) handEnded(card, device, reason string) {
	unlock := a.lockCard(card)
	defer unlock()
	var execs []board.HandExec
	out, _ := a.homeCardUpdate(card, func(c *board.Card) error {
		if c.Hand == nil || c.Hand.Device != device {
			return nil
		}
		execs = slices.Clone(c.Hand.Executors)
		endRun(c, a.now(), board.Failed)
		c.Hand = nil
		if !board.Terminal(c.State) {
			c.State = board.Failed
		}
		c.Note = reason
		return nil
	})
	a.boardChanged()
	if board.Terminal(out.State) {
		a.cardDepsChanged(context.Background(), out)
	}
	// Its executors went with it: the brain hears their sessions ended.
	a.endHandSessions(execs, reason)
}

// Banner is one bot working on this device (the target device's banner,
// with its 停止 button).
type Banner struct {
	CardID    string    `json:"cardId"`
	BotID     string    `json:"botId"`
	BotName   string    `json:"botName"`
	CardTitle string    `json:"cardTitle"`
	Home      string    `json:"home"`
	HomeName  string    `json:"homeName"`
	Text      string    `json:"text"`
	Since     time.Time `json:"since"`
}

// Banners are the bots working on this device now.
func (a *App) Banners() []Banner {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	out := []Banner{}
	for _, h := range a.hands.hosted {
		out = append(out, Banner{CardID: h.CardID, BotID: h.BotID, BotName: h.BotName, CardTitle: h.CardTitle, Home: h.Home, HomeName: h.HomeName,
			Text: fmt.Sprintf("「%s」正在这台设备上做「%s」", h.BotName, h.CardTitle), Since: h.Since})
	}
	slices.SortFunc(out, func(x, y Banner) int { return x.Since.Compare(y.Since) })
	return out
}

// StopFromBanner is the banner's 停止 on the device the hands are on: they
// stop here at once, and the card's home is told (or told once it is back).
func (a *App) StopFromBanner(ctx context.Context, card string) error {
	a.hands.mu.Lock()
	a.handsLoad()
	h := a.hands.hosted[card]
	a.hands.mu.Unlock()
	if h == nil {
		return errCard("这台设备上没有这张卡片在跑")
	}
	if h.Home != a.Identity.ID {
		if _, err := a.hostStop(ctx, "", card); err != nil {
			return err
		}
	}
	_, err := a.CardAction(ctx, mesh.CardUpdateRequest{ID: card, Action: "stop"})
	if errors.Is(err, board.ErrNotFound) && h.Home != a.Identity.ID {
		// This device never saw the card: tell its home directly.
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if rc, cerr := a.Mesh.Connect(cctx, h.Home); cerr == nil {
			return rc.Call(cctx, mesh.MethodCardUpdate, mesh.CardUpdateRequest{ID: card, Action: "stop"}, nil)
		}
		return nil // stopped here; the home finds the hand gone when it looks
	}
	return err
}

// ---- the home side: where a card's hands are

// cardForHand is a card of bot b kept here, still open.
func (a *App) cardForHand(botID, cardID string) (board.Card, bots.Bot, error) {
	b, err := a.handBot(botID)
	if err != nil {
		return board.Card{}, bots.Bot{}, errCard("bot %q 不在本机", botID)
	}
	c, err := a.homeCardGet(cardID)
	if err != nil {
		return board.Card{}, bots.Bot{}, errCard("卡片 %s 不在本机", cardID)
	}
	if c.Assignee != botID {
		return board.Card{}, bots.Bot{}, errCard("卡片 %s 不是交给 %s 的", cardID, botID)
	}
	if board.Terminal(c.State) {
		return board.Card{}, bots.Bot{}, errCard("卡片 %s 已经结束", cardID)
	}
	if b.Hands.Workspaces == bots.WorkspaceIsolated {
		return board.Card{}, bots.Bot{}, errCard("隔离任务不能使用卡片共享目录，请直接派发给本机内置执行者")
	}
	return c, b, nil
}

// DeviceCandidates is devices_candidates: the devices that may take the
// card, best first, with their facts, and the ones left out.
func (a *App) DeviceCandidates(ctx context.Context, botID, cardID string, needs HandNeeds) (Placements, error) {
	c, b, err := a.cardForHand(botID, cardID)
	if err != nil {
		return Placements{}, err
	}
	return a.placements(ctx, b, c, needs, ""), nil
}

// SandboxOpen is sandbox_open: the host checks the hard conditions again,
// opens the hands on the chosen device and tells the owner in three places
// without waiting for them: the bot's conversation, the card's device label
// and the banner on that device.
func (a *App) SandboxOpen(ctx context.Context, botID, cardID, deviceID, reason string, needs HandNeeds) (board.Card, error) {
	for {
		c, err := a.sandboxOpen(ctx, botID, cardID, deviceID, reason, needs)
		again, err := a.awaitPlace(ctx, err)
		if !again {
			return c, err
		}
	}
}

func (a *App) sandboxOpen(ctx context.Context, botID, cardID, deviceID, reason string, needs HandNeeds) (board.Card, error) {
	unlock := a.lockCard(cardID)
	defer unlock()
	c, b, err := a.cardForHand(botID, cardID)
	if err != nil {
		return board.Card{}, err
	}
	if c.Hand != nil {
		switch {
		case c.Hand.State == board.HandStopping:
			return board.Card{}, errCard("停止中：『%s』还没确认停下", c.Hand.DeviceName)
		case c.Hand.Device == deviceID && c.Hand.State == board.HandOpen:
			return c, nil // already there
		default:
			return board.Card{}, errCard("这张卡片已经在『%s』上做，要换就点「换一台」", c.Hand.DeviceName)
		}
	}
	return a.openHand(ctx, c, b, deviceID, reason, needs, "")
}

func (a *App) openHand(ctx context.Context, c board.Card, b bots.Bot, deviceID, reason string, needs HandNeeds, skip string) (board.Card, error) {
	if b.Hands.Workspaces == bots.WorkspaceIsolated {
		return board.Card{}, errCard("隔离任务不能使用卡片共享目录")
	}
	p := a.placements(ctx, b, c, needs, skip)
	var pick *CandidateDevice
	for i := range p.Candidates {
		if p.Candidates[i].Device == deviceID {
			pick = &p.Candidates[i]
		}
	}
	if pick == nil {
		for _, x := range p.Excluded {
			if x.Device == deviceID {
				return board.Card{}, errCard("『%s』不符合硬条件：%s", x.DeviceName, strings.Join(x.Why, "；"))
			}
		}
		return board.Card{}, errCard("没有这台设备：%s", deviceID)
	}
	if err := a.placeCard(c, deviceID, ""); err != nil {
		return board.Card{}, err
	}
	a.withdrawHandOps(c.ID) // of an earlier hand
	if strings.TrimSpace(reason) == "" {
		reason = pick.Reason
	}
	req := mesh.SandboxOpenRequest{
		HandRef: mesh.HandRef{BotID: b.ID, CardID: c.ID}, BotName: b.SoulName, CardTitle: c.Title, HomeName: a.Identity.Device, Reason: reason,
		Sandbox: b.Hands.Sandbox, Network: b.Permissions.Network, Secrets: b.Permissions.Secrets, WallTime: b.Permissions.Budget.WallTime,
		Executors: needs.Executors, Workspace: c.WorkspaceID,
	}
	var res mesh.SandboxOpenResponse
	if deviceID == a.Identity.ID {
		r, err := a.hostOpen(ctx, a.Identity.ID, a.Identity.Device, req)
		if err != nil {
			return board.Card{}, err
		}
		res = r
	} else {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		rc, err := a.Mesh.Connect(cctx, deviceID)
		if err == nil {
			err = rc.Call(cctx, mesh.MethodSandboxOpen, req, &res)
		}
		cancel()
		if err != nil {
			var rpcErr *jsonrpc.Error
			if rc != nil && !errors.As(err, &rpcErr) {
				// The answer may be lost after the device opened the hand:
				// take it back, so no hand is left there that this card
				// cannot stop.
				go a.undoOpen(c.ID, deviceID)
			}
			return board.Card{}, errCard("在『%s』上开不了：%v", pick.DeviceName, err)
		}
	}
	now := a.now()
	out, err := a.homeCardUpdate(c.ID, func(x *board.Card) error {
		if board.Terminal(x.State) || x.Assignee != b.ID || x.Hand != nil {
			return errHandGone
		}
		x.Hand = &board.Hand{Device: deviceID, DeviceName: pick.DeviceName, Reason: reason, Candidates: p.candidateList(), SandboxID: res.SandboxID, State: board.HandOpen, Since: now}
		if !board.Terminal(x.State) {
			x.State = board.Running
		}
		x.Runs = append(x.Runs, board.Run{Device: pick.DeviceName, Reason: reason, Started: now})
		x.Note = ""
		return nil
	})
	if errors.Is(err, errHandGone) {
		// Cancelled or handed on while the hand was opening.
		go a.undoOpen(c.ID, deviceID)
		return board.Card{}, errCard("卡片 %s 在开手的时候结束或换了人", c.ID)
	}
	if err != nil {
		return board.Card{}, err
	}
	if c.Device != "" && c.Device != "auto" && c.Origin == "me" {
		a.setLastOwner(b.ID, c.Device)
	}
	text := fmt.Sprintf("这件事我在『%s』上做：%s。要换就点「换一台」。", DeviceTitle(pick.DeviceName), reason)
	if skip != "" {
		text = fmt.Sprintf("已在『%s』上停下，改在『%s』上做：%s。在『%s』上做过的改动还留在那台设备：要么从头来，要么等它回来再接着做。",
			DeviceTitle(a.deviceName(skip)), DeviceTitle(pick.DeviceName), reason, DeviceTitle(a.deviceName(skip)))
	}
	a.handSay(b.ID, c.ID, deviceID, text)
	a.boardChanged()
	a.Sidecars.NotifyBots("onCardPlaced", map[string]any{"bot": b.ID, "cardId": c.ID, "device": deviceID, "deviceName": pick.DeviceName, "sandboxId": res.SandboxID, "reason": reason})
	return out, nil
}

// whyReassigned is the stop of a card handed to another bot.
const whyReassigned = "卡片已改派"

var errHandGone = errors.New("card changed while its hand opened")

// undoOpen takes back a hand opened on device for a card that no longer
// wants it.
//
// It runs after the failed open let go of the card and takes the card's
// lock itself, so it is ordered with any later open: one that adopted the
// same hand on device (a resend answered with the hand already there)
// keeps it.
func (a *App) undoOpen(card, device string) {
	unlock := a.lockCard(card)
	defer unlock()
	if c, err := a.homeCardGet(card); err == nil && c.Hand != nil && c.Hand.Device == device && c.Hand.State != board.HandStopping {
		return
	}
	if device == a.Identity.ID {
		_, _ = a.hostStop(context.Background(), "", card)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), a.handStopWait()+30*time.Second)
	defer cancel()
	if rc, err := a.Mesh.Connect(ctx, device); err == nil {
		_ = rc.Call(ctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{CardID: card}, nil)
	}
}

func (a *App) deviceName(id string) string {
	if id == a.Identity.ID {
		return a.Identity.Device
	}
	if a.Mesh != nil {
		if p, ok, _ := a.Mesh.Peers.Get(id); ok {
			return p.DeviceName
		}
	}
	return id
}

// handSay is the bot telling the owner where it works, in its conversation
// here and on every connected device.
func (a *App) handSay(bot, card, device, text string) {
	ref, _ := json.Marshal(map[string]string{"cardId": card, "device": device})
	m := bots.Message{ID: "hand-" + card + "-" + shortRandHex(4), From: "bot", Kind: "placement", Text: text, Card: ref, TS: a.now()}
	if _, err := a.Chats.Upsert(a.Identity.ID, bot, m); err != nil {
		a.pluginLog("host", "warn", "telling where a card runs: "+err.Error())
		return
	}
	a.broadcastBotMessage(bot, m)
	a.botsChanged()
}

// handCall runs fn against the device of the card's hand: here, or there
// over the mesh.
func (a *App) handCall(ctx context.Context, c board.Card, method string, params any, local func() (any, error)) (any, error) {
	// Input for an executor whose device is away waits in line.
	waits := c.Hand != nil && c.Hand.State == board.HandOffline && method == mesh.MethodTaskInput
	if c.Hand == nil || c.Hand.State != board.HandOpen && !waits {
		return nil, errCard("卡片 %s 没有开着的手，先 sandbox_open", c.ID)
	}
	// The organisation's devices: own came after the hand opened: nothing
	// more runs there, the hand stops (the caller may hold the card's lock).
	if method != mesh.MethodSandboxClose {
		if why := a.leaveRefusedDevice(c); why != "" {
			go a.stopHand(context.WithoutCancel(ctx), c.ID, why)
			return nil, errCard("『%s』%s", c.Hand.DeviceName, why)
		}
	}
	if c.Hand.Device == a.Identity.ID {
		return local()
	}
	if _, err := a.Mail(); err == nil && mesh.IsMailOp(method) {
		return a.handAsk(ctx, c, method, params)
	}
	rc, err := a.Mesh.Connect(ctx, c.Hand.Device)
	if err != nil {
		return nil, fmt.Errorf("『%s』连不上：%w", c.Hand.DeviceName, err)
	}
	var out json.RawMessage
	if err := rc.Call(ctx, method, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// leaveRefusedDevice puts a card's open hand 停止中 when the organisation's
// alcove_bots.devices: own no longer lets its device run the card's bot,
// and tells the owner; it answers why ("" when the device still may). The
// caller stops the hand (stopHand).
func (a *App) leaveRefusedDevice(c board.Card) string {
	if c.Hand == nil || c.Hand.State != board.HandOpen {
		return ""
	}
	why := a.devicesOwnRefuses(c.Hand.Device)
	if why == "" {
		return ""
	}
	moved := false
	var execs []board.HandExec
	_, _ = a.homeCardUpdate(c.ID, func(x *board.Card) error {
		if x.Hand != nil && x.Hand.Device == c.Hand.Device && x.Hand.State == board.HandOpen {
			x.Hand.State, moved = board.HandStopping, true
			x.Note = "停止中：" + why
			execs = slices.Clone(x.Hand.Executors)
		}
		return nil
	})
	if moved {
		a.boardChanged()
		said := fmt.Sprintf("『%s』不再能做这张卡片：%s", c.Hand.DeviceName, why)
		a.endHandSessions(execs, said)
		a.handSay(c.Assignee, c.ID, c.Hand.Device, said+"。那里的执行者和沙盒正在停下。")
	}
	return why
}

// HandExec is sandbox_exec on the card's device.
func (a *App) HandExec(ctx context.Context, botID, cardID string, req mesh.SandboxExecRequest) (any, error) {
	c, _, err := a.cardForHand(botID, cardID)
	if err != nil {
		return nil, err
	}
	req.HandRef = mesh.HandRef{BotID: botID, CardID: cardID}
	return a.handCall(ctx, c, mesh.MethodSandboxExec, req, func() (any, error) { return a.hostExec(ctx, a.Identity.ID, req) })
}

// HandFS reads, writes or lists in the card's sandbox.
func (a *App) HandFS(ctx context.Context, botID, cardID, method string, req mesh.SandboxFSRequest) (any, error) {
	c, _, err := a.cardForHand(botID, cardID)
	if err != nil {
		return nil, err
	}
	req.HandRef = mesh.HandRef{BotID: botID, CardID: cardID}
	return a.handCall(ctx, c, method, req, func() (any, error) { return a.hostFS(ctx, a.Identity.ID, method, req) })
}

// HandClose is sandbox_close: the sandbox ends, the card's executors and
// the hand stay until the card stops or ends.
func (a *App) HandClose(ctx context.Context, botID, cardID string) error {
	c, _, err := a.cardForHand(botID, cardID)
	if err != nil {
		return err
	}
	ref := mesh.HandRef{BotID: botID, CardID: cardID}
	_, err = a.handCall(ctx, c, mesh.MethodSandboxClose, ref, func() (any, error) { return nil, a.hostClose(a.Identity.ID, ref) })
	return err
}

// CardTaskRequest is task.start for a card (an executor on its device).
type CardTaskRequest struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Executor    string `json:"executor"`
	Worktree    string `json:"worktree,omitempty"`
	Title       string `json:"title,omitempty"`
	Brief       string `json:"brief"`
	// TaskID and Base are a coding task's (codecards.go).
	TaskID string `json:"taskId,omitempty"`
	Base   string `json:"base,omitempty"`
	// Permission is the tier the brain asks for; "" is the owner's
	// default for new tasks, and one looser than that is refused.
	Permission string `json:"permission,omitempty"`
}

// CardTaskStart starts an executor on the device of the card's hand.
func (a *App) CardTaskStart(ctx context.Context, botID, cardID string, in CardTaskRequest) (mesh.TaskStartResponse, error) {
	for {
		res, err := a.cardTaskStartNow(ctx, botID, cardID, in)
		again, err := a.awaitPlace(ctx, err)
		if !again {
			return res, err
		}
	}
}

func (a *App) cardTaskStartNow(ctx context.Context, botID, cardID string, in CardTaskRequest) (mesh.TaskStartResponse, error) {
	unlock := a.lockCard(cardID)
	defer unlock()
	c, b, err := a.cardForHand(botID, cardID)
	if err != nil {
		return mesh.TaskStartResponse{}, err
	}
	if in.Executor == "" || !slices.Contains(b.Hands.Executors, in.Executor) {
		return mesh.TaskStartResponse{}, errCard("「%s」不能用执行者 %s（hands.executors 里没有）", b.SoulName, in.Executor)
	}
	// An executor runs only in the workspace bound to the card; an unbound
	// personal card gets one of its own (created and bound under this lock).
	if c.WorkspaceID == "" && in.WorkspaceID == "" {
		if c, err = a.ensureCardWorkspaceLocked(ctx, botID, cardID); err != nil {
			return mesh.TaskStartResponse{}, err
		}
	}
	if c.WorkspaceID == "" {
		return mesh.TaskStartResponse{}, errCard("卡片没有绑定工作区，执行者无处可跑")
	}
	if in.WorkspaceID != "" && in.WorkspaceID != c.WorkspaceID {
		return mesh.TaskStartResponse{}, errCard("执行者只能在卡片绑定的工作区里跑")
	}
	// The owner's default for new tasks, as for a plugin's task: without a
	// tier the executor ran at 工作区内放行 whatever the owner picked, and
	// asked the owner for every step beyond the worktree.
	tier, why := a.taskPermission(in.Permission)
	if why != "" {
		return mesh.TaskStartResponse{}, errCard("%s", why)
	}
	if err := a.placeCard(c, "", in.Executor); err != nil {
		return mesh.TaskStartResponse{}, err
	}
	in.WorkspaceID = c.WorkspaceID
	req := mesh.TaskStartRequest{HandRef: mesh.HandRef{BotID: botID, CardID: cardID}, WorkspaceID: in.WorkspaceID, Executor: in.Executor, Worktree: in.Worktree, Title: in.Title, Brief: in.Brief,
		TaskID: in.TaskID, Base: in.Base, Permission: tier}
	raw, err := a.handCall(ctx, c, mesh.MethodTaskStart, req, func() (any, error) { return a.hostTaskStart(ctx, a.Identity.ID, req) })
	if err != nil {
		return mesh.TaskStartResponse{}, err
	}
	var res mesh.TaskStartResponse
	switch v := raw.(type) {
	case mesh.TaskStartResponse:
		res = v
	case json.RawMessage:
		if err := json.Unmarshal(v, &res); err != nil {
			return res, err
		}
	}
	_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
		if x.Hand != nil && !slices.ContainsFunc(x.Hand.Executors, func(e board.HandExec) bool { return e.SessionID == res.SessionID }) {
			x.Hand.Executors = append(x.Hand.Executors, board.HandExec{WorkspaceID: res.WorkspaceID, SessionID: res.SessionID, Executor: alrt.NormalizeKind(in.Executor)})
		}
		return nil
	})
	a.boardChanged()
	return res, nil
}

func endRun(c *board.Card, now time.Time, result string) {
	if n := len(c.Runs); n > 0 && c.Runs[n-1].Ended.IsZero() {
		c.Runs[n-1].Ended, c.Runs[n-1].Result = now, result
	}
}

// stopHand stops a card's hands: every executor is confirmed stopped (or
// ended), then the sandbox closes; only then does the card return to 等你.
// A device that cannot be reached leaves the card 停止中 (the pump stops it
// first thing once the device is back). It reports whether the stop was
// confirmed.
func (a *App) stopHand(ctx context.Context, cardID, why string) bool {
	unlock := a.lockCard(cardID)
	defer unlock()
	c, err := a.homeCardGet(cardID)
	if err != nil || c.Hand == nil {
		return true
	}
	a.withdrawHandOps(cardID)
	if c.Hand.State != board.HandStopping {
		c, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
			if x.Hand != nil {
				x.Hand.State = board.HandStopping
				x.Note = "停止中：等『" + x.Hand.DeviceName + "』确认停下"
			}
			return nil
		})
		a.boardChanged()
	}
	if c.Hand == nil {
		return true
	}
	h := *c.Hand
	var res mesh.TaskCancelResponse
	if h.Device == a.Identity.ID {
		res, err = a.hostStop(ctx, "", cardID)
	} else {
		cctx, cancel := context.WithTimeout(ctx, a.handStopWait()*time.Duration(max(len(h.Executors), 1))+30*time.Second)
		var rc *mesh.RemoteClient
		dctx, dcancel := context.WithTimeout(cctx, 10*time.Second)
		rc, err = a.Mesh.Connect(dctx, h.Device)
		dcancel()
		if err == nil {
			err = rc.Call(cctx, mesh.MethodTaskCancel, mesh.TaskCancelRequest{CardID: cardID}, &res)
		}
		cancel()
		var rpcErr *jsonrpc.Error
		if err != nil && !errors.As(err, &rpcErr) {
			_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
				x.Note = "停止中：『" + h.DeviceName + "』连不上，它一连上就先停下那里的执行者"
				return nil
			})
			a.boardChanged()
			return false
		}
	}
	stopped := err == nil && res.SandboxClosed
	var lines []string
	for _, e := range res.Executors {
		stopped = stopped && e.Stopped
		a.chargeHand(cardID, h.Device, e.SessionID, e.Tokens)
		lines = append(lines, e.SessionID+" "+e.Detail)
	}
	if !stopped {
		detail := strings.Join(lines, "；")
		if err != nil {
			detail = err.Error()
		}
		_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
			x.Note = "停止中：『" + h.DeviceName + "』还没确认全部停下（" + detail + "）"
			return nil
		})
		a.boardChanged()
		return false
	}
	now := a.now()
	note := fmt.Sprintf("已停止（%s）：『%s』上的 %d 个执行者已退出，沙盒已关闭", why, h.DeviceName, len(res.Executors))
	_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
		endRun(x, now, "stopped")
		x.Hand = nil
		if why == whyReassigned {
			return nil // handed on: the new bot's state stands
		}
		if !board.Terminal(x.State) {
			x.State = board.Waiting
		}
		x.Note = note
		return nil
	})
	a.boardChanged()
	a.Sidecars.NotifyBots("onCardHandStopped", map[string]any{"bot": c.Assignee, "cardId": cardID, "device": h.Device, "reason": why})
	return true
}

// handAction runs the owner's 停止 and 换一台 on a card kept here.
func (a *App) handAction(ctx context.Context, req mesh.CardUpdateRequest) (board.Card, error) {
	c, err := a.homeCardGet(req.ID)
	if err != nil {
		return board.Card{}, err
	}
	if c.Hand == nil {
		return c, errCard("卡片没有在哪台设备上做")
	}
	bg := context.WithoutCancel(ctx)
	switch req.Action {
	case "stop":
		go a.stopHand(bg, c.ID, "点了停止")
		return c, nil
	case "switch":
		switch c.Hand.State {
		case board.HandStopping:
			return c, errCard("停止中：『%s』还没确认停下，「换一台」不可用", c.Hand.DeviceName)
		case board.HandOffline:
			return c, errCard("『%s』离线，那里的执行者停不下来，「换一台」不可用", c.Hand.DeviceName)
		}
		b, err := a.handBot(c.Assignee)
		if err != nil {
			return c, errCard("bot %q 不在本机", c.Assignee)
		}
		out, _ := a.homeCardUpdate(c.ID, func(x *board.Card) error {
			if x.Hand != nil {
				x.Hand.Switch, x.Hand.SwitchTo = true, req.Device
			}
			// The owner's earlier device choice gives way to the switch.
			x.Device = req.Device
			return nil
		})
		go a.switchHand(bg, c.ID, b, req.Device)
		return out, nil
	}
	return c, errCard("未知的卡片操作 %q", req.Action)
}

// switchHand is 换一台: the stop must be confirmed before the card opens
// anywhere else; then the bot's ranking picks the next device (or the one
// the owner named) and the owner is told again.
func (a *App) switchHand(ctx context.Context, cardID string, b bots.Bot, want string) {
	c, err := a.homeCardGet(cardID)
	if err != nil || c.Hand == nil {
		return
	}
	h := *c.Hand
	if !a.stopHand(ctx, cardID, "换一台") {
		return // 停止中: the pump goes on with it once the device confirms
	}
	a.switchOpen(ctx, cardID, b, h, want)
}

// switchOpen is the second half of 换一台, once the old device confirmed
// the stop: open on the next device.
func (a *App) switchOpen(ctx context.Context, cardID string, b bots.Bot, h board.Hand, want string) {
	for {
		if again, _ := a.awaitPlace(ctx, a.switchOpenNow(ctx, cardID, b, h, want)); !again {
			return
		}
	}
}

// switchOpenNow returns an error only when the next device is full.
func (a *App) switchOpenNow(ctx context.Context, cardID string, b bots.Bot, h board.Hand, want string) error {
	old := h.Device
	var execs []string
	for _, e := range h.Executors {
		execs = append(execs, e.Executor)
	}
	unlock := a.lockCard(cardID)
	defer unlock()
	c, err := a.homeCardGet(cardID)
	if err != nil || c.Hand != nil || board.Terminal(c.State) {
		return nil
	}
	needs := HandNeeds{Executors: slices.Compact(execs)}
	p := a.placements(ctx, b, c, needs, old)
	target := want
	if target == "" && len(p.Candidates) > 0 {
		target = p.Candidates[0].Device
	}
	if target == "" {
		var why []string
		for _, x := range p.Excluded {
			why = append(why, x.DeviceName+"："+strings.Join(x.Why, "、"))
		}
		_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
			x.Note = "没有别的设备能接这张卡片：" + strings.Join(why, "；")
			return nil
		})
		a.boardChanged()
		return nil
	}
	if _, err := a.openHand(ctx, c, b, target, "", needs, old); err != nil {
		var full *placeFull
		if errors.As(err, &full) {
			return full
		}
		_, _ = a.homeCardUpdate(cardID, func(x *board.Card) error {
			x.Note = "换一台没成：" + err.Error()
			return nil
		})
		a.boardChanged()
	}
	return nil
}

// pumpHands runs first in every round of the pump: a stop waiting for a
// device goes out before anything else, hands on other devices are checked
// (one that went away puts its card in 等你), and sandboxes opened here for
// an offline home close once idle.
func (a *App) pumpHands(ctx context.Context) {
	cards, _ := a.homeCardList()
	byDevice := map[string][]board.Card{}
	var local []board.Card
	for _, c := range cards {
		if c.Hand == nil || c.Home != a.Identity.ID {
			continue
		}
		if c.Hand.State == board.HandStopping {
			why := "点了停止"
			if c.Hand.Switch {
				why = "换一台"
			}
			if a.stopHand(ctx, c.ID, why) && c.Hand.Switch {
				if b, err := a.handBot(c.Assignee); err == nil {
					go a.switchOpen(context.WithoutCancel(ctx), c.ID, b, *c.Hand, c.Hand.SwitchTo)
				}
			}
			continue
		}
		if c.Hand.Device != a.Identity.ID {
			byDevice[c.Hand.Device] = append(byDevice[c.Hand.Device], c)
		} else {
			local = append(local, c)
		}
	}
	// Hands here live as long as this process: after a restart they are
	// gone. Leased cards retry, legacy cards go back to 等你.
	if len(local) > 0 {
		a.hands.mu.Lock()
		a.handsLoad()
		here := map[string]bool{}
		for id := range a.hands.hosted {
			here[id] = true
		}
		a.hands.mu.Unlock()
		for _, c := range local {
			a.checkHand(c, a.Identity.ID, here, true)
		}
	}
	for dev, list := range byDevice {
		hosted, reachable := a.listHosted(ctx, dev)
		for _, c := range list {
			a.checkHand(c, dev, hosted, reachable)
		}
	}
	a.closeIdleHosted()
}

func (a *App) listHosted(ctx context.Context, dev string) (map[string]bool, bool) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rc, err := a.Mesh.Connect(cctx, dev)
	if err != nil {
		return nil, false
	}
	var list []mesh.HostedHand
	if err := rc.Call(cctx, mesh.MethodHandsList, nil, &list); err != nil {
		var rpcErr *jsonrpc.Error
		return nil, errors.As(err, &rpcErr)
	}
	out := map[string]bool{}
	for _, h := range list {
		out[h.CardID] = true
		for _, ex := range h.Executors {
			a.chargeHand(h.CardID, dev, ex.SessionID, ex.Tokens)
		}
	}
	return out, true
}

// checkHand updates one card from its device's answer: gone away → 等你
// with why; back → its hand is open again; no longer held there (the
// device restarted) → the hand is gone. A card waiting on a person (its
// question, its organisation's review, 开工) has no work on that hand: it
// keeps its state and note, and a lost hand sends nothing back to the bot,
// which opens another once the person answers.
func (a *App) checkHand(c board.Card, dev string, hosted map[string]bool, reachable bool) {
	unlock := a.lockCard(c.ID)
	defer unlock()
	changed, gone, lost := false, false, false
	_, _ = a.homeCardUpdate(c.ID, func(x *board.Card) error {
		if x.Hand == nil || x.Hand.Device != dev || x.Hand.State == board.HandStopping {
			return nil
		}
		idle := x.State == board.AwaitingStart || (x.State == board.Waiting && (x.Review || x.Question != "" || x.AwaitingHand()))
		switch {
		case !reachable && x.Hand.State == board.HandOpen:
			x.Hand.State = board.HandOffline
			if !idle {
				if !board.Terminal(x.State) {
					x.State = board.Waiting
				}
				x.Note = "『" + DeviceTitle(x.Hand.DeviceName) + "』离线了"
			}
			changed = true
		case reachable && hosted != nil && !hosted[x.ID]:
			gone, lost = true, !idle
			endRun(x, a.now(), "lost")
			if !idle {
				x.Note = "『" + DeviceTitle(x.Hand.DeviceName) + "』上的手已经不在了（那台设备重启过或已停下）"
				if !board.Terminal(x.State) {
					x.State = board.Waiting
				}
			}
			x.Hand = nil
			changed = true
		case reachable && x.Hand.State == board.HandOffline:
			x.Hand.State = board.HandOpen
			if !idle {
				x.Note = "『" + x.Hand.DeviceName + "』又连上了"
			}
			changed = true
		}
		return nil
	})
	if gone {
		a.withdrawHandOps(c.ID)
	}
	if lost {
		a.lostCardHand(c, dev)
	}
	if changed {
		a.boardChanged()
	}
}

// closeIdleHosted closes sandboxes opened here for another device's card
// whose home is offline and that sat idle (no call under way) for
// remoteSandboxIdle (design 4:
// 住处离线); the hand stays, and its sandbox opens again on the next use.
func (a *App) closeIdleHosted() {
	if a.Mesh == nil {
		return
	}
	connected := map[string]bool{}
	if statuses, err := a.Mesh.PeerStatuses(); err == nil {
		for _, ps := range statuses {
			connected[ps.Peer.DeviceID] = ps.Connected || ps.Inbound
		}
	}
	a.hands.mu.Lock()
	var idle []string
	for _, h := range a.hands.hosted {
		if h.Home != a.Identity.ID && !connected[h.Home] && h.SandboxID != "" && a.hands.inFlight[h.CardID] == 0 && time.Since(h.LastUse) > a.remoteSandboxIdle() {
			idle = append(idle, h.SandboxID)
			h.SandboxID = ""
		}
	}
	a.hands.mu.Unlock()
	for _, id := range idle {
		if sb := a.Sandboxes.Get(id); sb != nil {
			_ = sb.Close()
		}
	}
}

// handsOnCardEnd closes the hands of a card that ended or was taken away.
func (a *App) handsOnCardEnd(ctx context.Context, c board.Card, why string) {
	if c.Hand == nil {
		return
	}
	// 停止中 at once, so the card's next bot cannot take the old hand as
	// its own; the stop confirms in the background.
	_, _ = a.homeCardUpdate(c.ID, func(x *board.Card) error {
		if x.Hand != nil {
			x.Hand.State = board.HandStopping
		}
		return nil
	})
	go a.stopHand(context.WithoutCancel(ctx), c.ID, why)
}

// ---- remote requests about hands

// remoteHand serves the hand methods for peer, the home of the cards.
func (a *App) remoteHand(ctx context.Context, peer mesh.TrustedPeer, method string, params json.RawMessage) (any, error) {
	bad := func(err error) error { return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()} }
	home := peer.DeviceID
	// This device's organisation keeps bots to the member's own devices
	// (alcove_bots.devices: own), for hands open before it said so too:
	// nothing more runs for a device only paired, and its hand here stops
	// (its home hears it, hostedEnded).
	ownOnly := func(ref mesh.HandRef) error {
		if sameAccount(&peer) || !a.botPolicy().DevicesOwn {
			return nil
		}
		a.handLog(home, method, ref, "refused: alcove_bots.devices own")
		a.hands.mu.Lock()
		a.handsLoad()
		h := a.hands.hosted[ref.CardID]
		mine := h != nil && h.Home == home
		a.hands.mu.Unlock()
		if mine {
			go a.hostedEnded(ref.CardID, devicesOwnWhy)
		}
		return errCard("%s", devicesOwnWhy)
	}
	switch method {
	case mesh.MethodSandboxOpen:
		var req mesh.SandboxOpenRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		s, _ := a.Settings()
		if !botsAllowed(s.Bots.Allow, false, &peer) {
			a.handLog(home, method, req.HandRef, "refused: bots not allowed here")
			return nil, errCard("这台设备没有打开「允许 bot 在这台设备上运行」")
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostOpen(ctx, home, peer.DeviceName, req)
	case mesh.MethodSandboxExec:
		var req mesh.SandboxExecRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostExec(ctx, home, req)
	case mesh.MethodSandboxRead, mesh.MethodSandboxWrite, mesh.MethodSandboxList:
		var req mesh.SandboxFSRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostFS(ctx, home, method, req)
	case mesh.MethodSandboxClose:
		var req mesh.HandRef
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		return map[string]bool{"ok": true}, a.hostClose(home, req)
	case mesh.MethodTaskStart:
		var req mesh.TaskStartRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		// The switch turned off while the hand was open: no new executors.
		if s, _ := a.Settings(); !botsAllowed(s.Bots.Allow, false, &peer) {
			a.handLog(home, method, req.HandRef, "refused: bots not allowed here")
			return nil, errCard("这台设备没有打开「允许 bot 在这台设备上运行」")
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostTaskStart(ctx, home, req)
	case mesh.MethodHandsList:
		a.hands.mu.Lock()
		a.handsLoad()
		out := []mesh.HostedHand{}
		for _, h := range a.hands.hosted {
			if h.Home == home {
				out = append(out, hostedCopy(h))
			}
		}
		a.hands.mu.Unlock()
		return out, nil
	case mesh.MethodHandEnded:
		var req mesh.HandEndedRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		a.handEnded(req.CardID, home, req.Reason)
		return map[string]bool{"ok": true}, nil
	case mesh.MethodTaskInput:
		var req mesh.TaskInputRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostTaskInput(ctx, home, req)
	case mesh.MethodWorktree:
		var req mesh.WorktreeRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		if err := ownOnly(req.HandRef); err != nil {
			return nil, err
		}
		return a.hostWorktree(ctx, home, req)
	case mesh.MethodHandIdle:
		var req mesh.HandIdleRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad(err)
		}
		return map[string]bool{"ok": true}, a.handIdleHome(home, req)
	}
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
}

// Hands is the bots' brain asking about a card's hands (sidecar.BotService).
func (s botsService) Hands(ctx context.Context, _ string, method string, raw json.RawMessage) (any, error) {
	a := s.a
	var q struct {
		Bot      string            `json:"bot"`
		CardID   string            `json:"cardId"`
		DeviceID string            `json:"deviceId"`
		Reason   string            `json:"reason"`
		Needs    HandNeeds         `json:"needs"`
		Argv     []string          `json:"argv"`
		Cwd      string            `json:"cwd"`
		Env      map[string]string `json:"env"`
		Timeout  int64             `json:"timeoutMs"`
		Path     string            `json:"path"`
		Data     string            `json:"data"`
		CardTaskRequest
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, invalidParams("%s: %v", method, err)
	}
	switch method {
	case "devices.candidates":
		return a.DeviceCandidates(ctx, q.Bot, q.CardID, q.Needs)
	case "sandbox.open":
		if q.DeviceID == "" {
			return nil, invalidParams("sandbox.open needs deviceId")
		}
		c, err := a.SandboxOpen(ctx, q.Bot, q.CardID, q.DeviceID, q.Reason, q.Needs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"card": c, "sandboxId": c.Hand.SandboxID, "device": c.Hand.Device, "deviceName": c.Hand.DeviceName}, nil
	case "sandbox.exec":
		return a.HandExec(ctx, q.Bot, q.CardID, mesh.SandboxExecRequest{Argv: q.Argv, Cwd: q.Cwd, Env: q.Env, TimeoutMs: q.Timeout})
	case "sandbox.read", "sandbox.write", "sandbox.list":
		m := map[string]string{"sandbox.read": mesh.MethodSandboxRead, "sandbox.write": mesh.MethodSandboxWrite, "sandbox.list": mesh.MethodSandboxList}[method]
		return a.HandFS(ctx, q.Bot, q.CardID, m, mesh.SandboxFSRequest{Path: q.Path, Data: q.Data})
	case "sandbox.close":
		return map[string]bool{"ok": true}, a.HandClose(ctx, q.Bot, q.CardID)
	case "card.task.start":
		return a.CardTaskStart(ctx, q.Bot, q.CardID, q.CardTaskRequest)
	}
	return nil, invalidParams("unknown method %s", method)
}

// homeCardGet, homeCardUpdate and homeCardList reach the cards kept here,
// the organisation's (bot-org/) as well as the owner's: an organisation's
// code Issue card runs its hands like any card (ADR 0011 C5).
func (a *App) homeCardGet(id string) (board.Card, error) {
	if s, c, ok := a.cardStore(id); ok && s != nil {
		return c, nil
	}
	return board.Card{}, board.ErrNotFound
}

func (a *App) homeCardUpdate(id string, fn func(*board.Card) error) (board.Card, error) {
	s, _, ok := a.cardStore(id)
	if !ok {
		return board.Card{}, board.ErrNotFound
	}
	return s.Update(id, fn)
}

func (a *App) homeCardList() ([]board.Card, error) {
	out, err := a.Board.List()
	if err != nil {
		return nil, err
	}
	org, err := a.OrgBoard.List()
	return append(out, org...), err
}

// handBot is a bot whose cards may have hands here: the owner's, or the
// organisation's instance or bot by its contact id (org:<id>).
func (a *App) handBot(id string) (bots.Bot, error) {
	if isOrgBot(id) {
		if b, ok := a.localBot(id); ok {
			return b, nil
		}
		return bots.Bot{}, fmt.Errorf("bot %q is not here", id)
	}
	return a.Bots.Get(id)
}

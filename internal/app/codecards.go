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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Coding cards (ADR 0012 B6 with ADR 0011): a card given to 编码 is a
// coding task whose executors run in a worktree on the device the card's
// workspace is on. The brain asks task.start with the card; the host opens
// the card's hand on that device (the owner is told in three places, as
// for any hand) and starts the executor there as a task that device keeps
// for the bot (the hand plugin hand:<home>:<bot>), from the remote's
// default branch. Everything the coding task does to it afterwards goes
// the same way: its next turns and cancels (remote.task.input), its
// delivery with that device's git credentials (remote.worktree), and each
// turn's end back to the home's brain (remote.hand.idle → onSessionIdle).
// On the home device itself the same calls are made locally.

// handPluginPrefix names the tasks a device keeps for a card's bot.
const handPluginPrefix = "hand:"

func handPlugin(home, bot string) string { return handPluginPrefix + home + ":" + bot }

// splitHandPlugin is (home, bot) of a hand plugin name.
func splitHandPlugin(p string) (string, string, bool) {
	rest, ok := strings.CutPrefix(p, handPluginPrefix)
	if !ok {
		return "", "", false
	}
	home, bot, ok := strings.Cut(rest, ":")
	return home, bot, ok && home != "" && bot != ""
}

// cardTaskStart is task.start with a card: no question to the owner (they
// bound the card to the workspace), the hand placed where the workspace
// is, the executor started there.
func (a *App) cardTaskStart(ctx context.Context, plugin string, req sidecar.TaskRequest) (sidecar.TaskStart, error) {
	if !a.Sidecars.IsBotsBrain(plugin) {
		return sidecar.TaskStart{}, fmt.Errorf("%w: only the bots' brain starts a card's tasks", sidecar.ErrNotPermitted)
	}
	refuse := func(format string, args ...any) (sidecar.TaskStart, error) {
		return sidecar.TaskStart{Reason: fmt.Sprintf(format, args...)}, nil
	}
	c, b, err := a.cardForHand(req.Bot, req.CardID)
	if err != nil {
		return refuse("%v", err)
	}
	if c.WorkspaceID == "" {
		// Bind before choosing a device so placement sees the new workspace.
		if c, err = a.ensureCardWorkspace(ctx, b.ID, c.ID); err != nil {
			return refuse("%v", err)
		}
	}
	if c.WorkspaceID == "" {
		return refuse("卡片「%s」没有绑定工作区：编码任务在仓库里做，请在卡片上选一个工作区", c.Title)
	}
	// The executor: the brain's pick when the bot may use it, else the
	// first of the bot's executors some device can run.
	kinds := []string{}
	if k := req.Executor; k != "" && slices.Contains(b.Hands.Executors, k) {
		kinds = append(kinds, k)
	}
	for _, e := range b.Hands.Executors {
		if e != "" && !slices.Contains(kinds, e) {
			kinds = append(kinds, e)
		}
	}
	if len(kinds) == 0 {
		return refuse("「%s」没有可用的执行者（hands.executors 是空的）", b.SoulName)
	}
	kind := kinds[0]
	// The organisation's devices: own may have come after the hand opened:
	// it stops there first, and the card is placed again (or told why not).
	// The turn that found it out only began that stop (handCall), and the
	// brain starts its executor again right after: this waits for it too.
	why := a.leaveRefusedDevice(c)
	if why == "" && c.Hand != nil && c.Hand.State == board.HandStopping {
		why = a.devicesOwnRefuses(c.Hand.Device)
	}
	if why != "" {
		name := c.Hand.DeviceName
		if !a.stopHand(ctx, c.ID, why) {
			return refuse("『%s』%s；等那里的执行者确认停下", name, why)
		}
		if c, b, err = a.cardForHand(req.Bot, req.CardID); err != nil {
			return refuse("%v", err)
		}
	}
	if c.Hand == nil {
		var why []string
		var pick *CandidateDevice
		for _, k := range kinds {
			p := a.placements(ctx, b, c, HandNeeds{Executors: []string{k}}, "")
			if len(p.Candidates) > 0 {
				pick, kind = &p.Candidates[0], k
				break
			}
			for _, x := range p.Excluded {
				why = append(why, x.DeviceName+"："+strings.Join(x.Why, "、"))
			}
		}
		if pick == nil {
			return refuse("没有设备能做这张卡片：%s", strings.Join(slices.Compact(why), "；"))
		}
		if _, err := a.SandboxOpen(ctx, b.ID, c.ID, pick.Device, pick.Reason, HandNeeds{Executors: []string{kind}}); err != nil {
			return refuse("%v", err)
		}
	} else if c.Hand.State != board.HandOpen {
		return refuse("卡片的手在『%s』上%s，等它停下或回来", c.Hand.DeviceName, map[string]string{board.HandStopping: "停止中", board.HandOffline: "离线了"}[c.Hand.State])
	} else if len(c.Hand.Executors) > 0 {
		kind = c.Hand.Executors[0].Executor // the reviewer runs where the lead does, on what that device has
		if k := req.Executor; slices.Contains(kinds, k) {
			kind = k
		}
	}
	res, err := a.CardTaskStart(ctx, b.ID, c.ID, CardTaskRequest{Executor: kind, Worktree: req.Worktree, Title: req.Title, Brief: req.Prompt, TaskID: req.ID, Base: req.Base, Permission: req.Permission})
	if err != nil {
		var rpcErr *jsonrpc.Error
		if errors.As(err, &rpcErr) {
			return refuse("%s", rpcErr.Message)
		}
		return sidecar.TaskStart{}, err
	}
	return sidecar.TaskStart{Accepted: true, WorkspaceID: res.WorkspaceID, SessionID: res.SessionID, WorktreePath: res.WorktreePath, Branch: res.Branch, BaseSHA: res.BaseSHA}, nil
}

// hostCodeTaskStart starts a coding card's executor here as a task this
// device keeps for the card's bot: a grant of the hand plugin, so its
// worktree, turns and delivery are those of a workspace task.
func (a *App) hostCodeTaskStart(ctx context.Context, home string, h *mesh.HostedHand, w *workspace.Workspace, kind, tier string, req mesh.TaskStartRequest) (mesh.TaskStartResponse, error) {
	hp := handPlugin(home, req.BotID)
	sid := TaskSessionID(hp, req.TaskID)
	if !pluginSessionID.MatchString(sid) {
		return mesh.TaskStartResponse{}, errCard("任务 id 只能有字母、数字和 . _ : -")
	}
	switch req.Base {
	case "", baseHead:
	case baseRemoteDefault:
		if req.Worktree == "" {
			return mesh.TaskStartResponse{}, errCard("base remote-default 要和分支一起用")
		}
	default:
		return mesh.TaskStartResponse{}, errCard("base 只能是 head 或 remote-default")
	}
	var ts sidecar.TaskStart
	if g, ok := a.grantFor(hp, sid); ok && !g.Unstarted {
		ts = grantStart(g, sid) // a resend: the same task
	} else {
		if !ok {
			g = TaskGrant{Plugin: hp, Bot: req.BotID, ReviewCard: req.CardID, Workspace: w.ID, Session: sid, Runtime: kind, At: time.Now().UTC(), Unstarted: true, Worktree: req.Worktree, Permission: tier}
			a.wtMu.Lock()
			if req.Worktree != "" {
				info, err := a.taskWorktreeFor(ctx, w, hp, req.Worktree, "", req.Base)
				if err != nil {
					a.wtMu.Unlock()
					return mesh.TaskStartResponse{}, errCard("%v", err)
				}
				g.WorktreeInfo = info
			}
			if err := a.addGrant(g); err != nil {
				a.wtMu.Unlock()
				return mesh.TaskStartResponse{}, err
			}
			a.wtMu.Unlock()
		}
		a.wtMu.Lock()
		err := a.recordGrantedTask(g, req.Title)
		a.wtMu.Unlock()
		if err != nil {
			return mesh.TaskStartResponse{}, err
		}
		// Known as this card's before its first turn can end: the turn's
		// end goes to the card's home (notifySessionIdle).
		a.addHostedExec(h, mesh.HostExec{WorkspaceID: w.ID, SessionID: sid, Executor: kind})
		if ts, err = a.firstPrompt(ctx, g, req.Brief); err != nil {
			return mesh.TaskStartResponse{}, err
		}
	}
	ex := mesh.HostExec{WorkspaceID: w.ID, SessionID: sid, Executor: kind}
	a.sessions.mu.Lock()
	rt := ""
	if s := a.sessions.get(w.ID, sid); s != nil {
		rt = s.runtime
	}
	a.sessions.mu.Unlock()
	for _, info := range a.RunningRuntimes() {
		if info.ID == rt {
			ex.Profile, ex.Cwd, ex.Worktree = info.Key.Profile, info.Key.Cwd, info.Key.Worktree
			ex.Executor, ex.Permission, ex.BotMemory = info.Key.Kind, info.Key.Permission, info.Key.BotMemory
			break
		}
	}
	a.addHostedExec(h, ex)
	a.broadcastStateChanged("task.created")
	a.handLog(home, mesh.MethodTaskStart, req.HandRef, kind+" "+sid+" (coding task "+req.TaskID+")")
	return mesh.TaskStartResponse{WorkspaceID: w.ID, SessionID: sid, RuntimeID: rt, WorktreePath: ts.WorktreePath, Branch: ts.Branch, BaseSHA: ts.BaseSHA}, nil
}

// handRuns includes local Daily tasks, which have a card grant but no
// open Hand. Keep the bot and workspace for matching against the card.
func (a *App) handRuns() map[string][]TaskGrant {
	a.loadGrants()
	a.grantsMu.Lock()
	defer a.grantsMu.Unlock()
	out := map[string][]TaskGrant{}
	for _, g := range a.grants {
		if _, _, hand := splitHandPlugin(g.Plugin); g.ReviewCard != "" && (hand || g.Plugin == dailyBrain && !g.Unstarted) {
			out[g.ReviewCard] = append(out[g.ReviewCard], g)
		}
	}
	return out
}

// addHostedExec records (or completes) an executor of a hand here.
func (a *App) addHostedExec(h *mesh.HostedHand, ex mesh.HostExec) {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	for i, e := range h.Executors {
		if e.SessionID == ex.SessionID {
			ex.Tokens, ex.UsageSeq = e.Tokens, e.UsageSeq
			if ex.Cwd == "" {
				// Queued, so its runtime was not known to the caller; it
				// may have started since (hostedStarted).
				ex = e
			}
			h.Executors[i] = ex
			return
		}
	}
	h.Executors = append(h.Executors, ex)
}

// hostedExec is a hand executor here of home's bot: the card it runs for.
func (a *App) hostedExec(home, bot, ws, sid string) (mesh.HandRef, bool) {
	a.hands.mu.Lock()
	defer a.hands.mu.Unlock()
	a.handsLoad()
	for _, h := range a.hands.hosted {
		if h.Home != home || h.BotID != bot {
			continue
		}
		for _, e := range h.Executors {
			if e.SessionID == sid && (ws == "" || e.WorkspaceID == ws) {
				return h.HandRef, true
			}
		}
	}
	return mesh.HandRef{}, false
}

// notifySessionIdle tells a session's plugin its turn ended; a hand
// executor's goes to the card's home instead.
func (a *App) notifySessionIdle(plugin string, ev map[string]any) {
	home, bot, ok := splitHandPlugin(plugin)
	if !ok {
		a.Sidecars.Notify(plugin, "onSessionIdle", ev)
		return
	}
	ws, _ := ev["workspaceId"].(string)
	sid, _ := ev["sessionId"].(string)
	ref, found := a.hostedExec(home, bot, ws, sid)
	if !found {
		a.pluginLog("host", "info", "a coding card's turn ended after its hand here closed: "+sid)
		return
	}
	req := mesh.HandIdleRequest{HandRef: ref, WorkspaceID: ws, SessionID: sid}
	req.Text, _ = ev["text"].(string)
	req.Error, _ = ev["error"].(string)
	req.Tokens = a.hostedTokens(ref.CardID, sid)
	if home == a.Identity.ID {
		if err := a.handIdleHome(home, req); err != nil {
			a.pluginLog("host", "warn", "a coding card's turn: "+err.Error())
		}
		return
	}
	// The home may be away for a while: the report is kept on disk and sent
	// until the home takes or refuses it, after a restart of either device
	// too (the pump tries again; flushHandIdle).
	now := a.now()
	req.ID = fmt.Sprintf("%s@%d", sid, now.UnixNano())
	a.handIdle.mu.Lock()
	a.loadHandIdleLocked()
	a.handIdle.out = append(a.handIdle.out, handIdleOut{Home: home, Req: req, At: now})
	a.saveHandIdleLocked()
	a.handIdle.mu.Unlock()
	go a.flushHandIdle(context.Background())
}

// handIdleState is the turn reports of this device's hand executors that
// their card's home has not taken yet, kept in board/hand-idle.json.
type handIdleState struct {
	mu       sync.Mutex
	loaded   bool
	out      []handIdleOut
	flushing sync.Mutex
	// in is, on the home, the reports taken from the devices and not yet
	// given to the brain (deliverHandIdleIn).
	in         handIdleIn
	inLoaded   bool
	delivering sync.Mutex
}

type handIdleOut struct {
	Home string               `json:"home"`
	Req  mesh.HandIdleRequest `json:"req"`
	At   time.Time            `json:"at"`
}

func (a *App) handIdleFile() string { return filepath.Join(a.Layout.Root, "board", "hand-idle.json") }

func (a *App) loadHandIdleLocked() {
	if a.handIdle.loaded {
		return
	}
	a.handIdle.loaded = true
	_ = fsutil.ReadJSON(a.handIdleFile(), &a.handIdle.out)
}

func (a *App) saveHandIdleLocked() {
	if err := os.MkdirAll(filepath.Dir(a.handIdleFile()), 0o700); err == nil {
		err = fsutil.WriteJSON(a.handIdleFile(), a.handIdle.out, 0o600)
		if err != nil {
			a.pluginLog("host", "warn", "saving a coding card's turn for its home: "+err.Error())
		}
	}
}

// flushHandIdle sends the waiting turn reports in order, home by home; a
// home it cannot reach keeps its reports for the next try, one that
// refuses a report (the card ended or moved) drops that one.
func (a *App) flushHandIdle(ctx context.Context) {
	if a.Mesh == nil {
		return
	}
	a.handIdle.flushing.Lock()
	defer a.handIdle.flushing.Unlock()
	a.handIdle.mu.Lock()
	a.loadHandIdleLocked()
	pending := append([]handIdleOut(nil), a.handIdle.out...)
	a.handIdle.mu.Unlock()
	away := map[string]bool{}
	for _, o := range pending {
		if away[o.Home] {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		rc, err := a.Mesh.Connect(cctx, o.Home)
		if err == nil {
			err = rc.Call(cctx, mesh.MethodHandIdle, o.Req, nil)
		}
		cancel()
		var rpcErr *jsonrpc.Error
		if err != nil && (!errors.As(err, &rpcErr) || rpcErr.Code == codeHandIdleLater) {
			away[o.Home] = true // later ones of this home wait behind it
			continue
		}
		if err != nil {
			a.pluginLog("host", "warn", "the home refused a coding card's turn: "+err.Error())
		}
		a.handIdle.mu.Lock()
		for i, x := range a.handIdle.out {
			if x.Home == o.Home && x.At.Equal(o.At) && x.Req.SessionID == o.Req.SessionID {
				a.handIdle.out = slices.Delete(a.handIdle.out, i, i+1)
				break
			}
		}
		a.saveHandIdleLocked()
		a.handIdle.mu.Unlock()
	}
}

// handIdleHome is the home hearing that an executor of one of its cards
// ended a turn on device: the brain gets it as that session's idle.
func (a *App) handIdleHome(device string, req mesh.HandIdleRequest) error {
	c, err := a.homeCardGet(req.CardID)
	if err != nil || c.Assignee != req.BotID || c.Hand == nil || c.Hand.Device != device {
		return errCard("卡片 %s 的手不在这台设备上", req.CardID)
	}
	a.chargeHand(req.CardID, device, req.SessionID, req.Tokens)
	// The executor itself may not be on the card yet: its first turn can end
	// before remote.task.start's answer is recorded here. The device holds
	// the card's hand, and it ran the executor for this card.
	//
	// The report is kept here on disk before it is acknowledged: the device
	// drops it once this answers, and the brain may be stopped or
	// restarting right now. It goes to the brain when the brain runs
	// (deliverHandIdleIn); the id is marked seen as it is stored, so a
	// report sent again after its answer was lost is stored once.
	if req.ID == "" {
		req.ID = fmt.Sprintf("%s@%s@%d", req.SessionID, device, a.now().UnixNano())
	}
	a.handIdle.mu.Lock()
	a.loadHandIdleInLocked()
	if !slices.Contains(a.handIdle.in.Seen, req.ID) {
		a.handIdle.in.Pending = append(a.handIdle.in.Pending, req)
		a.handIdle.in.Seen = append(a.handIdle.in.Seen, req.ID)
		if n := len(a.handIdle.in.Seen); n > 500 {
			a.handIdle.in.Seen = a.handIdle.in.Seen[n-500:]
		}
		if err := a.saveHandIdleInLocked(); err != nil {
			// Not kept: refused as "later", so the device keeps it and tries again.
			a.handIdle.in.Pending = a.handIdle.in.Pending[:len(a.handIdle.in.Pending)-1]
			a.handIdle.in.Seen = slices.DeleteFunc(a.handIdle.in.Seen, func(s string) bool { return s == req.ID })
			a.handIdle.mu.Unlock()
			return &jsonrpc.Error{Code: codeHandIdleLater, Message: "设备没能存下这一轮的回报：" + err.Error()}
		}
	}
	a.handIdle.mu.Unlock()
	go a.deliverHandIdleIn()
	return nil
}

// codeHandIdleLater is the home's answer to a report it could not keep
// yet: the device keeps it and tries again, unlike a refusal.
const codeHandIdleLater = -32050

// handIdleIn is what a home keeps of the reports it took (board/
// hand-idle-in.json): those not yet given to the brain, and the ids taken.
type handIdleIn struct {
	Pending []mesh.HandIdleRequest `json:"pending"`
	Seen    []string               `json:"seen"`
	// Ended are the executor sessions whose hand went for good
	// (endHandSessions), with why.
	Ended []endedSession `json:"ended,omitempty"`
}

type endedSession struct {
	WorkspaceID string `json:"workspaceId"`
	SessionID   string `json:"sessionId"`
	Why         string `json:"why"`
}

// endedKeep caps the ended sessions remembered.
const endedKeep = 200

// endHandSessions is a card's hand gone for good from under its executors
// (its device no longer takes the card's bot, or the hand ended there):
// each executor's session ends for the brain as a failed turn, through the
// same reports as a turn's end on another device (hand-idle-in.json), so
// the coding task waits for the owner with why. What the brain sends such
// a session later ends the same way at once (promptSession) instead of
// failing to be retried; a cancel of it is done (cancelSession).
func (a *App) endHandSessions(execs []board.HandExec, why string) {
	if len(execs) == 0 {
		return
	}
	a.handIdle.mu.Lock()
	a.loadHandIdleInLocked()
	for _, e := range execs {
		if a.endedWhyLocked(e.WorkspaceID, e.SessionID) == "" {
			a.handIdle.in.Ended = append(a.handIdle.in.Ended, endedSession{WorkspaceID: e.WorkspaceID, SessionID: e.SessionID, Why: why})
		}
		a.queueEndedTurnLocked(e.WorkspaceID, e.SessionID, why)
	}
	if n := len(a.handIdle.in.Ended); n > endedKeep {
		a.handIdle.in.Ended = a.handIdle.in.Ended[n-endedKeep:]
	}
	if err := a.saveHandIdleInLocked(); err != nil {
		a.pluginLog("host", "warn", "saving the coding cards' reports: "+err.Error())
	}
	a.handIdle.mu.Unlock()
	go a.deliverHandIdleIn()
}

func (a *App) endedWhyLocked(ws, sid string) string {
	for _, e := range a.handIdle.in.Ended {
		if e.SessionID == sid && (ws == "" || e.WorkspaceID == ws) {
			return e.Why
		}
	}
	return ""
}

func (a *App) queueEndedTurnLocked(ws, sid, why string) {
	id := fmt.Sprintf("ended:%s@%d", sid, a.now().UnixNano())
	a.handIdle.in.Pending = append(a.handIdle.in.Pending, mesh.HandIdleRequest{ID: id, WorkspaceID: ws, SessionID: sid, Error: why})
}

// sessionEnded is why endHandSessions ended the session (ws, sid), "" when
// it did not; with turn, the brain's new turn of it ends at once with why.
func (a *App) sessionEnded(ws, sid string, turn bool) string {
	a.handIdle.mu.Lock()
	a.loadHandIdleInLocked()
	why := a.endedWhyLocked(ws, sid)
	if why != "" && turn {
		a.queueEndedTurnLocked(ws, sid, why)
		if err := a.saveHandIdleInLocked(); err != nil {
			a.pluginLog("host", "warn", "saving the coding cards' reports: "+err.Error())
		}
	}
	a.handIdle.mu.Unlock()
	if why != "" && turn {
		a.pluginLog("host", "info", "ended-hand prompt "+sid+": the turn ends at once ("+why+")")
		go a.deliverHandIdleIn()
	}
	return why
}

func (a *App) handIdleInFile() string {
	return filepath.Join(a.Layout.Root, "board", "hand-idle-in.json")
}

func (a *App) loadHandIdleInLocked() {
	if a.handIdle.inLoaded {
		return
	}
	a.handIdle.inLoaded = true
	_ = fsutil.ReadJSON(a.handIdleInFile(), &a.handIdle.in)
}

func (a *App) saveHandIdleInLocked() error {
	if err := os.MkdirAll(filepath.Dir(a.handIdleInFile()), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSON(a.handIdleInFile(), a.handIdle.in, 0o600)
}

// deliverHandIdleIn gives the brain the reports kept here, in order, while
// a brain holding bots runs; the rest wait for the next pump.
func (a *App) deliverHandIdleIn() {
	a.handIdle.delivering.Lock()
	defer a.handIdle.delivering.Unlock()
	for {
		if !a.Sidecars.HasBotsBrain() {
			return
		}
		a.handIdle.mu.Lock()
		a.loadHandIdleInLocked()
		if len(a.handIdle.in.Pending) == 0 {
			a.handIdle.mu.Unlock()
			return
		}
		req := a.handIdle.in.Pending[0]
		a.handIdle.mu.Unlock()
		ev := map[string]any{"workspaceId": req.WorkspaceID, "sessionId": req.SessionID, "text": req.Text}
		if req.Error != "" {
			ev["error"] = req.Error
		}
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		sent := a.Sidecars.NotifyBotsSent(cctx, "onSessionIdle", ev)
		cancel()
		if !sent {
			return // the brain went away meanwhile: kept for the next pump
		}
		a.handIdle.mu.Lock()
		if len(a.handIdle.in.Pending) > 0 && a.handIdle.in.Pending[0].ID == req.ID {
			a.handIdle.in.Pending = a.handIdle.in.Pending[1:]
		}
		if err := a.saveHandIdleInLocked(); err != nil {
			a.pluginLog("host", "warn", "saving the coding cards' reports: "+err.Error())
		}
		a.handIdle.mu.Unlock()
	}
}

// cardExec is the card here whose hand runs the session (ws, sid) of the
// brain's plugin.
func (a *App) cardExec(plugin, ws, sid string) (board.Card, bool) {
	if !a.Sidecars.IsBotsBrain(plugin) {
		return board.Card{}, false
	}
	cards, _ := a.homeCardList()
	for _, c := range cards {
		if c.Hand == nil {
			continue
		}
		for _, e := range c.Hand.Executors {
			if e.WorkspaceID == ws && (sid == "" || e.SessionID == sid) {
				return c, true
			}
		}
	}
	return board.Card{}, false
}

// promptSession is session.prompt of a plugin: a card's executor goes to
// its device.
func (a *App) promptSession(ctx context.Context, plugin, ws, sid, text string) (string, error) {
	if a.Sidecars.IsBotsBrain(plugin) && a.sessionEnded(ws, sid, true) != "" {
		return "", nil
	}
	c, ok := a.cardExec(plugin, ws, sid)
	if !ok {
		var err error
		if c, ok, err = a.reopenCardHand(ctx, plugin, ws, sid, text); err != nil {
			return "", err
		}
	}
	if ok {
		out, err := a.handInput(ctx, c, mesh.TaskInputRequest{WorkspaceID: ws, SessionID: sid, Text: text})
		msg, _ := out["messageId"].(string)
		return msg, err
	}
	return a.promptForPlugin(ctx, plugin, ws, sid, text)
}

// reopenCardHand opens the hand again for a follow-up of the brain on an
// executor its card's hand no longer has: the hand went while the card
// waited on a person (checkHand: this device restarted during the
// organisation's review), and 要求修改 brings the brain back to that
// session with task.input, not a new task.start. The hand opens as for
// task.start with the session's own task id, so it takes the session back
// from its grant (hostCodeTaskStart) instead of starting another, and its
// turns, their ends and the delivery go the hand's way again. The grant
// names the card, so of a bot's cards sharing the workspace the session's
// own is the one. An executor that ran on another device has no grant here
// and is left as before.
func (a *App) reopenCardHand(ctx context.Context, plugin, ws, sid, text string) (board.Card, bool, error) {
	if !a.Sidecars.IsBotsBrain(plugin) {
		return board.Card{}, false, nil
	}
	hp, ok := a.handOf(sid)
	if !ok {
		return board.Card{}, false, nil
	}
	g, ok := a.grantFor(hp, sid)
	if !ok || g.Unstarted || g.ReviewCard == "" || g.Workspace != ws {
		return board.Card{}, false, nil
	}
	_, bot, _ := splitHandPlugin(hp)
	if c, err := a.homeCardGet(g.ReviewCard); err != nil || c.Assignee != bot || c.WorkspaceID != ws || c.Hand != nil || board.Terminal(c.State) {
		return board.Card{}, false, nil
	}
	// The brief only satisfies task.start: a started grant keeps its own.
	res, err := a.cardTaskStart(ctx, plugin, sidecar.TaskRequest{ID: strings.TrimPrefix(sid, TaskSessionID(hp, "")), Bot: bot, CardID: g.ReviewCard,
		Title: "返工", Prompt: text, Executor: g.Runtime, Worktree: g.Worktree, Permission: g.Permission})
	if err != nil {
		return board.Card{}, false, err
	}
	if !res.Accepted {
		return board.Card{}, false, fmt.Errorf("%w: %s", sidecar.ErrNotPermitted, res.Reason)
	}
	if res.SessionID != sid {
		return board.Card{}, false, fmt.Errorf("the card's hand took up %s, not %s", res.SessionID, sid)
	}
	c, ok := a.cardExec(plugin, ws, sid)
	return c, ok, nil
}

// handOf is the hand plugin sid is a task of, when a bot here started it
// for a card. The id alone tells: the card's hand may have gone since (a
// restart here, a stop), and its grant and the card with it.
func (a *App) handOf(sid string) (string, bool) {
	own, _ := a.Bots.List()
	for _, b := range slices.Concat(own, a.orgLocalBots(a.botPolicy())) {
		if hp := handPlugin(a.Identity.ID, b.ID); taskOf(hp, sid) {
			return hp, true
		}
	}
	return "", false
}

// cancelSession is session.cancel of a plugin, likewise. A card's executor
// whose hand is gone is cancelled as the hand's task it was, not as the
// brain's own, which it never is.
func (a *App) cancelSession(ctx context.Context, plugin, ws, sid string) (bool, error) {
	if a.Sidecars.IsBotsBrain(plugin) && a.sessionEnded(ws, sid, false) != "" {
		return true, nil // stopped with its hand
	}
	if c, ok := a.cardExec(plugin, ws, sid); ok {
		out, err := a.handInput(ctx, c, mesh.TaskInputRequest{WorkspaceID: ws, SessionID: sid, Cancel: true})
		done, _ := out["cancelled"].(bool)
		return done, err
	}
	if a.Sidecars.IsBotsBrain(plugin) {
		if hp, ok := a.handOf(sid); ok {
			plugin = hp
		}
	}
	return a.cancelForPlugin(ctx, plugin, ws, sid)
}

func (a *App) handInput(ctx context.Context, c board.Card, req mesh.TaskInputRequest) (map[string]any, error) {
	req.HandRef = mesh.HandRef{BotID: c.Assignee, CardID: c.ID}
	raw, err := a.handCall(ctx, c, mesh.MethodTaskInput, req, func() (any, error) { return a.hostTaskInput(ctx, a.Identity.ID, req) })
	if err != nil {
		// The hand stopped from under it just now (handCall): this turn
		// ended already, as endHandSessions reported.
		if a.sessionEnded(req.WorkspaceID, req.SessionID, false) != "" {
			if req.Cancel {
				return map[string]any{"cancelled": true}, nil
			}
			a.pluginLog("host", "info", "ended-hand prompt "+req.SessionID+": the turn ends at once (its hand stopped)")
			return map[string]any{"messageId": ""}, nil
		}
		return nil, err
	}
	return asMap(raw)
}

func asMap(raw any) (map[string]any, error) {
	b, ok := raw.(json.RawMessage)
	if !ok {
		var err error
		if b, err = json.Marshal(raw); err != nil {
			return nil, err
		}
	}
	out := map[string]any{}
	return out, json.Unmarshal(b, &out)
}

// hostTaskInput is the next turn or a cancel of a card's executor here.
func (a *App) hostTaskInput(ctx context.Context, home string, req mesh.TaskInputRequest) (map[string]any, error) {
	hp := handPlugin(home, req.BotID)
	if req.Cancel {
		// Also one no hand here holds: after a restart its card's home may
		// not have noticed yet that the hand is gone.
		ok, err := a.cancelForPlugin(ctx, hp, req.WorkspaceID, req.SessionID)
		return map[string]any{"cancelled": ok}, err
	}
	if _, ok := a.hostedExec(home, req.BotID, req.WorkspaceID, req.SessionID); !ok {
		return nil, errCard("卡片 %s 在这台设备上没有执行者 %s", req.CardID, req.SessionID)
	}
	if strings.TrimSpace(req.Text) == "" {
		return nil, errCard("输入是空的")
	}
	msg, err := a.promptForPlugin(ctx, hp, req.WorkspaceID, req.SessionID, req.Text)
	a.handLog(home, mesh.MethodTaskInput, req.HandRef, req.SessionID)
	return map[string]any{"messageId": msg}, err
}

// handDelivery is the worktree delivery of the plugins: a coding card's
// worktree is delivered on the device its hand is on.
type handDelivery struct {
	a     *App
	inner *codeDelivery
}

// route is the card whose hand owns the worktree (ws, name) of plugin, when
// the plugin has no worktree of that name itself.
func (d handDelivery) route(plugin, ws, name string) (board.Card, bool) {
	if d.a.PanelTaskWorktree(plugin, ws, name) != nil {
		return board.Card{}, false
	}
	return d.a.cardExec(plugin, ws, "")
}

func (d handDelivery) call(ctx context.Context, c board.Card, op string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req := mesh.WorktreeRequest{HandRef: mesh.HandRef{BotID: c.Assignee, CardID: c.ID}, Op: op, Params: raw}
	res, err := d.a.handCall(ctx, c, mesh.MethodWorktree, req, func() (any, error) { return d.a.hostWorktree(ctx, d.a.Identity.ID, req) })
	if err != nil {
		return err
	}
	b, ok := res.(json.RawMessage)
	if !ok {
		if b, err = json.Marshal(res); err != nil {
			return err
		}
	}
	return json.Unmarshal(b, out)
}

func (d handDelivery) Commit(ctx context.Context, plugin string, req sidecar.CommitRequest) (sidecar.CommitResult, error) {
	if c, ok := d.route(plugin, req.WorkspaceID, req.Worktree); ok {
		var out sidecar.CommitResult
		return out, d.call(ctx, c, "worktree.commit", req, &out)
	}
	return d.inner.Commit(ctx, plugin, req)
}

func (d handDelivery) Restore(ctx context.Context, plugin string, req sidecar.RestoreRequest) (bool, error) {
	if c, ok := d.route(plugin, req.WorkspaceID, req.Worktree); ok {
		var out struct {
			Changed bool `json:"changed"`
		}
		return out.Changed, d.call(ctx, c, "worktree.restore", req, &out)
	}
	return d.inner.Restore(ctx, plugin, req)
}

func (d handDelivery) Publish(ctx context.Context, plugin string, req sidecar.PublishRequest) (sidecar.PublishResult, error) {
	if c, ok := d.route(plugin, req.WorkspaceID, req.Worktree); ok {
		var out sidecar.PublishResult
		return out, d.call(ctx, c, "worktree.publish", req, &out)
	}
	return d.inner.Publish(ctx, plugin, req)
}

func (d handDelivery) PRStatus(ctx context.Context, plugin string, req sidecar.CommitRequest) (sidecar.PRStatus, error) {
	if c, ok := d.route(plugin, req.WorkspaceID, req.Worktree); ok {
		var out sidecar.PRStatus
		return out, d.call(ctx, c, "pr.status", req, &out)
	}
	return d.inner.PRStatus(ctx, plugin, req)
}

// hostWorktree is a delivery call for a card's worktree here, done as the
// hand plugin's: the worktree its executor runs in.
func (a *App) hostWorktree(ctx context.Context, home string, req mesh.WorktreeRequest) (any, error) {
	var where struct {
		WorkspaceID string `json:"workspaceId"`
		Worktree    string `json:"worktree"`
	}
	if err := json.Unmarshal(req.Params, &where); err != nil || where.WorkspaceID == "" || where.Worktree == "" {
		return nil, errCard("%s needs workspaceId and worktree", req.Op)
	}
	a.hands.mu.Lock()
	a.handsLoad()
	h := a.hands.hosted[req.CardID]
	ok := h != nil && h.Home == home && h.BotID == req.BotID && slices.ContainsFunc(h.Executors, func(e mesh.HostExec) bool { return e.WorkspaceID == where.WorkspaceID })
	a.hands.mu.Unlock()
	if !ok {
		return nil, errCard("卡片 %s 在这台设备上没有这个任务的分支", req.CardID)
	}
	hp := handPlugin(home, req.BotID)
	a.handLog(home, mesh.MethodWorktree, req.HandRef, req.Op+" "+where.Worktree)
	switch req.Op {
	case "worktree.commit":
		var q sidecar.CommitRequest
		if err := json.Unmarshal(req.Params, &q); err != nil {
			return nil, errCard("%v", err)
		}
		return a.delivery.Commit(ctx, hp, q)
	case "pr.status":
		var q sidecar.CommitRequest
		if err := json.Unmarshal(req.Params, &q); err != nil {
			return nil, errCard("%v", err)
		}
		return a.delivery.PRStatus(ctx, hp, q)
	case "worktree.restore":
		var q sidecar.RestoreRequest
		if err := json.Unmarshal(req.Params, &q); err != nil {
			return nil, errCard("%v", err)
		}
		changed, err := a.delivery.Restore(ctx, hp, q)
		return map[string]bool{"changed": changed}, err
	case "worktree.publish":
		var q sidecar.PublishRequest
		if err := json.Unmarshal(req.Params, &q); err != nil {
			return nil, errCard("%v", err)
		}
		return a.delivery.Publish(ctx, hp, q)
	}
	return nil, errCard("unknown worktree op %q", req.Op)
}

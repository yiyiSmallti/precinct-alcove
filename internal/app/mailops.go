package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// Work this device asks another to do: an executor for a card (hands.go)
// or a plugin's task (dispatch.go). It is on disk before it leaves, waits
// while the device is away, runs there once, and its outcome is acted on
// even when the caller, or this Alcove, is long gone.

// opNote is what this device keeps about an op of its own.
type opNote struct {
	Key string `json:"key,omitempty"` // what is asked: a repeated call is the same op
	// A card's hand, and since when: a later hand is another one.
	Card      string    `json:"card,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Executor  string    `json:"executor,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Session   string    `json:"session,omitempty"`
	Cancel    bool      `json:"cancel,omitempty"`
	Told      bool      `json:"told,omitempty"` // the brain heard how a start went
	// A plugin's task.
	Plugin string `json:"plugin,omitempty"`
	Remote string `json:"remote,omitempty"`
}

func noteOf(o mailbox.Op) opNote {
	var n opNote
	_ = json.Unmarshal(o.Note, &n)
	return n
}

// opError is a failed op's outcome as the direct call would have given it.
func opError(o mailbox.Op) error {
	if !o.Failed() {
		return nil
	}
	return &jsonrpc.Error{Code: o.Code, Message: o.Error}
}

// askPeer has device do one thing and waits for how it went. queued is
// true when the device does not answer, or ctx ended after the work left:
// it stays in line, and settleMailOps acts on the outcome. An error means
// that it does not run. A call repeated with a key joins the one still
// open, or takes the outcome nobody took.
func (a *App) askPeer(ctx context.Context, device, method, lane string, params any, note opNote) (o mailbox.Op, queued bool, err error) {
	db, err := a.Mail()
	if err != nil {
		return o, false, err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return o, false, err
	}
	m := &a.mail
	m.mu.Lock()
	id := ""
	if note.Key != "" {
		for _, x := range db.Ops(func(x mailbox.Op) bool {
			return !x.In && x.Method == method && x.Peer == device && !x.Settled && noteOf(x).Key == note.Key && !x.Failed()
		}) {
			id, raw = x.ID, x.Params
		}
	}
	joined := id != ""
	if !joined {
		id = "op-" + shortRandHex(10)
	}
	m.callers[id]++ // before it exists: its outcome is this caller's
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.callers[id]--; m.callers[id] <= 0 {
			delete(m.callers, id)
		}
		m.mu.Unlock()
		a.kickMail()
	}()
	n, _ := json.Marshal(note)
	if _, err = db.Ask(mailbox.Op{ID: id, Peer: device, Method: method, Lane: lane, Params: raw, Note: n}); err != nil {
		return o, false, err
	}
	a.RetryMail(device)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		changed := db.Changed()
		o, _ = db.Op(id)
		if o.State == mailbox.OpDone {
			return o, false, db.Settle(id)
		}
		if a.mailAway(device) {
			return o, true, nil
		}
		select {
		case <-ctx.Done():
			if joined {
				return o, true, nil // an earlier call was told it runs
			}
			gone, err := db.TakeBack(id)
			a.scheduleError(nilUnlessStorage(err))
			if gone {
				return o, false, ctx.Err()
			}
			if o, _ = db.Op(id); o.State == mailbox.OpDone {
				return o, false, db.Settle(id)
			}
			return o, true, nil
		case <-tick.C:
		case <-changed:
			if m.closed() {
				return o, true, nil
			}
		}
	}
}

func (m *mailState) closed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closing
}

// mailAway reports whether a device has not answered for a while.
func (a *App) mailAway(device string) bool {
	m := &a.mail
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[device]
	return m.closing || p != nil && !p.failing.IsZero() && time.Since(p.failing) >= m.offline
}

// ---- a device without a mailbox

// directOps makes the calls for devices whose Alcove has no mailbox, as
// before there was one: in order within a lane, once each.
func (a *App) directOps(ctx context.Context, db *mailbox.Store) {
	now := time.Now()
	for _, o := range db.Ops(func(o mailbox.Op) bool { return !o.In && o.State == mailbox.OpQueued }) {
		if !db.Unsent(o.ID) {
			continue // already sent in a frame: it goes by mailbox
		}
		lane := "out\x00" + o.Peer + "\x00" + cmpOr(o.Lane, o.ID)
		m := &a.mail
		m.mu.Lock()
		p := m.peers[o.Peer]
		skip := p == nil || p.syncing || !now.Before(p.legacy) || now.Before(p.redial) || m.lanes[lane]
		if !skip {
			m.lanes[lane] = true
			p.direct++
		}
		m.mu.Unlock()
		if skip {
			continue
		}
		if !a.mailGo(func() {
			done := a.directOp(ctx, db, o)
			a.freeLane(lane)
			if done {
				a.kickMail() // else the next tick tries again
			}
		}) {
			return
		}
	}
}

// dialDirect connects to a device without a mailbox. While it cannot, its
// ops stay on the link as they are, and tries grow rarer.
func (a *App) dialDirect(ctx context.Context, device string) (*mesh.RemoteClient, error) {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rc, err := a.Mesh.Connect(dctx, device)
	a.mail.mu.Lock()
	defer a.mail.mu.Unlock()
	p := a.mail.peers[device]
	switch {
	case p == nil || ctx.Err() != nil:
	case err == nil:
		p.failing, p.redial, p.wait, p.why = time.Time{}, time.Time{}, 0, errMailLegacy.Error()
	case time.Now().Before(p.redial): // another op counted this failure
	default:
		p.wait = min(max(2*p.wait, mailRetry), mailRetryMax)
		p.redial, p.why = time.Now().Add(p.wait), err.Error()
		if p.failing.IsZero() {
			p.failing = time.Now()
		}
	}
	return rc, err
}

// directOp makes one call. It answers false when the op was left as it was.
func (a *App) directOp(ctx context.Context, db *mailbox.Store, o mailbox.Op) bool {
	rc, err := a.dialDirect(ctx, o.Peer)
	taken := false
	if err == nil {
		taken, err = db.Direct(o.ID)
		a.scheduleError(nilUnlessStorage(err))
	}
	a.mail.mu.Lock()
	if p := a.mail.peers[o.Peer]; p != nil {
		p.direct--
	}
	a.mail.mu.Unlock()
	if !taken {
		return false
	}
	params := o.Params
	if o.Method != mesh.MethodDispatchStart && strings.HasPrefix(o.Method, "remote.dispatch.") {
		params = a.dispatchParams(o) // queued before the workspace there was known
	}
	for try := 1; ; try++ {
		if try > 1 {
			if rc, err = a.dialDirect(ctx, o.Peer); err != nil {
				if ctx.Err() == nil {
					a.scheduleError(db.Redirect(o.ID)) // in line until it is back
				}
				return true
			}
		}
		limit := 10 * time.Minute
		if o.Method == mesh.MethodDispatchWait {
			limit = 6 * time.Hour
		}
		cctx, cancel := context.WithTimeout(ctx, limit)
		var res json.RawMessage
		err = rc.Call(cctx, o.Method, params, &res)
		cancel()
		if ctx.Err() != nil {
			return true // restoreMail decides
		}
		var rpc *jsonrpc.Error
		switch {
		case err == nil:
			err = db.FinishDirect(o.ID, res, 0, "")
		case errors.As(err, &rpc):
			err = db.FinishDirect(o.ID, nil, rpc.Code, rpc.Message)
		case try < 3 && mailRecallable(o):
			select {
			case <-ctx.Done():
				return true
			case <-time.After(5 * time.Second):
			}
			continue
		default:
			err = db.FinishDirect(o.ID, nil, mailbox.CodeInterrupted, "连接断开了，不知道那台设备有没有收到："+err.Error())
		}
		a.scheduleError(err)
		return true
	}
}

// ---- outcomes nobody waits for

func (a *App) settleMailOps(ctx context.Context, db *mailbox.Store) {
	a.directOps(ctx, db)
	for _, o := range db.Ops(func(o mailbox.Op) bool { return !o.In && o.State == mailbox.OpDone && !o.Settled }) {
		a.mail.mu.Lock()
		waited := a.mail.callers[o.ID] > 0
		a.mail.mu.Unlock()
		if waited {
			continue
		}
		done := true
		switch n := noteOf(o); {
		case n.Plugin != "":
			done = a.dispatchOutcome(o, n)
		case o.Method == mesh.MethodTaskStart:
			if n.Told {
				continue // kept for the call to be made again
			}
			a.handStartOutcome(db, o, n)
			done = o.Failed()
		case o.Method == mesh.MethodTaskInput && o.Failed() && !n.Cancel:
			why := "这条输入没有送到执行者：" + o.Error
			if o.Code == mailbox.CodeInterrupted {
				why = "不知道这条输入有没有送到执行者，没有自动重发：" + o.Error
			}
			a.handInputFailed(n, why)
		}
		if done {
			a.scheduleError(nilUnlessStorage(db.Settle(o.ID)))
		}
	}
}

// ---- a card's hand on another device

// handAsk is handCall for what must run once: an executor's start and its
// input.
func (a *App) handAsk(ctx context.Context, c board.Card, method string, params any) (json.RawMessage, error) {
	note := opNote{Card: c.ID, Since: c.Hand.Since}
	switch p := params.(type) {
	case mesh.TaskStartRequest:
		raw, _ := json.Marshal(p)
		note.Key, note.Executor = fmt.Sprintf("%d %s", c.Hand.Since.UnixNano(), raw), p.Executor
	case mesh.TaskInputRequest:
		note.Workspace, note.Session, note.Cancel = p.WorkspaceID, p.SessionID, p.Cancel
	}
	o, queued, err := a.askPeer(ctx, c.Hand.Device, method, "card/"+c.ID, params, note)
	if err != nil {
		return nil, err
	}
	if !queued {
		return o.Result, opError(o)
	}
	name, why := DeviceTitle(c.Hand.DeviceName), a.peerWhy(c.Hand.Device)
	switch {
	case method == mesh.MethodTaskStart && ctx.Err() != nil:
		return nil, fmt.Errorf("『%s』还没有回话，执行者已经交给它启动，有结果会通知你；不要换个名字再派一次", name)
	case method == mesh.MethodTaskStart:
		return nil, fmt.Errorf("『%s』现在连不上%s，执行者已经排队，它一连上就会启动并通知你；不要换个名字再派一次", name, why)
	case note.Cancel:
		return nil, fmt.Errorf("『%s』现在连不上%s，停止已经排队，它一连上就停", name, why)
	}
	return json.Marshal(map[string]string{"messageId": o.ID}) // in line: the turn's end is reported as ever
}

// withdrawHandOps takes back what is still in line for a card's hand that
// stops or is replaced.
func (a *App) withdrawHandOps(card string) {
	db, err := a.Mail()
	if err != nil {
		return
	}
	for _, o := range db.Ops(func(o mailbox.Op) bool { return !o.In && o.State == mailbox.OpQueued }) {
		if noteOf(o).Card == card {
			_, err := db.WithdrawOp(o.ID)
			a.scheduleError(nilUnlessStorage(err))
		}
	}
}

func (a *App) handStartOutcome(db *mailbox.Store, o mailbox.Op, n opNote) {
	where := DeviceTitle(a.deviceName(o.Peer))
	text := fmt.Sprintf("排队的执行者 %s 没能在『%s』上启动：%s", n.Executor, where, o.Error)
	if !o.Failed() {
		var res mesh.TaskStartResponse
		if err := json.Unmarshal(o.Result, &res); err != nil {
			return
		}
		ours := false
		_, _ = a.homeCardUpdate(n.Card, func(x *board.Card) error {
			if x.Hand == nil || x.Hand.Device != o.Peer || !x.Hand.Since.Equal(n.Since) {
				return nil // stopped meanwhile, and the executor with it
			}
			ours = true
			if !slices.ContainsFunc(x.Hand.Executors, func(e board.HandExec) bool { return e.SessionID == res.SessionID }) {
				x.Hand.Executors = append(x.Hand.Executors, board.HandExec{WorkspaceID: res.WorkspaceID, SessionID: res.SessionID, Executor: alrt.NormalizeKind(n.Executor)})
			}
			return nil
		})
		a.boardChanged()
		n.Told = true
		raw, _ := json.Marshal(n)
		a.scheduleError(nilUnlessStorage(db.Annotate(o.ID, raw)))
		if !ours {
			return
		}
		text = fmt.Sprintf("排队的执行者 %s 已经在『%s』上启动，会话是 %s（工作区 %s）。", n.Executor, where, res.SessionID, res.WorkspaceID)
	} else if o.Code == mailbox.CodeWithdrawn {
		return
	} else if o.Code == mailbox.CodeInterrupted {
		text = fmt.Sprintf("执行者 %s 交给『%s』启动后断了联系，不知道有没有启动（%s）。没有自动再派：它可能已经在做。要重派，先用 sandbox_close 停下这只手再开，免得两个一起做。", n.Executor, where, o.Error)
	}
	_, err := db.Post(mailbox.Message{ID: "told-" + o.ID, From: mailbox.Host, To: mailbox.KindCard + ":" + n.Card, Type: mailbox.Status, Body: text})
	a.scheduleError(nilUnlessStorage(err))
}

// handInputFailed ends the turn the brain was told is in line.
func (a *App) handInputFailed(n opNote, why string) {
	if a.sessionEnded(n.Workspace, n.Session, false) != "" {
		return // it heard already
	}
	a.handIdle.mu.Lock()
	a.loadHandIdleInLocked()
	a.queueEndedTurnLocked(n.Workspace, n.Session, why)
	if err := a.saveHandIdleInLocked(); err != nil {
		a.pluginLog("host", "warn", "saving the coding cards' reports: "+err.Error())
	}
	a.handIdle.mu.Unlock()
	go a.deliverHandIdleIn()
}

// ---- a plugin's task on another device

func dispatchLane(sid string) string { return "task/" + sid }

// askDispatch is askPeer for a handed-over task.
func (a *App) askDispatch(ctx context.Context, sid string, d dispatched, method string, params any, key string) (mailbox.Op, bool, error) {
	lane := dispatchLane(sid)
	if method == mesh.MethodDispatchWait {
		lane = "" // lasts as long as the turn
	}
	return a.askPeer(ctx, d.device, method, lane, params, opNote{Key: key, Plugin: d.plugin, Workspace: d.localWS, Session: sid, Remote: d.remoteSID})
}

// dispatchWatch asks the device for the end of the task's turn. The
// question outlives a restart of either device.
func (a *App) dispatchWatch(sid string, d dispatched) {
	db, err := a.Mail()
	if err != nil {
		return
	}
	note, _ := json.Marshal(opNote{Plugin: d.plugin, Workspace: d.localWS, Session: sid, Remote: d.remoteSID})
	params, _ := json.Marshal(mesh.DispatchWaitRequest{WorkspaceID: d.deviceWS, SessionID: d.remoteSID})
	_, err = db.Ask(mailbox.Op{ID: "op-" + shortRandHex(10), Peer: d.device, Method: mesh.MethodDispatchWait, Params: params, Note: note})
	a.scheduleError(err)
}

// withdrawDispatch takes back what is in line for a handed-over task. It
// reports whether the task itself never left.
func (a *App) withdrawDispatch(sid string) bool {
	db, err := a.Mail()
	if err != nil {
		return false
	}
	whole := false
	for _, o := range db.Ops(func(o mailbox.Op) bool {
		return !o.In && o.State == mailbox.OpQueued && (o.Method == mesh.MethodDispatchStart || o.Method == mesh.MethodDispatchPrompt)
	}) {
		if n := noteOf(o); n.Plugin == "" || n.Session != sid {
			continue
		}
		gone, err := db.WithdrawOp(o.ID)
		a.scheduleError(err)
		whole = whole || gone && o.Method == mesh.MethodDispatchStart
	}
	return whole
}

func (a *App) setDispatched(sid string, d dispatched) {
	a.dispatch.mu.Lock()
	defer a.dispatch.mu.Unlock()
	if a.dispatch.out == nil {
		a.dispatch.out = map[string]dispatched{}
	}
	a.dispatch.out[sid] = d
}

// dispatchOutcome acts on an outcome whose caller was told "in line", or
// is gone. It answers false while the plugin cannot hear it.
func (a *App) dispatchOutcome(o mailbox.Op, n opNote) bool {
	d := dispatched{device: o.Peer, plugin: n.Plugin, localWS: n.Workspace, remoteSID: n.Remote}
	if cur, ok := a.dispatchedOf(n.Plugin, n.Workspace, n.Session); ok {
		d = cur
	}
	ev := map[string]any{"sessionId": n.Session, "workspaceId": n.Workspace, "text": ""}
	why := o.Error
	switch o.Method {
	case mesh.MethodDispatchStart:
		var res sidecar.TaskStart
		if err := json.Unmarshal(o.Result, &res); err == nil && res.Accepted {
			d.deviceWS, d.remoteSID = res.WorkspaceID, res.SessionID
			a.setDispatched(n.Session, d)
			a.dispatchWatch(n.Session, d)
			return true
		}
		why = "那台设备没有接下：" + cmpOr(o.Error, res.Reason)
		if o.Code == mailbox.CodeInterrupted {
			why = "不知道那台设备有没有开始做：" + o.Error
		}
	case mesh.MethodDispatchPrompt:
		if !o.Failed() {
			a.dispatchWatch(n.Session, d)
			return true
		}
		why = "这条消息没有送到那台设备：" + o.Error
		if o.Code == mailbox.CodeInterrupted {
			why = "不知道这条消息有没有送到那台设备，没有自动重发：" + o.Error
		}
	case mesh.MethodDispatchWait:
		var res mesh.DispatchWaitResponse
		if !o.Failed() {
			if err := json.Unmarshal(o.Result, &res); err != nil {
				res.Error = err.Error()
			}
			ev["text"], why = res.Text, res.Error
		} else {
			why = "the task on the other device did not report back: " + o.Error
		}
	default:
		return true
	}
	if a.Sidecars.PID(n.Plugin) == 0 {
		// Not running yet, or gone for good.
		return a.now().Sub(o.Ended) > 7*24*time.Hour
	}
	if o.Method == mesh.MethodDispatchStart {
		a.dispatch.mu.Lock()
		delete(a.dispatch.out, n.Session)
		a.dispatch.mu.Unlock()
	}
	if why != "" {
		ev["error"] = why
	}
	if o.Code == mailbox.CodeWithdrawn {
		ev["stopped"] = true
	}
	a.Sidecars.Notify(n.Plugin, "onSessionIdle", ev)
	return true
}

// dispatchParams are the params of a queued prompt, cancel or wait with
// the workspace the device answered meanwhile.
func (a *App) dispatchParams(o mailbox.Op) json.RawMessage {
	n := noteOf(o)
	p := map[string]any{}
	if json.Unmarshal(o.Params, &p) != nil {
		return o.Params
	}
	if d, ok := a.dispatchedOf(n.Plugin, n.Workspace, n.Session); ok && p["workspaceId"] == "" {
		p["workspaceId"] = d.deviceWS
	}
	raw, _ := json.Marshal(p)
	return raw
}

// restoreDispatch finds the handed-over tasks again after a restart.
func (a *App) restoreDispatch(db *mailbox.Store) {
	for _, o := range db.Ops(func(o mailbox.Op) bool { return !o.In && o.Method == mesh.MethodDispatchStart }) {
		n := noteOf(o)
		d := dispatched{device: o.Peer, plugin: n.Plugin, localWS: n.Workspace, remoteSID: n.Remote}
		if o.State == mailbox.OpDone {
			var res sidecar.TaskStart
			if json.Unmarshal(o.Result, &res) != nil || !res.Accepted {
				continue
			}
			d.deviceWS, d.remoteSID = res.WorkspaceID, res.SessionID
		}
		a.setDispatched(n.Session, d)
	}
}

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/mailbox"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The mail between agents, and the durable link to the paired devices that
// carries it and the work handed to them (internal/core/mailbox). This file
// moves frames and runs what a peer asks for; mailops.go is the asking
// side, mailbox.go hands messages to their recipients.

const (
	mailTick  = time.Second
	mailRetry = time.Second // doubles up to mailRetryMax
	// mailRetryMax is how long a device that does not answer is left alone.
	mailRetryMax = 30 * time.Second
	// mailLegacy is how long a device that said it has no mailbox is
	// believed: it may be updated meanwhile.
	mailLegacy = 30 * time.Second
	// mailPoll asks a device that owes an answer, in case it cannot call
	// back itself.
	mailPoll = 15 * time.Second
	// mailOffline is how long a caller waits for a device that does not
	// answer before its work is left queued.
	mailOffline = 5 * time.Second
)

type mailState struct {
	mu      sync.Mutex
	db      *mailbox.Store
	err     error
	opened  bool
	stop    context.CancelFunc
	running sync.WaitGroup
	closing bool
	kick    chan struct{}

	peers   map[string]*mailPeer
	lanes   map[string]bool // work of a peer under way, by peer and lane
	callers map[string]int  // ops whose outcome somebody waits for
	// handing are the recipients a message is being handed to, and when
	// one that failed is tried again.
	handing map[string]bool
	retry   map[string]mailTry
	gates   map[string]bool // gates known to be settled
	offline time.Duration   // mailOffline, shorter in tests
	prefs   mailPrefsState
}

type mailTry struct {
	at   time.Time
	wait time.Duration
	why  string
}

// mailPeer is the link to one device, as this process sees it.
type mailPeer struct {
	syncing bool
	online  bool // a connection was seen
	next    time.Time
	wait    time.Duration
	failing time.Time // since when it does not answer
	legacy  time.Time // it has no mailbox; asked again then
	// A direct call is about to take its op off the link: no frame leaves
	// meanwhile. redial is when one that could not connect tries again.
	direct int
	redial time.Time
	asked  time.Time // last exchange
	why    string
}

// Mail is this host's mailbox. Like the scheduler's journal, one that
// cannot be opened says why; everything else works without it.
func (a *App) Mail() (*mailbox.Store, error) {
	m := &a.mail
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.opened {
		m.openLocked(a)
	}
	return m.db, m.err
}

func (m *mailState) openLocked(a *App) {
	m.opened = true
	if a.Layout.Root == "" {
		m.err = errors.New("消息数据目录未设置")
		return
	}
	m.db, m.err = mailbox.Open(MailLog(a.Layout.Root), mailbox.Options{Now: a.cfg.Clock})
	m.peers, m.lanes, m.callers = map[string]*mailPeer{}, map[string]bool{}, map[string]int{}
	m.handing, m.retry, m.gates = map[string]bool{}, map[string]mailTry{}, map[string]bool{}
	if m.offline == 0 {
		m.offline = mailOffline
	}
}

// MailLog is the mail's journal in a data directory.
func MailLog(data string) string { return filepath.Join(data, "scheduler", "mail.log") }

func (a *App) startMail(ctx context.Context) {
	m := &a.mail
	ctx, stop := context.WithCancel(ctx)
	m.mu.Lock()
	m.stop, m.kick = stop, make(chan struct{}, 1)
	m.mu.Unlock()
	m.running.Go(func() {
		db, err := a.Mail()
		for err != nil {
			a.scheduleError(fmt.Errorf("agent 信箱打不开：%w", err))
			select {
			case <-ctx.Done():
				return
			case <-time.After(a.reopenWait()):
			}
			m.mu.Lock()
			m.openLocked(a)
			db, err = m.db, m.err
			m.mu.Unlock()
		}
		if backup := db.Salvaged(); backup != "" {
			a.scheduleError(errors.New("agent 信箱的记录有损坏，损坏之后的消息没有恢复，原文件保存在 " + backup))
		}
		a.restoreMail(ctx, db)
		tick := time.NewTicker(mailTick)
		defer tick.Stop()
		for {
			changed := db.Changed()
			a.pumpMail(ctx, db)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-m.kick:
			case <-changed:
				a.boardChanged()
			}
		}
	})
}

func (a *App) mailClose() {
	m := &a.mail
	m.mu.Lock()
	m.closing = true
	stop, db := m.stop, m.db
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
	if db != nil {
		db.Close() // wakes whoever waits for an outcome
	}
	// Work that does not heed the end of its context goes with the process.
	done := make(chan struct{})
	go func() { m.running.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// mailGo runs fn until the app closes; it answers false while closing.
func (a *App) mailGo(fn func()) bool {
	a.mail.mu.Lock()
	defer a.mail.mu.Unlock()
	if a.mail.closing {
		return false
	}
	a.mail.running.Go(fn)
	return true
}

func (a *App) pumpMail(ctx context.Context, db *mailbox.Store) {
	a.syncMailPeers(ctx, db)
	a.runMailOps(ctx, db)
	a.settleMailOps(ctx, db)
	a.settleGates(db)
	a.settleWaits(db)
	a.deliverMail(ctx, db)
}

// restoreMail settles what the last run left under way. Work that can be
// repeated without doing it twice runs again. What came in met a hand that
// went with this process, or is known by its task ID. What was called
// directly met a device that did not restart: see mailRecallable. Who
// asked for anything else hears that it is unknown.
func (a *App) restoreMail(_ context.Context, db *mailbox.Store) {
	for _, o := range db.Ops(func(o mailbox.Op) bool { return o.State == mailbox.OpRunning }) {
		var err error
		switch {
		case !o.In && mailRecallable(o):
			err = db.Redirect(o.ID)
		case !o.In:
			err = db.FinishDirect(o.ID, nil, mailbox.CodeInterrupted, "Alcove 重启了，不知道那台设备有没有收到")
		case mailRepeatable(o.Method):
			err = db.Again(o.Peer, o.ID)
		default:
			err = db.Finish(o.Peer, o.ID, nil, mailbox.CodeInterrupted, "那台设备重启了，不知道这条消息有没有生效")
		}
		a.scheduleError(err)
	}
	a.restoreDispatch(db)
	a.restoreGates(db)
}

func mailRepeatable(method string) bool { return method != mesh.MethodDispatchPrompt }

// mailRecallable reports whether a direct call that may have arrived can be
// made again: a plugin's task is known there by its ID, and waiting or
// stopping twice is as once. An executor would start, or be told, twice.
func mailRecallable(o mailbox.Op) bool {
	switch o.Method {
	case mesh.MethodDispatchStart, mesh.MethodDispatchWait, mesh.MethodDispatchCancel:
		return true
	case mesh.MethodTaskInput:
		return noteOf(o).Cancel
	}
	return false
}

// ---- the link

func (a *App) syncMailPeers(ctx context.Context, db *mailbox.Store) {
	if a.Mesh == nil {
		return
	}
	statuses, err := a.Mesh.PeerStatuses()
	if err != nil {
		return
	}
	peers := map[string]mesh.PeerStatus{}
	for _, st := range statuses {
		peers[st.Peer.DeviceID] = st
	}
	now := time.Now()
	for id, load := range db.Peers() {
		st, ok := peers[id]
		if !ok {
			// The list may be empty for a moment; only the store decides.
			if _, paired, err := a.Mesh.Peers.Get(id); err == nil && !paired {
				a.scheduleError(db.Forget(id, "那台设备已经解除配对"))
			}
			continue
		}
		online := st.Connected || st.Inbound
		m := &a.mail
		m.mu.Lock()
		p := m.peers[id]
		if p == nil {
			p = &mailPeer{}
			m.peers[id] = p
		}
		if online && !p.online {
			p.next, p.wait, p.redial = time.Time{}, 0, time.Time{} // it is back
		}
		p.online = online
		due := !p.syncing && p.direct == 0 && !now.Before(p.next) && (load.Queued > 0 || online && load.Awaiting > 0 && now.Sub(p.asked) >= mailPoll || p.asked.IsZero())
		p.syncing = p.syncing || due
		m.mu.Unlock()
		if due && !a.mailGo(func() { a.syncMailPeer(ctx, db, id, st.Peer) }) {
			return
		}
	}
}

// syncMailPeer exchanges frames with a device until neither has more.
func (a *App) syncMailPeer(ctx context.Context, db *mailbox.Store, id string, peer mesh.TrustedPeer) {
	err := errors.New("这台设备是只读配对或手机，收不了消息")
	if mesh.MailPeer(peer) {
		err = a.exchangeMail(ctx, db, id)
	}
	if ctx.Err() != nil {
		return
	}
	var rpc *jsonrpc.Error
	legacy := errors.As(err, &rpc) && rpc.Code == jsonrpc.CodeMethodNotFound
	if legacy {
		err = errMailLegacy
		a.scheduleError(nilUnlessStorage(db.Refused(id)))
	}
	m := &a.mail
	m.mu.Lock()
	p := m.peers[id]
	p.syncing, p.asked = false, time.Now()
	switch {
	case err == nil:
		p.wait, p.why, p.failing, p.legacy = 0, "", time.Time{}, time.Time{}
	case legacy:
		p.failing, p.why = time.Time{}, err.Error()
		p.legacy = time.Now().Add(mailLegacy)
		p.next = p.legacy
	default:
		p.wait = min(max(2*p.wait, mailRetry), mailRetryMax)
		p.next, p.why = time.Now().Add(p.wait), err.Error()
		if p.failing.IsZero() {
			p.failing = time.Now()
		}
	}
	m.mu.Unlock()
	a.kickMail()
	a.scheduleError(nilUnlessStorage(err))
}

var errMailLegacy = errors.New("那台设备的 Alcove 版本还没有信箱，更新后自动送达")

func nilUnlessStorage(err error) error {
	if errors.Is(err, mailbox.ErrStorage) {
		return err
	}
	return nil
}

func (a *App) exchangeMail(ctx context.Context, db *mailbox.Store, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	rc, err := a.Mesh.Connect(dctx, id)
	dcancel()
	if err != nil {
		return err
	}
	for {
		out, err := db.Outgoing(id)
		if err != nil {
			return err
		}
		var in mailbox.Frame
		cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
		err = rc.Call(cctx, mesh.MethodMailExchange, out, &in)
		ccancel()
		if err != nil {
			return err
		}
		if _, err = db.Receive(id, in); err != nil {
			return err
		}
		if len(out.Items) == 0 && len(in.Items) == 0 {
			return nil
		}
	}
}

func (a *App) kickMail() {
	a.mail.mu.Lock()
	defer a.mail.mu.Unlock()
	select {
	case a.mail.kick <- struct{}{}:
	default:
	}
}

// handleMail serves the mail methods for peer.
func (a *App) handleMail(peer mesh.TrustedPeer, method string, params json.RawMessage) (any, bool, error) {
	if method != mesh.MethodMailExchange && method != mesh.MethodMailDirectory {
		return nil, false, nil
	}
	if !mesh.MailPeer(peer) {
		return nil, true, &jsonrpc.Error{Code: -32041, Message: "信箱只对完全信任的配对设备开放"}
	}
	if method == mesh.MethodMailDirectory {
		return a.MailContacts(""), true, nil
	}
	var f mailbox.Frame
	if err := json.Unmarshal(params, &f); err != nil || f.Epoch <= 0 {
		return nil, true, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "消息帧无效"}
	}
	db, err := a.Mail()
	if err != nil {
		return nil, true, err
	}
	if _, err := db.Receive(peer.DeviceID, f); err != nil {
		return nil, true, err
	}
	out, err := db.Outgoing(peer.DeviceID)
	return out, true, err
}

// ---- work a peer asks for

// runMailOps starts what came in: in order within a lane, lanes side by
// side. Each is noted before it starts, so it never starts twice.
func (a *App) runMailOps(ctx context.Context, db *mailbox.Store) {
	for _, o := range db.Ops(func(o mailbox.Op) bool { return o.In && o.State == mailbox.OpQueued }) {
		lane := o.Peer + "\x00" + cmpOr(o.Lane, o.ID)
		a.mail.mu.Lock()
		taken := a.mail.lanes[lane]
		a.mail.lanes[lane] = true
		a.mail.mu.Unlock()
		if taken {
			continue
		}
		if err := db.Begin(o.Peer, o.ID); err != nil {
			a.freeLane(lane)
			a.scheduleError(nilUnlessStorage(err))
			continue
		}
		if !a.mailGo(func() {
			a.runMailOp(ctx, db, o)
			a.freeLane(lane)
			a.kickMail()
		}) {
			return
		}
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *App) freeLane(lane string) {
	a.mail.mu.Lock()
	delete(a.mail.lanes, lane)
	a.mail.mu.Unlock()
}

func (a *App) runMailOp(ctx context.Context, db *mailbox.Store, o mailbox.Op) {
	res, err := a.mailOpResult(ctx, o)
	if ctx.Err() != nil {
		return // this Alcove closes: the next start decides (restoreMail)
	}
	var raw json.RawMessage
	code, why := 0, ""
	if err == nil {
		raw, err = json.Marshal(res)
	}
	if err != nil {
		raw, code, why = nil, jsonrpc.CodeInternal, err.Error()
		var rpc *jsonrpc.Error
		if errors.As(err, &rpc) {
			code, why = rpc.Code, rpc.Message
		}
	}
	for {
		err = db.Finish(o.Peer, o.ID, raw, code, why)
		if !errors.Is(err, mailbox.ErrStorage) {
			a.scheduleError(err)
			return
		}
		// The outcome is known only here: keep it until the disk takes it.
		a.scheduleError(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(mailRetry):
		}
	}
}

func (a *App) mailOpResult(ctx context.Context, o mailbox.Op) (any, error) {
	if !mesh.IsMailOp(o.Method) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "不能排队执行 " + o.Method}
	}
	// The peer as it is trusted now, not when it asked.
	peer, ok, err := a.Mesh.Peers.Get(o.Peer)
	if err != nil {
		return nil, err
	}
	if !ok || !mesh.MailPeer(*peer) || !a.Mesh.AllowControl() {
		return nil, &jsonrpc.Error{Code: -32041, Message: "这台设备不再接受你的派工"}
	}
	return a.HandleRemoteRequest(ctx, *peer, o.Method, o.Params)
}

// MailLink is the state of the link to one device.
type MailLink struct {
	Device, Name string
	Queued       int // not confirmed by it yet
	Awaiting     int // work without an outcome, long-running turns left out
	Online       bool
	Why          string // why nothing moves, "" when it does
}

// MailLinks are the devices something waits for, by name.
func (a *App) MailLinks() []MailLink {
	db := a.openMail()
	if db == nil {
		return nil
	}
	var out []MailLink
	awaiting, peers := a.pendingOps(db), db.Peers()
	for _, id := range slices.Sorted(maps.Keys(peers)) {
		l := MailLink{Device: id, Name: DeviceTitle(a.deviceName(id)), Queued: peers[id].Queued, Awaiting: awaiting[id]}
		a.mail.mu.Lock()
		if p := a.mail.peers[id]; p != nil {
			l.Online, l.Why = p.online, p.why
			if time.Now().Before(p.legacy) && p.failing.IsZero() {
				// Its work goes by direct calls; only mail waits.
				l.Queued, l.Awaiting = l.Queued-peers[id].Ops, 0
			}
		}
		a.mail.mu.Unlock()
		if l.Queued+l.Awaiting > 0 {
			out = append(out, l)
		}
	}
	slices.SortStableFunc(out, func(x, y MailLink) int { return cmpString(x.Name, y.Name) })
	return out
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// pendingOps counts the work devices still owe an answer for. Waiting for
// a turn to end is no work of its own.
func (a *App) pendingOps(db *mailbox.Store) map[string]int {
	out := map[string]int{}
	for _, o := range db.Ops(func(o mailbox.Op) bool {
		return !o.In && o.State != mailbox.OpDone && o.Method != mesh.MethodDispatchWait
	}) {
		out[o.Peer]++
	}
	return out
}

// peerWhy is why a device does not answer, in brackets, "" when unknown.
func (a *App) peerWhy(device string) string {
	a.mail.mu.Lock()
	defer a.mail.mu.Unlock()
	if p := a.mail.peers[device]; p != nil && p.why != "" {
		return "（" + p.why + "）"
	}
	return ""
}

// RetryMail tries a device again now.
func (a *App) RetryMail(device string) {
	a.mail.mu.Lock()
	if p := a.mail.peers[device]; p != nil {
		p.next, p.wait, p.asked, p.failing, p.redial = time.Time{}, 0, time.Time{}, time.Time{}, time.Time{}
	}
	a.mail.mu.Unlock()
	a.kickMail()
}

// ---- load, for placement

// workFact is how busy this device's scheduler is, and what other devices
// queued here.
func (a *App) workFact() *mesh.WorkFact {
	q, err := a.Scheduler()
	if err != nil {
		return nil
	}
	w := &mesh.WorkFact{}
	w.Running, w.Queued = q.Load(a.Identity.ID)
	l := q.Limits()
	if w.Limit = l.Device; l.Global > 0 && (w.Limit == 0 || l.Global < w.Limit) {
		w.Limit = l.Global
	}
	if db, err := a.Mail(); err == nil {
		w.Queued += len(db.Ops(func(o mailbox.Op) bool { return o.In && o.State == mailbox.OpQueued }))
	}
	return w
}

// maxBusy keeps the load below what speaks for a device strongly: where
// the workspace is, what the owner chose.
const maxBusy = 4

// deviceBusy is what a device's load takes from its rank, and how it is
// said. Work already queued for it here counts too.
func (a *App) deviceBusy(dv deviceView) (int, string) {
	queued, running, limit := 0, 0, 0
	if w := dv.facts.Work; w != nil {
		queued, running, limit = w.Queued, w.Running, w.Limit
	}
	if db, err := a.Mail(); err == nil && !dv.self {
		queued += a.pendingOps(db)[dv.id]
	}
	full := limit > 0 && running >= limit
	busy := queued
	if full {
		busy++
	}
	why := ""
	switch {
	case queued > 0:
		why = fmt.Sprintf("在跑 %d 个，前面还排着 %d 个", running, queued)
	case full:
		why = fmt.Sprintf("在跑 %d 个，已经满了", running)
	}
	return min(busy, maxBusy), why
}

// workOf orders devices that rank the same: the less busy first.
func workOf(f *mesh.Placement) int {
	if f == nil || f.Work == nil {
		return 0
	}
	return f.Work.Running + f.Work.Queued
}

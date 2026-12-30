package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Bots are contacts and the board gives them work (ADR 0012, B1–B2). A bot's
// brain lives on its home device; this file keeps the host's side: the
// registry, each conversation as this device shows it, the cards kept here,
// what the other devices last said of their bots and cards, and what waits
// for a home device that is offline.

// BoardPlugin is the panel source of workspace cards (task panel rows).
const BoardPlugin = "alcove/board"

// DefaultBotRetry is how often the host retries what waits: a home device
// offline, a brain not running.
const DefaultBotRetry = 15 * time.Second

type botsState struct {
	manager   botManager
	auto      automationState
	lifecycle sync.Map // bot ID -> *sync.RWMutex, see botLifecycle
	mu        sync.Mutex
	// peers is what each other device last reported (snapshot).
	peers map[string]*peerBots
	// online is whether a home device answered last time.
	online map[string]bool
	// outbox waits for homes that were offline.
	outbox []botOut
	// fired is when each schedule trigger last made a card.
	fired map[string]time.Time
	kick  chan struct{}
	// pumping serializes the pump.
	pumping sync.Mutex
	// policy is what the organisation's policy said of bots last time
	// (botshare.go), so a change is pushed to the brain.
	policy string
	// delivering guards message ids currently being handed to a local brain
	// so SendToBot and the background pump do not deliver the same message twice.
	delivering map[string]bool
	// roomProj serializes making a group's project folder so concurrent
	// cards of one group never make a second one.
	roomProj sync.Mutex
	// roomCost serializes budget checks and their one pause alert.
	roomCost sync.Mutex
	// adoptMu serializes cards.adopt so concurrent calls make one card per key.
	adoptMu sync.Mutex
	// telling counts the card actions whose word is still on its way to
	// the bot: each writes the card once it arrived, so Close waits.
	telling sync.WaitGroup
	// handoffs serializes handing a card on in a group (handoff.go): the
	// cycle and duplicate checks read the whole board, the card is written
	// right after.
	handoffs sync.Mutex
}

type peerBots struct {
	DeviceName string            `json:"deviceName"`
	Bots       []mesh.BotSummary `json:"bots"`
	Cards      []board.Card      `json:"cards"`
	// OrgID is the organisation the device said it is a member of, when it
	// is this one's too (snapshot): then its organisation's bots and cards
	// came along.
	OrgID string `json:"orgId,omitempty"`
	// OrgClaim is the member claim the device answered with (orgclaim.go):
	// its organisation's bots and cards show here only while it checks out.
	OrgClaim string    `json:"orgClaim,omitempty"`
	Seen     time.Time `json:"seen"`
	Dirty    bool      `json:"-"`
}

// botOut is one call waiting for its home device.
type botOut struct {
	Home   string                  `json:"home"`
	Bot    string                  `json:"bot,omitempty"`
	Send   *mesh.BotSendRequest    `json:"send,omitempty"`
	Create *mesh.CardCreateRequest `json:"create,omitempty"`
	Update *mesh.CardUpdateRequest `json:"update,omitempty"`
	At     time.Time               `json:"at"`
}

func (a *App) contactsDir() string { return filepath.Join(a.Layout.Root, "contacts") }

func (a *App) botRetry() time.Duration {
	if a.cfg.BotRetry > 0 {
		return a.cfg.BotRetry
	}
	return DefaultBotRetry
}

func (a *App) now() time.Time {
	if a.cfg.Clock != nil {
		return a.cfg.Clock().UTC()
	}
	return time.Now().UTC()
}

func (a *App) initBots() {
	a.Bots = &bots.Store{Dir: filepath.Join(a.Layout.Root, "bots"), Device: a.Identity.ID}
	a.Board = &board.Store{Path: filepath.Join(a.Layout.Root, "board", "cards.json")}
	a.Chats = &bots.Chats{Dir: a.contactsDir()}
	a.Workshop = &bots.Workshop{Store: a.Bots}
	a.imports = &bots.Workshop{Store: a.Bots, Area: ".imports"}
	org := filepath.Join(a.Layout.Root, OrgBotDir)
	a.OrgBots = &bots.Store{Dir: filepath.Join(org, "bots"), Device: a.Identity.ID}
	a.OrgBoard = &board.Store{Path: filepath.Join(org, "board", "cards.json")}
	a.OrgChats = &bots.Chats{Dir: filepath.Join(org, "contacts")}
	a.orgIncoming = &bots.Workshop{Store: a.OrgBots, Area: ".incoming"}
	a.maker.trials = map[string]*trialRun{}
	a.sweepTrials()
	st := &a.bots
	st.peers = map[string]*peerBots{}
	st.online = map[string]bool{}
	st.fired = map[string]time.Time{}
	st.kick = make(chan struct{}, 1)
	_ = fsutil.ReadJSON(filepath.Join(a.contactsDir(), "peers.json"), &st.peers)
	_ = fsutil.ReadJSON(filepath.Join(a.contactsDir(), "outbox.json"), &st.outbox)
	a.loadOrgBotsState()
	_ = fsutil.ReadJSON(filepath.Join(a.Layout.Root, "board", "schedule.json"), &st.fired)
	if st.peers == nil {
		st.peers = map[string]*peerBots{}
	}
	if st.fired == nil {
		st.fired = map[string]time.Time{}
	}
	if err := a.Bots.Seed(); err != nil {
		a.pluginLog("host", "warn", "adding the first-party bots: "+err.Error())
	}
	a.Mesh.HostNotification = a.meshBotNotification
	a.Mesh.HostPeerConnected = func(id string, connected bool) {
		a.bots.mu.Lock()
		a.bots.online[id] = connected
		if p := a.bots.peers[id]; p != nil && connected {
			p.Dirty = true
		}
		a.bots.mu.Unlock()
		// Connected: what waits goes out; gone: the cards whose hands were
		// there are checked now (hands.go).
		a.kickBots()
		a.botsChanged()
	}
}

// org reports whether a waiting call is about an organisation's bot.
func (o botOut) org() bool {
	return isOrgBot(o.Bot) || (o.Send != nil && isOrgBot(o.Send.BotID)) || (o.Create != nil && isOrgBot(o.Create.Assignee))
}

// splitPeer is what a peer said of its bots and cards, the owner's apart
// from the organisation's.
func splitPeer(p peerBots) (own, org peerBots) {
	own, org = p, peerBots{OrgID: p.OrgID, OrgClaim: p.OrgClaim, Seen: p.Seen}
	own.Bots, own.Cards, own.OrgID, own.OrgClaim = nil, nil, "", ""
	for _, b := range p.Bots {
		if isOrgBot(b.ID) {
			org.Bots = append(org.Bots, b)
		} else {
			own.Bots = append(own.Bots, b)
		}
	}
	for _, c := range p.Cards {
		if isOrgBot(c.Assignee) {
			org.Cards = append(org.Cards, c)
		} else {
			own.Cards = append(own.Cards, c)
		}
	}
	return own, org
}

func (a *App) orgContactsDir() string { return filepath.Join(a.Layout.Root, OrgBotDir, "contacts") }

// saveBotsLocked keeps the peers' bots and cards and the waiting calls:
// the organisation's under bot-org/contacts/, apart from the owner's.
func (a *App) saveBotsLocked() {
	st := &a.bots
	own, org := map[string]*peerBots{}, map[string]*peerBots{}
	for id, p := range st.peers {
		o, g := splitPeer(*p)
		own[id] = &o
		if len(g.Bots)+len(g.Cards) > 0 || g.OrgID != "" {
			org[id] = &g
		}
	}
	var ownOut, orgOut []botOut
	for _, o := range st.outbox {
		if o.org() {
			orgOut = append(orgOut, o)
		} else {
			ownOut = append(ownOut, o)
		}
	}
	save := func(path string, v any, what string) {
		if err := fsutil.WriteJSON(path, v, 0o600); err != nil {
			a.pluginLog("host", "warn", what+": "+err.Error())
		}
	}
	save(filepath.Join(a.contactsDir(), "peers.json"), own, "saving contacts")
	save(filepath.Join(a.contactsDir(), "outbox.json"), ownOut, "saving the bots' outbox")
	orgPeers, orgBox := filepath.Join(a.orgContactsDir(), "peers.json"), filepath.Join(a.orgContactsDir(), "outbox.json")
	if len(org) == 0 {
		_ = os.Remove(orgPeers)
	} else {
		save(orgPeers, org, "saving the organisation's contacts")
	}
	if len(orgOut) == 0 {
		_ = os.Remove(orgBox)
	} else {
		save(orgBox, orgOut, "saving the organisation's outbox")
	}
}

// loadOrgBotsState joins what bot-org/contacts/ keeps to the owner's.
func (a *App) loadOrgBotsState() {
	st := &a.bots
	org := map[string]*peerBots{}
	_ = fsutil.ReadJSON(filepath.Join(a.orgContactsDir(), "peers.json"), &org)
	for id, g := range org {
		p := st.peers[id]
		if p == nil {
			p = &peerBots{Seen: g.Seen}
			st.peers[id] = p
		}
		p.OrgID, p.OrgClaim = g.OrgID, g.OrgClaim
		p.Bots = append(p.Bots, g.Bots...)
		p.Cards = append(p.Cards, g.Cards...)
	}
	var orgOut []botOut
	_ = fsutil.ReadJSON(filepath.Join(a.orgContactsDir(), "outbox.json"), &orgOut)
	if len(orgOut) > 0 {
		st.outbox = append(st.outbox, orgOut...)
		sort.SliceStable(st.outbox, func(i, j int) bool { return st.outbox[i].At.Before(st.outbox[j].At) })
	}
}

func (a *App) kickBots() {
	select {
	case a.bots.kick <- struct{}{}:
	default:
	}
}

// botsChanged tells the window (OnBots) and other devices that contacts,
// conversations or cards changed.
func (a *App) botsChanged() {
	if a.OnBots != nil {
		a.OnBots()
	}
}

func (a *App) boardChanged() {
	a.panelChanged()
	a.botsChanged()
	a.broadcastStateChanged("cards")
	go a.reportChatTasks()
}

// runBots is the pump: it delivers what waits, refreshes what other devices
// said and fires schedule triggers, every botRetry and when kicked.
func (a *App) runBots(ctx context.Context) {
	t := time.NewTicker(a.botRetry())
	defer t.Stop()
	a.pumpBots(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.bots.kick:
		}
		if ctx.Err() != nil {
			return // closing: no new round
		}
		a.pumpBots(ctx)
	}
}

func (a *App) pumpBots(ctx context.Context) {
	a.bots.pumping.Lock()
	defer a.bots.pumping.Unlock()
	a.pumpHands(ctx) // a stop waiting for a device goes first
	a.flushHandIdle(ctx)
	a.deliverHandIdleIn()
	a.syncOrgBots()
	a.fireSchedules(ctx)
	a.reconcileHandoffs(ctx) // a hand a crash or a lost notice left unsettled
	a.deliverLocal(ctx)
	a.reportChatTasks()
	a.syncPeers(ctx)
	a.flushOutbox(ctx)
}

// ---- registry and contacts

// isOrgBot reports whether id names one of the organisation's bots.
func isOrgBot(id string) bool { return strings.HasPrefix(id, orgKey) }

// orgCode is the coding bot's organisation instance: the first-party
// definition and default SOUL (not the owner's changes to 编码), its
// folder, memory and cards under bot-org/bots/code/.
func (a *App) orgCode() (bots.Bot, bool) {
	d, soul, err := bots.FirstParty("code")
	if err != nil {
		return bots.Bot{}, false
	}
	d.Source, d.Home = bots.SourceFirstParty, a.Identity.ID
	dir := filepath.Join(a.OrgBots.Dir, "code")
	if err := os.MkdirAll(filepath.Join(dir, "memory"), 0o700); err != nil {
		return bots.Bot{}, false
	}
	return bots.Resolve(d, soul, dir), true
}

// orgLocalBots are the organisation's bots here, by contact id (org:<id>),
// while an organisation's policy is applied; the coding bot's instance
// first.
func (a *App) orgLocalBots(pol botPolicy) []bots.Bot {
	if !pol.Member {
		return nil
	}
	var out []bots.Bot
	if b, ok := a.orgCode(); ok {
		b.ID = OrgCodeID
		out = append(out, b)
	}
	list, _ := a.OrgBots.List()
	for _, b := range list {
		b.ID = orgContactID(b.ID)
		out = append(out, b)
	}
	return out
}

// localBot is a bot whose home is here: the owner's, or with id org:<id>
// the organisation's.
func (a *App) localBot(id string) (bots.Bot, bool) {
	if isOrgBot(id) {
		for _, b := range a.orgLocalBots(a.botPolicy()) {
			if b.ID == id {
				return b, true
			}
		}
		return bots.Bot{}, false
	}
	b, err := a.Bots.Get(id)
	if err != nil || a.ownBotsOff(b) {
		return bots.Bot{}, false
	}
	return b, true
}

// chatsFor is where a bot's conversation is kept, and under which key: the
// organisation's under bot-org/, on its home and on the member's other
// devices alike.
func (a *App) chatsFor(id string) (*bots.Chats, string) {
	if bare, ok := strings.CutPrefix(id, orgKey); ok {
		return a.OrgChats, bare
	}
	return a.Chats, id
}

// conversation is one conversation as this device keeps it, org ones
// included.
func (a *App) conversation(home, id string) (bots.Conversation, error) {
	c, key := a.chatsFor(id)
	conv, err := c.Get(home, key)
	conv.Bot = id
	return conv, err
}

func (a *App) upsertMessage(home, id string, m bots.Message) (bool, error) {
	c, key := a.chatsFor(id)
	return c.Upsert(home, key, m)
}

func (a *App) setMessageStatus(home, id, msg, status string) error {
	c, key := a.chatsFor(id)
	return c.SetStatus(home, key, msg, status)
}

// myOrg is the organisation this device is a member of, "" for none: what
// it says of itself in requests about the organisation's bots.
func (a *App) myOrg() string {
	if pol := a.botPolicy(); pol.Member {
		return pol.OrgID
	}
	return ""
}

// disabledWhy is what a contact the organisation's policy turned off says.
const disabledWhy = "组织策略停用了自建和导入的 bot（alcove_bots.enabled: false）"

// boardFor is the store cards of assignee are kept in: the
// organisation's bots' under bot-org/.
func (a *App) boardFor(assignee string) *board.Store {
	if isOrgBot(assignee) {
		return a.OrgBoard
	}
	return a.Board
}

// cardStore is the store holding card id here, if any.
func (a *App) cardStore(id string) (*board.Store, board.Card, bool) {
	for _, s := range []*board.Store{a.Board, a.OrgBoard} {
		if c, err := s.Get(id); err == nil {
			return s, c, true
		}
	}
	return nil, board.Card{}, false
}

// allLocalCards are the cards kept here, the organisation's included.
func (a *App) allLocalCards() []board.Card {
	list, _ := a.Board.List()
	if a.botPolicy().Member {
		org, _ := a.OrgBoard.List()
		list = append(list, org...)
	}
	return list
}

func botInfo(b bots.Bot) sidecar.BotInfo {
	info := sidecar.BotInfo{ID: b.ID, Name: b.SoulName, Signature: b.Signature, Source: b.Source, Home: b.Home, Dir: b.Dir, Persona: b.Persona(), Triggers: b.Triggers}
	info.Permissions.Assign = append([]string{}, b.Assignees()...)
	info.Tools = append([]string{}, b.Tools...)
	info.Executors = b.Hands.ActiveExecutors()
	if b.Hands.Workspaces == bots.WorkspaceIsolated {
		info.Persona += "\n每次派发新任务时，宿主自动创建独立的空工作区和沙盒。直接交给内置执行者（index），不用询问目录，不复用历史文件。隔离失败时停止。"
	}
	return info
}

// BotInfos are the local bots as their brain gets them. The member's own
// bots are left out while the organisation's policy turns them off; the
// organisation's come with org set.
func (a *App) BotInfos() ([]sidecar.BotInfo, error) {
	list, err := a.Bots.List()
	if err != nil {
		return nil, err
	}
	pol := a.botPolicy()
	out := make([]sidecar.BotInfo, 0, len(list))
	for _, b := range list {
		if (b.Source == bots.SourceSelf || b.Source == bots.SourceImported) && !pol.Own {
			continue
		}
		info := botInfo(b)
		info.Persona += a.botContext(b)
		info.Coding = b.ID == "code" && b.Source == bots.SourceFirstParty
		info.OrgIssueRepos = a.orgIssueRepos(pol, b)
		info.Rooms = a.botRooms(b.ID)
		out = append(out, info)
	}
	for _, b := range a.orgLocalBots(pol) {
		info := botInfo(b)
		info.Org, info.Coding = true, b.ID == OrgCodeID
		if info.Coding {
			info.Name = OrgCodeName
		}
		out = append(out, info)
	}
	return append(out, a.trialInfos()...), nil
}

// PutBot adds or changes a bot whose home is here.
func (a *App) PutBot(d bots.Def, soul string) (bots.Bot, error) {
	defer a.useBot(d.ID)()
	b, err := a.Bots.Put(d, soul)
	if err != nil {
		return b, err
	}
	a.registryChanged()
	return b, nil
}

// RemoveBot deletes a contact; withMemory deletes its memory too.
func (a *App) RemoveBot(id string, withMemory bool) error {
	if err := a.removeBot(id, withMemory); err != nil {
		return err
	}
	// After the bot's lock is let go: whoever edits automations holds their
	// lock first and then the bot's.
	a.sweepAutomations()
	return nil
}

func (a *App) removeBot(id string, withMemory bool) error {
	unlock, err := a.lockBotForRemoval(id)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := a.Bots.Get(id)
	if err != nil {
		return err
	}
	if !a.CanRemoveBot(b.Home, b.Source) {
		return errors.New("只能删除本机自建或导入的助手")
	}
	if err := a.removeBotData(b, withMemory); err != nil {
		return err
	}
	a.registryChanged()
	return nil
}

func (a *App) registryChanged() {
	if list, err := a.BotInfos(); err == nil {
		a.Sidecars.BotsChanged(list)
	}
	a.botsChanged()
	a.broadcastStateChanged("bots")
}

// Contact is one row of the contact list.
type Contact struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	Source    string `json:"source"`
	Home      string `json:"home"`
	HomeName  string `json:"homeName"`
	Pinned    bool   `json:"pinned,omitempty"` // Index
	// Status is online, busy or offline (design 2); Busy counts cards in
	// progress, on the devices in BusyOn.
	Status string        `json:"status"`
	Busy   int           `json:"busy,omitempty"`
	BusyOn []string      `json:"busyOn,omitempty"`
	Last   *bots.Message `json:"last,omitempty"`
	Unread int           `json:"unread,omitempty"`
	Queued int           `json:"queued,omitempty"` // the owner's messages waiting for the home
	Assign []string      `json:"assign,omitempty"`
	// Rooms are the project groups the contact is in, and in each the
	// members it may hand work to (cards.create with for).
	Rooms []sidecar.RoomPeers `json:"rooms,omitempty"`
	// AvatarFile is the picture the owner uploaded for a bot whose home is
	// here, "" without one.
	AvatarFile string `json:"-"`
	// Local task-start receipts, in conversation order. Do not publish
	// personal execution identifiers in device or organisation snapshots.
	DispatchRuns []string `json:"-"`
}

// localSummaries are this device's own bots as other devices see them (the
// snapshot adds the organisation's for its member devices: orgSummaries).
func (a *App) localSummaries() []mesh.BotSummary { return a.summaries(false) }

// orgSummaries are the organisation's distributed bots here, for the
// member's other devices in the same organisation.
func (a *App) orgSummaries() []mesh.BotSummary {
	var out []mesh.BotSummary
	for _, s := range a.summaries(true) {
		if isOrgBot(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

// summaries are this device's bots as contacts see them; withOrg adds the
// organisation's distributed bots (not the coding bot's instance, which is
// no contact). The member's own bots the organisation's policy turned off
// are listed as disabled (停用): they do not run, take no message or card.
func (a *App) summaries(withOrg bool) []mesh.BotSummary {
	list, _ := a.Bots.List()
	pol := a.botPolicy()
	if withOrg {
		for _, b := range a.orgLocalBots(pol) {
			if b.ID != OrgCodeID {
				list = append(list, b)
			}
		}
	}
	cards := a.allLocalCards()
	out := make([]mesh.BotSummary, 0, len(list))
	for _, b := range list {
		s := mesh.BotSummary{ID: b.ID, Name: b.SoulName, Signature: b.Signature, Avatar: b.Avatar, Source: b.Source, Home: b.Home, HomeName: a.Identity.Device, Status: "online", Assign: b.Assignees()}
		if (b.Source == bots.SourceSelf || b.Source == bots.SourceImported) && !pol.Own {
			s.Status = "disabled"
			out = append(out, s)
			continue
		}
		on := map[string]bool{}
		for _, c := range cards {
			if isOrchestrationCard(c) {
				continue
			}
			if c.Assignee == b.ID && (c.State == board.Running || c.State == board.Planning) {
				s.Busy++
				dev := c.Device
				if dev == "" || dev == "auto" || dev == a.Identity.ID {
					dev = a.Identity.Device
				}
				on[dev] = true
			}
		}
		if s.Busy > 0 {
			s.Status = "busy"
			for d := range on {
				s.BusyOn = append(s.BusyOn, d)
			}
			sort.Strings(s.BusyOn)
		}
		out = append(out, s)
	}
	return out
}

// Contacts is the contact list: Index first, then by latest message.
func (a *App) Contacts() []Contact {
	var out []Contact
	soul, _ := a.Personal.Soul()
	idx := Contact{ID: bots.IndexID, Name: soul.Name, Signature: "你的助手", Source: bots.SourceFirstParty, Home: a.Identity.ID, HomeName: a.Identity.Device, Pinned: true, Status: "online"}
	cards, _ := a.Board.List()
	for _, c := range cards {
		if isOrchestrationCard(c) {
			continue
		}
		if c.Assignee == bots.IndexID && (c.State == board.Running || c.State == board.Planning) {
			idx.Busy++
		}
	}
	if idx.Busy > 0 {
		idx.Status = "busy"
	}
	add := func(s mesh.BotSummary, status string) Contact {
		c := Contact{ID: s.ID, Name: s.Name, Signature: s.Signature, Avatar: s.Avatar, Source: s.Source, Home: s.Home, HomeName: s.HomeName, Status: status, Busy: s.Busy, BusyOn: s.BusyOn, Assign: s.Assign, Rooms: a.botRooms(s.ID)}
		if s.Home == a.Identity.ID && !isOrgBot(s.ID) {
			if p := a.avatarFile(s.ID); fileExists(p) {
				c.AvatarFile = p
			}
		}
		if conv, err := a.conversation(s.Home, s.ID); err == nil {
			c.Last, c.Unread = conv.Last(), conv.Unread()
			for _, m := range conv.Messages {
				if s.Home == a.Identity.ID && !isOrgBot(s.ID) && s.Source != bots.SourceLocalAgent && m.From == "bot" && len(m.Card) == 0 {
					if run, ok := strings.CutPrefix(m.ID, "task-started-"); ok && run != "" {
						c.DispatchRuns = append(c.DispatchRuns, run)
					}
				}
				if m.From == "me" && m.Status == "queued" {
					c.Queued++
				}
			}
		}
		return c
	}
	var rest []Contact
	for _, s := range a.summaries(true) {
		rest = append(rest, add(s, s.Status))
	}
	a.bots.mu.Lock()
	peers := map[string]peerBots{}
	online := map[string]bool{}
	for id, p := range a.bots.peers {
		peers[id] = *p
		online[id] = a.bots.online[id]
	}
	a.bots.mu.Unlock()
	for id, p := range peers {
		for _, s := range p.Bots {
			if isOrgBot(s.ID) && !a.orgCaller(id, p.OrgClaim) {
				continue // the organisation's bots show on its member devices only
			}
			s.Home, s.HomeName = id, p.DeviceName
			status := s.Status
			if !online[id] {
				status, s.Busy, s.BusyOn = "offline", 0, nil
			}
			rest = append(rest, add(s, status))
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		ti, tj := time.Time{}, time.Time{}
		if rest[i].Last != nil {
			ti = rest[i].Last.TS
		}
		if rest[j].Last != nil {
			tj = rest[j].Last.TS
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return rest[i].Name < rest[j].Name
	})
	out = append(out, idx)
	return append(out, rest...)
}

// findContact resolves a bot id to its home: here first, then the other
// devices (home narrows it when two devices have bots of one id).
func (a *App) findContact(id, home string) (mesh.BotSummary, bool) {
	if id == bots.IndexID {
		return mesh.BotSummary{ID: id, Home: a.Identity.ID}, true
	}
	if home == "" || home == a.Identity.ID {
		for _, s := range a.summaries(true) {
			if s.ID == id {
				return s, true
			}
		}
	}
	a.bots.mu.Lock()
	defer a.bots.mu.Unlock()
	ids := make([]string, 0, len(a.bots.peers))
	for d := range a.bots.peers {
		ids = append(ids, d)
	}
	sort.Strings(ids)
	for _, d := range ids {
		if home != "" && d != home {
			continue
		}
		if isOrgBot(id) && !a.orgCaller(d, a.bots.peers[d].OrgClaim) {
			continue
		}
		for _, s := range a.bots.peers[d].Bots {
			if s.ID == id {
				s.Home, s.HomeName = d, a.bots.peers[d].DeviceName
				return s, true
			}
		}
	}
	return mesh.BotSummary{}, false
}

// ---- conversations

// BotConversation is one conversation as this device keeps it.
func (a *App) BotConversation(home, bot string) (bots.Conversation, error) {
	if home == "" {
		home = a.Identity.ID
	}
	return a.conversation(home, bot)
}

// MarkBotRead marks a conversation read.
func (a *App) MarkBotRead(home, bot string) error {
	if home == "" {
		home = a.Identity.ID
	}
	c, key := a.chatsFor(bot)
	err := c.MarkRead(home, key)
	a.botsChanged()
	return err
}

// SendToBot is the owner's message to a bot (home "" finds it). A bot
// whose home is offline gets it when the home is back: the message stays
// queued here (排队). It returns the message id.
func (a *App) SendToBot(ctx context.Context, home, bot, text string) (string, error) {
	defer a.useBot(bot)()
	if strings.TrimSpace(text) == "" {
		return "", errors.New("消息是空的")
	}
	if bot == bots.IndexID {
		return "", errors.New("和 Index 的对话走她自己的对话视图")
	}
	s, ok := a.findContact(bot, home)
	if !ok {
		return "", fmt.Errorf("联系人里没有 %q", bot)
	}
	if s.Status == "disabled" {
		return "", errors.New(disabledWhy)
	}
	id := "m-" + shortRandHex(8)
	now := a.now()
	if _, err := a.upsertMessage(s.Home, bot, bots.Message{ID: id, From: "me", Kind: "message", Text: text, TS: now, Status: "queued"}); err != nil {
		return "", err
	}
	if s.Home == a.Identity.ID {
		a.broadcastBotMessage(bot, bots.Message{ID: id, From: "me", Kind: "message", Text: text, TS: now})
		a.deliverInput(ctx, bot, id, text, now)
	} else {
		req := &mesh.BotSendRequest{BotID: bot, ID: id, Text: text, TS: now, OrgID: a.orgFor(bot)}
		a.bots.mu.Lock()
		a.bots.outbox = append(a.bots.outbox, botOut{Home: s.Home, Bot: bot, Send: req, At: now})
		a.saveBotsLocked()
		a.bots.mu.Unlock()
		a.flushHome(ctx, s.Home)
	}
	a.botsChanged()
	return id, nil
}

// botAttachments copies the files text lists (a line each, "- <path>")
// from Alcove's attachments folder into the bot's own folder and lists those
// instead: its brain is sealed off from the rest of Alcove's data
// (sealBrain), where the owner's uploads for everyone else lie too.
func (a *App) botAttachments(bot, text string) string {
	b, ok := a.localBot(bot)
	if !ok || b.Dir == "" || !strings.Contains(text, "\n- ") {
		return text
	}
	inbox := filepath.Join(a.Layout.Root, "attachments")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok || !filepath.IsAbs(p) || !within(p, inbox) || p == inbox {
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		rel, _ := filepath.Rel(inbox, p)
		dst := filepath.Join(b.Dir, "attachments", rel)
		if _, err := os.Stat(dst); err != nil {
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				continue
			}
			if err := copyFile(p, dst); err != nil {
				_ = os.Remove(dst)
				continue
			}
		}
		lines[i] = strings.Replace(line, p, dst, 1)
	}
	return strings.Join(lines, "\n")
}

// deliverInput hands a message to the local brain; on failure it stays
// queued for the pump.
func (a *App) deliverInput(ctx context.Context, bot, id, text string, ts time.Time) {
	key := bot + "/" + id
	a.bots.mu.Lock()
	if a.bots.delivering == nil {
		a.bots.delivering = map[string]bool{}
	}
	if a.bots.delivering[key] {
		a.bots.mu.Unlock()
		return
	}
	a.bots.delivering[key] = true
	a.bots.mu.Unlock()
	defer func() {
		a.bots.mu.Lock()
		delete(a.bots.delivering, key)
		a.bots.mu.Unlock()
	}()

	// A brain still on the model picked before restarts on the new one.
	a.refreshBotRuntime(bot)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.Sidecars.BotInput(cctx, bot, id, a.botAttachments(bot, text), ts); err != nil {
		return
	}
	_ = a.setMessageStatus(a.Identity.ID, bot, id, "sent")
}

// BotCardAction is the owner's click on a card in a bot's conversation
// (the coding bot's 开工 / 退回): it goes to the brain that posted it, on the
// bot's home; from another device through remote.bot.action, like the
// questions and approvals the devices mirror (design 3).
func (a *App) BotCardAction(ctx context.Context, home, bot, msgID, action string) error {
	if home == "" {
		home = a.Identity.ID
	}
	if home != a.Identity.ID {
		if a.Mesh == nil {
			return errors.New("没有多设备连接")
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		rc, err := a.Mesh.Connect(cctx, home)
		if err != nil {
			a.setOnline(home, false)
			return fmt.Errorf("「%s」所在的设备离线，这张卡片等它上线后再点：%w", bot, err)
		}
		return rc.Call(cctx, mesh.MethodBotAction, mesh.BotActionRequest{BotID: bot, MessageID: msgID, Action: action, OrgID: a.orgFor(bot), OrgClaim: a.claimFor(bot)}, nil)
	}
	return a.botCardActionHere(ctx, bot, msgID, action)
}

// remoteBotAction is remote.bot.action on the bot's home: the organisation's
// bots only for the member's devices in the same organisation.
func (a *App) remoteBotAction(ctx context.Context, peer string, req mesh.BotActionRequest) (any, error) {
	if isOrgBot(req.BotID) && !a.orgCaller(peer, req.OrgClaim) {
		return nil, errCard("组织的 bot 只在同一个组织的设备之间操作")
	}
	if _, ok := a.localBot(req.BotID); !ok {
		return nil, errCard("bot %q 不在这台设备上", req.BotID)
	}
	return map[string]bool{"ok": true}, a.botCardActionHere(ctx, req.BotID, req.MessageID, req.Action)
}

func (a *App) botCardActionHere(ctx context.Context, bot, msgID, action string) error {
	conv, err := a.conversation(a.Identity.ID, bot)
	if err != nil {
		return err
	}
	for _, m := range conv.Messages {
		if m.ID != msgID || m.From != "bot" || len(m.Card) == 0 {
			continue
		}
		var card struct {
			Actions []struct {
				ID string `json:"id"`
			} `json:"actions"`
		}
		_ = json.Unmarshal(m.Card, &card)
		for _, act := range card.Actions {
			if act.ID == action {
				return a.Sidecars.BotCardAction(ctx, msgID, action, json.RawMessage(`{}`))
			}
		}
		return fmt.Errorf("卡片 %s 没有「%s」这个按钮", msgID, action)
	}
	return fmt.Errorf("「%s」的对话里没有卡片 %s", bot, msgID)
}

// botPost is the brain's bots.post: a line of the bot's conversation,
// shown here and pushed to every connected device.
func (a *App) botPost(bot string, item json.RawMessage) error {
	defer a.useBot(bot)()
	if a.trialPost(bot, item) {
		return nil // a trial bot speaks only to its trial (botmaker.go)
	}
	b, ok := a.localBot(bot)
	if !ok {
		return fmt.Errorf("bot %q is not at home here", bot)
	}
	var it struct {
		ID   string          `json:"id"`
		Kind string          `json:"kind"`
		Text string          `json:"text"`
		TS   string          `json:"ts"`
		Card json.RawMessage `json:"card"`
		// Issue is the organisation's Issue the line is about, if any.
		Issue *sidecar.IssueRef `json:"issue"`
	}
	if err := json.Unmarshal(item, &it); err != nil {
		return invalidParams("bots.post item: %v", err)
	}
	ts, _ := time.Parse(time.RFC3339Nano, it.TS)
	if ts.IsZero() {
		ts = a.now()
	}
	m := bots.Message{ID: it.ID, From: "bot", Kind: it.Kind, Text: it.Text, Card: it.Card, TS: ts.UTC()}
	fresh, err := a.upsertMessage(a.Identity.ID, bot, m)
	if err != nil {
		return err
	}
	if fresh && !isOrgBot(bot) {
		// Named after the bot, as its row in the sidebar is.
		name := b.SoulName
		if name == "" {
			name = b.ID
		}
		a.alertBotPost(bot, name, it.ID, it.Issue)
	}
	// The reply being written is this message now.
	a.dropBotDraft(bot)
	a.broadcastBotMessage(bot, m)
	a.botsChanged()
	return nil
}

func (a *App) broadcastBotMessage(bot string, m bots.Message) {
	if a.Mesh == nil {
		return
	}
	ev := mesh.EventPush{BotID: bot, Home: a.Identity.ID, BotMessage: &m}
	if !isOrgBot(bot) {
		a.Mesh.BroadcastNotification(mesh.NotifyEvent, ev)
		return
	}
	// The organisation's bots: only to the devices that last showed a
	// member claim of this organisation and member that still holds
	// (memberPeer); any other device, same account or not, never gets the
	// line. It carries this device's claim, and the receiver keeps it only
	// when that checks out (meshBotNotification).
	ev.OrgID, ev.OrgClaim = a.myOrg(), a.myClaim()
	if ev.OrgClaim == "" {
		return
	}
	a.Mesh.BroadcastNotificationTo(mesh.NotifyEvent, ev, a.memberPeer)
}

// meshBotNotification takes what a home device pushes: a bot's line, or a
// change of its bots and cards.
func (a *App) meshBotNotification(n mesh.RemoteNotification) {
	switch n.Method {
	case mesh.NotifyEvent:
		var ev mesh.EventPush
		if json.Unmarshal(n.Params, &ev) != nil || ev.BotMessage == nil || ev.BotID == "" {
			return
		}
		// A device speaks only for its own bots.
		if ev.Home != n.DeviceID {
			return
		}
		if isOrgBot(ev.BotID) && !a.orgCaller(n.DeviceID, ev.OrgClaim) {
			return // not from the member's own device in this organisation
		}
		if ev.BotID == bots.IndexID {
			return // Index's own conversation is read from its home, never kept here
		}
		m := *ev.BotMessage
		if m.From == "me" {
			m.Status = "sent"
		}
		if _, err := a.upsertMessage(n.DeviceID, ev.BotID, m); err == nil {
			a.botsChanged()
		}
	case mesh.NotifyStateChanged:
		var sc mesh.StateChangedPush
		if json.Unmarshal(n.Params, &sc) == nil && (sc.Reason == "bots" || sc.Reason == "cards") {
			a.bots.mu.Lock()
			if p := a.bots.peers[n.DeviceID]; p != nil {
				p.Dirty = true
			} else {
				a.bots.peers[n.DeviceID] = &peerBots{Dirty: true}
			}
			a.bots.mu.Unlock()
			a.kickBots()
		}
	}
}

// ---- other devices

// syncPeers refreshes what the full-control desktop peers say of their
// bots and cards: a peer that does not answer is offline.
func (a *App) syncPeers(ctx context.Context) {
	if a.Mesh == nil {
		return
	}
	peers, err := a.Mesh.PeerStatuses()
	if err != nil {
		return
	}
	for _, ps := range peers {
		p := ps.Peer
		if p.ControllerOnly || p.DeviceID == a.Identity.ID {
			continue
		}
		a.bots.mu.Lock()
		known := a.bots.peers[p.DeviceID]
		stale := known == nil || known.Dirty || a.now().Sub(known.Seen) > 5*a.botRetry()
		a.bots.mu.Unlock()
		if ps.Connected && !stale {
			a.setOnline(p.DeviceID, true)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		rc, err := a.Mesh.Connect(cctx, p.DeviceID)
		if err != nil {
			cancel()
			a.setOnline(p.DeviceID, false)
			continue
		}
		var snap mesh.Snapshot
		err = rc.Call(cctx, mesh.MethodSnapshot, a.snapshotRequest(p), &snap)
		cancel()
		if err != nil {
			a.setOnline(p.DeviceID, false)
			continue
		}
		a.bots.mu.Lock()
		a.bots.peers[p.DeviceID] = &peerBots{DeviceName: snap.Device.DeviceName, Bots: snap.Bots, Cards: snap.Cards, OrgID: snap.OrgID, OrgClaim: snap.OrgClaim, Seen: a.now()}
		a.bots.online[p.DeviceID] = true
		a.saveBotsLocked()
		a.bots.mu.Unlock()
		a.botsChanged()
	}
}

// snapshotRequest is what this device asks a peer's snapshot with: its
// member claim, so a device of the same member and organisation adds the
// organisation's bots and cards. Only a peer that could be one gets it: a
// device only paired, or a phone, never learns the organisation.
func (a *App) snapshotRequest(p mesh.TrustedPeer) any {
	if !orgDevice(p) {
		return nil
	}
	if claim := a.myClaim(); claim != "" {
		return mesh.SnapshotRequest{OrgID: a.myOrg(), OrgClaim: claim}
	}
	return nil
}

// withOrg adds the organisation's bots and cards to a snapshot for the
// authenticated requester peer when its member claim says it is a device
// of this member in this organisation (orgCaller); any other device gets
// none, whatever it says. The answer carries this device's claim, which the
// requester checks in turn.
func (a *App) withOrg(snap *mesh.Snapshot, peer mesh.TrustedPeer, req mesh.SnapshotRequest) {
	if !a.orgCaller(peer.DeviceID, req.OrgClaim) {
		return
	}
	pol := a.botPolicy()
	mine := a.myClaim()
	if mine == "" {
		return // the requester would not take them without it
	}
	snap.OrgID, snap.OrgClaim = pol.OrgID, mine
	snap.Bots = append(snap.Bots, a.orgSummaries()...)
	snap.Cards = append(snap.Cards, a.orgHomeCards()...)
}

func (a *App) setOnline(id string, on bool) {
	a.bots.mu.Lock()
	was := a.bots.online[id]
	a.bots.online[id] = on
	a.bots.mu.Unlock()
	if was != on {
		a.botsChanged()
	}
}

// flushOutbox sends what waits, home by home, in order.
func (a *App) flushOutbox(ctx context.Context) {
	a.bots.mu.Lock()
	homes := map[string]bool{}
	for _, o := range a.bots.outbox {
		homes[o.Home] = true
	}
	a.bots.mu.Unlock()
	for h := range homes {
		a.flushHome(ctx, h)
	}
}

// flushHome sends home's waiting calls in order and stops at the first
// failure. A call the home refuses (not a transport error) is dropped and
// written into the conversation or onto the card.
func (a *App) flushHome(ctx context.Context, home string) {
	if a.Mesh == nil {
		return
	}
	a.bots.mu.Lock()
	var mine []botOut
	for _, o := range a.bots.outbox {
		if o.Home == home {
			mine = append(mine, o)
		}
	}
	a.bots.mu.Unlock()
	if len(mine) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rc, err := a.Mesh.Connect(cctx, home)
	if err != nil {
		a.setOnline(home, false)
		return
	}
	a.setOnline(home, true)
	for _, o := range mine {
		var callErr error
		switch {
		// The member claim goes on as the call goes out: one kept since
		// may have expired.
		case o.Send != nil:
			r := *o.Send
			r.OrgClaim = a.claimFor(r.BotID)
			callErr = rc.Call(cctx, mesh.MethodBotSend, r, nil)
		case o.Create != nil:
			r := *o.Create
			r.OrgClaim = a.claimFor(r.Assignee)
			callErr = rc.Call(cctx, mesh.MethodCardCreate, r, nil)
		case o.Update != nil:
			r := *o.Update
			r.OrgClaim = a.claimFor(o.Bot)
			callErr = rc.Call(cctx, mesh.MethodCardUpdate, r, nil)
		}
		var rpcErr *jsonrpc.Error
		if callErr != nil && !errors.As(callErr, &rpcErr) {
			a.setOnline(home, false)
			return // transport: keep it and the rest
		}
		a.bots.mu.Lock()
		for i, x := range a.bots.outbox {
			if x.Home == o.Home && x.At.Equal(o.At) && x.Send == o.Send && x.Create == o.Create && x.Update == o.Update {
				a.bots.outbox = slices.Delete(a.bots.outbox, i, i+1)
				break
			}
		}
		a.saveBotsLocked()
		a.bots.mu.Unlock()
		switch {
		case o.Send != nil && callErr == nil:
			_ = a.setMessageStatus(home, o.Send.BotID, o.Send.ID, "sent")
		case o.Send != nil:
			_ = a.setMessageStatus(home, o.Send.BotID, o.Send.ID, "refused: "+callErr.Error())
		case o.Create != nil && callErr == nil:
			_ = a.boardFor(o.Create.Assignee).Delete(o.Create.ID) // the home keeps it now
		case o.Create != nil:
			_, _ = a.boardFor(o.Create.Assignee).Update(o.Create.ID, func(c *board.Card) error {
				c.Pending, c.State, c.Note = false, board.Failed, "设备拒收："+callErr.Error()
				return nil
			})
		}
		a.bots.mu.Lock()
		if p := a.bots.peers[home]; p != nil {
			p.Dirty = true
		}
		a.bots.mu.Unlock()
	}
	a.botsChanged()
	a.kickBots()
}

// ---- local delivery to the brain

// deliverLocal hands the brain what it does not have yet: the owner's
// messages to local bots, queued cards, answers.
func (a *App) deliverLocal(ctx context.Context) {
	if !a.Sidecars.HasBotsBrain() {
		return
	}
	for _, s := range a.summaries(true) {
		if s.Status == "disabled" {
			continue // queued until the policy turns it on again
		}
		a.forQueuedMessages(s.ID, func(m bots.Message) {
			a.deliverInput(ctx, s.ID, m.ID, m.Text, m.TS)
		})
	}
	for _, c := range a.allLocalCards() {
		if c.Pending || c.Home != a.Identity.ID {
			continue
		}
		if !c.Delivered && !board.Terminal(c.State) && c.State != board.Proposed {
			a.deliverCard(ctx, c)
		}
		for _, an := range c.Answers {
			if !an.Delivered && c.Delivered && c.State != board.Cancelled {
				a.deliverAnswer(ctx, c.ID, an)
			}
		}
		if c.AwaitingCheck() && !c.CheckDelivered {
			a.deliverCardCheck(ctx, c)
		}
	}
}

func (a *App) deliverAnswer(ctx context.Context, cardID string, an board.Answer) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.Sidecars.CardAnswer(cctx, cardID, an.ID, an.Text); err != nil {
		return
	}
	store, _, ok := a.cardStore(cardID)
	if !ok {
		return
	}
	_, _ = store.Update(cardID, func(x *board.Card) error {
		for i := range x.Answers {
			if x.Answers[i].ID == an.ID {
				x.Answers[i].Delivered = true
			}
		}
		return nil
	})
}

// ---- cards

// CardInput is a card the owner makes.
type CardInput struct {
	DoneMeans   string         `json:"doneMeans,omitempty"`
	UserWords   string         `json:"userWords,omitempty"`
	Needs       []string       `json:"needs,omitempty"`
	Title       string         `json:"title"`
	Body        string         `json:"body,omitempty"`
	Assignee    string         `json:"assignee"`
	Home        string         `json:"home,omitempty"`
	ParentID    string         `json:"parentId,omitempty"`
	WorkspaceID string         `json:"workspaceId,omitempty"`
	Device      string         `json:"device,omitempty"`
	Due         *time.Time     `json:"due,omitempty"`
	Project     *board.Project `json:"project,omitempty"`
	// Room is the project group the card is given in (its id).
	Room string `json:"room,omitempty"`
}

// errCard is a card refused by the board's rules.
func errCard(format string, args ...any) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// findCard is a card here or on another device as last reported.
func (a *App) findCard(id string) (board.Card, bool) {
	if _, c, ok := a.cardStore(id); ok {
		return c, true
	}
	a.bots.mu.Lock()
	defer a.bots.mu.Unlock()
	for d, p := range a.bots.peers {
		for _, c := range p.Cards {
			if c.ID == id {
				c.Home = d
				return c, true
			}
		}
	}
	return board.Card{}, false
}

// CreateCard is the owner making a card ("me").
func (a *App) CreateCard(ctx context.Context, in CardInput) (board.Card, error) {
	return a.createCard(ctx, in, "me")
}

// createCard applies the board's rules (design 3): who may give whom a
// card, proposals of bots, depth, and where it is kept.
func (a *App) createCard(ctx context.Context, in CardInput, origin string) (board.Card, error) {
	defer a.useBot(in.Assignee)()
	if origin == orchCardOrigin {
		return board.Card{}, errCard("「%s」是编排卡片自己的来源，不能手动创建", orchCardOrigin)
	}
	if err := board.CheckText(in.Title, in.Body); err != nil {
		return board.Card{}, errCard("%v", err)
	}
	if err := board.CheckUserWords(in.UserWords); err != nil {
		return board.Card{}, errCard("%v", err)
	}
	to, ok := a.findContact(in.Assignee, in.Home)
	if origin == orgIndex && in.Assignee == OrgCodeID {
		to, ok = mesh.BotSummary{ID: OrgCodeID, Home: a.Identity.ID}, a.botPolicy().Member
	}
	if !ok {
		return board.Card{}, errCard("联系人里没有 %q", in.Assignee)
	}
	if to.Status == "disabled" {
		return board.Card{}, errCard("%s", disabledWhy)
	}
	var groupRoom bots.Room
	if in.Room != "" {
		room, err := a.checkGroupCardTarget(in.Room, to.ID)
		if err != nil {
			return board.Card{}, err
		}
		if in.WorkspaceID != "" && in.WorkspaceID != room.WorkspaceID {
			return board.Card{}, errCard("群里的卡片一律用群的项目，不能另外指定项目")
		}
		if to.Home != a.Identity.ID {
			return board.Card{}, errCard("群里的卡片只能交给这台设备上的群成员")
		}
		room, err = a.ensureRoomWorkspace(ctx, room.ID)
		if err != nil {
			return board.Card{}, err
		}
		in.WorkspaceID, groupRoom = room.WorkspaceID, room
		a.checkRoomTokenLimit(room.ID)
	}
	if to.Home != a.Identity.ID && len(in.Needs) > 0 {
		return board.Card{}, errCard("跨设备的卡片暂不支持依赖")
	}
	// A brain's card names a project of the owner's own: one that does not
	// exist, or an organisation's, would be placed on no device.
	if _, brain := strings.CutPrefix(origin, "bot:"); in.WorkspaceID != "" && (brain || origin == "index") {
		w, err := a.Workspaces.Find(in.WorkspaceID)
		if err != nil {
			return board.Card{}, errCard("workspace: 没有 id 为 %q 的项目", in.WorkspaceID)
		}
		if w.OwnerName() != workspace.Personal {
			return board.Card{}, errCard("workspace: 「%s」不是个人项目", w.Name)
		}
	}
	// The organisation's bots get cards from the owner and the
	// organisation's Index only: the personal brains' cards carry personal
	// context, and organisation cards never go to a personal bot, except a
	// code Issue to a member's own bot the policy lets take it (orgissues.go).
	memberIssue := origin == orgIndex && !isOrgBot(to.ID) && in.Project != nil && a.orgIssueBot(to.ID, in.Project.Repo)
	if isOrgBot(to.ID) != (origin == orgIndex) && origin != "me" && !memberIssue {
		return board.Card{}, errCard("组织的 bot 只接手动派的卡和组织 Index 派的卡，组织 Index 也只派给组织的 bot")
	}
	state := board.Queued
	if by, isBot := strings.CutPrefix(origin, "bot:"); isBot {
		b, err := a.Bots.Get(by)
		if err != nil {
			return board.Card{}, errCard("bot %q 不在本机", by)
		}
		if !b.CanAssign(to.ID) {
			return board.Card{}, errCard("assign: 「%s」不能给「%s」派卡：bot 之间不互相转交，自己做完或请主人决定", b.SoulName, to.ID)
		}
		state = board.Proposed // owner review unless the parent dispatcher approves below
	}
	var parent board.Card
	depth := 1
	if in.ParentID != "" {
		parent, ok = a.findCard(in.ParentID)
		if !ok {
			return board.Card{}, errCard("父卡片 %q 不在看板上", in.ParentID)
		}
		if isOrchestrationCard(parent) {
			return board.Card{}, errCard("编排卡片不能作为父卡片：普通卡片不能挂在编排任务下")
		}
		if parent.Project != nil {
			return board.Card{}, errCard("%s", noIssueChild)
		}
		depth = max(parent.Depth, 1) + 1
	}
	if depth > board.MaxDepth {
		return board.Card{}, errCard("depth: 卡片链最多 %d 层，这张是第 %d 层", board.MaxDepth, depth)
	}
	c := board.Card{
		ID: board.NewID(), Title: strings.TrimSpace(in.Title), Body: in.Body, UserWords: in.UserWords, Assignee: to.ID, Home: to.Home, Origin: origin,
		Room: in.Room, RulesRev: groupRoom.RulesRev,
		WorkspaceID: in.WorkspaceID, Device: in.Device, State: state, ParentID: in.ParentID, Depth: depth, Due: in.Due, Project: in.Project,
	}
	if in.DoneMeans != "" {
		if to.Home != a.Identity.ID {
			return board.Card{}, errCard("请在任务所在设备设置完成标准")
		}
		if err := c.Discuss("criteria", "", in.DoneMeans, a.now()); err != nil {
			return board.Card{}, err
		}
	}
	if in.Needs != nil {
		for _, id := range in.Needs {
			if dep, ok := a.findCard(strings.TrimSpace(id)); ok && isOrchestrationCard(dep) {
				return board.Card{}, errCard("编排卡片不能作为普通卡片的前置依赖")
			}
		}
		needs, err := board.CheckNeeds(c.ID, in.Needs, a.localDependencyCards())
		if err != nil {
			return board.Card{}, errCard("%v", err)
		}
		c.Needs = needs
	}
	if origin == "index" && c.Home == a.Identity.ID && c.DoneMeans != "" {
		c.Checker = "index"
	}
	if c.Device == "" {
		c.Device = "auto"
	}
	if in.Room != "" {
		latest, err := a.checkGroupCardTarget(in.Room, to.ID)
		if err != nil {
			return board.Card{}, err
		}
		if latest.WorkspaceID != "" {
			c.WorkspaceID = latest.WorkspaceID
		}
		c.RulesRev = latest.RulesRev
	}
	if to.Home == a.Identity.ID {
		if c.State == board.Proposed && c.ParentID != "" {
			c.State, c.Note = a.reviewProposal(ctx, parent, c)
			c.ReviewedChild = c.State == board.Queued
		}
		return a.storeCard(ctx, c)
	}
	req := &mesh.CardCreateRequest{At: a.now(), ID: c.ID, Title: c.Title, Body: c.Body, UserWords: c.UserWords, Assignee: c.Assignee, Origin: c.Origin, ParentID: c.ParentID,
		Depth: c.Depth, WorkspaceID: c.WorkspaceID, Device: c.Device, Due: c.Due, OrgID: a.orgFor(c.Assignee), OrgClaim: a.claimFor(c.Assignee)}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if rc, err := a.Mesh.Connect(cctx, to.Home); err == nil {
		var out board.Card
		err = rc.Call(cctx, mesh.MethodCardCreate, req, &out)
		var rpcErr *jsonrpc.Error
		if err == nil {
			a.markPeerDirty(to.Home)
			a.kickBots()
			return out, nil
		}
		if errors.As(err, &rpcErr) {
			return board.Card{}, err
		}
	}
	// The home is offline: the card waits here (待送达), an organisation
	// bot's in the organisation's store, never in the owner's board.
	a.setOnline(to.Home, false)
	c.Pending = true
	c.CreatedAt = a.now()
	if _, err := a.boardFor(c.Assignee).Put(c); err != nil {
		return board.Card{}, err
	}
	a.bots.mu.Lock()
	a.bots.outbox = append(a.bots.outbox, botOut{Home: to.Home, Bot: c.Assignee, Create: req, At: a.now()})
	a.saveBotsLocked()
	a.bots.mu.Unlock()
	a.boardChanged()
	return c, nil
}

func (a *App) markPeerDirty(id string) {
	a.bots.mu.Lock()
	if p := a.bots.peers[id]; p != nil {
		p.Dirty = true
	}
	a.bots.mu.Unlock()
}

// storeCard keeps a card whose bot is at home here and hands it on.
func (a *App) storeCard(ctx context.Context, c board.Card) (board.Card, error) {
	if isOrchestrationCard(c) {
		return board.Card{}, errCard("「%s」是编排卡片自己的来源，不能手动创建", orchCardOrigin)
	}
	if c.Home == "" {
		c.Home = a.Identity.ID
	}
	store := a.boardFor(c.Assignee)
	if existing, err := store.Get(c.ID); err == nil {
		return existing, nil // a resend
	}
	c.CreatedAt = a.now()
	out, err := store.Put(c)
	if err != nil {
		return board.Card{}, err
	}
	a.boardChanged()
	if !isOrgBot(out.Assignee) {
		a.alertCard(out, "")
	}
	if out.State == board.Queued {
		a.deliverCard(ctx, out)
		if now, err := store.Get(out.ID); err == nil {
			return now, nil
		}
	}
	return out, nil
}

// orgIndex is the organisation's Index as the origin of a card.
const orgIndex = "org:index"

// noIssueChild is why an organisation Issue's card gets no child card: the
// bot that took the Issue does it with its own executors, and never hands
// it on (to the coding bot or anyone).
const noIssueChild = "组织 Issue 的卡片不能再派子卡片：由接下它的 bot 用自己的执行者做完"

// cardsCreate is the brain's cards.create: by is "index", "org:index" or
// "bot:<id>". With for, a bot hands work on to a member of its group
// (handoff.go); the answer then is {card, reused}.
func (a *App) cardsCreate(ctx context.Context, by string, in sidecar.CardInput) (any, error) {
	if bot, ok := strings.CutPrefix(by, "bot:"); ok {
		if _, err := a.Bots.Get(bot); err != nil {
			return nil, errCard("bot %q 不在本机", bot)
		}
	} else if by != "index" && by != orgIndex {
		return nil, errCard(`cards.create 的 by 只能是 "index"、"org:index" 或本机存在的 "bot:<id>"`)
	}
	if by == orgIndex {
		return a.CreateOrgCard(ctx, CardInput{Title: in.Title, Body: in.Body, DoneMeans: in.DoneMeans, UserWords: in.UserWords, Needs: in.Needs, Assignee: in.Assignee, ParentID: in.ParentID, Project: in.Project, Room: in.Room})
	}
	if in.For != "" {
		if !strings.HasPrefix(by, "bot:") {
			return nil, errCard("for 只能由 bot 用：它手里正做的卡片才能把活交给群成员")
		}
		return a.handOnCard(ctx, strings.TrimPrefix(by, "bot:"), in)
	}
	return a.createCard(ctx, CardInput{Title: in.Title, Body: in.Body, DoneMeans: in.DoneMeans, UserWords: in.UserWords, Needs: in.Needs, Assignee: in.Assignee, ParentID: in.ParentID, WorkspaceID: in.WorkspaceID, Due: in.Due, Room: in.Room}, by)
}

// AdoptCard registers work a brain runs itself as a card on its own board:
// it is not scheduled here and the brain reports its state with cards.update.
func (a *App) AdoptCard(_ context.Context, req sidecar.AdoptCardRequest) (board.Card, error) {
	var assignee string
	switch {
	case req.By == "index":
		assignee = bots.IndexID
	case strings.HasPrefix(req.By, "bot:"):
		id := strings.TrimPrefix(req.By, "bot:")
		if id == "" {
			return board.Card{}, errCard("cards.adopt 的 bot 不能为空")
		}
		if _, err := a.Bots.Get(id); err != nil {
			return board.Card{}, errCard("bot %q 不在本机", id)
		}
		assignee = id
	default:
		return board.Card{}, errCard(`cards.adopt 的 by 只能是 "index" 或本机存在的 "bot:<id>"`)
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		return board.Card{}, errCard("cards.adopt 需要 key")
	}
	if err := board.CheckText(req.Title, req.Body); err != nil {
		return board.Card{}, errCard("%v", err)
	}
	if err := board.CheckUserWords(req.UserWords); err != nil {
		return board.Card{}, errCard("%v", err)
	}
	if req.WorkspaceID != "" {
		w, err := a.Workspaces.Find(req.WorkspaceID)
		if err != nil {
			return board.Card{}, errCard("workspace: 没有 id 为 %q 的项目", req.WorkspaceID)
		}
		if w.OwnerName() != workspace.Personal {
			return board.Card{}, errCard("workspace: 「%s」不是个人项目", w.Name)
		}
	}
	now := a.now()
	c := board.Card{
		ID: board.NewID(), Title: strings.TrimSpace(req.Title), Body: req.Body, UserWords: req.UserWords,
		Assignee: assignee, Home: a.Identity.ID, Origin: req.By, Executor: req.Executor, AdoptKey: key,
		WorkspaceID: req.WorkspaceID, State: board.Running, Delivered: true, CreatedAt: now, UpdatedAt: now,
	}
	if req.DoneMeans != "" {
		if err := c.Discuss("criteria", "", req.DoneMeans, now); err != nil {
			return board.Card{}, errCard("%v", err)
		}
	}
	a.bots.adoptMu.Lock()
	defer a.bots.adoptMu.Unlock()
	for _, old := range a.allLocalCards() {
		if old.AdoptKey == key && old.Origin == req.By {
			return old, nil
		}
	}
	out, err := a.boardFor(assignee).Put(c)
	if err != nil {
		return board.Card{}, err
	}
	a.boardChanged()
	if !isOrgBot(out.Assignee) {
		a.alertCard(out, "")
	}
	return out, nil
}

// cardsAdopt is the brain's cards.adopt.
func (a *App) cardsAdopt(ctx context.Context, req sidecar.AdoptCardRequest) (any, error) {
	c, err := a.AdoptCard(ctx, req)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// CreateOrgCard is the organisation's Index handing a card on (ADR 0012
// design 8, ADR 0011 决定 5): a code Issue goes to the coding bot's
// organisation instance (assignee "code"), never to the owner's 编码, or,
// while the policy lets it, to a member's own bot that takes the Issue's
// repository (its bare id; orgissues.go); other cards to a bot the
// organisation distributed (org:<id>). The organisation's bots' cards are
// kept under bot-org/, a member's own bot's with its others.
func (a *App) CreateOrgCard(ctx context.Context, in CardInput) (board.Card, error) {
	if !a.botPolicy().Member {
		return board.Card{}, errCard("这台设备不在组织里")
	}
	switch {
	case in.Assignee == "code" || in.Assignee == OrgCodeID:
		in.Assignee = OrgCodeID
	case in.Project != nil && !isOrgBot(in.Assignee):
		// A code Issue for a member's own bot: checked below.
	case !isOrgBot(in.Assignee):
		in.Assignee = orgContactID(in.Assignee)
	}
	in.Home, in.WorkspaceID = a.Identity.ID, ""
	if p := in.Project; p != nil {
		// A code Issue runs here, in the organisation workspace that holds a
		// clone of its repository (the one its owner plugin pushes from).
		if p.ProjectID == "" || p.IssueID == "" || p.Repo == "" {
			return board.Card{}, errCard("组织 Issue 的卡片要带上项目、Issue 和仓库")
		}
		if !a.orgIssueBot(in.Assignee, p.Repo) {
			return board.Card{}, errCard("组织 Issue 的卡片要交给编码（组织），或交给组织策略允许接代码 Issue、并声明接 %s 的成员自己的 bot", p.Repo)
		}
		ws, err := a.orgRepoWorkspace(p.Repo)
		if err != nil {
			return board.Card{}, err
		}
		in.WorkspaceID, in.Device = ws, a.Identity.ID
	}
	return a.createCard(ctx, in, orgIndex)
}

// cardOriginName names who adopted a card, for what the owner reads.
func (a *App) cardOriginName(origin string) string {
	if origin == "index" {
		if a.Personal != nil {
			if soul, err := a.Personal.Soul(); err == nil && soul.Name != "" {
				return soul.Name
			}
		}
		return personal.DefaultName
	}
	if id, ok := strings.CutPrefix(origin, "bot:"); ok {
		if b, err := a.Bots.Get(id); err == nil && b.SoulName != "" {
			return b.SoulName
		}
		return id
	}
	return origin
}

// CardAction is one owner action on a card, wherever it is kept.
func (a *App) CardAction(ctx context.Context, req mesh.CardUpdateRequest) (board.Card, error) {
	c, ok := a.findCard(req.ID)
	if !ok {
		return board.Card{}, board.ErrNotFound
	}
	if req.Action == "comment" && req.AnswerID == "" {
		req.AnswerID = "c-" + shortRandHex(8)
	}
	if c.Home == a.Identity.ID || c.Home == "" {
		return a.applyCardAction(ctx, req)
	}
	if req.Action == "answer" && req.AnswerID == "" {
		req.AnswerID = "a-" + shortRandHex(6)
	}
	req.OrgID, req.OrgClaim = a.orgFor(c.Assignee), a.claimFor(c.Assignee)
	// Actions still waiting for that home go first: a newer one sent now
	// would be undone when the older one is replayed after it.
	a.bots.mu.Lock()
	behind := false
	for _, o := range a.bots.outbox {
		behind = behind || o.Home == c.Home
	}
	a.bots.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if behind {
		a.bots.mu.Lock()
		r := req
		a.bots.outbox = append(a.bots.outbox, botOut{Home: c.Home, Bot: c.Assignee, Update: &r, At: a.now()})
		a.saveBotsLocked()
		a.bots.mu.Unlock()
		a.kickBots()
		c.Note = "待送达：排在先前的操作之后"
		return c, nil
	}
	if rc, err := a.Mesh.Connect(cctx, c.Home); err == nil {
		var out board.Card
		err = rc.Call(cctx, mesh.MethodCardUpdate, req, &out)
		var rpcErr *jsonrpc.Error
		if err == nil || errors.As(err, &rpcErr) {
			a.markPeerDirty(c.Home)
			a.kickBots()
			return out, err
		}
	}
	a.setOnline(c.Home, false)
	a.bots.mu.Lock()
	r := req
	a.bots.outbox = append(a.bots.outbox, botOut{Home: c.Home, Bot: c.Assignee, Update: &r, At: a.now()})
	a.saveBotsLocked()
	a.bots.mu.Unlock()
	c.Note = "待送达：设备离线"
	return c, nil
}

// applyCardAction runs an owner action on a card kept here.
func (a *App) applyCardAction(ctx context.Context, req mesh.CardUpdateRequest) (board.Card, error) {
	if _, c, ok := a.cardStore(req.ID); ok && isOrchestrationCard(c) {
		return a.orchestrationCardAction(ctx, c, req)
	}
	if req.Action == "stop" || req.Action == "switch" {
		return a.handAction(ctx, req)
	}
	if req.Action == "delete" {
		return a.deleteCard(ctx, req.ID)
	}
	if req.Action == "workspace" {
		return a.changeCardWorkspace(ctx, req)
	}
	var stop, deliver bool
	var oldAssignee, oldJob string
	var answer *board.Answer
	// The assignee is resolved before the board's lock: findContact reads the
	// board (localSummaries) and would wait on the lock Update holds.
	var to mesh.BotSummary
	if req.Action == "assign" {
		defer a.useBot(req.Assignee)()
		var ok bool
		to, ok = a.findContact(req.Assignee, a.Identity.ID)
		if !ok || to.Home != a.Identity.ID {
			return board.Card{}, errCard("改派只能改给同一台设备上的 bot")
		}
	}
	store, current, found := a.cardStore(req.ID)
	if !found {
		return board.Card{}, board.ErrNotFound
	}
	var needKeep []string
	needStopped := false
	if req.Action == "answer" || req.Action == "retry" {
		needKeep, needStopped = a.needStopped(current)
	}
	var previous string
	var before board.Card
	out, err := store.Update(req.ID, func(c *board.Card) error {
		previous, before = c.State, *c
		switch req.Action {
		case "criteria", "comment":
			return c.Discuss(req.Action, req.AnswerID, req.Text, a.now())
		case "assign":
			if c.Project != nil {
				return errCard("组织 Issue 的卡片不能改派：由接下它的 bot 自己做完")
			}
			if c.AwaitingHand() {
				return errCard("这张卡片在等它派出去的活，不能改派：要换人先取消它，派出去的活会交给 Index 或你来验收")
			}
			if c.Room != "" {
				room, ok, err := a.roomByID(c.Room)
				if err != nil {
					return err
				}
				if !ok || !room.HasMember(to.ID) {
					return errCard("「%s」不是这个群的成员，不能再接群里的卡片", to.ID)
				}
			}
			if c.Assignee == OrgCodeID || isOrgBot(c.Assignee) != isOrgBot(to.ID) {
				return errCard("组织的卡片只在组织的 bot 之间改派，「%s」的卡片不能改派", OrgCodeName)
			}
			if (c.State == board.Running || c.State == board.Planning) && !req.Force {
				return errCard("running: 卡片正在进行，确认停下来再改派")
			}
			if board.Terminal(c.State) {
				return errCard("卡片已经结束")
			}
			oldJob = cardJob(*c)
			c.ScheduleGeneration++
			oldAssignee, stop = c.Assignee, c.Delivered
			c.ReviewedChild = false
			c.Assignee, c.Delivered, c.Question, c.CheckAt = to.ID, false, "", nil
			c.CheckAsked = false
			if c.State != board.Proposed {
				c.State, deliver = board.Queued, true
			}
		case "dispatch":
			// A review is for this recipient, even if another window
			// reassigned the proposal while the review was open.
			if req.Assignee != "" && req.Assignee != c.Assignee {
				return errCard("接收任务的 Bot 已变更，请重新查看")
			}
			if c.State != board.Proposed {
				return errCard("只有「提议」的卡片能派出")
			}
			c.State, deliver = board.Queued, true
		case "answer":
			if strings.TrimSpace(req.Text) == "" {
				return errCard("回答是空的")
			}
			id := req.AnswerID
			if id == "" {
				id = "a-" + shortRandHex(6)
			}
			for _, an := range c.Answers {
				if an.ID == id {
					return nil // a resend
				}
			}
			an := board.Answer{ID: id, Text: req.Text, At: a.now()}
			c.Answers = append(c.Answers, an)
			answer = &an
			if needStopped && !c.Delivered && c.State == board.Waiting && !c.Review && len(c.Needs) > 0 {
				c.Needs = slices.Clone(needKeep)
				reopenCard(c)
				deliver = true
			} else if c.CheckAsked {
				// The checker handed the card to its owner: answering sends
				// it back for rework with the answer as the reason.
				reopenCard(c)
				deliver = true
			} else if c.AwaitingCheck() || a.cardStalled(*c) {
				reopenCard(c)
				deliver = true
			} else if len(c.Held) > 0 && c.State == board.Waiting && !c.Review {
				// A card that asked its owner while it still waits for cards
				// it handed on goes back to that wait: the answer reaches
				// its brain, the hands end it as before.
				c.WaitHand, c.Question = true, ""
			}
		case "retry":
			if c.AdoptKey != "" {
				return errCard("这张卡片由 %s 自己执行，不由本机调度，重试请在它的对话里说", a.cardOriginName(c.Origin))
			}
			if needStopped && !c.Delivered && c.State == board.Waiting && !c.Review && len(c.Needs) > 0 {
				c.Needs = slices.Clone(needKeep)
				reopenCard(c)
				deliver = true
				break
			}
			if !a.cardStalled(*c) {
				return errCard("这张卡片没有暂停，不用重试")
			}
			reopenCard(c)
			deliver = true
		case "done":
			if c.Checker == "" {
				return errCard("只有带验收人的卡片能直接完成")
			}
			if c.Project != nil {
				return errCard("组织 Issue 的卡片只能走组织评审，不能直接完成")
			}
			if !c.AwaitingCheck() && !c.CheckAsked {
				return errCard("这张卡片不是在等验收，也不是验收人交给你处理的，不能直接算完成")
			}
			c.State, c.Review, c.Question, c.CheckAt, c.CheckAsked = board.Done, false, "", nil, false
		case "cancel":
			if board.Terminal(c.State) {
				return nil
			}
			oldJob = cardJob(*c)
			stop, oldAssignee = c.Delivered, c.Assignee
			c.State, c.Review, c.Question, c.CheckAt = board.Cancelled, false, "", nil
			c.CheckAsked = false
			// Cards it handed on go on working; with their checker gone
			// they are accepted by Index when she is in the group, else by
			// the owner (handoffsReleased, once this is stored).
			c.WaitHand, c.Held = false, nil
		default:
			return errCard("未知的卡片操作 %q", req.Action)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	a.boardChanged()
	if !isOrgBot(out.Assignee) {
		a.alertCard(out, previous)
	}
	if oldJob != "" {
		a.cancelCardJob(oldJob)
	}
	finished := req.Action == "done"
	if req.Action == "cancel" || req.Action == "assign" || finished {
		why := "卡片已取消"
		switch {
		case req.Action == "assign":
			why = whyReassigned
		case finished:
			why = "卡片已结束"
		}
		a.stopAutomation(out.ID)
		a.handsOnCardEnd(ctx, out, why)
	}
	if finished {
		a.settleCard(out)
		if out.Origin == "schedule" {
			a.kickBots()
		}
	}
	if board.Terminal(out.State) {
		a.handoffsReleased(ctx, out)
		a.cardDepsChanged(context.WithoutCancel(ctx), out)
	}
	bg := context.WithoutCancel(ctx)
	a.bots.telling.Add(1)
	go func() {
		defer a.bots.telling.Done()
		if before.Delivered && (req.Action == "criteria" || req.Action == "comment") {
			a.tellMissed(bg, before, out)
		}
		if stop {
			cctx, cancel := context.WithTimeout(bg, 10*time.Second)
			_ = a.Sidecars.CardStopped(cctx, out.ID, oldAssignee, "reassigned from "+oldAssignee)
			cancel()
		}
		if deliver {
			a.deliverCard(bg, out)
		}
		if answer != nil && out.Delivered {
			a.deliverAnswer(bg, out.ID, *answer)
		}
	}()
	return out, nil
}

// deleteCard takes a card kept here off its board for good (the owner's
// 删除). One not yet ended is cancelled first, by 取消's own path, so its
// job, automation and bot stop with it. Its hand must be stopped before the
// card goes: the stop finds the hand on the card, and one left without its
// card would run on unseen. The cards it handed on stay, each its own row.
func (a *App) deleteCard(ctx context.Context, id string) (board.Card, error) {
	_, c, ok := a.cardStore(id)
	if !ok {
		return board.Card{}, board.ErrNotFound
	}
	if !board.Terminal(c.State) {
		var err error
		if c, err = a.applyCardAction(ctx, mesh.CardUpdateRequest{ID: id, Action: "cancel"}); err != nil {
			return c, err
		}
	}
	if c.Hand != nil {
		a.stopHand(ctx, id, "卡片已删除")
	}
	unlock := a.lockCard(id)
	defer unlock()
	store, c, ok := a.cardStore(id)
	if !ok {
		return board.Card{}, board.ErrNotFound
	}
	if c.Hand != nil {
		return c, errCard("「%s」的执行者还没停下（%s），停下后再删", c.Title, c.Note)
	}
	if err := store.Delete(id); err != nil {
		return c, err
	}
	a.boardChanged()
	return c, nil
}

// cardsUpdate is the brain moving a card it holds: its Ticket's state, an
// open question, what it delivered.
func (a *App) cardsUpdate(_ context.Context, u sidecar.CardUpdate) (any, error) {
	if u.State != "" && !board.ValidState(u.State) {
		return nil, errCard("unknown state %q", u.State)
	}
	var dl *board.Deliverable
	if len(u.Deliverable) > 0 && string(u.Deliverable) != "null" {
		d, err := cardDeliverable(u.Deliverable)
		if err != nil {
			return nil, errCard("%v", err)
		}
		dl = d
	}
	now := a.now()
	store, cc, found := a.cardStore(u.ID)
	if !found {
		return nil, errCard("卡片 %s 不在本机", u.ID)
	}
	if isOrchestrationCard(cc) {
		return nil, errCard("编排卡片由编排同步，不能直接改")
	}
	var previous string
	var wasReview, hadPR, enteredCheck bool
	out, err := store.Update(u.ID, func(c *board.Card) error {
		previous, wasReview = c.State, c.Review
		hadPR = c.Deliverable != nil && c.Deliverable.URL != ""
		wasAwaiting := c.AwaitingCheck()
		if c.State == board.Waiting && (c.Review || c.AwaitingHand()) {
			previous = board.Running // to its owner it was under way
		}
		if err := a.checkCardReport(*c, u); err != nil {
			return err
		}
		if c.Home != a.Identity.ID && c.Home != "" {
			return errCard("卡片 %s 不在本机", c.ID)
		}
		if board.Terminal(c.State) && c.State == board.Cancelled {
			return nil // the owner cancelled; a late report does not revive it
		}
		// The owner is the checker ("me": a card handed on whose hander
		// ended, with no Index in the group): its check waits on them at
		// once, no brain is told.
		ownerChecks := c.Checker == ownerChecker
		checkDone := u.State == board.Done && c.Checker != "" && !board.Terminal(c.State)
		// A card waiting for cards it handed on stays waiting until they
		// all ended: a report of running does not take it out of the wait.
		// Done or failed ends the wait for good (the card goes on to its
		// check or ends); a question waits on the owner meanwhile, with
		// what it still waits for kept, and comes back to the wait once
		// answered (applyCardAction).
		switch {
		case c.AwaitingHand() && (u.State == board.Running || u.State == board.Planning),
			c.AwaitingHand() && u.State == board.Waiting && (u.Question == nil || strings.TrimSpace(*u.Question) == ""):
			// Waiting and asking nothing is this same wait, as its brain
			// sees it: nothing here is the owner's to answer.
			u.State = ""
		case c.AwaitingHand() && (u.State == board.Done || u.State == board.Failed || u.State == board.Cancelled):
			c.WaitHand, c.Held = false, nil
		case c.AwaitingHand() && u.State == board.Waiting:
			c.WaitHand = false
		}
		if u.State != "" && u.State != c.State {
			live := u.State == board.Running || u.State == board.Planning
			if live && (len(c.Runs) == 0 || !c.Runs[len(c.Runs)-1].Ended.IsZero()) {
				c.Runs = append(c.Runs, board.Run{Device: a.Identity.Device, Reason: "设备", Started: now})
			}
			if board.Terminal(u.State) && len(c.Runs) > 0 && c.Runs[len(c.Runs)-1].Ended.IsZero() {
				c.Runs[len(c.Runs)-1].Ended, c.Runs[len(c.Runs)-1].Result = now, u.State
			}
			c.State = u.State
			c.CheckAsked = false
			if checkDone {
				c.State = board.Waiting
			}
		}
		if u.Question != nil {
			c.Question = *u.Question
		}
		if checkDone || board.Terminal(c.State) {
			c.Question = ""
		}
		if dl != nil {
			c.Deliverable = dl
		}
		if u.Note != "" {
			c.Note = u.Note
		}
		if c.Checker != "" {
			if checkDone {
				if ownerChecks {
					c.Question, c.CheckAsked = checkOwnerQuestion, true
					_ = c.AddCheck(board.Check{By: c.Checker, Verdict: board.CheckAsk, Note: checkOwnerQuestion, At: now})
				} else {
					c.Review = true
					c.CheckAt = &now
				}
			}
		} else if u.Review != nil {
			c.Review = *u.Review && c.Project != nil
		}
		if c.State != board.Waiting {
			c.Review = false
		}
		if !c.AwaitingCheck() {
			c.CheckAt = nil
			c.CheckDelivered = false
		} else if !wasAwaiting {
			if c.CheckRound > 0 {
				c.CheckRound++
			} else {
				c.CheckRound = len(c.Checks) + 1
			}
			c.CheckDelivered = false
			enteredCheck = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	a.boardChanged()
	if out.Room != "" {
		a.checkRoomTokenLimit(out.Room)
	}
	if enteredCheck {
		a.kickBots()
	}
	if !isOrgBot(out.Assignee) && !out.Review {
		a.alertCard(out, previous)
	}
	if !isOrgBot(out.Assignee) && out.Checker == "" {
		switch {
		case out.Review && !wasReview && hadPR:
			a.cardSay(out, fmt.Sprintf("「%s」改好了，已更新交付：%s，等组织再评审。", out.Title, out.Deliverable.URL), mesh.AlertDone)
		case out.Review && !wasReview:
			a.cardSay(out, fmt.Sprintf("「%s」做好了%s，等组织评审。", out.Title, deliveredWhere(out.Deliverable)), mesh.AlertDone)
		case wasReview && (out.State == board.Running || out.State == board.Planning):
			a.cardSay(out, fmt.Sprintf("「%s」收到修改意见，我接着改。", out.Title), mesh.AlertFollowUp)
		case out.State == board.Done && previous != board.Done && out.Project != nil:
			a.cardSay(out, fmt.Sprintf("「%s」组织评审通过，完成了。", out.Title), "")
		}
	}
	if board.Terminal(out.State) {
		a.handoffsReleased(context.Background(), out)
		a.settleCard(out)
		a.handsOnCardEnd(context.Background(), out, "卡片已结束")
		if out.Origin == "schedule" {
			a.kickBots()
		}
		a.cardDepsChanged(context.Background(), out)
	}
	return out, nil
}

// cardSay is the card's bot telling its owner, in their conversation, where
// the card's work got to; the message names the card so the conversation's
// progress card can follow it. With an alert kind the desktop is told too: a
// card at the organisation's review, or back from it, waits on nobody here,
// so alertCard stays quiet about it.
func (a *App) cardSay(c board.Card, text, kind string) {
	ref, _ := json.Marshal(map[string]string{"cardId": c.ID})
	m := bots.Message{ID: "card-" + c.ID + "-" + shortRandHex(4), From: "bot", Kind: "progress", Text: text, Card: ref, TS: a.now()}
	if _, err := a.Chats.Upsert(a.Identity.ID, c.Assignee, m); err != nil {
		a.pluginLog("host", "warn", "telling how a card went on: "+err.Error())
		return
	}
	a.broadcastBotMessage(c.Assignee, m)
	a.botsChanged()
	if kind != "" {
		issue := ""
		if c.Project != nil {
			issue = c.Project.IssueID
		}
		push := "任务交付了，等组织评审"
		if kind == mesh.AlertFollowUp {
			push = "任务收到修改意见，接着改"
		}
		al := mesh.TaskAlert{Message: text, Push: push, Kind: kind, Session: TaskSessionID(BoardPlugin, c.ID)}
		if issue != "" {
			al.Issue, al.IssueStep = issue, mesh.IssueCard
		}
		a.sendAlert(al)
	}
}

// deliveredWhere is where a card's work went, for cardSay: its pull
// request, or nothing to name.
func deliveredWhere(d *board.Deliverable) string {
	if d == nil || d.URL == "" {
		return ""
	}
	if d.Kind == "pr" {
		return "，已开 PR：" + d.URL
	}
	return "：" + d.URL
}

// cardDeliverable takes the panel's kinds as they are and maps the
// engine's (file, code, answer) as daily-tools 9.8 does.
func cardDeliverable(raw json.RawMessage) (*board.Deliverable, error) {
	var d struct {
		Kind     string   `json:"kind"`
		Summary  string   `json:"summary"`
		URL      string   `json:"url"`
		Text     string   `json:"text"`
		Paths    []string `json:"paths"`
		Revision string   `json:"revision"`
		PR       int      `json:"pr"`
		Repo     string   `json:"repo"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	out := &board.Deliverable{Kind: d.Kind, Summary: d.Summary, URL: d.URL, Paths: d.Paths}
	switch d.Kind {
	case "diff", "files", "pr", "revision", "text":
	case "answer":
		out.Kind = "text"
		if out.Summary == "" {
			out.Summary = d.Text
		}
	case "code":
		out.Kind = "pr"
		if out.Summary == "" {
			out.Summary = fmt.Sprintf("%s #%d", d.Repo, d.PR)
		}
	case "file":
		out.Kind = "files"
		if d.Revision != "" {
			out.Kind = "revision"
		}
		if out.Summary == "" {
			out.Summary = strings.Join(d.Paths, "\n")
		}
	default:
		return nil, fmt.Errorf("未知的交付物 %q", d.Kind)
	}
	if out.URL != "" && !strings.HasPrefix(out.URL, "http://") && !strings.HasPrefix(out.URL, "https://") {
		return nil, errors.New("交付物的链接只能是 http 或 https")
	}
	if out.Summary == "" {
		out.Summary = out.Kind
	}
	return out, nil
}

// BoardItem is one card on the board view, with its column.
type BoardItem struct {
	QueueLabel string `json:"queueLabel,omitempty"`
	board.Card
	Column       string `json:"column"`
	AssigneeName string `json:"assigneeName"`
	// ReadOnly rows are tasks of the task panel (Index's, plugins'): on
	// the board, not reassignable there (design 3).
	ReadOnly bool   `json:"readOnly,omitempty"`
	Plugin   string `json:"plugin,omitempty"`
	// DeviceLabel is the card's device tag (the hand's device, 停止中 while
	// a stop waits); CanStop and CanSwitch say whether 停止 and 换一台 are
	// available now (ADR 0012 design 4).
	DeviceLabel string `json:"deviceLabel,omitempty"`
	CanStop     bool   `json:"canStop,omitempty"`
	CanSwitch   bool   `json:"canSwitch,omitempty"`
	// Sessions are the executor sessions the card's hands ran: the open
	// hand's, and here those of hands closed since (handRuns). They are
	// the card's work, its one row on the board, gone from it once the
	// user deleted them all.
	Sessions []board.HandExec `json:"sessions,omitempty"`
}

func boardItem(c board.Card, name string) BoardItem {
	it := BoardItem{Card: c, Column: c.Column(), AssigneeName: name, DeviceLabel: c.Label()}
	if c.Hand != nil {
		it.Sessions = slices.Clone(c.Hand.Executors)
		it.CanStop = c.Hand.State != board.HandStopping
		it.CanSwitch = c.Hand.State == board.HandOpen
		if c.Hand.State == board.HandStopping {
			it.Column = board.ColDoing // 停止中 stays out of 等你 until confirmed
		}
	}
	return it
}

// BoardView is the whole board: cards here and on the other devices, then
// the task panel's own rows.
func (a *App) BoardView() []BoardItem {
	names := map[string]string{}
	for _, c := range a.Contacts() {
		names[c.Home+"/"+c.ID] = c.Name
		if c.ID == bots.IndexID {
			names[bots.IndexID] = c.Name
		}
	}
	name := func(c board.Card) string {
		if c.Assignee == bots.IndexID {
			return names[bots.IndexID]
		}
		if n := names[c.Home+"/"+c.Assignee]; n != "" {
			return n
		}
		return c.Assignee
	}
	var out []BoardItem
	queues := a.cardQueueLabels()
	ran := a.handRuns()
	seen := map[string]bool{}
	for _, c := range a.allLocalCards() {
		seen[c.ID] = true
		it := boardItem(c, name(c))
		if isOrchestrationCard(c) {
			it.AssigneeName, it.ReadOnly = tx("编排"), true
		}
		it.QueueLabel = queues[cardJob(c)]
		for _, g := range ran[c.ID] {
			if g.Plugin == dailyBrain && !a.dailyCardGrant(g, c) {
				continue
			}
			e := board.HandExec{WorkspaceID: g.Workspace, SessionID: g.Session, Executor: g.Runtime}
			if !slices.ContainsFunc(it.Sessions, func(x board.HandExec) bool { return x.WorkspaceID == e.WorkspaceID && x.SessionID == e.SessionID }) {
				it.Sessions = append(it.Sessions, e)
			}
		}
		if c.Assignee == OrgCodeID {
			// The coding bot's organisation instance: no contact, its
			// profile card read-only (design 8).
			it.AssigneeName, it.ReadOnly = OrgCodeName, true
		}
		out = append(out, it)
	}
	a.bots.mu.Lock()
	for d, p := range a.bots.peers {
		for _, c := range p.Cards {
			if seen[c.ID] || (isOrgBot(c.Assignee) && !a.orgCaller(d, p.OrgClaim)) {
				continue
			}
			seen[c.ID] = true
			c.Home = d
			it := boardItem(c, "")
			if isOrchestrationCard(c) {
				it.AssigneeName, it.ReadOnly = tx("编排"), true
			} else if c.Assignee == OrgCodeID {
				it.AssigneeName, it.ReadOnly = OrgCodeName, true
			}
			out = append(out, it)
		}
	}
	a.bots.mu.Unlock()
	for i := range out {
		if out[i].AssigneeName == "" {
			out[i].AssigneeName = name(out[i].Card)
		}
	}
	adopted := map[string]bool{}
	for _, c := range a.allLocalCards() {
		if c.AdoptKey != "" {
			adopted[c.ID], adopted[c.AdoptKey] = true, true
		}
	}
	for _, t := range a.PanelTasks() {
		if t.Plugin == BoardPlugin || adopted[t.ID] {
			continue
		}
		if t.Plugin == OrchestrationPlugin && (seen[t.ID] || seen[t.ParentID]) {
			continue // an orchestration card, or a gate already on its task card
		}
		c := board.Card{ID: t.ID, Title: t.Title, State: t.State, Origin: t.Origin, WorkspaceID: t.WorkspaceID, Worktree: t.Worktree, Assignee: bots.IndexID, Home: a.Identity.ID}
		out = append(out, BoardItem{Card: c, Column: board.Column(t.State), AssigneeName: names[bots.IndexID], ReadOnly: true, Plugin: t.Plugin})
	}
	return out
}

// boardPanelTasks are the workspace cards kept here as task panel rows.
func (a *App) boardPanelTasks() []PanelTask {
	cards, _ := a.Board.List()
	a.orch.watch.Lock()
	orchRows := map[string]PanelTask{}
	for _, r := range a.orch.rows {
		orchRows[r.ID] = r
	}
	var gateRows []PanelTask
	for _, r := range a.orch.rows {
		if strings.HasPrefix(r.ID, "gate_") {
			gateRows = append(gateRows, r)
		}
	}
	a.orch.watch.Unlock()
	var out []PanelTask
	for _, c := range cards {
		if isOrchestrationCard(c) {
			var t PanelTask
			if row, ok := orchRows[c.ID]; ok {
				t = row
			} else {
				t = PanelTask{PanelTask: sidecar.PanelTask{Detail: c.Note, WorkspaceID: c.WorkspaceID, Worktree: c.Worktree}}
			}
			t.Plugin = OrchestrationPlugin
			t.Origin, t.WorkspaceID, t.Worktree = c.Origin, c.WorkspaceID, c.Worktree
			t.ID, t.Title, t.State = c.ID, c.Title, c.State
			if c.ParentID == "" {
				if !board.Terminal(c.State) {
					t.Actions = []sidecar.PanelAction{{ID: "cancel", Label: "取消", Style: "danger"}}
				} else {
					t.Actions = nil
				}
			} else if c.State == board.Waiting && c.Question != "" {
				for _, g := range gateRows {
					if g.ParentID == c.ID && g.State == board.Waiting && len(g.Actions) > 0 {
						t.Actions = append([]sidecar.PanelAction(nil), g.Actions...)
						break
					}
				}
			} else if len(t.Actions) == 0 && !board.Terminal(c.State) {
				t.Actions = []sidecar.PanelAction{{ID: "cancel", Label: "取消", Style: "danger"}}
			}
			out = append(out, t)
			continue
		}
		stalled := a.cardStalled(c)
		if c.WorkspaceID == "" && !stalled {
			continue
		}
		t := PanelTask{Plugin: BoardPlugin, PanelTask: sidecar.PanelTask{
			ID: c.ID, Title: c.Title, State: c.State, Origin: c.Origin, WorkspaceID: c.WorkspaceID, Worktree: c.Worktree,
			Detail: "交给 " + c.Assignee + "（看板卡片）",
		}}
		if c.Deliverable != nil {
			t.Deliverable = &sidecar.Deliverable{Kind: c.Deliverable.Kind, Summary: c.Deliverable.Summary, URL: c.Deliverable.URL, Paths: c.Deliverable.Paths}
		}
		if c.State == board.Waiting && (c.Review || c.AwaitingHand()) {
			t.State = board.Running // under the organisation's review, or waiting for cards it handed on: nothing waits on the owner
		}
		switch c.State {
		case board.Proposed:
			t.Actions = []sidecar.PanelAction{{ID: "dispatch", Label: "派出", Style: "primary"}, {ID: "cancel", Label: "取消"}}
		case board.Queued, board.Planning, board.Running, board.Waiting, board.AwaitingStart:
			t.Actions = []sidecar.PanelAction{{ID: "cancel", Label: "取消", Style: "danger"}}
		}
		if stalled && c.AdoptKey == "" {
			t.Detail = c.Note
			t.Actions = append([]sidecar.PanelAction{{ID: "retry", Label: "重试", Style: "primary"}}, t.Actions...)
		}
		if c.AwaitingHand() {
			// Still the owner's to stop, never to answer: the row says what it waits for.
			t.Actions = []sidecar.PanelAction{{ID: "cancel", Label: "取消", Style: "danger"}}
			t.Detail = a.handWaitDetail(c)
		}
		out = append(out, t)
	}
	return out
}

// botsService is sidecar.BotService.
type botsService struct{ a *App }

func (s botsService) List(context.Context) ([]sidecar.BotInfo, error) { return s.a.BotInfos() }
func (s botsService) Post(_ context.Context, _ string, bot string, item json.RawMessage) error {
	return s.a.botPost(bot, item)
}
func (s botsService) CreateCard(ctx context.Context, _ string, by string, in sidecar.CardInput) (any, error) {
	return s.a.cardsCreate(ctx, by, in)
}
func (s botsService) UpdateCard(ctx context.Context, _ string, u sidecar.CardUpdate) (any, error) {
	return s.a.cardsUpdate(ctx, u)
}
func (s botsService) CheckCard(ctx context.Context, _ string, id, by, verdict, note string) (any, error) {
	if by == "" {
		return nil, errCard("cards.check needs by")
	}
	return s.a.CheckCard(ctx, id, by, verdict, note)
}
func (s botsService) AdoptCard(ctx context.Context, _ string, req sidecar.AdoptCardRequest) (any, error) {
	return s.a.cardsAdopt(ctx, req)
}
func (s botsService) ListCards(_ context.Context, assignee string) (any, error) {
	out := []board.Card{}
	for _, c := range s.a.allLocalCards() {
		if isOrchestrationCard(c) {
			continue // orchestration is nobody's bot work
		}
		if assignee == "" || c.Assignee == assignee {
			out = append(out, c)
		}
	}
	return out, nil
}

// ---- schedule triggers

// fireSchedules makes the cards of local bots' schedule triggers that came
// due (design 1: at the time, a card given to the bot itself). A trigger
// seen for the first time starts counting from now; times missed while
// Alcove was closed fire once. The organisation's bots fire too, as org:<id>
// (their cards go to the organisation's board); the member's own bots the
// policy turned off do not.
func (a *App) fireSchedules(ctx context.Context) {
	own, _ := a.Bots.List()
	pol := a.botPolicy()
	var list []bots.Bot
	for _, b := range own {
		if !a.ownBotsOff(b) {
			list = append(list, b)
		}
	}
	for _, b := range a.orgLocalBots(pol) {
		if b.ID != OrgCodeID {
			list = append(list, b)
		}
	}
	// Index has no bot folder: her automations are kept beside the board.
	if trs := a.indexTriggers(); len(trs) > 0 {
		list = append(list, bots.Bot{Def: bots.Def{ID: bots.IndexID, Triggers: trs}})
	}
	a.pumpAutomations(ctx, list)
	now := a.now()
	changed := false
	for _, b := range list {
		release, ok := a.holdListedBot(b)
		if !ok {
			continue
		}
		a.pumpPatrol(ctx, b, now)
		for i, tr := range b.Triggers {
			if tr.Kind != "schedule" || tr.LocalRule != "" {
				continue
			}
			key := fmt.Sprintf("%s#%d#%s#%s", b.ID, i, tr.Cron, tr.TZ)
			a.bots.mu.Lock()
			last, seen := a.bots.fired[key]
			// A paused automation counts from when it is turned on again,
			// so what it missed while paused does not fire then.
			if !seen || tr.Paused {
				a.bots.fired[key] = now
				changed = true
			}
			a.bots.mu.Unlock()
			if seen && tr.Paused {
				continue
			}
			if !seen {
				continue
			}
			cr, err := bots.ParseCron(tr.Cron, tr.TZ)
			if err != nil {
				continue
			}
			next := cr.Next(last)
			if next.IsZero() || next.After(now) {
				continue
			}
			c := scheduleCard(b.ID, tr, "原定 "+next.Format(time.RFC3339))
			c.ID = scheduleOccurrence(key, next)
			if _, err := a.storeCard(context.Background(), c); err != nil {
				a.pluginLog("host", "warn", "schedule card of "+b.ID+": "+err.Error())
				continue
			}
			a.bots.mu.Lock()
			a.bots.fired[key] = now
			a.bots.mu.Unlock()
			changed = true
		}
		release()
	}
	if changed {
		a.bots.mu.Lock()
		_ = fsutil.WriteJSON(filepath.Join(a.Layout.Root, "board", "schedule.json"), a.bots.fired, 0o600)
		a.bots.mu.Unlock()
	}
}

// PumpBots runs one round of the pump now (for the window's "retry" and
// tests).
func (a *App) PumpBots(ctx context.Context) { a.pumpBots(ctx) }

// localCards are the owner's cards kept here, for every peer's snapshot:
// none of an organisation's bot, whichever store it is in (withOrg adds
// those for the member's devices).
func (a *App) localCards() []board.Card {
	list, _ := a.Board.List()
	var out []board.Card
	for _, c := range list {
		if !c.Pending && !isOrgBot(c.Assignee) {
			out = append(out, c)
		}
	}
	return out
}

// orgHomeCards are the organisation's cards whose home is here, for the
// member's devices: not those waiting for (or refused by) another home.
func (a *App) orgHomeCards() []board.Card {
	list, _ := a.OrgBoard.List()
	var out []board.Card
	for _, c := range list {
		if !c.Pending && (c.Home == "" || c.Home == a.Identity.ID) {
			out = append(out, c)
		}
	}
	return out
}

// remoteBotHistory is remote.bot.history on the bot's home: returns the
// bot's conversation messages so a phone or remote controller can read them.
func (a *App) remoteBotHistory(peer string, req mesh.BotHistoryRequest) (any, error) {
	if isOrgBot(req.BotID) && !a.orgCaller(peer, req.OrgClaim) {
		return nil, errCard("组织的 bot 只和同一个组织的设备往来")
	}
	if _, ok := a.localBot(req.BotID); !ok {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("bot %q 不在这台设备上", req.BotID)}
	}
	conv, err := a.conversation(a.Identity.ID, req.BotID)
	if err != nil {
		return nil, err
	}
	return botHistoryPage(req, conv.Messages), nil
}

// botHistoryPage preserves the old response size for older clients. A cursor
// that has aged out has no predecessors left; never loop back to page one.
func botHistoryPage(req mesh.BotHistoryRequest, msgs []bots.Message) mesh.BotHistoryResponse {
	if req.Before != "" {
		end := slices.IndexFunc(msgs, func(m bots.Message) bool { return m.ID == req.Before })
		msgs = msgs[:max(0, end)]
	}
	limit := req.Limit
	if limit <= 0 || limit > bots.MaxMessages {
		limit = bots.MaxMessages
	}
	start := max(0, len(msgs)-limit)
	return mesh.BotHistoryResponse{BotID: req.BotID, Messages: append([]bots.Message{}, msgs[start:]...), HasMore: start > 0}
}

// remoteBotSend is remote.bot.send on the bot's home: the message joins
// the conversation here (and every connected device's) and goes to the
// brain; the sender marks it sent once this answers.
func (a *App) remoteBotSend(ctx context.Context, peer string, req mesh.BotSendRequest) (any, error) {
	defer a.useBot(req.BotID)()
	if isOrgBot(req.BotID) && !a.orgCaller(peer, req.OrgClaim) {
		return nil, errCard("组织的 bot 只和同一个组织的设备往来")
	}
	if _, ok := a.localBot(req.BotID); !ok {
		why := fmt.Sprintf("bot %q 不在这台设备上", req.BotID)
		if b, err := a.Bots.Get(req.BotID); err == nil && a.ownBotsOff(b) {
			why = disabledWhy
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: why}
	}
	if err := a.beforeBotRemoval(req.BotID, req.TS); err != nil {
		return nil, err
	}
	ts := req.TS
	if ts.IsZero() {
		ts = a.now()
	}
	isNew, err := a.upsertMessage(a.Identity.ID, req.BotID, bots.Message{ID: req.ID, From: "me", Kind: "message", Text: req.Text, TS: ts, Status: "queued"})
	if err != nil {
		return nil, err
	}
	if isNew {
		a.broadcastBotMessage(req.BotID, bots.Message{ID: req.ID, From: "me", Kind: "message", Text: req.Text, TS: ts})
		a.deliverInput(ctx, req.BotID, req.ID, req.Text, ts)
		a.botsChanged()
	}
	return map[string]bool{"accepted": true}, nil
}

// remoteCardCreate is remote.card.create on the assignee's home: the
// board's rules again here, with the depth the caller worked out.
func (a *App) remoteCardCreate(ctx context.Context, peer string, req mesh.CardCreateRequest) (any, error) {
	if req.Origin == orchCardOrigin {
		return nil, errCard("「%s」是编排卡片自己的来源，不能由别的设备创建", orchCardOrigin)
	}
	if len(req.Needs) > 0 {
		return nil, errCard("跨设备的卡片暂不支持依赖")
	}
	if err := board.CheckUserWords(req.UserWords); err != nil {
		return nil, errCard("%v", err)
	}
	if store, c, ok := a.cardStore(req.ID); ok {
		// The idempotent answer is the card itself: an organisation's card
		// only for the member's devices, as everywhere else.
		if (store == a.OrgBoard || isOrgBot(c.Assignee)) && !a.orgCaller(peer, req.OrgClaim) {
			return nil, errCard("组织的 bot 只接同一个组织的设备上手动派的卡")
		}
		return c, nil
	}
	defer a.useBot(req.Assignee)()
	if err := a.beforeBotRemoval(req.Assignee, req.At); err != nil {
		return nil, err
	}
	if err := board.CheckText(req.Title, req.Body); err != nil {
		return nil, errCard("%v", err)
	}
	to, ok := a.findContact(req.Assignee, a.Identity.ID)
	if !ok || to.Home != a.Identity.ID {
		return nil, errCard("bot %q 不在这台设备上", req.Assignee)
	}
	if to.Status == "disabled" {
		return nil, errCard("%s", disabledWhy)
	}
	// The organisation's bots take the owner's cards from the member's
	// devices in the same organisation (the coding bot's instance is no
	// contact, so none of its cards come this way).
	if isOrgBot(to.ID) && (!a.orgCaller(peer, req.OrgClaim) || (req.Origin != "" && req.Origin != "me")) {
		return nil, errCard("组织的 bot 只接同一个组织的设备上手动派的卡")
	}
	depth := max(req.Depth, 1)
	if req.ParentID != "" {
		if parent, ok := a.findCard(req.ParentID); ok {
			if isOrchestrationCard(parent) {
				return nil, errCard("编排卡片不能作为父卡片：普通卡片不能挂在编排任务下")
			}
			if parent.Project != nil {
				return nil, errCard("%s", noIssueChild)
			}
			depth = max(depth, parent.Depth+1)
		}
	}
	if depth > board.MaxDepth {
		return nil, errCard("depth: 卡片链最多 %d 层", board.MaxDepth)
	}
	state := board.Queued
	if strings.HasPrefix(req.Origin, "bot:") {
		state = board.Proposed
	}
	if req.Origin == "" {
		req.Origin = "me"
	}
	return a.storeCard(ctx, board.Card{ID: req.ID, Title: strings.TrimSpace(req.Title), Body: req.Body, UserWords: req.UserWords, Assignee: to.ID, Home: a.Identity.ID,
		FromPeer: true, Origin: req.Origin, ParentID: req.ParentID, Depth: depth, WorkspaceID: req.WorkspaceID, Device: req.Device, Due: req.Due, State: state})
}

// botStores are the bots' stores and the UI's hooks for them, kept on App.
type botStores struct {
	// Bots is the bot registry, Board the cards kept here, Chats the
	// conversations with bots as this device shows them (ADR 0012).
	Bots  *bots.Store
	Board *board.Store
	Chats *bots.Chats
	// Workshop is 造 bot's draft area; maker its interviews and trials
	// (botmaker.go).
	Workshop *bots.Workshop
	// OrgBots, OrgBoard and OrgChats are the organisation's bots, their
	// cards and conversations, under bot-org/ (botshare.go); imports and
	// orgIncoming are the packages waiting on the add-contact page.
	OrgBots     *bots.Store
	OrgBoard    *board.Store
	OrgChats    *bots.Chats
	imports     *bots.Workshop
	orgIncoming *bots.Workshop
	// OnBots is called after contacts, conversations, cards or the banners
	// of bots working on this device changed (the UI's redraw hook); set
	// it before Start.
	OnBots func()
	// OnBotDraft is called as a bot whose home is here writes a reply
	// (botlive.go): the draft so far, nil once it is over. Calls come in
	// order, one at a time; it must not block or call back into the app.
	OnBotDraft func(bot string, d *BotDraft)
}

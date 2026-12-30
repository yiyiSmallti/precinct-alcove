package shell

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/stoneface"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Plugin pages (PRD 3.4, SPEC 3.2): the unified 插件 page (PagePlugins)
// managing installed and available plugins together, one page per plugin with
// its declarative settings pages, a settings page of its own when a sidebar
// item opens it ("view:<plugin>#<id>"), and the conversation view of each
// plugin that holds inbox.
const (
	PagePlugins = "plugins"
	pagePlugin  = "plugin:"
	pageInbox   = "inbox:"
	pageView    = "view:"
	// marketPlugin ships with Alcove and carries the plugin market page.
	marketPlugin = "@precinct/dovetail"
)

// sidecarCalls is what the shell asks of running sidecars: App.Sidecars, or
// a fake in tests.
type sidecarCalls interface {
	UIAction(ctx context.Context, plugin, contributionID, action string, payload json.RawMessage) error
	InboxInputFiles(ctx context.Context, plugin, id, text string, ts time.Time, files []sidecar.InboxFile) error
}

// callTimeout bounds one call into a sidecar from the UI.
const callTimeout = 15 * time.Second

// hostCalls sends a window's plugin calls to the resident host it shows
// (ADR 0017 第 2 期): its plugins run there.
type hostCalls struct{ s *Shell }

func (h hostCalls) call(ctx context.Context, method string, params any) error {
	id := h.s.HostID()
	rc, err := h.s.App.Mesh.Connect(ctx, id)
	if err != nil {
		return err
	}
	return rc.Call(ctx, method, params, nil)
}

func (h hostCalls) UIAction(ctx context.Context, plugin, contributionID, action string, payload json.RawMessage) error {
	return h.call(ctx, mesh.MethodPluginUIAction, mesh.PluginUIActionRequest{Plugin: plugin, Contribution: contributionID, Action: action, Payload: payload})
}

func (h hostCalls) InboxInputFiles(ctx context.Context, plugin, id, text string, ts time.Time, files []sidecar.InboxFile) error {
	return h.call(ctx, mesh.MethodPluginInbox, mesh.PluginInboxRequest{Plugin: plugin, ID: id, Text: text, At: ts, Files: files})
}

// setPluginSecret keeps a plugin form's secret where the plugin runs: in
// the resident host's store for a window attached to one.
func (s *Shell) setPluginSecret(plugin, name string, value []byte) (string, error) {
	if s.HostID() == "" {
		return s.App.SetPluginSecret(plugin, name, value)
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	rc, err := s.App.Mesh.Connect(ctx, s.HostID())
	if err != nil {
		return "", err
	}
	var res struct {
		Ref string `json:"ref"`
	}
	err = rc.Call(ctx, mesh.MethodPluginSecretSet, mesh.PluginSecretRequest{Plugin: plugin, Name: name, Value: value}, &res)
	return res.Ref, err
}

// hostPreparePlugin has the resident host check the package at path; the
// token names the snapshot it keeps.
func (s *Shell) hostPreparePlugin(path string) (*host.Plan, string, error) {
	return s.hostPrepare(mesh.PluginPrepareRequest{Path: path})
}

func (s *Shell) hostPrepare(req mesh.PluginPrepareRequest) (*host.Plan, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rc, err := s.App.Mesh.Connect(ctx, s.HostID())
	if err != nil {
		return nil, "", err
	}
	var res mesh.PluginPrepared
	if err := rc.Call(ctx, mesh.MethodPluginPrepareFile, req, &res); err != nil {
		return nil, "", err
	}
	return &res.Plan, res.Token, nil
}

func (s *Shell) calls() sidecarCalls {
	if s.sidecarCalls != nil {
		return s.sidecarCalls
	}
	return s.App.Sidecars
}

// pluginsState is the plugin part of the shell's state.
type pluginsState struct {
	ext      extensionState
	plugins  []host.Installed
	sidecars map[string]sidecar.Status
	plan     *host.Plan // checked package waiting for the user's yes
	planBusy bool       // checking or installing
	planErr  string
	// planSource is the package file the user picked for plan; planHost the
	// resident host that checked it, which installs it ("" for this one).
	planSource string
	planHost   string
	planToken  string // the host's name of its snapshot of plan
	// planFrom is the market that asked for plan (plugin_install), "" for
	// a file the user picked; planAnswer takes the user's answer to it.
	planFrom   string
	planAnswer chan bool
	background bool            // an installed plugin holds background
	confirm    string          // plugin whose uninstall waits for a second click
	busy       map[string]bool // plugin → uninstall or restart running
	permOpen   map[string]bool // plugin → permissions drawer expanded in pluginView
	forms      map[string]*settingsForm
	chats      map[string]*chat
	chatGen    int                     // the newest chat's gen
	cards      map[string]*contribCard // card contributions, by plugin#id
	avatars    map[string]*ui.Bitmap   // alcove.avatar of installed plugins, by name
	taskAsks   []*taskAsk              // workspace task requests waiting for the user
	// Where pluginView's back crumb returns; empty returns to 插件 (openPlugins).
	pluginBackPage string
	pluginBackTab  int
	pluginBackName string
	// pluginFilter filters the unified 插件 page: 0=全部, 1=已安装, 2=未安装.
	pluginFilter int
	// marketSrc shows the market page's index source, behind its gear.
	marketSrc   bool
	pluginCheck *pluginUpdateCheck
	// flowMenu holds a flow page's ⋯ open: its sections placed "menu" (改派、
	// 关闭 Issue) wait there rather than in the page's aside.
	flowMenu bool
}

func (s *Shell) openPluginFrom(name, backPage string, backTab int, backLabel string) {
	s.pluginBackPage, s.pluginBackTab, s.pluginBackName = backPage, backTab, backLabel
	s.page = pagePlugin + name
}

// contribCard is a card contribution (ui.register type card) with its
// click state.
type contribCard struct {
	raw  string
	item *inboxItem
}

// chat is one plugin's conversation view: what the plugin posted and what
// the user typed, in arrival order.
type chat struct {
	visit   botVisit
	next    nextPrompt
	reader  chatReader
	editor  chatEditor
	doc     *chatDocument
	input   string
	entries []*chatEntry
	byID    map[string]*chatEntry // plugin items by id
	// waiting is when the plugin last took an input of the user's with no
	// item from it since: the view shows it is working on a reply, for at
	// most replyWait (it may decide an input needs none).
	waiting time.Time
	// attached are the files picked for the next input (the assistant's
	// view only), sent with it.
	attached []sidecar.InboxFile
	saved    int // versions handed to the app to store
	gen      int // which chat this is: an uninstall drops saves of earlier ones
	// unread counts the items that came while the view was not shown.
	unread   int
	toLatest bool // explicit open or send, even if already reading this chat
}

// replyWait is how long the conversation view shows a plugin working on
// a reply after taking an input.
const replyWait = 3 * time.Minute

type chatEntry struct {
	item *inboxItem // from the plugin
	out  *outgoing  // typed by the user
}

// inboxItem is one inbox.post item (SPEC 3.2).
type inboxItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // message | card
	Text    string `json:"text"`
	TS      string `json:"ts"`
	ReplyTo string `json:"replyTo"`
	Card    *card  `json:"card"`
	// Issue is the organisation's Issue the item is about, if any.
	Issue *sidecar.IssueRef `json:"issue,omitempty"`
	busy  string            // action id being sent
	err   string
}

type card struct {
	Title   string       `json:"title"`
	Body    string       `json:"body"`
	Actions []cardAction `json:"actions"`
}

// reminder reports whether a card is a reminder: the ways to put it off are
// its own actions. The window draws the clock for it, so the words of the
// card carry no picture of their own.
func (c *card) reminder() bool {
	if c == nil {
		return false
	}
	for _, a := range c.Actions {
		if strings.HasPrefix(a.ID, "snooze:") {
			return true
		}
	}
	return false
}

type cardAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style"` // primary | danger
}

// outgoing is one input of the user's: sent until the plugin acknowledges
// it, resent under the same id when its sidecar comes back.
type outgoing struct {
	id    string
	text  string
	files []sidecar.InboxFile
	ts    time.Time
	state outState
}

type outState int

const (
	outSending outState = iota
	outDelivered
	outFailed // shown as 未送达
)

func (s *Shell) chat(plugin string) *chat {
	c := s.chats[plugin]
	if c == nil {
		s.chatGen++
		c = &chat{byID: map[string]*chatEntry{}, gen: s.chatGen}
		s.chats[plugin] = c
		if s.App != nil {
			c.restore(s.App.LoadInbox(plugin))
		}
	}
	return c
}

// maxSavedEntries is how much of a conversation view is kept across
// restarts.
const maxSavedEntries = 300

type savedEntry struct {
	Item *inboxItem `json:"item,omitempty"`
	Out  *savedOut  `json:"out,omitempty"`
}

type savedOut struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	TS        time.Time `json:"ts"`
	Delivered bool      `json:"delivered,omitempty"`
	// Files are the attachments' paths and names, sent again with a resend.
	Files []sidecar.InboxFile `json:"files,omitempty"`
}

// restore reads a saved view. Cards come back without their buttons: the
// plugin that still waits on one posts it again. Inputs never
// acknowledged are sent again once the plugin runs.
func (c *chat) restore(data []byte) {
	var saved []savedEntry
	if len(data) == 0 || json.Unmarshal(data, &saved) != nil {
		return
	}
	for _, e := range saved {
		switch {
		case e.Item != nil:
			if e.Item.Card != nil {
				e.Item.Card.Actions = nil
			}
			ce := &chatEntry{item: e.Item}
			c.byID[e.Item.ID] = ce
			c.entries = append(c.entries, ce)
		case e.Out != nil:
			o := &outgoing{id: e.Out.ID, text: e.Out.Text, files: e.Out.Files, ts: e.Out.TS, state: outFailed}
			if e.Out.Delivered {
				o.state = outDelivered
			}
			c.entries = append(c.entries, &chatEntry{out: o})
		}
	}
}

// save hands the view to the app to store (under mu).
func (s *Shell) saveChat(plugin string, c *chat) {
	c.doc = nil
	if s.App == nil {
		return
	}
	entries := c.entries
	limit := maxSavedEntries
	if plugin == s.assistantPlugin() {
		limit = bots.DirectHistory
	}
	saved := make([]savedEntry, 0, min(limit, len(entries)))
	for i, e := range entries {
		if i < len(entries)-limit && (e.out == nil || e.out.state == outDelivered) {
			continue
		}
		if e.item != nil {
			saved = append(saved, savedEntry{Item: e.item})
		} else {
			saved = append(saved, savedEntry{Out: &savedOut{ID: e.out.id, Text: e.out.text, TS: e.out.ts, Delivered: e.out.state == outDelivered, Files: e.out.files}})
		}
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return
	}
	c.saved++
	seq := c.saved
	s.inboxSaves.Add(1)
	go func() {
		defer s.inboxSaves.Done()
		s.App.SaveInbox(plugin, c.gen, seq, data)
	}()
}

// Inbox is the sidecars' inbox.post: it shows item in the plugin's
// conversation view; a repeated id replaces the earlier item in place.
func (s *Shell) Inbox(plugin string, raw json.RawMessage) error {
	var it inboxItem
	if err := json.Unmarshal(raw, &it); err != nil {
		return err
	}
	switch it.Kind {
	case "message":
	case "card":
		if it.Card == nil {
			return errors.New("inbox card item needs card")
		}
	default:
		return fmt.Errorf("unknown inbox item kind %q", it.Kind)
	}
	s.post(func() {
		c := s.chat(plugin)
		defer s.saveChat(plugin, c)
		if e := c.byID[it.ID]; e != nil {
			e.item = &it
			return
		}
		e := &chatEntry{item: &it}
		c.byID[it.ID] = e
		c.entries = append(c.entries, e)
		c.waiting = time.Time{}
		s.noteNew(plugin, c, &it)
	})
	return nil
}

// noteNew counts a new item as unread unless its view is shown, and
// notifies unless the user is looking at it.
func (s *Shell) noteNew(plugin string, c *chat, it *inboxItem) {
	shown := s.page == pageInbox+plugin
	if !shown {
		c.unread++
		s.badge()
	}
	cat := notifCategoryGeneral
	subtitle, body := "", it.Text
	if it.Card != nil {
		subtitle, body = it.Card.Title, it.Card.Body
		if len(it.Card.Actions) > 0 {
			cat = notifCategoryWaiting
		}
	}
	tell := func(shown bool) {
		s.deliverPluginNotification(cat, plugin, s.pluginTitle(plugin), plainText(subtitle, 60), plainText(body, 200), shown)
	}
	issue := it.Issue
	if s.App == nil || issue == nil || issue.ID == "" {
		tell(shown)
		return
	}
	tellIssue := func(shown bool) {
		s.App.IssueTold(issue.ID, issue.Step)
		tell(shown)
	}
	// Index on an organisation's Issue: what its bot's card tells, or what
	// was told a moment ago, is not told again (app.IssueHeard). Buttons to
	// press are always told.
	switch {
	case cat == notifCategoryWaiting:
		tellIssue(shown)
	case s.App.IssueHeard(*issue):
	case issue.Step == "" && s.issueCard(issue.ID):
		time.AfterFunc(issueHold, func() {
			s.post(func() {
				shown := s.page == pageInbox+plugin
				if read := !shown && c.unread == 0; !read && !s.App.IssueHeard(*issue) {
					tellIssue(shown)
				}
			})
		})
	default:
		tellIssue(shown)
	}
}

// issueHold is app.IssueHold, shorter in tests.
var issueHold = app.IssueHold

// issueCard reports whether a bot's card, here or on another of the user's
// devices, works on the organisation's Issue, or did until a moment ago.
func (s *Shell) issueCard(issue string) bool {
	for i := range s.bots.board {
		it := &s.bots.board[i]
		if it.Plugin == "" && it.Project != nil && it.Project.IssueID == issue && !strings.HasPrefix(it.Assignee, "org:") &&
			(!board.Terminal(it.State) || s.nowTime().Sub(it.UpdatedAt) < issueHold) {
			return true
		}
	}
	return false
}

// markRead clears plugin's unread count; its view is shown.
func (s *Shell) markRead(plugin string) {
	if c := s.chats[plugin]; c != nil && c.unread > 0 {
		c.unread = 0
		s.badge()
	}
}

func (s *Shell) unread(plugin string) int {
	if c := s.chats[plugin]; c != nil {
		return c.unread
	}
	return 0
}

// badge shows the unread total on the app icon.
func (s *Shell) badge() {
	s.syncDockBadge(true)
}

// OpenPlugin shows plugin's page (an alcove:// link for it was opened),
// after raise brings the window to the front.
func (s *Shell) OpenPlugin(plugin string, raise func()) {
	s.post(func() {
		if raise != nil {
			raise()
		}
		if _, ok := s.installed(plugin); ok {
			s.page = pagePlugin + plugin
		}
	})
}

// OpenInbox shows plugin's conversation view (a notification was clicked),
// or the bot's conversation a bot page names.
func (s *Shell) OpenInbox(plugin string) {
	s.post(func() { s.openInboxLocked(plugin) })
}

// openInboxLocked is OpenInbox on the UI thread, s.mu held.
func (s *Shell) openInboxLocked(plugin string) {
	if plugin == waitingNote {
		s.page = PageWaiting
		return
	}
	if plugin == trialNote {
		s.openNotificationSettings()
		return
	}
	if strings.HasPrefix(plugin, pageBot) {
		if ct, ok := s.contact(plugin); ok {
			s.openBotHistory(ct)
		} else {
			s.page = plugin
			s.loadContacts()
		}
		return
	}
	if strings.HasPrefix(plugin, pageRoom) {
		s.page = plugin
		s.loadContacts()
		return
	}
	if _, ok := s.installed(plugin); ok {
		if plugin == s.assistantPlugin() {
			s.chat(plugin).visit.history = true
			s.chat(plugin).toLatest = true
		}
		s.page = pageInbox + plugin
	}
}

// plainText is markdown as one line of text, at most n runes.
func plainText(md string, n int) string {
	r := strings.NewReplacer("**", "", "__", "", "`", "", "#", "")
	out := strings.Join(strings.Fields(r.Replace(md)), " ")
	if rs := []rune(out); len(rs) > n {
		out = string(rs[:n]) + "…"
	}
	return out
}

// OnSidecarState is the sidecar manager's state hook. A sidecar coming back
// gets the inputs it never acknowledged again.
func (s *Shell) OnSidecarState(name string, st sidecar.Status) {
	s.post(func() {
		s.sidecars[name] = st
		if st.State != sidecar.Running {
			if c := s.chats[name]; c != nil {
				c.waiting = time.Time{} // a stopped plugin replies to nothing
			}
			return
		}
		c := s.chats[name]
		if c == nil && s.App != nil && len(s.App.LoadInbox(name)) > 0 {
			c = s.chat(name) // inputs saved before a restart go out too
		}
		if c != nil {
			for _, e := range c.entries {
				if e.out != nil && e.out.state == outFailed {
					s.deliver(name, e.out)
				}
			}
		}
	})
}

func newID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// sendInbox sends what the user typed in a plugin's conversation view.
func (s *Shell) sendInbox(plugin string, c *chat, text string) {
	o := &outgoing{id: newID(), text: text, files: c.attached, ts: time.Now()}
	c.attached = nil
	c.entries = append(c.entries, &chatEntry{out: o})
	if plugin == s.assistantPlugin() && !s.chatPrefs().KeepPlaceOnSend {
		c.toLatest = true
	}
	s.saveChat(plugin, c)
	if s.App != nil && plugin == s.assistantPlugin() {
		s.App.RecordInboxInput(plugin, o.id, o.text, o.ts, o.files)
	}
	s.deliver(plugin, o)
}

// InboxSent shows a message another device sent to the assistant in the
// window's conversation view, as if it had been typed here.
func (s *Shell) InboxSent(plugin, id, text string, ts time.Time, files []sidecar.InboxFile) {
	if s.App == nil {
		return
	}
	s.post(func() {
		c := s.chat(plugin)
		for _, e := range c.entries {
			if e.out != nil && e.out.id == id {
				return
			}
		}
		o := &outgoing{id: id, text: text, files: files, ts: ts, state: outDelivered}
		c.entries = append(c.entries, &chatEntry{out: o})
		c.waiting = time.Now()
		s.saveChat(plugin, c)
	})
}

// deliver (under mu) sends o and records the outcome. The plugin treats a
// repeated id as handled, so sending again is always safe.
func (s *Shell) deliver(plugin string, o *outgoing) {
	o.state = outSending
	ch := s.chat(plugin)
	calls := s.calls()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		err := calls.InboxInputFiles(ctx, plugin, o.id, o.text, o.ts, o.files)
		cancel()
		s.post(func() {
			if err != nil {
				o.state = outFailed
				return
			}
			o.state = outDelivered
			for _, f := range o.files {
				s.releaseImage(f.Path)
			}
			if s.App != nil && plugin == s.assistantPlugin() {
				s.App.MarkInboxInputDelivered(plugin, o.id)
			}
			s.saveChat(plugin, ch)
			ch.waiting = time.Now()
			// Redraw when the wait runs out, to drop the indicator.
			time.AfterFunc(replyWait, func() { s.post(func() {}) })
		})
	}()
}

// cardAction forwards a click on an inbox card's button.
func (s *Shell) cardAction(plugin string, it *inboxItem, action string) {
	it.busy, it.err = action, ""
	calls := s.calls()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		err := calls.UIAction(ctx, plugin, it.ID, action, json.RawMessage(`{}`))
		cancel()
		s.post(func() {
			it.busy = ""
			if err != nil {
				it.err = describe(err)
			}
		})
	}()
}

// reloadPlugins reads the install records and sidecar states.
func (s *Shell) reloadPlugins() {
	recs, err := s.App.Plugins.List()
	sort.Slice(recs, func(i, j int) bool { return recs[i].Name < recs[j].Name })
	avatars := map[string]*ui.Bitmap{}
	for _, r := range recs {
		if p := s.App.Plugins.AvatarPath(r); p != "" && !r.Incomplete {
			if data, err := os.ReadFile(p); err == nil {
				if b, err := ui.DecodeBitmap(data); err == nil {
					avatars[r.Name] = b
				}
			}
		}
	}
	st := map[string]sidecar.Status{}
	for _, r := range recs {
		if v, ok := s.App.Sidecars.Status(r.Name); ok {
			st[r.Name] = v
		}
	}
	s.postLocalWindow(func() {
		if err != nil {
			s.notice = fmt.Sprintf(tx("无法读取插件列表：%s"), describe(err))
			return
		}
		s.plugins, s.avatars = recs, avatars
		s.retireWebPages()
		for k, v := range st {
			s.sidecars[k] = v
		}
		bg := false
		for _, r := range recs {
			bg = bg || !r.Incomplete && hasCap(r, "background")
		}
		if bg != s.background {
			s.background = bg
			if s.OnBackground != nil {
				s.OnBackground(bg)
			}
		}
	})
}

// maxAttached is how many files one input carries; the assistant keeps at
// most this many.
const maxAttached = 5

func (c *chat) addFile(f sidecar.InboxFile) {
	if len(c.attached) < maxAttached && !slices.ContainsFunc(c.attached, func(a sidecar.InboxFile) bool { return a.Path == f.Path }) {
		c.attached = append(c.attached, f)
	}
}

// attachFiles asks for files to send with the next input of plugin's view.
func (s *Shell) attachFiles(plugin string) {
	if s.PickFiles == nil {
		return
	}
	go func() {
		paths, err := s.PickFiles()
		if err != nil || len(paths) == 0 {
			return
		}
		var files []sidecar.InboxFile
		for _, p := range paths {
			if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
				files = append(files, sidecar.InboxFile{Path: p, Name: filepath.Base(p), Size: info.Size()})
			}
		}
		s.post(func() {
			c := s.chat(plugin)
			for _, f := range files {
				c.addFile(f)
			}
		})
	}()
}

// pickPlugin asks for a package file and checks it.
func (s *Shell) pickPlugin() {
	if s.PickFile == nil {
		return
	}
	go func() {
		path, err := s.PickFile()
		if err != nil || path == "" {
			return
		}
		s.post(func() { s.planBusy, s.planErr = true, "" })
		var plan *host.Plan
		token := ""
		if s.HostID() != "" {
			// Checked by the resident host, against its plugins: it installs it.
			plan, token, err = s.hostPreparePlugin(path)
		} else {
			plan, err = s.App.PreparePlugin(context.Background(), path)
		}
		s.post(func() {
			s.planBusy = false
			s.dropPlan()
			s.plan, s.planSource = plan, path
			if plan != nil && s.hostID != "" { // s.mu is held here (post)
				s.planHost, s.planToken = s.hostID, token
			}
			if err != nil {
				s.planErr = describeInstall(err)
			}
		})
	}()
}

func (s *Shell) cancelPlan() {
	s.dropPlan()
	s.planErr = ""
}

// dropPlan clears the install card: a market's request is declined (the
// app discards its plan), a picked file's plan is discarded.
func (s *Shell) dropPlan() {
	switch {
	case s.planAnswer != nil:
		s.planAnswer <- false
	case s.plan != nil && s.planHost != "":
		// The host keeps the snapshot it checked: it lets it go.
		s.discardHostPlan(s.planHost, s.planToken)
	case s.plan != nil:
		s.App.DiscardPlugin(s.plan)
	}
	s.plan, s.planFrom, s.planAnswer, s.planHost, s.planToken = nil, "", nil, "", ""
}

func (s *Shell) discardHostPlan(hostID, token string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if rc, err := s.App.Mesh.Connect(ctx, hostID); err == nil {
			rc.Call(ctx, mesh.MethodPluginDiscard, map[string]string{"token": token}, nil)
		}
	}()
}

// ConfirmInstall shows a package a plugin market asks to install or update
// in the install card and waits for the user's answer
// (app.Config.ConfirmInstall). A newer request or a picked file replaces
// it, declining it.
func (s *Shell) ConfirmInstall(ctx context.Context, plugin string, plan *host.Plan) bool {
	answer := make(chan bool, 1)
	s.post(func() {
		s.dropPlan()
		s.plan, s.planFrom, s.planAnswer, s.planErr = plan, plugin, answer, ""
	})
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		s.post(func() {
			if s.planAnswer == answer {
				s.plan, s.planFrom, s.planAnswer = nil, "", nil
			}
		})
		return false
	}
}

// PluginsChanged reloads the plugin list after a market or a preinstall
// changed it (app.Config.PluginsChanged).
func (s *Shell) PluginsChanged() { s.reloadPlugins() }

// installPlan installs the checked package (Install discards the plan
// whatever the outcome).
func (s *Shell) installPlan() {
	plan := s.plan
	if plan == nil || !plan.OK() {
		return
	}
	if s.planAnswer != nil {
		// The market's request: the app installs it and the market reports.
		s.planAnswer <- true
		s.plan, s.planFrom, s.planAnswer, s.planErr = nil, "", nil, ""
		return
	}
	s.planBusy, s.planErr = true, ""
	// A window of the resident host: the host installs the package (it
	// checks it again itself); the window's own check only showed it.
	if s.planHost != "" {
		// The host's snapshot, by its digest: what the user saw is what installs.
		token, hostID := s.planToken, s.planHost
		s.planHost, s.planToken = "", ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			var res struct {
				Name string `json:"name"`
			}
			rc, err := s.App.Mesh.Connect(ctx, hostID)
			if err == nil {
				err = rc.Call(ctx, mesh.MethodPluginInstallFile, map[string]string{"token": token}, &res)
			}
			s.post(func() {
				s.planBusy = false
				if s.plan == plan {
					s.plan = nil
				}
				if err != nil {
					s.planErr = describe(err)
					return
				}
				s.refreshActiveRemote()
				s.page = pagePlugin + res.Name
			})
		}()
		return
	}
	// Keep the install card's plan separate from the in-flight install.
	work := *plan
	go func() {
		rec, err := s.App.InstallPlugin(context.Background(), &work)
		s.reloadPlugins()
		s.post(func() {
			s.planBusy = false
			if s.plan == plan {
				s.plan = nil
			}
			if err != nil {
				s.planErr = describeInstall(err)
				return
			}
			s.page = pagePlugin + rec.Name
		})
	}()
}

func (s *Shell) uninstall(name string) {
	s.confirm = ""
	s.busy[name] = true
	if s.isRemote() {
		rc := s.remote.activeClient
		go func() {
			var err error
			if rc != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				err = rc.Call(ctx, mesh.MethodPluginUninstall, mesh.PluginNameRequest{Name: name}, nil)
				cancel()
			}
			s.post(func() {
				delete(s.busy, name)
				if err != nil {
					s.notice = fmt.Sprintf(tx("远程卸载失败：%s"), describe(err))
					return
				}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		err := s.App.UninstallPlugin(context.Background(), name)
		s.reloadPlugins()
		s.post(func() {
			delete(s.busy, name)
			if err != nil {
				s.notice = fmt.Sprintf(tx("卸载失败：%s"), describeInstall(err))
				return
			}
			delete(s.sidecars, name)
			delete(s.chats, name)
			go s.App.DropInbox(name, s.chatGen)
			for k := range s.forms {
				if strings.HasPrefix(k, name+"#") {
					delete(s.forms, k)
				}
			}
			for k := range s.cards {
				if strings.HasPrefix(k, name+"#") {
					delete(s.cards, k)
				}
			}
			if s.page == pagePlugin+name || s.page == pageInbox+name || strings.HasPrefix(s.page, pageView+name+"#") {
				s.openPlugins()
			}
		})
	}()
}

func (s *Shell) restart(name string) {
	s.busy[name] = true
	if s.isRemote() {
		rc := s.remote.activeClient
		go func() {
			var err error
			if rc != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				err = rc.Call(ctx, mesh.MethodPluginRestart, mesh.PluginNameRequest{Name: name}, nil)
				cancel()
			}
			s.post(func() {
				delete(s.busy, name)
				if err != nil {
					s.notice = fmt.Sprintf(tx("远程重启 %s 失败：%s"), s.packageTitle(name), describe(err))
					return
				}
				s.refreshActiveRemote()
			})
		}()
		return
	}
	go func() {
		err := s.App.RestartPlugin(context.Background(), name)
		s.post(func() {
			delete(s.busy, name)
			if err != nil {
				s.notice = fmt.Sprintf(tx("无法启动 %s：%s"), s.packageTitle(name), describe(err))
			}
		})
	}()
}

// describeInstall spells out an install step failure.
func describeInstall(err error) string {
	var se *host.StepError
	if !errors.As(err, &se) {
		return describe(err)
	}
	step := map[string]string{
		"signature": tx("签名校验"), "inspect": tx("读取插件包"), "check": tx("兼容性检查"), "store": tx("保存插件包"),
	}[se.Step]
	if step == "" {
		step = se.Step
	}
	msg := fmt.Sprintf(tx("%s失败：%s"), step, fmt.Sprint(se.Err))
	if se.RolledBack {
		msg += tx("。已回滚，没有留下改动")
	}
	return msg
}

// pluginTitle is the name a plugin goes by in the window: its alcove.title,
// or its package name without the scope.
// pluginTitle names a plugin in the window: Index's assistant by the SOUL's
// name (Charter ADR 0010), others by alcove.title.
func (s *Shell) pluginTitle(name string) string {
	if name != "" && name == s.assistantPlugin() {
		return s.agentName()
	}
	return s.packageTitle(name)
}

// packageTitle is alcove.title, what the plugin page lists a plugin as; a
// first-party plugin without a title goes by the name people know it by
// rather than its package name. Index's assistant is titled by her own name
// alone, the one her conversation, her row in the sidebar and her pages
// carry: the plugin behind her is no second name (Index · 日常助手) for her.
func (s *Shell) packageTitle(name string) string {
	if name != "" && name == s.assistantPlugin() {
		return s.agentName()
	}
	if r, ok := s.installed(name); ok && r.Title != "" {
		return r.Title
	}
	if title := knownPluginNames[name]; title != "" {
		return tx(title)
	}
	return displayName(name)
}

// knownPluginNames are the names first-party plugins go by in the interface,
// for the ones whose package name means nothing to read (dovetail is the
// plugin market to everyone but its package).
var knownPluginNames = map[string]string{
	"@precinct/pstack":   "编码方法", // ui-word: 第一方插件的包名，界面上显示的是编码方法
	"@precinct/cloister": "组织",
	"@precinct/daily":    "日常助手",
	"@precinct/dovetail": "插件市场",
	app.BuiltinSkills:    "Alcove 自带",
}

// assistantPlugin is the plugin that is Index's assistant side, "" when
// none is installed.
func (s *Shell) assistantPlugin() string { return host.Assistant(s.plugins) }

// indexAvatar is Index's picture, a stone like the bots' (the phone app's
// and the site's index-avatar.png are drawn from it), which the assistant
// plugin is shown with whatever its package carries.
func indexAvatar() *ui.Bitmap { return stoneBitmap(stoneface.Index) }

// SoulChanged rereads SOUL.md after a plugin rewrote it.
func (s *Shell) SoulChanged() {
	if s.App == nil {
		return
	}
	soul, err := s.App.Personal.Soul()
	if err != nil {
		return
	}
	s.post(func() {
		// While the window shows another device, s.soul is that device's:
		// the local SOUL goes to the saved local state.
		if s.isRemote() && s.remote.local != nil {
			s.remote.local.soul = soul
			return
		}
		// Unsaved edits in 设置 › SOUL stay: noting the new file as loaded
		// keeps soulSettings from replacing the draft with it.
		if strings.TrimSpace(s.prefs.soulDraft) != strings.TrimSpace(s.prefs.soulLoaded) {
			s.prefs.soulLoaded = soul.Raw
		}
		s.soul = soul
	})
}

// knownPluginTitle is packageTitle where there is no shell at hand: a
// first-party plugin's name in the interface, else its package name.
func knownPluginTitle(pkg string) string {
	if title := knownPluginNames[pkg]; title != "" {
		return tx(title)
	}
	return displayName(pkg)
}

// displayName is a package name without its scope.
func displayName(pkg string) string {
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		return pkg[i+1:]
	}
	return pkg
}

// capNames says in words what each capability lets a plugin do.
var capNames = map[string]string{
	"settings_page":       "在设置里加自己的页面",
	"sidebar_item":        "在「更多页面」里加一个入口",
	"web_page":            "给自己的网页提供数据，处理你在网页里的操作",
	"inbox":               "在对话里给你发消息",
	"background":          "在你不用它的时候也在后台跑",
	"runtime_launch_hook": "在执行者启动前准备好环境变量",
	"workspace_hook":      "知道你新建、打开和删掉了哪些项目",
	"provider_endpoint":   "接入一个模型服务",
	"workspace_session":   "在它自己管的项目里跑任务",
	"workspace_task":      "请你挑一个项目跑它的任务，每次都问你",
	"task_source":         "往任务面板里加卡片，也读你在面板上的改动",
	"session_export":      "读它管的组织工作区里的对话，传到组织的会话仓库（本机先去掉敏感信息）",
	"code_delivery":       "用你本机的 git 凭据把组织的提交推到 Issue 的分支，并读交付状态",
	"deep_link":           "打开 alcove:// 链接",
	"policy_write":        "改策略设置，比如关掉本地执行",
	"plugin_install":      "装和更新插件，每次都问你",
	"browser":             "在 Alcove 的浏览器里开网页、读网页、替你点，你能看到也能随时接手",
	"personal_history":    "读你在个人工作区里的对话，了解你的习惯，只在本机用",
	"personal_context":    "改写个人工作区共用的「关于我」和全局技能",
	"runtime_provider":    "在个人工作区里提供一个执行者",
	"bots":                "当联系人里 bot 的大脑：替它们收发消息，接交给它们的卡片",
	"mesh":                "和你其他已完全信任的设备上的同一个插件互通消息",
}

func capName(c string) string {
	if n := capNames[c]; n != "" {
		return tx(n)
	}
	return c
}

func hasCap(r host.Installed, c string) bool {
	for _, x := range r.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

func (s *Shell) installed(name string) (host.Installed, bool) {
	for _, r := range s.plugins {
		if r.Name == name {
			return r, true
		}
	}
	return host.Installed{}, false
}

// contributions lists a plugin's registered contributions of one type, by id.
func (s *Shell) contributions(plugin, typ string) []sidecar.Contribution {
	var out []sidecar.Contribution
	for k, c := range s.contribs {
		if strings.HasPrefix(k, plugin+"#") && c.Type == typ {
			out = append(out, c)
		}
	}
	// In the order the plugin registered them (its ready lists them so).
	seq := func(c sidecar.Contribution) int { return s.contribSeq[plugin+"#"+c.ID] }
	sort.Slice(out, func(i, j int) bool {
		if a, b := seq(out[i]), seq(out[j]); a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// navItem is one plugin entry in the sidebar.
type navItem struct {
	page, title string
	icon        *ui.SVG
	avatar      *ui.Bitmap // an assistant's picture, instead of icon
}

// navIcons are the sidebar_item icon names the sidebar knows; others get
// the conversation icon.
var navIcons = map[string]*ui.SVG{
	"puzzle": icPuzzle, "chat": icChat, "inbox": icInbox, "cloud": icCloud,
	"folder": icFolder, "file": icFile, "terminal": icTerminal, "gear": icGear,
}

// pluginNav lists the sidebar entries plugins add: their sidebar_item
// contributions, and a conversation view for each plugin holding inbox that
// has no sidebar_item leading there.
func (s *Shell) pluginNav() []navItem {
	out := s.extensionNav()
	seen := map[string]bool{}
	for _, r := range s.plugins {
		toInbox := false
		for _, c := range s.contributions(r.Name, "sidebar_item") {
			var it struct {
				Title  string `json:"title"`
				Icon   string `json:"icon"`
				ViewID string `json:"viewId"`
			}
			json.Unmarshal(c.Raw, &it)
			if it.Title == "" {
				it.Title = s.packageTitle(r.Name)
			}
			page := pagePlugin + r.Name
			switch {
			case it.ViewID == "inbox" && hasCap(r, "inbox"):
				page, toInbox = pageInbox+r.Name, true
			case it.ViewID != "" && s.settingsPage(r.Name, it.ViewID) != nil:
				page = pageView + r.Name + "#" + it.ViewID
			}
			if !seen[page] {
				seen[page] = true
				ic := navIcons[it.Icon]
				if ic == nil {
					ic = icChat
				}
				out = append(out, navItem{page: page, title: it.Title, icon: ic})
			}
		}
		if hasCap(r, "inbox") && !toInbox && s.avatars[r.Name] == nil && r.Name != s.assistantPlugin() {
			out = append(out, navItem{page: pageInbox + r.Name, title: s.pluginTitle(r.Name), icon: icChat})
		}
	}
	return out
}

// assistants lists the plugins holding inbox that have an avatar: the
// sidebar shows them apart, by picture and title, each opening its
// conversation view. Index's assistant comes first, with her picture and
// the SOUL's name.
func (s *Shell) assistants() []navItem {
	var out []navItem
	index := s.assistantPlugin()
	if index != "" {
		out = append(out, navItem{page: pageInbox + index, title: s.agentName(), avatar: s.face(index)})
	}
	for _, r := range s.plugins {
		if b := s.avatars[r.Name]; b != nil && !r.Incomplete && hasCap(r, "inbox") && r.Name != index {
			out = append(out, navItem{page: pageInbox + r.Name, title: s.pluginTitle(r.Name), avatar: b})
		}
	}
	return out
}

// face is the picture a plugin goes by where it speaks (its conversation,
// its requests, the tasks it started), nil without one: Index's for her
// assistant whatever its package carries, the package's avatar for others.
func (s *Shell) face(name string) *ui.Bitmap {
	if name != "" && name == s.assistantPlugin() {
		return s.indexFace()
	}
	return s.avatars[name]
}

// avatar is a plugin's picture cropped to a circle size across.
func avatar(c *ui.Context, b *ui.Bitmap, size float32) {
	ui.Box(c).Size(size, size).Radius(size / 2).Clip().Shrink(0).Children(func() {
		ui.Image(c, b).Fit(ui.Cover).Size(size, size)
	})
}

// contribCard returns the click state of a card contribution, rebuilt when
// the plugin changed it.
func (s *Shell) contribCard(plugin string, ct sidecar.Contribution) *inboxItem {
	key := plugin + "#" + ct.ID
	cc := s.cards[key]
	if cc == nil || cc.raw != string(ct.Raw) && cc.item.busy == "" {
		var cd card
		json.Unmarshal(ct.Raw, &cd)
		cc = &contribCard{raw: string(ct.Raw), item: &inboxItem{ID: ct.ID, Kind: "card", Card: &cd}}
		s.cards[key] = cc
	}
	return cc.item
}

// contribState is what plugins registered with the window, kept on Shell.
type contribState struct {
	contribs     map[string]sidecar.Contribution
	contribSeq   map[string]int   // when each was registered: the plugin's order
	hostContribs map[string]bool  // the keys of contribs the resident host registered (applyHostUI)
	hostUISeq    map[string]int64 // per key, the Seq of the newest host UI change applied
	hostUIEpoch  string           // the host run hostUISeq counts in
	contribN     int
}

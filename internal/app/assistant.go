package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/jsonrpc"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// Index's conversation is the daily assistant plugin's inbox view: plugin
// items arrive through inbox.post and the owner's messages go through
// onInboxInput. Other devices read and write it through the bot conversation
// methods with botId "index", so phones reuse the conversation UI and the
// live botMessage push.
type assistantInbox struct {
	mu     sync.Mutex
	loaded map[string]bool
	msgs   map[string][]bots.Message
	send   sync.Mutex
}

// maxAssistantMessages is how much of the conversation is kept for other
// devices, as much as a bot's conversation keeps here.
const maxAssistantMessages = bots.MaxMessages

type assistantSavedItem struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	Text    string          `json:"text"`
	TS      string          `json:"ts"`
	ReplyTo string          `json:"replyTo,omitempty"`
	Card    json.RawMessage `json:"card,omitempty"`
}

type assistantSavedOut struct {
	ID        string              `json:"id"`
	Text      string              `json:"text"`
	TS        time.Time           `json:"ts"`
	Delivered bool                `json:"delivered,omitempty"`
	Files     []sidecar.InboxFile `json:"files,omitempty"`
}

type assistantSavedEntry struct {
	Item *assistantSavedItem `json:"item,omitempty"`
	Out  *assistantSavedOut  `json:"out,omitempty"`
}

func (a *App) assistantInboxPath() string {
	return filepath.Join(a.Layout.Root, "assistant-inbox.json")
}

// assistantPlugin is the package name of Index's assistant sidecar, "" when
// none is installed.
func (a *App) assistantPlugin() string {
	if a.Plugins == nil {
		return ""
	}
	list, err := a.Plugins.List()
	if err != nil {
		return ""
	}
	return host.Assistant(list)
}

func assistantTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func assistantCard(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

func assistantFiles(files []sidecar.InboxFile) []string {
	if len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if f.Name != "" {
			out = append(out, f.Name)
		}
	}
	return out
}

func assistantMessageFromSaved(e assistantSavedEntry) (bots.Message, bool) {
	switch {
	case e.Item != nil && e.Item.ID != "":
		kind := e.Item.Kind
		if kind == "" {
			kind = "message"
		}
		return bots.Message{
			ID: e.Item.ID, From: "bot", Kind: kind, Text: e.Item.Text,
			Card: assistantCard(e.Item.Card), TS: assistantTS(e.Item.TS),
		}, true
	case e.Out != nil && e.Out.ID != "":
		status := "queued"
		if e.Out.Delivered {
			status = "sent"
		}
		return bots.Message{
			ID: e.Out.ID, From: "me", Kind: "message", Text: e.Out.Text,
			TS: e.Out.TS, Status: status, Files: assistantFiles(e.Out.Files),
		}, true
	}
	return bots.Message{}, false
}

// savedAssistantMessages reads the conversation view the window saved for
// the plugin, the history an upgraded desktop already had.
func (a *App) savedAssistantMessages(plugin string) []bots.Message {
	raw := a.LoadInbox(plugin)
	if len(raw) == 0 {
		return nil
	}
	var saved []assistantSavedEntry
	if json.Unmarshal(raw, &saved) != nil {
		return nil
	}
	var out []bots.Message
	for _, e := range saved {
		if m, ok := assistantMessageFromSaved(e); ok {
			out = append(out, m)
		}
	}
	return out
}

// assistantSame says whether two records of one message tell the same
// thing, so the newer need not replace the older.
func assistantSame(x, y bots.Message) bool {
	return x.From == y.From && x.Kind == y.Kind && x.Text == y.Text && x.Status == y.Status &&
		string(x.Card) == string(y.Card) && x.TS.Equal(y.TS) && strings.Join(x.Files, "\x00") == strings.Join(y.Files, "\x00")
}

// assistantNewer says whether x tells more than y of one message: a line
// delivered, a later time, or the attachments it carries. Of one time it
// says so whenever the two differ: the caller that just heard of the
// message (the plugin posting its card again) is the newer record.
func assistantNewer(x, y bots.Message) bool {
	if x.From != y.From {
		return true
	}
	if y.Status == "queued" && x.Status == "sent" {
		return true
	}
	if len(x.Files) > len(y.Files) {
		return true
	}
	if !x.TS.Equal(y.TS) {
		return x.TS.After(y.TS)
	}
	return !assistantSame(x, y)
}

// mergeAssistant joins the records of the conversation from two places:
// first the window's saved view, then what was mirrored for other devices.
// By id; where both have a message and differ, the mirrored record wins,
// for it is what the plugin last posted (a card updated once its button was
// pressed) while the window's file may be from before that. Then a stable
// sort by time (of one time, the window's order, the one the person saw)
// and only the newest max kept.
func mergeAssistant(max int, lists ...[]bots.Message) []bots.Message {
	byID := map[string]int{}
	var out []bots.Message
	for li, list := range lists {
		for _, m := range list {
			if m.ID == "" {
				continue
			}
			if i, ok := byID[m.ID]; ok {
				if li > 0 && !assistantSame(out[i], m) {
					// The two records name the same files: keep the fuller list.
					if len(m.Files) < len(out[i].Files) {
						m.Files = out[i].Files
					}
					out[i] = m
				} else if len(out[i].Files) < len(m.Files) {
					out[i].Files = m.Files
				}
				continue
			}
			byID[m.ID] = len(out)
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].TS, out[j].TS
		// What never got a time goes first, where the window shows it.
		if a.IsZero() || b.IsZero() {
			return a.IsZero() && !b.IsZero()
		}
		return a.Before(b)
	})
	if len(out) > max {
		out = append([]bots.Message(nil), out[len(out)-max:]...)
	}
	return out
}

func (a *App) loadAssistantLocked(plugin string) {
	st := &a.assistant
	if st.loaded == nil {
		st.loaded = map[string]bool{}
	}
	if st.msgs == nil {
		st.msgs = map[string][]bots.Message{}
	}
	if st.loaded[plugin] {
		return
	}
	st.loaded[plugin] = true
	persisted := map[string][]bots.Message{}
	_ = fsutil.ReadJSON(a.assistantInboxPath(), &persisted)
	// The saved window view holds the newest 300 lines; what was mirrored
	// before holds the rest, in time order and cut to the same length.
	st.msgs[plugin] = mergeAssistant(maxAssistantMessages, a.savedAssistantMessages(plugin), persisted[plugin])
}

// saveAssistantLocked keeps the conversation for a restart.
func (a *App) saveAssistantLocked() {
	_ = fsutil.WriteJSON(a.assistantInboxPath(), a.assistant.msgs, 0o600)
}

// AssistantMessages is Index's conversation as other devices read it,
// oldest first; empty without an assistant plugin.
func (a *App) AssistantMessages() []bots.Message {
	plugin := a.assistantPlugin()
	if plugin == "" {
		return nil
	}
	return a.assistantMessages(plugin)
}

func (a *App) assistantMessages(plugin string) []bots.Message {
	st := &a.assistant
	st.mu.Lock()
	defer st.mu.Unlock()
	a.loadAssistantLocked(plugin)
	return append([]bots.Message(nil), st.msgs[plugin]...)
}

// putAssistantLocked records m under its id: replaced by the newer record
// when it is already there, else added; the list is kept in time order and
// to its length. It reports whether anything changed.
func putAssistantLocked(st *assistantInbox, plugin string, m bots.Message) bool {
	msgs := st.msgs[plugin]
	for i := range msgs {
		if msgs[i].ID != m.ID {
			continue
		}
		if assistantSame(msgs[i], m) {
			return false
		}
		if !assistantNewer(m, msgs[i]) {
			// The record here tells more (a card already updated, a line
			// already delivered): only what m adds is taken.
			if len(m.Files) > len(msgs[i].Files) {
				msgs[i].Files = m.Files
				st.msgs[plugin] = msgs
				return true
			}
			return false
		}
		if len(m.Files) == 0 {
			m.Files = msgs[i].Files
		}
		msgs[i] = m
		st.msgs[plugin] = msgs
		return true
	}
	msgs = append(msgs, m)
	st.msgs[plugin] = mergeAssistant(maxAssistantMessages, msgs)
	return true
}

// assistantPosted records a plugin inbox item for remote readers and pushes
// it to the devices. It runs after the window's own inbox callback.
func (a *App) assistantPosted(plugin string, raw json.RawMessage) {
	if plugin == "" || plugin != a.assistantPlugin() {
		return
	}
	var it struct {
		ID   string          `json:"id"`
		Kind string          `json:"kind"`
		Text string          `json:"text"`
		TS   string          `json:"ts"`
		Card json.RawMessage `json:"card"`
	}
	if json.Unmarshal(raw, &it) != nil || it.ID == "" {
		return
	}
	kind := it.Kind
	if kind == "" {
		kind = "message"
	}
	m := bots.Message{
		ID: it.ID, From: "bot", Kind: kind, Text: it.Text,
		Card: assistantCard(it.Card), TS: assistantTS(it.TS),
	}
	if m.TS.IsZero() {
		m.TS = a.now()
	}
	st := &a.assistant
	st.mu.Lock()
	a.loadAssistantLocked(plugin)
	changed := putAssistantLocked(st, plugin, m)
	if changed {
		a.saveAssistantLocked()
	}
	st.mu.Unlock()
	if changed {
		a.pushAssistant(m)
	}
}

// pushAssistant tells the other devices of one line of Index's
// conversation: only the devices that just control this one (a phone), as
// no desktop keeps a conversation of Index's own. A desktop peer, of this
// version or an older one, would file it as a bot's lines and keep a copy
// of her conversation of its own; the receiver ignores them too.
func (a *App) pushAssistant(m bots.Message) {
	if a.Mesh == nil {
		return
	}
	ev := mesh.EventPush{BotID: bots.IndexID, Home: a.Identity.ID, BotMessage: &m}
	a.Mesh.BroadcastNotificationTo(mesh.NotifyEvent, ev, controllerPeer)
}

// controllerPeer keeps the devices that only control this one.
func controllerPeer(p mesh.TrustedPeer) bool { return p.ControllerOnly }

// recordAssistantOutgoing stores one of the owner's messages and pushes it.
// delivered is true once the plugin has taken it.
func (a *App) recordAssistantOutgoing(plugin, id, text string, ts time.Time, files []sidecar.InboxFile, delivered bool) (bots.Message, error) {
	if ts.IsZero() {
		ts = a.now()
	}
	status := "queued"
	if delivered {
		status = "sent"
	}
	m := bots.Message{ID: id, From: "me", Kind: "message", Text: text, TS: ts, Status: status, Files: assistantFiles(files)}
	st := &a.assistant
	st.mu.Lock()
	a.loadAssistantLocked(plugin)
	msgs := st.msgs[plugin]
	for i := range msgs {
		if msgs[i].ID == id && msgs[i].From != "me" {
			st.mu.Unlock()
			return bots.Message{}, errors.New("消息编号重复")
		}
	}
	changed := putAssistantLocked(st, plugin, m)
	m = *assistantFind(st.msgs[plugin], id)
	if changed {
		a.saveAssistantLocked()
	}
	st.mu.Unlock()
	if changed {
		a.pushAssistant(m)
	}
	return m, nil
}

func assistantFind(msgs []bots.Message, id string) *bots.Message {
	for i := range msgs {
		if msgs[i].ID == id {
			return &msgs[i]
		}
	}
	return &bots.Message{}
}

func (a *App) markAssistantDelivered(plugin, id string) {
	st := &a.assistant
	st.mu.Lock()
	a.loadAssistantLocked(plugin)
	msgs := st.msgs[plugin]
	changed := false
	var m bots.Message
	for i := range msgs {
		if msgs[i].ID == id && msgs[i].From == "me" && msgs[i].Status != "sent" {
			msgs[i].Status = "sent"
			m = msgs[i]
			changed = true
			break
		}
	}
	if changed {
		a.saveAssistantLocked()
	}
	st.mu.Unlock()
	if changed {
		a.pushAssistant(m)
	}
}

// RecordInboxInput mirrors a message the desktop window sent to the
// assistant plugin so other devices see it too.
func (a *App) RecordInboxInput(plugin, id, text string, ts time.Time, files []sidecar.InboxFile) {
	if plugin == "" || plugin != a.assistantPlugin() {
		return
	}
	_, _ = a.recordAssistantOutgoing(plugin, id, text, ts, files, false)
}

// MarkInboxInputDelivered marks a mirrored desktop message as taken by the
// plugin.
func (a *App) MarkInboxInputDelivered(plugin, id string) {
	if plugin == "" || plugin != a.assistantPlugin() {
		return
	}
	a.markAssistantDelivered(plugin, id)
}

// dropAssistant forgets the assistant's conversation, in memory and on
// disk, when its plugin is uninstalled: a reinstall starts without it.
func (a *App) dropAssistant(plugin string) {
	st := &a.assistant
	st.mu.Lock()
	delete(st.loaded, plugin)
	delete(st.msgs, plugin)
	st.mu.Unlock()
	persisted := map[string][]bots.Message{}
	if fsutil.ReadJSON(a.assistantInboxPath(), &persisted) != nil {
		os.Remove(a.assistantInboxPath())
		return
	}
	if _, ok := persisted[plugin]; !ok {
		return
	}
	delete(persisted, plugin)
	if len(persisted) == 0 {
		os.Remove(a.assistantInboxPath())
		return
	}
	_ = fsutil.WriteJSON(a.assistantInboxPath(), persisted, 0o600)
}

// assistantSessions are the live runtime sessions of the assistant plugin,
// so the phone can show her approvals and questions in her conversation.
func (a *App) assistantSessions(plugin string) []string {
	if plugin == "" {
		return nil
	}
	set := map[string]bool{}
	a.sessions.mu.Lock()
	for _, s := range a.sessions.byID {
		if s.plugin == plugin && s.ws == "" && s.id != "" {
			set[s.id] = true
		}
	}
	runtimes := map[string]bool{}
	for g := range a.sessions.handles {
		if g.plugin == plugin {
			runtimes[g.id] = true
		}
	}
	a.sessions.mu.Unlock()
	if a.remote != nil {
		apps, qs := a.remote.pending()
		for _, p := range apps {
			if runtimes[p.RuntimeID] && p.Request.SessionID != "" {
				set[p.Request.SessionID] = true
			}
		}
		for _, q := range qs {
			if runtimes[q.RuntimeID] && q.Request.SessionID != "" {
				set[q.Request.SessionID] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (a *App) remoteAssistantHistory() (any, error) {
	plugin := a.assistantPlugin()
	if plugin == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "这台电脑没有管家对话"}
	}
	msgs := a.assistantMessages(plugin)
	if msgs == nil {
		msgs = []bots.Message{}
	}
	return mesh.BotHistoryResponse{BotID: bots.IndexID, Messages: msgs}, nil
}

func (a *App) remoteAssistantSend(ctx context.Context, req mesh.BotSendRequest) (any, error) {
	plugin := a.assistantPlugin()
	if plugin == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "这台电脑没有管家对话"}
	}
	a.assistant.send.Lock()
	defer a.assistant.send.Unlock()
	for _, m := range a.assistantMessages(plugin) {
		if m.ID == req.ID && m.From == "me" && m.Status == "sent" {
			return map[string]bool{"accepted": true}, nil
		}
	}
	ts := req.TS
	if ts.IsZero() {
		ts = a.now()
	}
	if _, err := a.recordAssistantOutgoing(plugin, req.ID, req.Text, ts, nil, false); err != nil {
		return nil, err
	}
	if a.Sidecars == nil {
		return nil, errors.New("助手插件未运行")
	}
	if err := a.Sidecars.InboxInputFiles(ctx, plugin, req.ID, req.Text, ts, nil); err != nil {
		return nil, fmt.Errorf("消息没有送到助手：%w", err)
	}
	a.markAssistantDelivered(plugin, req.ID)
	if a.cfg.InboxSent != nil {
		a.cfg.InboxSent(plugin, req.ID, req.Text, ts, nil)
	}
	return map[string]bool{"accepted": true}, nil
}

func (a *App) remoteAssistantAction(ctx context.Context, req mesh.BotActionRequest) (any, error) {
	plugin := a.assistantPlugin()
	if plugin == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "这台电脑没有管家对话"}
	}
	for _, m := range a.assistantMessages(plugin) {
		if m.ID != req.MessageID || m.From != "bot" || len(m.Card) == 0 {
			continue
		}
		var card struct {
			Actions []struct {
				ID string `json:"id"`
			} `json:"actions"`
		}
		_ = json.Unmarshal(m.Card, &card)
		for _, act := range card.Actions {
			if act.ID == req.Action {
				if a.Sidecars == nil {
					return nil, errors.New("助手插件未运行")
				}
				return map[string]bool{"ok": true}, a.Sidecars.UIAction(ctx, plugin, req.MessageID, req.Action, json.RawMessage(`{}`))
			}
		}
		return nil, fmt.Errorf("卡片 %s 没有「%s」这个按钮", req.MessageID, req.Action)
	}
	return nil, fmt.Errorf("「%s」的对话里没有卡片 %s", bots.IndexID, req.MessageID)
}

//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

// noted is what one connected device is told: every notification's method
// and params, as the wire carries them.
type noted struct {
	mu   chan struct{}
	got  []mesh.EventPush
	rest []string
}

func newNoted() *noted { return &noted{mu: make(chan struct{}, 1)} }

func (n *noted) Request(context.Context, string, json.RawMessage) (any, error) { return nil, nil }

func (n *noted) Notify(method string, params json.RawMessage) {
	<-n.mu
	if method == mesh.NotifyEvent {
		var ev mesh.EventPush
		if json.Unmarshal(params, &ev) == nil {
			n.got = append(n.got, ev)
		}
	} else {
		n.rest = append(n.rest, method)
	}
	n.mu <- struct{}{}
}

func (n *noted) events() []mesh.EventPush {
	<-n.mu
	defer func() { n.mu <- struct{}{} }()
	return append([]mesh.EventPush(nil), n.got...)
}

// A device connected to a as a phone or a desktop is: a pipe served as an
// inbound session of the role and kind given, closed with the test.
func (a *App) connectTestDevice(t *testing.T, id string, controller bool, role string) *noted {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	here, there := net.Pipe()
	n := newNoted()
	n.mu <- struct{}{}
	go a.Mesh.ServeLocal(ctx, there, mesh.TrustedPeer{DeviceID: id, DeviceName: id, ControllerOnly: controller, Role: role})
	rc := mesh.NewLocalClient(here, a.Identity.ID, a.Identity.Device, n)
	t.Cleanup(func() { _ = rc.Close() })
	return n
}

func ts(h, m int) time.Time { return time.Date(2026, 5, 20, h, m, 0, 0, time.UTC) }

func botMsg(id string, at time.Time, text string) bots.Message {
	return bots.Message{ID: id, From: "bot", Kind: "message", Text: text, TS: at}
}

// A legacy window kept the newest 300 lines, with more in the mirror.
// Restore both in chronological order and apply the new retention limit.
func TestAssistantMergeKeepsTimeOrderAndLimit(t *testing.T) {
	t0 := ts(0, 0)
	// 450 mirrored lines (the whole history), of which the window kept the
	// newest 300.
	var mirrored, window []bots.Message
	for i := 0; i < 450; i++ {
		m := botMsg("m"+string(rune('a'+i%26))+itoa(i), t0.Add(time.Duration(i)*time.Minute), "line")
		mirrored = append(mirrored, m)
		if i >= 150 {
			window = append(window, m)
		}
	}
	merged := mergeAssistant(maxAssistantMessages, window, mirrored)
	if len(merged) != 450 {
		t.Fatalf("merged %d lines", len(merged))
	}
	for i := 1; i < len(merged); i++ {
		if merged[i].TS.Before(merged[i-1].TS) {
			t.Fatalf("line %d (%s) is before line %d (%s)", i, merged[i].ID, i-1, merged[i-1].ID)
		}
	}
	if merged[0].ID != mirrored[0].ID || merged[449].ID != mirrored[449].ID {
		t.Fatalf("ends = %s, %s", merged[0].ID, merged[449].ID)
	}

	// Retain the last 5000 even after a restart or device sync.
	var many []bots.Message
	for i := 0; i < 5100; i++ {
		many = append(many, botMsg("x"+itoa(i), t0.Add(time.Duration(i)*time.Second), "x"))
	}
	many = mergeAssistant(maxAssistantMessages, many)
	if len(many) != 5000 || many[0].ID != "x100" || many[4999].ID != "x5099" {
		t.Fatalf("kept %d: %s..%s", len(many), many[0].ID, many[len(many)-1].ID)
	}

	// Of one time, the order the lists came in is kept.
	same := mergeAssistant(maxAssistantMessages,
		[]bots.Message{botMsg("w1", t0, ""), botMsg("w2", t0, "")},
		[]bots.Message{botMsg("p1", t0, ""), botMsg("w2", t0, "")})
	if ids := []string{same[0].ID, same[1].ID, same[2].ID}; ids[0] != "w1" || ids[1] != "w2" || ids[2] != "p1" {
		t.Fatalf("same-time order = %v", ids)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// Through the files, as after a real restart: the window keeps the newest
// 300 lines of a 450-line conversation, the mirror all of them; read back
// together they are in time order, the oldest first and the newest last.
func TestAssistantOrderAfterRestartThroughFiles(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	t0 := now.Add(-10 * time.Hour)
	var window []map[string]any
	for i := 0; i < 450; i++ {
		id := "r" + strconv.Itoa(i)
		a.assistantPosted(dailyBrain, assistantJSON(map[string]any{"id": id, "kind": "message", "text": "line " + strconv.Itoa(i),
			"ts": t0.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}))
		if i >= 150 {
			window = append(window, map[string]any{"item": map[string]any{"id": id, "kind": "message", "text": "line " + strconv.Itoa(i),
				"ts": t0.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}})
		}
	}
	// The window saves its own view of the same lines, newest 300.
	a.SaveInbox(dailyBrain, 1, 1, assistantJSON(window))
	a2, err := New(Config{DataDir: a.Layout.Root, Secrets: a.cfg.Secrets, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a2.Close)
	writeInstalled(t, a2, map[string]any{dailyBrain: map[string]any{
		"name": dailyBrain, "version": "1.0.0", "assistant": true, "capabilities": []string{"inbox"},
	}})
	msgs := a2.assistantMessages(dailyBrain)
	if len(msgs) != 450 {
		t.Fatalf("after restart %d lines", len(msgs))
	}
	for i := 1; i < len(msgs); i++ {
		if msgs[i].TS.Before(msgs[i-1].TS) || msgs[i].ID == msgs[i-1].ID {
			t.Fatalf("line %d (%s) out of order after %s", i, msgs[i].ID, msgs[i-1].ID)
		}
	}
	if msgs[0].ID != "r0" || msgs[449].ID != "r449" {
		t.Fatalf("ends = %s, %s", msgs[0].ID, msgs[449].ID)
	}
	// The file on disk is bounded too.
	info, err := os.Stat(a2.assistantInboxPath())
	if err != nil || info.Size() > 200_000 {
		t.Fatalf("mirror file = %v, %v", info, err)
	}
}

// A card the plugin posted again (it no longer waits on a button) is the
// newer record of its message, also after a restart: never the old card.
func TestAssistantCardUpdateSurvivesRestart(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	waiting, _ := json.Marshal(map[string]any{"id": "c-1", "kind": "card", "text": "继续吗", "ts": now.Format(time.RFC3339),
		"card": map[string]any{"title": "确认", "actions": []map[string]string{{"id": "go", "label": "继续"}}}})
	a.assistantPosted(dailyBrain, waiting)
	done, _ := json.Marshal(map[string]any{"id": "c-1", "kind": "card", "text": "继续吗", "ts": now.Format(time.RFC3339),
		"card": map[string]any{"title": "确认"}})
	a.assistantPosted(dailyBrain, done)
	cardOf := func(msgs []bots.Message) string {
		for _, m := range msgs {
			if m.ID == "c-1" {
				return string(m.Card)
			}
		}
		return ""
	}
	if c := cardOf(a.assistantMessages(dailyBrain)); c == "" || strings.Contains(c, "actions") {
		t.Fatalf("card after the update = %s", c)
	}
	// The window's saved view may still hold the card as it waited: on a
	// restart that does not put the buttons back.
	a.SaveInbox(dailyBrain, 1, 1, waiting)
	a2, err := New(Config{DataDir: a.Layout.Root, Secrets: a.cfg.Secrets, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a2.Close)
	writeInstalled(t, a2, map[string]any{dailyBrain: map[string]any{
		"name": dailyBrain, "version": "1.0.0", "assistant": true, "capabilities": []string{"inbox"},
	}})
	if c := cardOf(a2.assistantMessages(dailyBrain)); c == "" || strings.Contains(c, "actions") {
		t.Fatalf("card after restart = %s", c)
	}
}

// A message sent with only files has no text: the phone shows the names
// of the files, after the text when there is one.
func TestAssistantAttachedFilesAreNamed(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	if _, err := a.recordAssistantOutgoing(dailyBrain, "f-1", "", *now, []sidecar.InboxFile{{Path: "/tmp/a.png", Name: "截图.png"}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.recordAssistantOutgoing(dailyBrain, "f-2", "看看这个", *now, []sidecar.InboxFile{{Path: "/tmp/b.md", Name: "笔记.md"}}, true); err != nil {
		t.Fatal(err)
	}
	// The window's saved view of an older message with a file is read the
	// same way (it is read once, before the first message of this run).
	a2, err := New(Config{DataDir: a.Layout.Root, Secrets: a.cfg.Secrets, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a2.Close)
	writeInstalled(t, a2, map[string]any{dailyBrain: map[string]any{
		"name": dailyBrain, "version": "1.0.0", "assistant": true, "capabilities": []string{"inbox"},
	}})
	saved, _ := json.Marshal([]map[string]any{
		{"out": map[string]any{"id": "f-0", "text": "", "ts": now.Add(-time.Hour).Format(time.RFC3339), "delivered": true,
			"files": []map[string]any{{"path": "/tmp/c.pdf", "name": "合同.pdf", "size": 10}}}},
	})
	a2.SaveInbox(dailyBrain, 1, 1, saved)
	msgs := a2.assistantMessages(dailyBrain)
	byID := map[string]bots.Message{}
	for _, m := range msgs {
		byID[m.ID] = m
	}
	if f := byID["f-1"]; f.Text != "" || len(f.Files) != 1 || f.Files[0] != "截图.png" {
		t.Fatalf("files-only message = %+v", f)
	}
	if f := byID["f-2"]; f.Text != "看看这个" || len(f.Files) != 1 || f.Files[0] != "笔记.md" {
		t.Fatalf("text and files = %+v", f)
	}
	if f := byID["f-0"]; f.Text != "" || len(f.Files) != 1 || f.Files[0] != "合同.pdf" {
		t.Fatalf("saved view's file = %+v", f)
	}
	if f := byID["c-9"]; len(f.Files) != 0 {
		t.Fatalf("a plugin item has files: %+v", f)
	}
	// On the wire the names are there and nothing else of the file is.
	history, err := a2.remoteAssistantHistory(mesh.BotHistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(history)
	if !json.Valid(out) || !strings.Contains(string(out), `"files":["截图.png"]`) || strings.Contains(string(out), "/tmp/a.png") {
		t.Fatalf("wire = %s", out)
	}
}

// Uninstalling the assistant drops its conversation, here and on disk: a
// reinstall does not bring the old one back.
func TestAssistantDroppedWithPlugin(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	item, _ := json.Marshal(map[string]any{"id": "old-1", "kind": "message", "text": "以前的对话", "ts": now.Format(time.RFC3339)})
	a.assistantPosted(dailyBrain, item)
	if _, err := os.Stat(a.assistantInboxPath()); err != nil {
		t.Fatalf("mirror not written: %v", err)
	}
	a.DropInbox(dailyBrain, 1)
	if _, err := os.Stat(a.assistantInboxPath()); !os.IsNotExist(err) {
		t.Fatalf("mirror still on disk: %v", err)
	}
	// Still installed as far as the records say: nothing comes back.
	if msgs := a.assistantMessages(dailyBrain); len(msgs) != 0 {
		t.Fatalf("conversation came back after uninstall: %+v", msgs)
	}
	// A file of another assistant's (a different package once installed)
	// is left alone.
	other := map[string][]bots.Message{"other": {botMsg("o-1", *now, "别的")}}
	if err := os.WriteFile(a.assistantInboxPath(), assistantJSON(other), 0o600); err != nil {
		t.Fatal(err)
	}
	a.DropInbox(dailyBrain, 2)
	var left map[string][]bots.Message
	if raw, _ := os.ReadFile(a.assistantInboxPath()); json.Unmarshal(raw, &left) != nil || len(left["other"]) != 1 {
		t.Fatalf("another plugin's mirror = %s", raw)
	}
}

func assistantJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// Index's conversation is pushed to the phones only: a desktop peer, of
// this version or an older one, would keep a copy of it as a bot's.
func TestAssistantPushedToPhonesOnly(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	phone := a.connectTestDevice(t, "phone", true, mesh.RoleFull)
	reader := a.connectTestDevice(t, "reader", true, mesh.RoleReadOnly)
	desktop := a.connectTestDevice(t, "desktop", false, mesh.RoleFull)
	item, _ := json.Marshal(map[string]any{"id": "p-1", "kind": "message", "text": "只给手机", "ts": now.Format(time.RFC3339)})
	a.assistantPosted(dailyBrain, item)
	waitFor(t, func() bool { return len(phone.events()) > 0 && len(reader.events()) > 0 })
	if ev := phone.events(); len(ev) != 1 || ev[0].BotID != bots.IndexID || ev[0].BotMessage.Text != "只给手机" {
		t.Fatalf("phone got %+v", ev)
	}
	if ev := reader.events(); len(ev) != 1 || ev[0].BotMessage.Text != "只给手机" {
		t.Fatalf("read-only phone got %+v", ev)
	}
	time.Sleep(50 * time.Millisecond)
	if ev := desktop.events(); len(ev) != 0 {
		t.Fatalf("a desktop peer was told of Index's conversation: %+v", ev)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing arrived")
		}
	}
}

// A desktop that is told of Index's lines anyway (an older peer pushing
// them) files none of them: it keeps no conversation of hers.
func TestAssistantLinesFromOthersAreNotKept(t *testing.T) {
	a, _, _ := assistantTestApp(t, true)
	for _, m := range []bots.Message{botMsg("x-1", ts(1, 0), "别的电脑的 Index"), {ID: "x-2", From: "me", Kind: "message", Text: "主人", TS: ts(1, 1)}} {
		b, _ := json.Marshal(mesh.EventPush{BotID: bots.IndexID, Home: "other-desktop", BotMessage: &m})
		a.meshBotNotification(mesh.RemoteNotification{DeviceID: "other-desktop", Method: mesh.NotifyEvent, Params: b})
	}
	if conv, _ := a.conversation("other-desktop", bots.IndexID); len(conv.Messages) != 0 {
		t.Fatalf("kept a conversation of another desktop's Index: %+v", conv.Messages)
	}
	// Nothing of it on disk either.
	found := false
	filepath.WalkDir(a.contactsDir(), func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(filepath.Base(path), "index") {
			found = true
		}
		return nil
	})
	if found {
		t.Fatalf("a file of Index's conversation was written under %s", a.contactsDir())
	}
	// A bot's lines are kept as before.
	m := botMsg("b-1", ts(1, 0), "阿桂")
	b, _ := json.Marshal(mesh.EventPush{BotID: "agui", Home: "other-desktop", BotMessage: &m})
	a.meshBotNotification(mesh.RemoteNotification{DeviceID: "other-desktop", Method: mesh.NotifyEvent, Params: b})
	if conv, _ := a.conversation("other-desktop", "agui"); len(conv.Messages) != 1 {
		t.Fatalf("a bot's line was not kept: %+v", conv.Messages)
	}
}

// Two records of one message that differ (one delivered) name its files
// once, however often they are merged.
func TestAssistantMergeNamesFilesOnce(t *testing.T) {
	ts := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	window := []bots.Message{{ID: "m", From: "me", Status: "queued", TS: ts, Files: []string{"a.png"}}}
	mirror := []bots.Message{{ID: "m", From: "me", Status: "sent", TS: ts, Files: []string{"a.png"}}}
	for range 3 {
		mirror = mergeAssistant(maxAssistantMessages, window, mirror)
	}
	if len(mirror) != 1 || mirror[0].Status != "sent" || len(mirror[0].Files) != 1 {
		t.Fatalf("merged = %+v", mirror)
	}
}

func TestBotHistoryPaging(t *testing.T) {
	var msgs []bots.Message
	for i := range 720 {
		msgs = append(msgs, bots.Message{ID: itoa(i)})
	}
	req := mesh.BotHistoryRequest{BotID: "code"}
	legacy := botHistoryPage(req, msgs)
	if len(legacy.Messages) != 500 || !legacy.HasMore {
		t.Fatal("legacy window changed")
	}
	req.Limit = 100
	for left := len(msgs); left > 0; {
		page := botHistoryPage(req, msgs)
		n := min(left, 100)
		if len(page.Messages) != n || page.HasMore != (left > n) || page.Messages[0].ID != itoa(left-n) || page.Messages[n-1].ID != itoa(left-1) {
			t.Fatalf("page at %d", left)
		}
		req.Before = page.Messages[0].ID
		left -= n
	}
	req.Before = "expired"
	if page := botHistoryPage(req, msgs); page.Messages == nil || len(page.Messages) > 0 || page.HasMore {
		t.Fatal("expired cursor restarted history")
	}
}

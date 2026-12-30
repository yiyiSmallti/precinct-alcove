//go:build !windows

package app

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// fakeAssistantSidecar speaks the sidecar protocol for the assistant inbox:
// it answers hello, logs onInboxInput and onUiAction, and shuts down.
func fakeAssistantSidecar(log string) {
	name := os.Getenv("ALCOVE_FAKE_ASSISTANT_NAME")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 64<<20)
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		var res any = map[string]any{}
		switch m.Method {
		case "hello":
			var ui []any
			for _, id := range strings.Split(os.Getenv("ALCOVE_FAKE_ASSISTANT_UI"), ",") {
				if id != "" {
					ui = append(ui, map[string]any{"id": id, "type": "card"})
				}
			}
			res = map[string]any{"name": name, "version": "1.0.0", "uiContributions": ui}
		case "onInboxInput", "onUiAction":
			f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if f != nil {
				f.WriteString(m.Method + "\t" + string(m.Params) + "\n")
				f.Close()
			}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		os.Stdout.Write(append(b, '\n'))
		if m.Method == "shutdown" {
			return
		}
	}
}

func assistantTestApp(t *testing.T, installed bool) (*App, string, *time.Time) {
	t.Helper()
	now := time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC)
	log := filepath.Join(t.TempDir(), "assistant.log")
	a, err := New(Config{
		DataDir: t.TempDir(), Secrets: &memSecrets{m: map[string][]byte{}},
		MeshListenAddr: "-", Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env,
		"ALCOVE_FAKE_ASSISTANT_LOG="+log,
		"ALCOVE_FAKE_ASSISTANT_NAME="+dailyBrain,
		"ALCOVE_FAKE_ASSISTANT_UI=card-1",
		"GORACE=atexit_sleep_ms=0")
	t.Cleanup(func() {
		a.Sidecars.StopAll(context.Background())
		a.Close()
	})
	if installed {
		writeInstalled(t, a, map[string]any{dailyBrain: map[string]any{
			"name": dailyBrain, "version": "1.0.0", "assistant": true,
			"capabilities": []string{"inbox"},
		}})
		if err := a.Sidecars.Start(context.Background(), sidecar.Spec{
			Name: dailyBrain, Version: "1.0.0", Exe: os.Args[0],
			Args: []string{"-test.run=^$"}, Caps: []string{"inbox"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return a, log, &now
}

func TestAssistantSnapshotHistoryAndSend(t *testing.T) {
	a, sidecarLog, now := assistantTestApp(t, true)
	ctx := context.Background()

	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Assistant {
		t.Fatal("installed assistant not reported in snapshot")
	}
	raw, _ := json.Marshal(snap)
	if !strings.Contains(string(raw), `"assistant":true`) {
		t.Fatalf("snapshot json has no assistant flag: %s", raw)
	}

	// The conversation view saved by an earlier desktop version seeds the
	// history, including cards and delivered outgoing messages.
	saved, _ := json.Marshal([]map[string]any{
		{"item": map[string]any{"id": "old-item", "kind": "message", "text": "旧消息", "ts": "2026-05-19T10:00:00Z"}},
		{"out": map[string]any{"id": "old-out", "text": "旧问题", "ts": "2026-05-19T10:01:00Z", "delivered": true}},
	})
	a.SaveInbox(dailyBrain, 1, 1, saved)
	// A plugin post made now arrives through the wrapped inbox service.
	post, _ := json.Marshal(map[string]any{
		"id": "card-1", "kind": "card", "text": "要不要继续", "ts": now.Format(time.RFC3339),
		"card": map[string]any{"title": "确认", "actions": []map[string]string{{"id": "approve", "label": "继续"}}},
	})
	if err := a.Sidecars.Services.Inbox(dailyBrain, post); err != nil {
		t.Fatal(err)
	}

	call := func(role, method string, params any) (any, error) {
		b, _ := json.Marshal(params)
		return a.HandleRemoteRequest(ctx, mesh.TrustedPeer{DeviceID: "phone", Role: role}, method, b)
	}
	history := func() mesh.BotHistoryResponse {
		t.Helper()
		out, err := call(mesh.RoleFull, mesh.MethodBotHistory, mesh.BotHistoryRequest{BotID: bots.IndexID})
		if err != nil {
			t.Fatal(err)
		}
		return out.(mesh.BotHistoryResponse)
	}
	h := history()
	byID := map[string]bots.Message{}
	for _, m := range h.Messages {
		byID[m.ID] = m
	}
	if byID["old-item"].Text != "旧消息" || byID["old-out"].Status != "sent" || byID["card-1"].Kind != "card" || len(byID["card-1"].Card) == 0 {
		t.Fatalf("history = %+v", h.Messages)
	}

	// Read-only pairing cannot send; full control delivers to onInboxInput.
	sendReq := mesh.BotSendRequest{BotID: bots.IndexID, ID: "m-1", Text: "帮我看看", TS: *now}
	if _, err := call(mesh.RoleReadOnly, mesh.MethodBotSend, sendReq); err == nil {
		t.Fatal("read-only device sent to the assistant")
	}
	out, err := call(mesh.RoleFull, mesh.MethodBotSend, sendReq)
	if err != nil || out.(map[string]bool)["accepted"] != true {
		t.Fatalf("send = %v, %v", out, err)
	}
	if _, err := call(mesh.RoleFull, mesh.MethodBotSend, sendReq); err != nil {
		t.Fatalf("idempotent resend: %v", err)
	}
	logData, _ := os.ReadFile(sidecarLog)
	lines := strings.Split(strings.TrimSpace(string(logData)), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "onInboxInput\t") || !strings.Contains(lines[0], "m-1") || !strings.Contains(lines[0], "帮我看看") {
		t.Fatalf("sidecar log = %q", logData)
	}
	h = history()
	found := 0
	for _, m := range h.Messages {
		if m.ID == "m-1" {
			found++
			if m.From != "me" || m.Status != "sent" || m.Text != "帮我看看" {
				t.Fatalf("sent message = %+v", m)
			}
		}
	}
	if found != 1 {
		t.Fatalf("history has m-1 %d times: %+v", found, h.Messages)
	}

	// Card actions go to onUiAction, only for buttons the card has.
	if _, err := call(mesh.RoleReadOnly, mesh.MethodBotAction, mesh.BotActionRequest{BotID: bots.IndexID, MessageID: "card-1", Action: "approve"}); err == nil {
		t.Fatal("read-only device pressed a card action")
	}
	if _, err := call(mesh.RoleFull, mesh.MethodBotAction, mesh.BotActionRequest{BotID: bots.IndexID, MessageID: "card-1", Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(mesh.RoleFull, mesh.MethodBotAction, mesh.BotActionRequest{BotID: bots.IndexID, MessageID: "card-1", Action: "other"}); err == nil {
		t.Fatal("unknown card action accepted")
	}
	logData, _ = os.ReadFile(sidecarLog)
	if !strings.Contains(string(logData), "onUiAction\t") || !strings.Contains(string(logData), `"action":"approve"`) {
		t.Fatalf("card action was not forwarded: %q", logData)
	}
}

func TestAssistantNotificationAndDesktopMirror(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	var mirrored struct {
		plugin, id, text string
		ts               time.Time
	}
	a.cfg.InboxSent = func(plugin, id, text string, ts time.Time, _ []sidecar.InboxFile) {
		mirrored.plugin, mirrored.id, mirrored.text, mirrored.ts = plugin, id, text, ts
	}
	// A message posted by the plugin is stored and available to the phone.
	item, _ := json.Marshal(map[string]any{"id": "reply-1", "kind": "message", "text": "办好了", "ts": now.Format(time.RFC3339)})
	a.assistantPosted(dailyBrain, item)
	b, _ := json.Marshal(mesh.BotSendRequest{BotID: bots.IndexID, ID: "phone-1", Text: "查一下"})
	if _, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{DeviceID: "phone", Role: mesh.RoleFull}, mesh.MethodBotSend, b); err != nil {
		t.Fatal(err)
	}
	if mirrored.plugin != dailyBrain || mirrored.id != "phone-1" || mirrored.text != "查一下" || !mirrored.ts.Equal(*now) {
		t.Fatalf("desktop mirror = %+v", mirrored)
	}
	// A fresh App reading the same data keeps the conversation.
	a2, err := New(Config{DataDir: a.Layout.Root, Secrets: a.cfg.Secrets, MeshListenAddr: "-"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a2.Close)
	msgs := a2.assistantMessages(dailyBrain)
	ids := map[string]string{}
	for _, m := range msgs {
		ids[m.ID] = m.Text
	}
	if ids["reply-1"] != "办好了" || ids["phone-1"] != "查一下" {
		t.Fatalf("messages after restart = %+v", msgs)
	}
}

func TestAssistantSessionsInSnapshot(t *testing.T) {
	a, _, _ := assistantTestApp(t, true)
	a.sessions.byID = map[string]*pluginSession{
		"\x00task-own": {plugin: dailyBrain, id: "task-own"},
		"\x00task-x":   {plugin: "other-plugin", id: "task-x"},
	}
	a.sessions.handles = map[runtimeGrant]*alrt.Process{
		{plugin: dailyBrain, id: "rt-assistant"}: nil,
		{plugin: "other-plugin", id: "rt-other"}: nil,
	}
	a.remote.approvals["req-1"] = &pendingApprovalEntry{info: mesh.PendingApproval{
		RuntimeID: "rt-assistant", Request: alrt.ApprovalRequest{RequestID: "req-1", SessionID: "task-ask"},
	}}
	a.remote.questions["q-1"] = &pendingQuestionEntry{info: mesh.PendingQuestion{
		RuntimeID: "rt-other", Request: alrt.QuestionRequest{RequestID: "q-1", SessionID: "task-elsewhere"},
	}}
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(snap.AssistantSessions, ",")
	if got != "task-ask,task-own" {
		t.Fatalf("assistant sessions = %q", got)
	}
}

func TestAssistantHiddenWhenNotInstalled(t *testing.T) {
	a, sidecarLog, _ := assistantTestApp(t, false)
	snap, err := a.BuildSnapshot(mesh.RoleFull)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Assistant || len(snap.AssistantSessions) != 0 {
		t.Fatalf("snapshot offers an assistant that is not installed: %+v", snap)
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), `"assistant"`) || strings.Contains(string(raw), `"assistantSessions"`) {
		t.Fatalf("empty assistant fields should be omitted: %s", raw)
	}
	b, _ := json.Marshal(mesh.BotSendRequest{BotID: bots.IndexID, ID: "m-1", Text: "hi"})
	if _, err := a.HandleRemoteRequest(context.Background(), mesh.TrustedPeer{DeviceID: "phone", Role: mesh.RoleFull}, mesh.MethodBotSend, b); err == nil {
		t.Fatal("sent to an assistant that is not installed")
	}
	if data, _ := os.ReadFile(sidecarLog); len(data) != 0 {
		t.Fatalf("unexpected sidecar activity: %q", data)
	}
}

// What the phone reads is the wire form of the conversation: a plugin card
// keeps its buttons, and a message still queued is marked so.
func TestAssistantHistoryWireForm(t *testing.T) {
	a, _, now := assistantTestApp(t, true)
	card, _ := json.Marshal(map[string]any{
		"id": "c-1", "kind": "card", "text": "选一个", "ts": now.Format(time.RFC3339),
		"card": map[string]any{"title": "方案", "body": "两种", "actions": []map[string]string{{"id": "a", "label": "甲"}, {"id": "b", "label": "乙", "style": "danger"}}},
	})
	a.assistantPosted(dailyBrain, card)
	a.assistantPosted(dailyBrain, card) // a repeated post is one message
	out, err := a.remoteAssistantHistory(mesh.BotHistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	var h struct {
		BotID    string `json:"botId"`
		Messages []struct {
			ID   string `json:"id"`
			From string `json:"from"`
			Kind string `json:"kind"`
			Card struct {
				Actions []struct{ ID, Label, Style string } `json:"actions"`
			} `json:"card"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if h.BotID != bots.IndexID || len(h.Messages) != 1 || h.Messages[0].Kind != "card" || len(h.Messages[0].Card.Actions) != 2 || h.Messages[0].Card.Actions[1].Style != "danger" {
		t.Fatalf("history = %s", raw)
	}
}

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

func TestBotManageFlow(t *testing.T) {
	exe, _ := os.Executable()
	a, err := New(Config{DataDir: t.TempDir(), IndexBin: exe, MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := a.NewContact(bots.DirectoryBot{Name: "小文", Soul: "整理文档", Skills: map[string]string{"readme": "检查链接"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SaveMCPServer(MCPServer{Name: "sample", Type: MCPHTTP, URL: "http://127.0.0.1:12345"}); err != nil {
		t.Fatal(err)
	}
	p, err := a.BotSettingsPage(b.ID)
	if err != nil || !slices.Contains(p.Servers, "sample") {
		t.Fatal(err, p)
	}
	p.MCPOff = []string{"sample", mcpKey("plugin", "other")}
	if err = a.SaveBotEditor(p.Editor); err != nil {
		t.Fatal(err)
	}
	var settings mcpFile
	if err = a.filterBotMCP(b.Dir, "", &settings); err != nil || settings.pluginServerEnabled("plugin", "other", "") || !settings.pluginServerEnabled("plugin", "other", "elsewhere") {
		t.Fatal("plugin MCP settings", err)
	}
	config, err := a.MCPConfigFor("daily", b.Dir)
	if err != nil || config != "" {
		t.Fatal(err, config)
	}
	config, err = a.MCPConfigFor("daily", filepath.Join(a.Bots.Dir, "code"))
	if err != nil || config == "" {
		t.Fatal("other bot lost server", err)
	}
	if _, err = a.ChangeBotNote(b.ID, 0, "添加", 0, "例行周报"); err != nil {
		t.Fatal(err)
	}
	infos, err := a.BotInfos()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range infos {
		if strings.Contains(v.Persona, "例行周报") != (v.ID == b.ID) || strings.Contains(v.Persona, "检查链接") != (v.ID == b.ID) {
			t.Fatal("incorrect context", v.ID)
		}
	}
	r, err := a.CreateRoom("评审", []string{b.ID, "code"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var updates []bots.Post
	var calls []string
	err = a.sendRoom(t.Context(), r.ID, "@小文 @Mason 检查文档", func(ctx context.Context, bot bots.Bot, mode, text string) (string, error) {
		calls = append(calls, bot.ID)
		if bot.ID == b.ID {
			return "@Mason 请复核", nil
		}
		if !strings.Contains(text, "请复核") {
			t.Fatal("missing history")
		}
		return "@小文 已复核", nil
	}, func(p bots.Post) { updates = append(updates, p) })
	// Each member the owner names answers once; naming each other brings
	// nobody in again.
	if err != nil || len(updates) != 3 || !slices.Equal(calls, []string{b.ID, "code"}) {
		t.Fatal(calls, err)
	}
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) != 1 || len(rooms[0].Posts) != 3 {
		t.Fatal(err, rooms)
	}
	calls = nil
	err = a.sendRoom(t.Context(), r.ID, "@小文 再看一遍", func(ctx context.Context, bot bots.Bot, mode, text string) (string, error) {
		calls = append(calls, bot.ID)
		return "@Mason 请复核", nil
	}, nil)
	if err != nil || !slices.Equal(calls, []string{b.ID}) {
		t.Fatal("a reply brought in another member", calls, err)
	}
	card, err := a.CreateCard(t.Context(), CardInput{Assignee: b.ID, Title: "检查", DoneMeans: "无死链"})
	if err != nil {
		t.Fatal(err)
	}
	card, err = a.CardAction(t.Context(), mesh.CardUpdateRequest{ID: card.ID, Action: "comment", Text: "优先首页"})
	if err != nil || card.DoneMeans != "无死链" || len(card.Comments) != 1 {
		t.Fatal(card, err)
	}
	if p.Patrol.On {
		t.Fatal("patrol on by default")
	}
	p.Patrol.On = true
	if err = a.SavePatrol(b.ID, p.Patrol); err != nil {
		t.Fatal(err)
	}
	patrol, err := a.BotPatrol(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.runPatrol(t.Context(), b, patrol, func(ctx context.Context, bot bots.Bot, mode, text string) (string, error) {
		if !strings.Contains(text, "无死链") {
			t.Fatal(text)
		}
		return `{"suggestions":[{"title":"复核首页","why":"等你确认","ask":"请复核首页"}]}`, nil
	})
	saved, e := a.BotPatrol(b.ID)
	if err != nil || e != nil || len(got.Items) != 1 || len(saved.Items) != 1 || saved.Items[0].Ask != "请复核首页" {
		t.Fatal(err, e, saved)
	}
}

func manageApp(t *testing.T, names ...string) (*App, []bots.Bot) {
	t.Helper()
	a, err := New(Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	var list []bots.Bot
	for _, name := range names {
		b, err := a.NewContact(bots.DirectoryBot{Name: name, Soul: name})
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, b)
	}
	return a, list
}

func TestBotPatrolSuggestions(t *testing.T) {
	a, list := manageApp(t, "小文")
	b := list[0]
	reply := `{"suggestions":[{"title":"回复评审","ask":"去回复","link":"https://example.com/pull/1?token=x#a"},{"title":" 回复评审 ","ask":"重复"},{"title":"催进度","ask":"催一下"},{"title":"没有原话"}]}`
	var seen string
	turn := func(_ context.Context, _ bots.Bot, _, text string) (string, error) { seen = text; return reply, nil }
	if _, err := a.patrolNow(t.Context(), b.ID, turn); err == nil {
		t.Fatal("patrolled while off")
	}
	if err := a.SavePatrol(b.ID, Patrol{On: true}); err != nil {
		t.Fatal(err)
	}
	p, err := a.patrolNow(t.Context(), b.ID, turn)
	if err != nil || len(p.Items) != 2 || p.Items[0].Link != "https://example.com/pull/1" {
		t.Fatal(err, p)
	}
	kept := p.Items[0].ID
	if _, _, err = a.DecideSuggestion(b.ID, p.Items[1].ID, false); err != nil {
		t.Fatal(err)
	}
	p, err = a.patrolNow(t.Context(), b.ID, turn)
	if err != nil || len(p.Items) != 1 || p.Items[0].ID != kept {
		t.Fatal("a dismissed suggestion came back", err, p)
	}
	if !strings.Contains(seen, "忽略过的建议（换说法也不要再提）：\n- 催进度") {
		t.Fatal(seen)
	}
	p, v, err := a.DecideSuggestion(b.ID, kept, true)
	if err != nil || v.Ask != "去回复" || len(p.Items) != 0 {
		t.Fatal(err, v, p)
	}
	if p, err = a.BotPatrol(b.ID); err != nil || len(p.Items) != 0 || !slices.Equal(p.Started, []string{"回复评审"}) {
		t.Fatal(err, p)
	}
	for i := range patrolFailLimit {
		if p, err = a.patrolNow(t.Context(), b.ID, func(context.Context, bots.Bot, string, string) (string, error) { return "不是 JSON", nil }); err != nil {
			t.Fatal(i, err)
		}
	}
	if p.On || p.Failed != patrolFailLimit {
		t.Fatal("still on after repeated failures", p)
	}
}

func TestBotRoomEdit(t *testing.T) {
	a, list := manageApp(t, "甲", "乙", "丙")
	r, err := a.CreateRoom("评审", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(_ context.Context, b bots.Bot, _, _ string) (string, error) {
		if _, err := a.UpdateRoom(r.ID, "改名", []string{list[0].ID, list[1].ID}, false); err == nil {
			t.Error("room changed during a reply")
		}
		return "好", nil
	}
	if err = a.sendRoom(t.Context(), r.ID, "你好", turn, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = a.UpdateRoom(r.ID, "评审", []string{list[0].ID}, false); err == nil {
		t.Fatal("one-member room")
	}
	got, err := a.UpdateRoom(r.ID, "复审", []string{list[1].ID, list[2].ID}, true)
	if err != nil || got.Name != "复审" || len(got.Posts) != 2 || got.Members[1].Name != "丙" {
		t.Fatal(err, got)
	}
	if err = a.DeleteRoom(r.ID, false); err != nil {
		t.Fatal(err)
	}
	if rooms, err := a.BotRooms(); err != nil || len(rooms) != 0 {
		t.Fatal(err, rooms)
	}
	if _, err = a.managedBot(list[0].ID); err != nil {
		t.Fatal("bot went with the room", err)
	}
}

func TestBotRoomIndex(t *testing.T) {
	a, list := manageApp(t, "甲", "乙")
	soul, err := a.Personal.Soul()
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.CreateRoom("评审", []string{bots.IndexID, list[0].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Members) != 2 || r.Members[0].ID != bots.IndexID || r.Members[0].Name != soul.Name {
		t.Fatal(r)
	}
	if _, err = a.UpdateRoom(r.ID, "评审", []string{bots.IndexID, bots.IndexID}, false); err == nil {
		t.Fatal("Index joined twice")
	}
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) != 1 || rooms[0].Members[0].ID != bots.IndexID {
		t.Fatal(err, rooms)
	}
	var calls []string
	var seen bots.Bot
	turn := func(ctx context.Context, b bots.Bot, mode, text string) (string, error) {
		calls = append(calls, b.ID)
		seen = b
		return "我在", nil
	}
	if err = a.sendRoom(t.Context(), r.ID, "大家好", turn, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{bots.IndexID}) {
		t.Fatal("unnamed room with Index answered by", calls)
	}
	if seen.Dir != filepath.Join(a.Layout.Root, "bot") || seen.SoulName != soul.Name || seen.Persona() == "" {
		t.Fatal("Index member runtime", seen)
	}
	rooms, _ = a.BotRooms()
	if len(rooms) != 1 || len(rooms[0].Posts) != 2 || rooms[0].Posts[1].Sender != soul.Name {
		t.Fatal(rooms)
	}
	calls = nil
	if err = a.sendRoom(t.Context(), r.ID, "@甲 你说", turn, nil); err != nil || !slices.Equal(calls, []string{list[0].ID}) {
		t.Fatal(calls, err)
	}
	r, err = a.UpdateRoom(r.ID, "评审", []string{bots.IndexID, list[0].ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	calls = nil
	if err = a.sendRoom(t.Context(), r.ID, "全员", turn, nil); err != nil || !slices.Equal(calls, []string{bots.IndexID, list[0].ID}) {
		t.Fatal("everyone", calls, err)
	}
}

func TestBotRoomStopAndParallel(t *testing.T) {
	a, list := manageApp(t, "甲", "乙")
	r, err := a.CreateRoom("评审", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- a.sendRoom(ctx, r.ID, "你好", func(ctx context.Context, _ bots.Bot, _, _ string) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}, nil)
	}()
	<-started
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("stop", err)
	}
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) != 1 || len(rooms[0].Posts) != 1 || rooms[0].Posts[0].Sender != "我" {
		t.Fatal("stopped reply posted", err, rooms)
	}
	// Two rooms can be answering at once.
	r2, err := a.CreateRoom("复审", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	both, release := make(chan string, 2), make(chan struct{})
	send := func(id string) {
		err := a.sendRoom(t.Context(), id, "你好", func(ctx context.Context, _ bots.Bot, _, _ string) (string, error) {
			both <- id
			<-release
			return "好", nil
		}, nil)
		if err != nil {
			t.Error(err)
		}
	}
	go send(r.ID)
	go send(r2.ID)
	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case id := <-both:
			got[id] = true
		case <-time.After(5 * time.Second):
			t.Fatal("two rooms did not reply together", got)
		}
	}
	close(release)
	// Wait for both to finish and release their rooms before the temp dir clears.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		m := &a.bots.manager
		m.mu.Lock()
		n := len(m.running)
		m.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBotRoomLegacyFile(t *testing.T) {
	a, list := manageApp(t, "甲", "乙")
	if err := os.MkdirAll(filepath.Dir(a.roomPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `[{"ID":"old","Name":"旧群","Members":[{"ID":"` + list[0].ID + `","Name":"甲"},{"ID":"` + list[1].ID + `","Name":"乙"}],"Posts":[{"Sender":"我","Text":"早上好","At":"2025-01-02T03:04:05Z","Failed":false}]}]`
	if err := os.WriteFile(a.roomPath(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	rooms, err := a.BotRooms()
	if err != nil || len(rooms) != 1 || rooms[0].ID != "old" || rooms[0].Name != "旧群" || len(rooms[0].Posts) != 1 || rooms[0].All {
		t.Fatal(err, rooms)
	}
	var calls []string
	err = a.sendRoom(t.Context(), "old", "继续", func(ctx context.Context, b bots.Bot, _, _ string) (string, error) {
		calls = append(calls, b.ID)
		return "好", nil
	}, nil)
	if err != nil || !slices.Equal(calls, []string{list[0].ID}) {
		t.Fatal(err, calls)
	}
}

// What the owner adds to a card its bot already holds reaches the bot once;
// before that it travels with the card.
func TestBotCardCommentDelivery(t *testing.T) {
	a, list := manageApp(t, "小文")
	b := list[0]
	c, err := a.CreateCard(t.Context(), CardInput{Assignee: b.ID, Title: "检查"})
	if err != nil {
		t.Fatal(err)
	}
	comment := func(id, text string) {
		t.Helper()
		if _, err := a.applyCardAction(t.Context(), mesh.CardUpdateRequest{ID: c.ID, Action: "comment", AnswerID: id, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	texts := func() []string {
		conv, err := a.BotConversation("", b.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range conv.Messages {
			out = append(out, m.Text)
		}
		return out
	}
	comment("c-1", "先看首页")
	if _, err = a.Board.Update(c.ID, func(x *board.Card) error { x.Delivered = true; return nil }); err != nil {
		t.Fatal(err)
	}
	comment("c-2", "再看页脚")
	comment("c-2", "再看页脚") // a resend
	deadline := time.Now().Add(5 * time.Second)
	for len(texts()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := texts(); len(got) != 1 || !strings.Contains(got[0], "再看页脚") || !strings.Contains(got[0], c.ID) {
		t.Fatal(got)
	}
}
func TestBotPatrolSchedule(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 15, 0, 0, time.Local)
	p := Patrol{Weekdays: true}
	if p.due(now) {
		t.Fatal("off")
	}
	p.On = true
	if !p.due(now) || p.due(now.Add(2*time.Hour)) || p.due(now.AddDate(0, 0, 2)) {
		t.Fatal("wrong interval")
	}
	p.Since = now
	if p.due(now) || !p.due(now.Add(time.Hour*4)) {
		t.Fatal("caught up")
	}
	p.Last = now.Add(time.Hour * 4)
	if p.due(p.Last) {
		t.Fatal("duplicate")
	}
}

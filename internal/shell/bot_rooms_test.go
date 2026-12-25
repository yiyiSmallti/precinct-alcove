package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

func roomsReady(t *testing.T, s *Shell, tt *ui.Tester) {
	t.Helper()
	until(t, tt, s, func() bool { return !s.bots.loading })
	tt.Frame()
}

// roomPostDisk appends a committed post to rooms.json as the app would, so
// that the page's reload after a reply sees it.
func roomPostDisk(s *Shell, id string, p bots.Post) {
	path := filepath.Join(s.App.Layout.Root, "contacts", "rooms.json")
	var rooms []bots.Room
	if err := fsutil.ReadJSON(path, &rooms); err != nil {
		panic(err)
	}
	for i := range rooms {
		if rooms[i].ID == id {
			rooms[i].Posts = append(rooms[i].Posts, p)
		}
	}
	if err := fsutil.WriteJSON(path, rooms, 0o600); err != nil {
		panic(err)
	}
}

func roomTestSetup(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	autoBot(t, s, "writer", "写手")
	autoBot(t, s, "reviewer", "审稿")
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		ids := map[string]bool{}
		for _, ct := range s.bots.contacts {
			ids[ct.ID] = true
		}
		return ids["writer"] && ids["reviewer"]
	})
	return s, tt
}

func TestBotRoomFromPlusToPage(t *testing.T) {
	s, tt := roomTestSetup(t)
	tt.Frame()
	if err := tt.Click("添加 Bot"); err != nil {
		t.Fatalf("plus menu: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("新建群聊") {
		t.Fatalf("menu has no 新建群聊: %v", tt.Texts())
	}
	if err := tt.Click("新建群聊"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "新群聊" })
	tt.Frame()
	if err := tt.Click("群名"); err != nil {
		t.Fatalf("群名: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("评审组")
	tt.Frame()
	s.mu.Lock()
	if s.bots.dialog == nil || s.bots.dialog.room.Name != "评审组" {
		name := ""
		if s.bots.dialog != nil {
			name = s.bots.dialog.room.Name
		}
		s.mu.Unlock()
		t.Fatalf("group name field did not take: %q", name)
	}
	hasIndex := false
	indexName := s.agentName()
	for _, ct := range s.roomContacts() {
		hasIndex = hasIndex || ct.ID == bots.IndexID
	}
	s.bots.dialog.members = []string{"writer", "reviewer"}
	s.mu.Unlock()
	if !hasIndex {
		t.Fatal("Index is not offered as a group member")
	}
	tt.Frame()
	if err := tt.Click("创建群聊"); err != nil {
		t.Fatalf("创建群聊: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		return s.bots.dialog == nil && strings.HasPrefix(s.page, pageRoom) && !s.bots.loading && len(s.bots.rooms) == 1
	})
	tt.Frame()
	id := strings.TrimPrefix(s.page, pageRoom)
	s.mu.Lock()
	r, ok := s.roomByID(id)
	s.mu.Unlock()
	if !ok || r.Name != "评审组" || len(r.Members) != 2 || r.Members[0].Name != "写手" || r.Members[1].Name != "审稿" {
		t.Fatalf("room %+v %v", r, ok)
	}
	rooms, err := s.App.BotRooms()
	if err != nil || len(rooms) != 1 || rooms[0].ID != id || rooms[0].Name != "评审组" {
		t.Fatalf("room not on disk: %v %v", rooms, err)
	}
	if !tt.HasText("评审组") || !tt.HasText("写手") || !tt.HasText("审稿") {
		t.Fatalf("group page lacks its name and members: %v", tt.Texts())
	}
	// Back to the tasks: the sidebar lists the group and opens it.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("评审组") || !tt.HasText("还没有消息") {
		t.Fatalf("group missing from the sidebar: %v", tt.Texts())
	}
	if err := tt.Click("评审组"); err != nil {
		t.Fatalf("click group row: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.page == roomPage(id) })
	// Reading rooms again from disk (as a new window does) still lists it.
	s.mu.Lock()
	s.page = PageTasks
	s.bots.rooms = nil
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })
	tt.Frame()
	if !tt.HasText("评审组") {
		t.Fatalf("room lost after reload: %v", tt.Texts())
	}
	if indexName == "" {
		t.Fatal("Index has no name")
	}
}

func TestBotRoomMentionsAndReplies(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r, err := s.App.CreateRoom("评审组", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })
	tt.Frame()

	// Typing @ shows every member and 所有人.
	if err := tt.Click("消息"); err != nil {
		t.Fatalf("composer: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("@")
	tt.Frame()
	for _, name := range []string{"提及 写手", "提及 审稿", "提及 所有人"} {
		if _, ok := tt.Find(name); !ok {
			t.Fatalf("mention menu lacks %s: %v", name, tt.Texts())
		}
	}
	if err := tt.Click("提及 所有人"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ch := s.roomChatState(r.ID)
	s.mu.Lock()
	input := ch.input
	s.mu.Unlock()
	if input != "@所有人 " {
		t.Fatalf("mention did not fill the box: %q", input)
	}

	old := roomSend
	t.Cleanup(func() { roomSend = old })
	var mu sync.Mutex
	roomSend = func(a *app.App, ctx context.Context, id, text string, update func(bots.Post)) error {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		posts := []bots.Post{
			{Sender: "我", Text: text, At: now},
			{Sender: "写手", Text: "**第一**", At: now.Add(time.Second)},
			{Sender: "审稿", Text: "回复失败：模型错误", At: now.Add(2 * time.Second), Failed: true},
		}
		for _, p := range posts {
			roomPostDisk(s, id, p)
			update(p)
		}
		return nil
	}
	s.mu.Lock()
	setDraft(&ch.input, "@所有人 大家好")
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	until(t, tt, s, func() bool {
		return !ch.sending && len(ch.recips) == 0 && !s.bots.loading && len(s.bots.rooms) == 1 && len(s.bots.rooms[0].Posts) == 3
	})
	tt.Frame()
	for _, want := range []string{"第一", "回复失败：模型错误", "@所有人 大家好"} {
		if !tt.HasText(want) {
			t.Fatalf("page lacks %q: %v", want, tt.Texts())
		}
	}
	first, ok1 := tt.Find("第一")
	last, ok2 := tt.Find("回复失败：模型错误")
	if ok1 && ok2 && first.Y >= last.Y {
		t.Fatalf("replies are not oldest first: %v then %v", first, last)
	}
	s.mu.Lock()
	atEnd := ch.list.AtEnd()
	s.mu.Unlock()
	if !atEnd {
		t.Fatal("list did not follow the end")
	}
	// The sidebar row carries the last post in one line.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("审稿：回复失败：模型错误") {
		t.Fatalf("sidebar lacks the last message: %v", tt.Texts())
	}
}

func TestBotRoomRunsOffPage(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r, err := s.App.CreateRoom("评审组", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })
	tt.Frame()

	old := roomSend
	t.Cleanup(func() { roomSend = old })
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	roomSend = func(a *app.App, ctx context.Context, id, text string, update func(bots.Post)) error {
		mu.Lock()
		p := bots.Post{Sender: "我", Text: text, At: time.Now()}
		roomPostDisk(s, id, p)
		mu.Unlock()
		update(p)
		close(started)
		<-release
		p = bots.Post{Sender: "写手", Text: "后台回复", At: time.Now()}
		mu.Lock()
		roomPostDisk(s, id, p)
		mu.Unlock()
		update(p)
		return nil
	}
	ch := s.roomChatState(r.ID)
	s.mu.Lock()
	setDraft(&ch.input, "傍晚好")
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	<-started
	// Leave the page while the member is still answering.
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	close(release)
	until(t, tt, s, func() bool {
		return !ch.sending && !s.bots.loading && len(s.bots.rooms) == 1 && len(s.bots.rooms[0].Posts) == 2
	})
	tt.Frame()
	if !tt.HasText("评审组") || !tt.HasText("写手：后台回复") {
		t.Fatalf("sidebar lost the reply: %v", tt.Texts())
	}
	if err := tt.Click("评审组"); err != nil {
		t.Fatalf("reopen room: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.page == roomPage(r.ID) })
	tt.Frame()
	if !tt.HasText("傍晚好") || !tt.HasText("后台回复") {
		t.Fatalf("messages lost after leaving the page: %v", tt.Texts())
	}
}

func TestBotRoomStop(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r, err := s.App.CreateRoom("评审组", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })
	tt.Frame()

	old := roomSend
	t.Cleanup(func() { roomSend = old })
	started := make(chan struct{})
	roomSend = func(a *app.App, ctx context.Context, id, text string, update func(bots.Post)) error {
		p := bots.Post{Sender: "我", Text: text, At: time.Now()}
		roomPostDisk(s, id, p)
		update(p)
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	ch := s.roomChatState(r.ID)
	s.mu.Lock()
	setDraft(&ch.input, "开始吧")
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	<-started
	until(t, tt, s, func() bool { return ch.sending && ch.active == "写手" })
	tt.Frame()
	if !tt.HasText("写手 正在回复…") {
		t.Fatalf("page does not name the member replying: %v", tt.Texts())
	}
	if !tt.HasText("进行中") {
		t.Fatalf("sidebar does not say 进行中: %v", tt.Texts())
	}
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("stop button: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !ch.sending && ch.cancel == nil })
	tt.Frame()
	if ch.err != "" {
		t.Fatalf("stopped reply left an error: %q", ch.err)
	}
	s.mu.Lock()
	posts := len(s.bots.rooms[0].Posts)
	s.mu.Unlock()
	if posts != 1 {
		t.Fatalf("stopped reply posted more: %d", posts)
	}
	if tt.HasText("进行中") {
		t.Fatalf("sidebar still says 进行中 after stop: %v", tt.Texts())
	}
}

func TestBotRoomSidebarOrderAndDelete(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	oldRoom, err := s.App.CreateRoom("旧群", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	newRoom, err := s.App.CreateRoom("新群", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(newRoom.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 2 })
	tt.Frame()

	now := time.Now()
	s.mu.Lock()
	for i := range s.bots.rooms {
		switch s.bots.rooms[i].ID {
		case oldRoom.ID:
			s.bots.rooms[i].Posts = []bots.Post{{Sender: "写手", Text: "老消息", At: now.Add(-3 * time.Hour)}}
		case newRoom.ID:
			s.bots.rooms[i].Posts = []bots.Post{{Sender: "审稿", Text: "新消息", At: now.Add(-time.Hour)}}
		}
	}
	for i := range s.bots.contacts {
		switch s.bots.contacts[i].ID {
		case "writer":
			s.bots.contacts[i].Last = &bots.Message{ID: "old-bot", From: "bot", Text: "旧话", TS: now.Add(-2 * time.Hour)}
		case "reviewer":
			s.bots.contacts[i].Last = &bots.Message{ID: "new-bot", From: "bot", Text: "新话", TS: now.Add(-30 * time.Minute)}
		}
	}
	order := s.rosterEntries()
	var names []string
	for _, it := range order {
		if it.room != nil {
			names = append(names, it.room.Name)
		} else if it.contact.ID == "writer" || it.contact.ID == "reviewer" {
			names = append(names, it.contact.Name)
		}
	}
	s.mu.Unlock()
	if strings.Join(names, ",") != "审稿,新群,写手,旧群" {
		t.Fatalf("groups and bots are not mixed by activity: %v", names)
	}
	tt.Frame()
	if !tt.HasText("新群") || !tt.HasText("审稿：新消息") || !tt.HasText("写手：老消息") {
		t.Fatalf("sidebar rows missing group lines: %v", tt.Texts())
	}
	// The folded rail still draws the room's composed picture and opens it.
	s.mu.Lock()
	s.sidebarOff = true
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("新群") {
		t.Fatalf("rail has no room: %v", tt.Texts())
	}
	s.mu.Lock()
	s.sidebarOff = false
	s.page = roomPage(newRoom.ID)
	s.mu.Unlock()
	tt.Frame()

	// Group settings rename it; the page and sidebar follow.
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("room menu: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("群设置"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "群设置" })
	tt.Frame()
	if !tt.HasText("保存群设置") || !tt.HasText("未点名时全员回复") {
		t.Fatalf("group settings form missing: %v", tt.Texts())
	}
	s.mu.Lock()
	s.bots.dialog.room.Name = "改名群"
	s.mu.Unlock()
	if err := tt.Click("保存群设置"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog == nil && !s.bots.loading })
	tt.Frame()
	if !tt.HasText("改名群") {
		t.Fatalf("rename did not show: %v", tt.Texts())
	}

	// Delete from the menu asks first.
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("删除这个群聊？") || !tt.HasText("确认删除") {
		t.Fatalf("delete did not ask: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rooms, err := s.App.BotRooms(); err != nil || len(rooms) != 2 {
		t.Fatalf("cancel deleted the room: %v %v", rooms, err)
	}
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.bots.rooms) == 1 && !s.bots.loading && s.page == PageTasks })
	tt.Frame()
	rooms, err := s.App.BotRooms()
	if err != nil || len(rooms) != 1 || rooms[0].ID != oldRoom.ID {
		t.Fatalf("deleted room remains: %v %v", rooms, err)
	}
	if tt.HasText("改名群") {
		t.Fatalf("deleted room still in the sidebar: %v", tt.Texts())
	}
}

func TestBotRoomPageMissing(t *testing.T) {
	s, tt := newShell(t)
	offSettings(s)
	tt.SetSize(1280, 900)
	s.mu.Lock()
	s.page = roomPage("gone")
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("群聊不在了") {
		t.Fatalf("missing room page: %v", tt.Texts())
	}
}

func TestBotRoomStopOnClose(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r, err := s.App.CreateRoom("评审组", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })

	old := roomSend
	t.Cleanup(func() { roomSend = old })
	started := make(chan struct{})
	canceled := make(chan struct{})
	roomSend = func(a *app.App, ctx context.Context, id, text string, update func(bots.Post)) error {
		close(started)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}
	ch := s.roomChatState(r.ID)
	s.mu.Lock()
	ch.input = "关闭窗口"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	<-started
	s.HangUpTerminals()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the window did not cancel the group reply")
	}
	// Keep cleanup from depending on a write after the TempDir is gone.
	if _, err := os.Stat(filepath.Join(s.App.Layout.Root, "contacts", "rooms.json")); err != nil {
		t.Fatal(err)
	}
}

package shell

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/i18n"
)

// projectRoom makes a group with a goal and opens its page, ready for a test
// of its project side (the overview strip, its cards and its settings).
func projectRoom(t *testing.T, s *Shell, name, goal string, ids ...string) bots.Room {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.App.CreateRoom(name, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	if goal != "" {
		if r, err = s.App.SetRoomGoal(r.ID, goal); err != nil {
			t.Fatal(err)
		}
	}
	s.openRoom(r.ID)
	return r
}

// roomFormIdle waits until the settings form has heard back from the app:
// no field's save is under way.
func roomFormIdle(t *testing.T, tt *ui.Tester, s *Shell, d *botDialog) {
	t.Helper()
	until(t, tt, s, func() bool { return d.project.busy == "" && !s.bots.loading })
}

// foldSidebar folds the sidebar to its rail and lets its transition end, so
// a name the page shows is the only one the tester finds.
func foldSidebar(t *testing.T, tt *ui.Tester, s *Shell) {
	t.Helper()
	s.mu.Lock()
	s.sidebarOff = true
	s.mu.Unlock()
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
}

// roomSay puts a message in the group as a member's committed post, on disk
// as the app keeps them, and has the window read the group again.
func roomSay(s *Shell, id string, p bots.Post) {
	s.mu.Lock()
	s.bots.loading = false
	s.bots.again = false
	s.mu.Unlock()
	roomPostDisk(s, id, p)
	s.mu.Lock()
	s.loadContacts()
	s.mu.Unlock()
}

// roomHas waits for the page to say text.
func roomHas(t *testing.T, tt *ui.Tester, s *Shell, text string) {
	t.Helper()
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText(text) })
}

// roomOut waits for cond, which reads the app outside the window's lock (the
// app's own lock is taken by the read the window starts, so under mu it
// could wait on itself), redrawing as it goes.
func roomOut(t *testing.T, tt *ui.Tester, s *Shell, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; {
		tt.Frame()
		if cond() {
			s.mu.Lock()
			loading := s.bots.loading
			s.mu.Unlock()
			if !loading {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func roomDisk(t *testing.T, s *Shell) []bots.Room {
	t.Helper()
	var rooms []bots.Room
	if err := fsutil.ReadJSON(filepath.Join(s.App.Layout.Root, "contacts", "rooms.json"), &rooms); err != nil {
		t.Fatal(err)
	}
	return rooms
}

// The new-group form takes an optional goal, says what it is for, and the
// group's page shows the goal in its strip; one made without a goal has only
// the way to write one.
func TestBotRoomNewFormGoal(t *testing.T) {
	s, tt := roomTestSetup(t)
	tt.Frame()
	if err := tt.Click("添加 Bot"); err != nil {
		t.Fatalf("plus menu: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("新建群聊"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "新群聊" })
	tt.Frame()
	for _, want := range []string{"目标（可选）", "写了目标，群里的 Bot 就能领活；不写也能先聊。"} {
		if !tt.HasText(want) {
			t.Fatalf("new-group form lacks %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("选择文件夹") {
		t.Fatalf("the form asks for a folder: %v", tt.Texts())
	}
	s.mu.Lock()
	d := s.bots.dialog
	d.room.Name = "发布组"
	d.members = []string{"writer", "reviewer"}
	s.mu.Unlock()
	if err := tt.Click("目标（可选）"); err != nil {
		t.Fatalf("goal field: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("把新版本发出去")
	tt.Frame()
	s.mu.Lock()
	goal := s.bots.dialog.room.Goal
	s.mu.Unlock()
	if goal != "把新版本发出去" {
		t.Fatalf("goal field did not take: %q", goal)
	}
	if err := tt.Click("创建群聊"); err != nil {
		t.Fatalf("创建群聊: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		return s.bots.dialog == nil && strings.HasPrefix(s.page, pageRoom) && !s.bots.loading && len(s.bots.rooms) == 1
	})
	tt.Frame()
	id := strings.TrimPrefix(s.page, pageRoom)
	rooms, err := s.App.BotRooms()
	if err != nil || len(rooms) != 1 || rooms[0].ID != id || rooms[0].Goal != "把新版本发出去" {
		t.Fatalf("goal not saved with the room: %v %v", rooms, err)
	}
	for _, want := range []string{"目标", "把新版本发出去", "进行中 0 · 排队 0 · 完成 0"} {
		if !tt.HasText(want) {
			t.Fatalf("the strip lacks %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("写上目标") {
		t.Fatalf("a group with a goal still offers 写上目标: %v", tt.Texts())
	}

	// A group without a goal: no counts, only the way to write one.
	s.mu.Lock()
	r, err := s.App.CreateRoom("闲聊", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomHas(t, tt, s, "写上目标")
	tt.Frame()
	if tt.HasText("进行中 ") || tt.HasText("目标：") {
		t.Fatalf("a group without a goal shows counts or a goal: %v", tt.Texts())
	}
	if err := tt.Click("写上目标"); err != nil {
		t.Fatalf("写上目标: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "群设置" })
	tt.Frame()
	if _, ok := tt.Find("目标"); !ok {
		t.Fatalf("写上目标 did not open the goal field: %v", tt.Texts())
	}
	// The goal is typed and saved from there; the page then has a strip.
	if err := tt.Click("目标"); err != nil {
		t.Fatalf("目标: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("把周报写好")
	tt.Frame()
	if err := tt.Click("保存目标"); err != nil {
		t.Fatalf("保存目标: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.bots.dialog == nil || tt.HasText("进行中 ") })
	s.mu.Lock()
	dialog := s.bots.dialog
	s.mu.Unlock()
	if dialog != nil {
		if err := tt.Click("关闭 Bot 管理"); err != nil {
			t.Fatalf("close the settings: %v %v", err, tt.Texts())
		}
	}
	roomHas(t, tt, s, "目标：把周报写好")
}

// A group's strip says which project its cards share and how its cards are
// going, and opens the project; its cards are listed in the conversation by
// when they were made, one line each, in place as they change, and a click
// opens the card on the board.
func TestBotRoomOverviewAndCards(t *testing.T) {
	s, tt := roomTestSetup(t)
	proj, err := s.App.Workspaces.Create("季报", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{*proj}
	r, err := s.App.CreateRoom("发布组", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err = s.App.SetRoomGoal(r.ID, "把版本发出去"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err = s.App.SetRoomWorkspace(r.ID, proj.ID); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Hour)
	for _, c := range []board.Card{
		{ID: "c-run", Title: "写发布公告", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running, Room: r.ID, WorkspaceID: proj.ID, CreatedAt: now, UpdatedAt: now, Deliverable: &board.Deliverable{Kind: "text", Summary: "公告写了一半"}},
		{ID: "c-queue", Title: "核对版本号", Assignee: "reviewer", Home: s.App.Identity.ID, Origin: "me", State: board.Queued, Room: r.ID, WorkspaceID: proj.ID, CreatedAt: now.Add(time.Minute), UpdatedAt: now},
		{ID: "c-done", Title: "整理变更记录", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Done, Room: r.ID, WorkspaceID: proj.ID, CreatedAt: now.Add(2 * time.Minute), UpdatedAt: now, Deliverable: &board.Deliverable{Kind: "text", Summary: "共 12 条变更"}},
		{ID: "c-other", Title: "别的群的卡片", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running, CreatedAt: now},
	} {
		if _, err = s.App.Board.Put(c); err != nil {
			s.mu.Unlock()
			t.Fatal(err)
		}
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomHas(t, tt, s, "季报")
	tt.Frame()
	for _, want := range []string{"目标", "把版本发出去", "项目：季报", "进行中 1 · 排队 1 · 完成 1", "写发布公告", "核对版本号", "整理变更记录", "公告写了一半", "共 12 条变更"} {
		if !tt.HasText(want) {
			t.Fatalf("the page lacks %q: %v", want, tt.Texts())
		}
	}
	// Another group's card is not listed (the sidebar's bot row may still
	// say 写手 is at work on it, so the sidebar is folded for this check).
	foldSidebar(t, tt, s)
	if tt.HasText("别的群的卡片") {
		t.Fatalf("another group's card is listed: %v", tt.Texts())
	}
	s.mu.Lock()
	s.sidebarOff = false
	s.mu.Unlock()
	tt.Frame()
	// A message before and after the cards: all by time.
	s.mu.Lock()
	for i := range s.bots.rooms {
		if s.bots.rooms[i].ID == r.ID {
			s.bots.rooms[i].Posts = []bots.Post{
				{Sender: "写手", Text: "第一句话", At: now.Add(-time.Minute)},
				{Sender: "审稿", Text: "最后一句", At: now.Add(10 * time.Minute)},
			}
		}
	}
	s.mu.Unlock()
	tt.Frame()
	y := func(text string) float32 {
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("no %q: %v", text, tt.Texts())
		}
		return r.Y
	}
	if !(y("第一句话") < y("写发布公告") && y("写发布公告") < y("核对版本号") && y("核对版本号") < y("整理变更记录") && y("整理变更记录") < y("最后一句")) {
		t.Fatalf("cards and messages are not by time: %v", tt.Texts())
	}
	// The card changes in place.
	s.mu.Lock()
	if _, err := s.App.Board.Update("c-queue", func(c *board.Card) error {
		c.State, c.Deliverable = board.Done, &board.Deliverable{Kind: "text", Summary: "版本号核对无误"}
		return nil
	}); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		return !s.bots.loading && tt.HasText("版本号核对无误")
	})
	tt.Frame()
	for _, want := range []string{"进行中 1 · 排队 0 · 完成 2", "公告写了一半"} {
		if !tt.HasText(want) {
			t.Fatalf("after the change the page lacks %q: %v", want, tt.Texts())
		}
	}
	// Opening a card goes to the board with that card selected.
	if err := tt.Click("整理变更记录"); err != nil {
		t.Fatalf("click the card: %v %v", err, tt.Texts())
	}
	s.mu.Lock()
	page, sel := s.page, s.taskSel
	s.mu.Unlock()
	if page != PageTasks || sel != "b:c-done" {
		t.Fatalf("the card did not open on the board: %q %q", page, sel)
	}
	// The project's name opens the project.
	s.mu.Lock()
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomHas(t, tt, s, "打开项目")
	if err := tt.Click("打开项目"); err != nil {
		t.Fatalf("打开项目: %v %v", err, tt.Texts())
	}
	s.mu.Lock()
	page = s.page
	s.mu.Unlock()
	if page != pageWS+proj.ID {
		t.Fatalf("the project did not open: %q", page)
	}
	// rooms.json keeps only the messages: the cards are the board's.
	for _, room := range roomDisk(t, s) {
		for _, p := range room.Posts {
			if strings.Contains(p.Text, "写发布公告") {
				t.Fatalf("a card was written into the room's messages: %+v", p)
			}
		}
	}
}

// A paused group says why, loudly, with 继续; a key point waiting for the
// owner says so with 看过了，继续, which confirms it and goes on. 继续 alone
// does not confirm a waiting key point: it is not offered then, and the
// strip keeps saying what waits.
func TestBotRoomPauseStrip(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	if _, err := s.App.PauseRoom(r.ID, "等资料齐了"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomHas(t, tt, s, "已暂停")
	tt.Frame()
	for _, want := range []string{"已暂停：等资料齐了", "在等你说继续"} {
		if !tt.HasText(want) {
			t.Fatalf("the pause is not said: %q %v", want, tt.Texts())
		}
	}
	if tt.HasText("看过了，继续") {
		t.Fatalf("an owner's pause offers 看过了: %v", tt.Texts())
	}
	if err := tt.Click("继续"); err != nil {
		t.Fatalf("继续: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !s.bots.loading && !tt.HasText("已暂停") })
	tt.Frame()
	room, _ := s.App.GetRoom(r.ID)
	if room.PausedByOwner {
		t.Fatalf("still paused by owner: %+v", room)
	}

	// A key point waiting for confirmation is the other pause.
	s.mu.Lock()
	ms, err := s.App.AddRoomMilestone(r.ID, "初稿")
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err = s.App.ReachRoomMilestone(r.ID, ms.Milestones[0].ID); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.loadContacts()
	s.mu.Unlock()
	roomHas(t, tt, s, "看过了，继续")
	tt.Frame()
	for _, want := range []string{"在等你确认关键节点「初稿」", "看过了，继续"} {
		if !tt.HasText(want) {
			t.Fatalf("the waiting point is not said: %q %v", want, tt.Texts())
		}
	}
	if tt.HasText("已暂停：主人") {
		t.Fatalf("a waiting point reads as the owner's pause: %v", tt.Texts())
	}
	// The owner pauses too: both are said, and the point's button confirms
	// only the point, leaving the owner's pause standing.
	s.mu.Lock()
	if _, err = s.App.PauseRoom(r.ID, "再想想"); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.loadContacts()
	s.mu.Unlock()
	roomHas(t, tt, s, "再想想")
	tt.Frame()
	if !tt.HasText("看过了，继续") || !tt.HasText("再想想") {
		t.Fatalf("both pauses are not said: %v", tt.Texts())
	}
	if err := tt.Click("看过了，继续"); err != nil {
		t.Fatalf("看过了，继续: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		return !s.bots.loading && !tt.HasText("在等你确认关键节点") && tt.HasText("再想想")
	})
	tt.Frame()
	if tt.HasText("看过了，继续") || !tt.HasText("继续") {
		t.Fatalf("after confirming the point the owner's pause has no plain 继续: %v", tt.Texts())
	}
	if err := tt.Click("继续"); err != nil {
		t.Fatalf("继续: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !s.bots.loading && !tt.HasText("已暂停") })
	room, _ = s.App.GetRoom(r.ID)
	if room.Paused {
		t.Fatalf("still paused: %+v", room)
	}
}

func projectRoomNoOpen(t *testing.T, s *Shell, name, goal string, ids ...string) bots.Room {
	t.Helper()
	r, err := s.App.CreateRoom(name, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.App.SetRoomGoal(r.ID, goal); err != nil {
		t.Fatal(err)
	}
	return r
}

// Group settings change the goal, the agreement (saying that the cards at
// work are told), the project, the caps (an empty field says its default),
// key points and the pause; the app's refusal lands under its own field.
func TestBotRoomProjectSettings(t *testing.T) {
	s, tt := roomTestSetup(t)
	one, err := s.App.Workspaces.Create("项目一", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.App.Workspaces.Create("项目二", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{*one, *two}
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomHas(t, tt, s, "进行中 0")
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("room menu: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("群设置"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "群设置" })
	tt.Frame()
	for _, want := range []string{"目标", "约定", "项目", "项目一", "项目二", "同时进行几张", "用量上限", "关键节点", "暂停", "留空默认 12", "留空默认 2000000"} {
		if !tt.HasText(want) {
			t.Fatalf("the settings lack %q: %v", want, tt.Texts())
		}
	}
	for _, banned := range []string{"工作区", "token", "里程碑", "上限 ID"} {
		if tt.HasText(banned) {
			t.Fatalf("the settings say %q: %v", banned, tt.Texts())
		}
	}

	s.mu.Lock()
	d := s.bots.dialog
	s.mu.Unlock()
	// The goal: typed over and saved.
	if err := tt.Click("目标"); err != nil {
		t.Fatalf("目标: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Command("selectAll")
	tt.Type("把版本发出去，并写好公告")
	tt.Frame()
	if err := tt.Click("保存目标"); err != nil {
		t.Fatalf("保存目标: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && r.Goal == "把版本发出去，并写好公告"
	})
	roomFormIdle(t, tt, s, d)
	// The agreement: typed and saved, and the cards at work are told.
	if err := tt.Click("约定"); err != nil {
		t.Fatalf("约定: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("先写测试，再改代码")
	tt.Frame()
	if err := tt.Click("保存约定"); err != nil {
		t.Fatalf("保存约定: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText("正在做的卡片会收到通知") })
	room, _ := s.App.GetRoom(r.ID)
	if room.Rules != "先写测试，再改代码" || room.RulesRev != 1 {
		t.Fatalf("rules not saved: %+v", room)
	}
	// The caps are typed into their fields and saved.
	if err := tt.Click("同时进行几张"); err != nil {
		t.Fatalf("同时进行几张: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("3")
	tt.Frame()
	if err := tt.Click("保存上限"); err != nil {
		t.Fatalf("保存上限: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && r.Limits.ActiveCards == 3
	})
	roomFormIdle(t, tt, s, d)
	if !tt.HasText("现在：3") || !tt.HasText("留空默认 2000000") {
		t.Fatalf("the caps do not say their values: %v", tt.Texts())
	}
	// A refusal lands under the field it is about, in the app's words.
	// The form takes no typing while a save is under way; the caps are
	// typed once the first save has come back to the form.
	roomFormIdle(t, tt, s, d)
	s.mu.Lock()
	d.project.tokens = "-5"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存上限"); err != nil {
		t.Fatalf("保存上限: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return tt.HasText("群上限不能是负数") })
	// Another project: the group's cards follow it. (The sidebar lists the
	// projects by name too; folded, only the form's chip carries the name.)
	foldSidebar(t, tt, s)
	if err := tt.Click("项目二"); err != nil {
		t.Fatalf("pick 项目二: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && r.WorkspaceID == two.ID
	})
	roomFormIdle(t, tt, s, d)
	tt.Frame()
	s.mu.Lock()
	dialogOpen := s.bots.dialog != nil
	s.mu.Unlock()
	if !dialogOpen {
		t.Fatalf("the settings closed on 换项目: %v", tt.Texts())
	}
	if !tt.HasText("现在用「项目二」。") {
		t.Fatalf("the settings do not show the new project: %v", tt.Texts())
	}
	// Key points: add one, rename it.
	s.mu.Lock()
	d.project.newPoint = "初稿"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("添加: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && len(r.Milestones) == 1 && tt.HasText("初稿")
	})
	roomFormIdle(t, tt, s, d)
	if err := tt.Click("改名"); err != nil {
		t.Fatalf("改名: %v %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	if d.project.renaming == "" {
		s.mu.Unlock()
		t.Fatalf("改名 did not open the name field: %v", tt.Texts())
	}
	d.project.rename = "初稿完成"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("保存 the rename: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && r.Milestones[0].Title == "初稿完成"
	})
	// An empty point is refused by the app, said under the list.
	// Pause and go on from the settings: the pause is at the foot of the
	// form, so the form is scrolled to it first. The page's strip behind the
	// dialog says 继续 too once the group is paused; the form is the window's
	// whatever page is under it, so the group's page is put away for the
	// press and brought back after it.
	tt.Scroll(640, 500, 0, 4000)
	tt.Frame()
	if pos, ok := tt.Find("暂停"); !ok || pos.W == 0 {
		t.Fatalf("暂停 is not in view: %v %v", pos, tt.Texts())
	}
	if err := tt.Click("暂停"); err != nil {
		t.Fatalf("暂停: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && r.PausedByOwner && tt.HasText("继续")
	})
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("继续"); err != nil {
		t.Fatalf("继续: %v %v", err, tt.Texts())
	}
	roomOut(t, tt, s, func() bool {
		r, _ := s.App.GetRoom(r.ID)
		return !s.bots.loading && !r.Paused && tt.HasText("暂停")
	})
	s.mu.Lock()
	s.page = roomPage(r.ID)
	stillOpen := s.bots.dialog == d
	s.mu.Unlock()
	tt.Frame()
	if !stillOpen {
		t.Fatalf("继续 in the settings closed them: %v", tt.Texts())
	}
}

// 变成卡片 on a message opens a small form prefilled with it, makes a card
// of the group (with a goal) or an ordinary card for Index (without one),
// keeps the owner's words whole, and the message then says which card it
// became and offers no second one.
func TestBotRoomMakeCard(t *testing.T) {
	s, tt := roomTestSetup(t)
	// A group's project is made under the default folder's parent, as the
	// settings name it.
	st, err := s.App.Settings()
	if err != nil {
		t.Fatal(err)
	}
	st.ScratchDir = t.TempDir()
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	s.openRoom(r.ID)
	s.mu.Unlock()
	now := time.Now()
	roomSay(s, r.ID, bots.Post{Sender: "写手", Text: "我来写发布公告", At: now})
	roomHas(t, tt, s, "我来写发布公告")
	// The sidebar lists the members by name too; folded, only the form's
	// chips carry them.
	foldSidebar(t, tt, s)
	if err := tt.Click("变成卡片"); err != nil {
		t.Fatalf("变成卡片: %v %v", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"标题", "内容", "做到什么算完", "创建卡片"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the form lacks %q: %v", want, tt.Texts())
		}
	}
	s.mu.Lock()
	d := s.roomChatState(r.ID).card
	title, body, assignee := d.title, d.body, d.assignee
	s.mu.Unlock()
	if title != "我来写发布公告" || body != "我来写发布公告" {
		t.Fatalf("not prefilled with the message: %q %q", title, body)
	}
	// No Index in this group: the speaker is the default.
	if assignee != "writer" {
		t.Fatalf("default assignee %q", assignee)
	}
	// Pick the other member, set what counts as done, and create.
	if err := tt.Click("交给 审稿"); err != nil {
		t.Fatalf("pick 审稿: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("做到什么算完"); err != nil {
		t.Fatalf("做到什么算完: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("公告发到博客")
	tt.Frame()
	if err := tt.Click("创建卡片"); err != nil {
		t.Fatalf("创建卡片: %v %v", err, tt.Texts())
	}
	// Making the card makes the group's project folder too, which takes a
	// moment; the form closes once it is done, or says why it was not.
	until(t, tt, s, func() bool {
		f := s.roomChatState(r.ID).card
		return !s.bots.loading && (f == nil || !f.busy)
	})
	s.mu.Lock()
	ferr := ""
	if f := s.roomChatState(r.ID).card; f != nil {
		ferr = f.err
	}
	s.mu.Unlock()
	if ferr != "" {
		t.Fatalf("the card was not made: %s", ferr)
	}
	tt.Frame()
	cards := s.App.BoardView()
	var made *app.BoardItem
	for i := range cards {
		if cards[i].Room == r.ID {
			made = &cards[i]
		}
	}
	if made == nil || made.Title != "我来写发布公告" || made.Assignee != "reviewer" || made.UserWords != "我来写发布公告" || made.DoneMeans != "公告发到博客" {
		t.Fatalf("the card is not as the form said: %+v", made)
	}
	if made.WorkspaceID == "" {
		t.Fatalf("a group's card has no project: %+v", made)
	}
	// The card is in the conversation, the message says what it became, and
	// there is no second 变成卡片 on it.
	if _, ok := tt.Find("已变成卡片：我来写发布公告"); !ok {
		t.Fatalf("the message does not say its card: %v", tt.Texts())
	}
	if _, ok := tt.Find("变成卡片"); ok {
		t.Fatalf("the message offers a second card: %v", tt.Texts())
	}
	// The group's project, made with the card, is named on the page.
	w, err := s.App.Workspaces.Find(made.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("项目：" + w.Name) {
		t.Fatalf("the page does not name the group's project: %v", tt.Texts())
	}
	if err := tt.Click("已变成卡片：我来写发布公告"); err != nil {
		t.Fatalf("open the made card: %v %v", err, tt.Texts())
	}
	s.mu.Lock()
	page, sel := s.page, s.taskSel
	s.mu.Unlock()
	if page != PageTasks || sel != "b:"+made.ID {
		t.Fatalf("the made card did not open: %q %q", page, sel)
	}
	// After a reload the message still knows its card, by its UserWords.
	s.mu.Lock()
	s.openRoom(r.ID)
	delete(s.bots.roomChats, r.ID)
	s.bots.rooms = nil
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText("已变成卡片：我来写发布公告") })
	tt.Frame()
	if _, ok := tt.Find("变成卡片"); ok {
		t.Fatalf("after a reload the message offers a second card: %v", tt.Texts())
	}

	// A group without a goal: the card is an ordinary one for Index, unless
	// the owner picks a member; Index is the default when she is in.
	s.mu.Lock()
	r2, err := s.App.CreateRoom("闲聊", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r2.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 2 })
	roomSay(s, r2.ID, bots.Post{Sender: "审稿", Text: "帮我把会议纪要整理一下", At: now})
	roomHas(t, tt, s, "帮我把会议纪要整理一下")
	foldSidebar(t, tt, s)
	if err := tt.Click("变成卡片"); err != nil {
		t.Fatalf("变成卡片 in a group without a goal: %v %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	f2 := s.roomChatState(r2.ID).card
	if f2.assignee != "reviewer" {
		s.mu.Unlock()
		t.Fatalf("without Index and a goal the speaker should be default: %q", f2.assignee)
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("创建卡片"); err != nil {
		t.Fatalf("创建卡片: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		f := s.roomChatState(r2.ID).card
		return !s.bots.loading && (f == nil || !f.busy)
	})
	s.mu.Lock()
	ferr = ""
	if f := s.roomChatState(r2.ID).card; f != nil {
		ferr = f.err
	}
	s.mu.Unlock()
	if ferr != "" {
		t.Fatalf("the card for Index was not made: %s", ferr)
	}
	roomHas(t, tt, s, "已变成卡片：帮我把会议纪要整理一下")
	for _, it := range s.App.BoardView() {
		if it.UserWords == "帮我把会议纪要整理一下" && (it.Room != "" || it.Assignee != bots.IndexID) {
			t.Fatalf("a group without a goal made a group card: %+v", it)
		}
	}
}

// With Index in the group she is the default for a made card, and she is
// among the choices; a member who is not in the group is not.
func TestBotRoomMakeCardDefaultsToIndex(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", bots.IndexID, "writer")
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomSay(s, r.ID, bots.Post{Sender: "写手", Text: "我来写发布公告", At: time.Now()})
	roomHas(t, tt, s, "我来写发布公告")
	foldSidebar(t, tt, s)
	if err := tt.Click("变成卡片"); err != nil {
		t.Fatalf("变成卡片: %v %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	indexName, assignee := s.agentName(), s.roomChatState(r.ID).card.assignee
	s.mu.Unlock()
	if assignee != bots.IndexID {
		t.Fatalf("Index in the group is not the default: %q", assignee)
	}
	if _, ok := tt.Find("交给 " + indexName); !ok {
		t.Fatalf("Index is not among the choices: %v", tt.Texts())
	}
	if _, ok := tt.Find("交给 写手"); !ok {
		t.Fatalf("写手 is not among the choices: %v", tt.Texts())
	}
	if _, ok := tt.Find("交给 审稿"); ok {
		t.Fatalf("a bot outside the group is a choice: %v", tt.Texts())
	}
}

// Deleting a group that still has cards not done asks with how many, offers
// 一起取消并删除 and 先不删, and says the project and its files stay.
func TestBotRoomDeleteWithCards(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	now := time.Now()
	for _, c := range []board.Card{
		{ID: "c-open", Title: "写发布公告", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running, Room: r.ID, CreatedAt: now, UpdatedAt: now},
		{ID: "c-open2", Title: "核对版本号", Assignee: "reviewer", Home: s.App.Identity.ID, Origin: "me", State: board.Queued, Room: r.ID, CreatedAt: now, UpdatedAt: now},
		{ID: "c-done", Title: "整理变更记录", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Done, Room: r.ID, CreatedAt: now, UpdatedAt: now},
	} {
		if _, err := s.App.Board.Put(c); err != nil {
			s.mu.Unlock()
			t.Fatal(err)
		}
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText("写发布公告") })
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"删除这个群聊？", "2 张没做完的卡片", "项目和文件不会删", "一起取消并删除", "先不删"} {
		if !tt.HasText(want) {
			t.Fatalf("the question lacks %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("先不删"); err != nil {
		t.Fatalf("先不删: %v %v", err, tt.Texts())
	}
	tt.Frame()
	if rooms, err := s.App.BotRooms(); err != nil || len(rooms) != 1 {
		t.Fatalf("先不删 deleted the room: %v %v", rooms, err)
	}
	if cards := s.App.BoardView(); len(cards) != 3 {
		t.Fatalf("先不删 touched the cards: %d", len(cards))
	}
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("一起取消并删除"); err != nil {
		t.Fatalf("一起取消并删除: %v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool { return len(s.bots.rooms) == 0 && !s.bots.loading })
	tt.Frame()
	if rooms, err := s.App.BotRooms(); err != nil || len(rooms) != 0 {
		t.Fatalf("the room remains: %v %v", rooms, err)
	}
	open := 0
	for _, c := range s.App.BoardView() {
		if !board.Terminal(c.State) {
			open++
		}
	}
	if open != 0 {
		t.Fatalf("%d cards still open after 一起取消", open)
	}
	// A group with no open cards asks as before, with 确认删除.
	s.mu.Lock()
	r2 := projectRoomNoOpen(t, s, "收尾组", "收尾", "writer", "reviewer")
	s.openRoom(r2.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && len(s.bots.rooms) == 1 })
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") || tt.HasText("一起取消并删除") {
		t.Fatalf("a group with no open cards asks the other question: %v", tt.Texts())
	}
}

// A group with no cards reads as before: messages only, nothing of cards
// in its conversation, and nothing of the project until it has a goal.
func TestBotRoomLegacyNoCardsUnchanged(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r, err := s.App.CreateRoom("老群", []string{"writer", "reviewer"}, false)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err = s.App.UpdateRoom(r.ID, "老群", []string{"writer", "reviewer"}, true); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	if _, err := s.App.Board.Put(board.Card{ID: "c-old", Title: "老卡片", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running}); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.openRoom(r.ID)
	s.mu.Unlock()
	roomSay(s, r.ID, bots.Post{Sender: "写手", Text: "老消息", At: time.Now().Add(-time.Hour)})
	roomHas(t, tt, s, "老消息")
	foldSidebar(t, tt, s)
	for _, want := range []string{"老群", "老消息", "写上目标", "变成卡片"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("the old group's page lacks %q: %v", want, tt.Texts())
		}
	}
	// The rail's row still says what 写手 is at work on (the sidebar's own
	// business); the page lists no card and nothing of a project group.
	for _, banned := range []string{"卡片：老卡片", "进行中 ", "项目：", "已暂停", "打开项目"} {
		if tt.HasText(banned) {
			t.Fatalf("the old group's page shows %q: %v", banned, tt.Texts())
		}
	}
}

// The strip and the settings fit a narrow window and read in the dark.
func TestBotRoomOverviewNarrowAndDark(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去，并把所有平台的安装包都核对一遍再发", "writer", "reviewer")
	s.App.PauseRoom(r.ID, "等资料齐了，资料在另一个盘上，明天才能拿到")
	now := time.Now()
	s.App.Board.Put(board.Card{ID: "c-run", Title: "写发布公告", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running, Room: r.ID, CreatedAt: now, UpdatedAt: now})
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText("已暂停") })
	tt.SetSize(760, 620)
	tt.Frame()
	for _, text := range []string{"已暂停", "看过了", "继续", "目标"} {
		if r, ok := tt.Find(text); ok && r.X+r.W > 760 {
			t.Fatalf("%s runs past the window: %v", text, r)
		}
	}
	if rect, ok := tt.Find("消息"); !ok || rect.X+rect.W > 760 {
		t.Fatalf("composer out of bounds: %v", rect)
	}
	s.mu.Lock()
	ap := s.settings.Appearance
	ap.Mode = "dark"
	s.setAppearance(ap)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return saved(s).Appearance.Mode == "dark" })
	tt.Frame()
	if !tt.HasText("已暂停") || !tt.HasText("继续") {
		t.Fatalf("the strip is gone in the dark: %v", tt.Texts())
	}
	// The settings in the dark and narrow.
	if err := tt.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("群设置"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.bots.dialog != nil && s.bots.dialog.section == "群设置" })
	tt.Frame()
	for _, text := range []string{"保存目标", "换项目", "同时进行几张", "用量上限", "关键节点", "暂停"} {
		if r, ok := tt.Find(text); ok && r.X+r.W > 760 {
			t.Fatalf("%s runs past the window: %v", text, r)
		}
	}
}

// rooms.json is not rewritten with cards when the page is shown.
func TestBotRoomDiskUnchangedByView(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	s.App.Board.Put(board.Card{ID: "c-run", Title: "写发布公告", Assignee: "writer", Home: s.App.Identity.ID, Origin: "me", State: board.Running, Room: r.ID})
	s.openRoom(r.ID)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.bots.loading && tt.HasText("写发布公告") })
	before, _ := json.Marshal(roomDisk(t, s))
	tt.Frame()
	tt.Frame()
	after, _ := json.Marshal(roomDisk(t, s))
	if string(before) != string(after) {
		t.Fatalf("showing the page rewrote rooms.json:\n%s\n%s", before, after)
	}
	if len(roomDisk(t, s)) != 1 || len(roomDisk(t, s)[0].Posts) != 0 {
		t.Fatalf("rooms.json changed shape: %s", after)
	}
}

// The mention menu offers 所有人 in English too, and it reaches everyone.
func TestBotRoomMentionEveryoneEnglish(t *testing.T) {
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
	i18n.Set("en")
	t.Cleanup(func() { i18n.Set("zh") })
	tt.Frame()
	if err := tt.Click("Message"); err != nil {
		t.Fatalf("composer: %v %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("@")
	tt.Frame()
	if !tt.HasText("Everyone") {
		t.Fatalf("the mention menu has no Everyone in English: %v", tt.Texts())
	}
	if err := tt.Click("Mention Everyone"); err != nil {
		t.Fatalf("choose Everyone: %v %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	input := s.roomChatState(r.ID).input
	s.mu.Unlock()
	// The menu inserts the name as the window says it; the group takes
	// everyone either way, whatever the case.
	recips, err := r.Recipients(input)
	if err != nil || len(recips) != 2 || !strings.EqualFold(input, "@everyone ") {
		t.Fatalf("@everyone in English: %q %v %v", input, recips, err)
	}
}

// A card is of one message: said twice, only the one it was made from says
// so, also after the oldest messages left the room.
func TestBotRoomMadeIsOfOneMessage(t *testing.T) {
	s, _ := roomTestSetup(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	at := time.Now().Add(-time.Hour)
	room := bots.Room{ID: "r", Posts: []bots.Post{
		{Sender: "我", Text: "继续", At: at},
		{Sender: "写手", Text: "好的", At: at.Add(time.Minute)},
		{Sender: "我", Text: "继续", At: at.Add(2 * time.Minute)},
		{Sender: "我", Text: "继续", At: at.Add(10 * time.Minute)},
	}}
	card := app.BoardItem{}
	card.ID, card.Origin, card.Room, card.UserWords, card.CreatedAt = "c1", "me", "r", "继续", at.Add(5*time.Minute)
	s.bots.board = []app.BoardItem{card}
	ch := s.roomChatState("r")
	keys := roomPostKeys(room.Posts)
	if made := s.roomMade(room, ch, keys); len(made) != 1 || made[keys[2]] != "c1" {
		t.Fatalf("made %v of %v", made, keys)
	}
	room.Posts = room.Posts[1:]
	later := roomPostKeys(room.Posts)
	if later[1] != keys[2] {
		t.Fatal("a message's key moved when an older one left", later, keys)
	}
	// What this window made is of the message it was made from.
	ch.made[keys[3]] = "c1"
	if made := s.roomMade(room, ch, later); len(made) != 1 || made[keys[3]] != "c1" {
		t.Fatalf("made %v", made)
	}
}

// 变成卡片 on another message starts over with that message, and the
// settings' own 保存 saves a goal typed above it.
func TestBotRoomDraftsAreNotMixedOrLost(t *testing.T) {
	s, tt := roomTestSetup(t)
	s.mu.Lock()
	r := projectRoomNoOpen(t, s, "发布组", "把版本发出去", "writer", "reviewer")
	s.openRoom(r.ID)
	s.mu.Unlock()
	now := time.Now()
	roomSay(s, r.ID, bots.Post{Sender: "写手", Text: "第一件事", At: now})
	roomSay(s, r.ID, bots.Post{Sender: "审稿", Text: "第二件事", At: now.Add(time.Second)})
	roomHas(t, tt, s, "第二件事")
	foldSidebar(t, tt, s)
	for _, text := range []string{"第一件事", "第二件事"} {
		if err := tt.Click("变成卡片：" + text); err != nil {
			t.Fatalf("%s: %v %v", text, err, tt.Texts())
		}
		tt.Frame()
		s.mu.Lock()
		f := s.roomChatState(r.ID).card
		s.mu.Unlock()
		if f == nil || f.title != text || f.body != text {
			t.Fatalf("the form of %q holds %+v", text, f)
		}
	}
	s.mu.Lock()
	s.openRoomSettings(r)
	d := s.bots.dialog
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	d.project.goal, d.project.activeCards = "把 2.0 发出去", "5"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存群设置"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	until(t, tt, s, func() bool { return s.bots.dialog == nil && !s.bots.loading })
	if got := roomDisk(t, s); len(got) != 1 || got[0].Goal != "把 2.0 发出去" || got[0].Limits.ActiveCards != 5 {
		t.Fatalf("saved without what was typed: %+v", got)
	}
}

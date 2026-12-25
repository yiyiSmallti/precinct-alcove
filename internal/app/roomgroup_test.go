package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

func t9GroupApp(t *testing.T, names ...string) (*App, []bots.Bot, string) {
	t.Helper()
	a, list := manageApp(t, names...)
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ScratchDir = scratch
	return a, list, scratch
}

func t9GroupAlerts(a *App, needle string) int {
	n := 0
	for _, al := range a.RecentAlerts() {
		if strings.Contains(al.Message, needle) {
			n++
		}
	}
	return n
}

func TestT9GroupProjectRulesAndSidecar(t *testing.T) {
	a, list, scratch := t9GroupApp(t, "甲", "乙", "丙")
	r, err := a.CreateRoom("发布组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	// A group without a goal refuses cards and says why.
	if _, err := a.CreateCard(t.Context(), CardInput{Title: "先做", Assignee: list[0].ID, Room: r.ID}); err == nil || !strings.Contains(err.Error(), "目标") {
		t.Fatalf("no goal: %v", err)
	}
	if r, err = a.SetRoomGoal(r.ID, "把版本发出去"); err != nil || r.Goal == "" {
		t.Fatal(r, err)
	}
	// Only members (Index included when in the room) may receive group cards.
	if _, err := a.CreateCard(t.Context(), CardInput{Title: "外人", Assignee: list[2].ID, Room: r.ID}); err == nil || !strings.Contains(err.Error(), "成员") {
		t.Fatalf("non-member: %v", err)
	}
	if r, err = a.SetRoomRules(r.ID, "先写测试，再写文档"); err != nil || r.RulesRev != 1 {
		t.Fatal(r, err)
	}
	c1, err := a.CreateCard(t.Context(), CardInput{Title: "第一张", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if c1.Room != r.ID || c1.WorkspaceID == "" || c1.RulesRev != 1 {
		t.Fatalf("group card %+v", c1)
	}
	w, err := a.Workspaces.Find(c1.WorkspaceID)
	if err != nil || w.Name != "发布组" || w.Dir != filepath.Join(scratch, "发布组") {
		t.Fatalf("group project %+v %v", w, err)
	}
	c2, err := a.CreateCard(t.Context(), CardInput{Title: "第二张", Assignee: list[1].ID, Room: r.ID})
	if err != nil || c2.WorkspaceID != c1.WorkspaceID {
		t.Fatalf("second card %+v %v", c2, err)
	}
	if got := scratchEntries(t, scratch); !slices.Equal(got, []string{"发布组"}) {
		t.Fatalf("group folders %v", got)
	}
	// A card already with its bot is told the new rules through a comment and
	// the conversation; a queued card is not and takes the newest at dispatch.
	if _, err := a.Board.Update(c1.ID, func(c *board.Card) error {
		c.State, c.Delivered = board.Running, true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, err = a.SetRoomRules(r.ID, "先写测试，再写文档\n每条都要跑一遍"); err != nil || r.RulesRev != 2 {
		t.Fatal(r, err)
	}
	got1, _ := a.homeCardGet(c1.ID)
	if got1.RulesRev != 2 || len(got1.Comments) == 0 || !strings.Contains(got1.Comments[len(got1.Comments)-1].Text, "每条都要跑一遍") {
		t.Fatalf("running card rules %+v", got1)
	}
	got2, _ := a.homeCardGet(c2.ID)
	if got2.RulesRev != 1 || len(got2.Comments) != 0 {
		t.Fatalf("queued card was commented %+v", got2)
	}
	conv, err := a.BotConversation("", list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages {
		found = found || strings.Contains(m.Text, "群约定更新为第 2 版") && strings.Contains(m.Text, "每条都要跑一遍")
	}
	if !found {
		t.Fatalf("rules notice not delivered to brain: %+v", conv.Messages)
	}
	// The assignment carries the group's goal and current rules.
	now, _ := a.homeCardGet(c2.ID)
	room, _ := a.GetRoom(r.ID)
	assigned := roomCardForDispatch(now, room).Assignment()
	if !strings.Contains(assigned.Body, "把版本发出去") || !strings.Contains(assigned.Body, "每条都要跑一遍") {
		t.Fatalf("assignment body %q", assigned.Body)
	}
	if _, err := a.SetRoomRules(r.ID, strings.Repeat("长", bots.MaxRoomRules/3+1)); err == nil || !strings.Contains(err.Error(), "16 KiB") {
		t.Fatalf("long rules accepted: %v", err)
	}
	// Sidecar rooms.get and rooms.milestone validate membership.
	svc := botsService{a}
	if _, err := svc.RoomGet(t.Context(), "@p", "outsider", r.ID); err == nil || !strings.Contains(err.Error(), "成员") {
		t.Fatalf("outsider rooms.get: %v", err)
	}
	if _, err := svc.RoomGet(t.Context(), "@p", "bot:"+list[0].ID, r.ID); err != nil {
		t.Fatal(err)
	}
	res, err := svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, By: list[1].ID, Action: "add", Title: "初稿"})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := res.(map[string]any)["milestone"].(bots.Milestone)
	if ms.ID == "" || ms.Title != "初稿" || ms.State != bots.MilestoneOpen {
		t.Fatalf("milestone %+v", res)
	}
	if _, err := svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, By: list[1].ID, Action: "waiting", MilestoneID: ms.ID}); err != nil {
		t.Fatal(err)
	}
	room, _ = a.GetRoom(r.ID)
	if !room.Paused || !strings.Contains(room.PauseReason, "初稿") {
		t.Fatalf("reaching milestone did not pause: %+v", room)
	}
	ov, err := a.RoomOverview(r.ID)
	if err != nil || len(ov.Waiting) == 0 || !ov.Room.Paused {
		t.Fatalf("overview waiting %+v %v", ov, err)
	}
	if _, err := svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, By: list[1].ID, Action: "done", MilestoneID: ms.ID}); err == nil {
		t.Fatal("member confirmed a milestone")
	}
	if room, err = a.ConfirmRoomMilestone(r.ID, ms.ID); err != nil || room.Paused {
		t.Fatalf("confirm %+v %v", room, err)
	}
	for _, m := range room.Milestones {
		if m.ID == ms.ID && (m.State != bots.MilestoneDone || m.At.IsZero()) {
			t.Fatalf("confirmed milestone %+v", m)
		}
	}
}

func TestT9GroupWorkspaceConcurrentCrashAndExisting(t *testing.T) {
	a, list, scratch := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("并发项目组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "并发"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	type cardRes struct {
		c   board.Card
		err error
	}
	results := make(chan cardRes, 6)
	for i := range 6 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			c, err := a.CreateCard(context.Background(), CardInput{Title: "卡片" + string(rune('A'+i)), Assignee: []string{list[0].ID, list[1].ID}[i%2], Room: r.ID})
			results <- cardRes{c, err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	wsID := ""
	for res := range results {
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.c.WorkspaceID == "" {
			t.Fatalf("card unbound: %+v", res.c)
		}
		if wsID == "" {
			wsID = res.c.WorkspaceID
		} else if res.c.WorkspaceID != wsID {
			t.Fatalf("concurrent cards got %q and %q", wsID, res.c.WorkspaceID)
		}
	}
	all, err := a.Workspaces.All()
	if err != nil || len(all) != 1 {
		t.Fatalf("workspaces %+v %v", all, err)
	}
	if got := scratchEntries(t, scratch); !slices.Equal(got, []string{"并发项目组"}) {
		t.Fatalf("scratch %v", got)
	}

	// Crash recovery: an empty folder recorded as pending is resumed, not
	// duplicated; an existing workspace at pending is reused.
	r2, err := a.CreateRoom("崩溃组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r2.ID, "恢复"); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(scratch, "崩溃组")
	if err := os.Mkdir(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.mutateRoom(r2.ID, true, func(rs []bots.Room, i int) ([]bots.Room, error) {
		rs[i].PendingProjectDir = pending
		return rs, nil
	}); err != nil {
		t.Fatal(err)
	}
	bound, err := a.ensureRoomWorkspace(t.Context(), r2.ID)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := a.Workspaces.Find(bound.WorkspaceID)
	if err != nil || w2.Dir != pending || w2.Name != "崩溃组" || bound.PendingProjectDir != "" {
		t.Fatalf("resumed %+v %+v %v", bound, w2, err)
	}
	r3, err := a.CreateRoom("已建组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r3.ID, "复用"); err != nil {
		t.Fatal(err)
	}
	dir3 := filepath.Join(scratch, "已建组")
	if err := os.Mkdir(dir3, 0o700); err != nil {
		t.Fatal(err)
	}
	w3, err := a.Workspaces.Create("已建组", dir3)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.mutateRoom(r3.ID, true, func(rs []bots.Room, i int) ([]bots.Room, error) {
		rs[i].PendingProjectDir = dir3
		return rs, nil
	}); err != nil {
		t.Fatal(err)
	}
	bound3, err := a.ensureRoomWorkspace(t.Context(), r3.ID)
	if err != nil || bound3.WorkspaceID != w3.ID {
		t.Fatalf("reuse pending workspace %+v %v", bound3, err)
	}
	// A pre-existing non-empty folder is never touched or reused.
	r4, err := a.CreateRoom("占用组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r4.ID, "别碰"); err != nil {
		t.Fatal(err)
	}
	taken := filepath.Join(scratch, "占用组")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(taken, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	bound4, err := a.ensureRoomWorkspace(t.Context(), r4.ID)
	if err != nil {
		t.Fatal(err)
	}
	w4, err := a.Workspaces.Find(bound4.WorkspaceID)
	if err != nil || w4.Name != "占用组 2" {
		t.Fatalf("existing folder reused %+v %v", w4, err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "mine" {
		t.Fatalf("existing folder changed: %q %v", b, err)
	}

	// The owner can point the group at an existing personal project.
	ownDir := t.TempDir()
	own, err := a.Workspaces.Create("已有项目", ownDir)
	if err != nil {
		t.Fatal(err)
	}
	rr, err := a.SetRoomWorkspace(r.ID, own.ID)
	if err != nil || rr.WorkspaceID != own.ID {
		t.Fatalf("set workspace %+v %v", rr, err)
	}
	c, err := a.CreateCard(t.Context(), CardInput{Title: "用已有", Assignee: list[0].ID, Room: r.ID})
	if err != nil || c.WorkspaceID != own.ID {
		t.Fatalf("card project %+v %v", c, err)
	}
	for _, old := range a.roomCards(r.ID) {
		if old.ID != c.ID && old.WorkspaceID != own.ID {
			t.Fatalf("existing group card kept old project: %+v", old)
		}
	}
}

func TestT9GroupLimitsAndPauseRestart(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("限额组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "别超支"); err != nil {
		t.Fatal(err)
	}
	if r, err = a.SetRoomLimits(r.ID, bots.RoomLimits{ActiveCards: 1, Tokens: 1000}); err != nil {
		t.Fatal(err)
	}
	c1, err := a.CreateCard(t.Context(), CardInput{Title: "在跑", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := a.CreateCard(t.Context(), CardInput{Title: "排队", Assignee: list[1].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Update(c1.ID, func(c *board.Card) error {
		c.State = board.Running
		c.Hand = &board.Hand{Device: a.Identity.ID, DeviceName: a.Identity.Device, State: board.HandOpen,
			Executors: []board.HandExec{{SessionID: "s1", Executor: "fake", Tokens: 1500}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	blocked := a.cardBlocked(sched.Task{Spec: sched.Spec{Card: c2.ID, Bot: list[1].ID}})
	if !strings.Contains(blocked, "上限") || !strings.Contains(blocked, "群") {
		t.Fatalf("active limit reason %q", blocked)
	}
	// Tokens over the cap pause the room and alert the owner once.
	if r, err = a.SetRoomLimits(r.ID, bots.RoomLimits{ActiveCards: 1, Tokens: 1000}); err != nil || !r.Paused || !strings.Contains(r.PauseReason, "token") {
		t.Fatalf("token limit pause %+v %v", r, err)
	}
	if n := t9GroupAlerts(a, "限额组"); n != 1 {
		t.Fatalf("alerts %d", n)
	}
	a.checkRoomTokenLimit(r.ID)
	ov, err := a.RoomOverview(r.ID)
	if err != nil || !ov.Room.Paused || ov.Tokens != 1500 || ov.TokenLimit != 1000 {
		t.Fatalf("overview %+v %v", ov, err)
	}
	if n := t9GroupAlerts(a, "限额组"); n != 1 {
		t.Fatalf("alert repeated: %d", n)
	}
	pausedBlocked := a.cardBlocked(sched.Task{Spec: sched.Spec{Card: c2.ID, Bot: list[1].ID}})
	if !strings.Contains(pausedBlocked, "已暂停") || !strings.Contains(pausedBlocked, "token") {
		t.Fatalf("paused reason %q", pausedBlocked)
	}

	// Pause survives a restart; resume lets the queued card start again.
	root := t.TempDir()
	scratch, _ := filepath.EvalSymlinks(t.TempDir())
	cfg := Config{DataDir: root, ScratchDir: scratch, Secrets: &memSecrets{m: map[string][]byte{}}, MeshListenAddr: "-", BotRetry: 100 * time.Millisecond}
	a2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b1, err := a2.NewContact(bots.DirectoryBot{Name: "甲", Soul: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := a2.NewContact(bots.DirectoryBot{Name: "乙", Soul: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := a2.CreateRoom("重启组", []string{b1.ID, b2.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a2.SetRoomGoal(r2.ID, "重启后还暂停"); err != nil {
		t.Fatal(err)
	}
	if _, err = a2.PauseRoom(r2.ID, "检查一下"); err != nil {
		t.Fatal(err)
	}
	c, err := a2.CreateCard(t.Context(), CardInput{Title: "等着", Assignee: b1.ID, Room: r2.ID})
	if err != nil {
		t.Fatal(err)
	}
	a2.Close()
	a3, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a3.Close()
	loaded, ok, err := a3.roomByID(r2.ID)
	if err != nil || !ok || !loaded.Paused || loaded.PauseReason != "检查一下" {
		t.Fatalf("paused room after restart %+v %v", loaded, err)
	}
	if blocked := a3.cardBlocked(sched.Task{Spec: sched.Spec{Card: c.ID, Bot: b1.ID}}); !strings.Contains(blocked, "已暂停") {
		t.Fatalf("restarted card did not see pause: %q", blocked)
	}
	if rr, err := a3.ResumeRoom(r2.ID); err != nil || rr.Paused || rr.PauseReason != "" {
		t.Fatalf("resume %+v %v", rr, err)
	}
	if blocked := a3.cardBlocked(sched.Task{Spec: sched.Spec{Card: c.ID, Bot: b1.ID}}); blocked != "" {
		t.Fatalf("resumed card still blocked: %q", blocked)
	}
}

func TestT9GroupDefaultTokenLineMemberRemovalAndDelete(t *testing.T) {
	a, list, scratch := t9GroupApp(t, "甲", "乙", "丙")
	r, err := a.CreateRoom("收尾组", []string{list[0].ID, list[1].ID, list[2].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetRoomGoal(r.ID, "收尾"); err != nil {
		t.Fatal(err)
	}
	// Default token reminder line still stops the group at 2,000,000.
	c, err := a.CreateCard(t.Context(), CardInput{Title: "花钱", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Update(c.ID, func(x *board.Card) error {
		x.Runs = []board.Run{{Device: a.Identity.ID, Started: a.now(), Tokens: bots.DefaultRoomTokens}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if ov, err := a.RoomOverview(r.ID); err != nil || !ov.Room.Paused || ov.TokenLimit != bots.DefaultRoomTokens {
		t.Fatalf("default line overview %+v %v", ov, err)
	}
	if _, err := a.ResumeRoom(r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Board.Update(c.ID, func(x *board.Card) error {
		x.Runs = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A member taken out of the group keeps the card they hold, but cannot
	// receive a new one.
	if _, err := a.UpdateRoom(r.ID, "收尾组", []string{list[1].ID, list[2].ID}, false); err != nil {
		t.Fatal(err)
	}
	if got, err := a.homeCardGet(c.ID); err != nil || got.State == board.Cancelled || got.Assignee != list[0].ID {
		t.Fatalf("removed member's card %+v %v", got, err)
	}
	if _, err := a.CreateCard(t.Context(), CardInput{Title: "新卡", Assignee: list[0].ID, Room: r.ID}); err == nil || !strings.Contains(err.Error(), "成员") {
		t.Fatalf("removed member took new card: %v", err)
	}
	if blocked := a.cardBlocked(sched.Task{Spec: sched.Spec{Card: c.ID, Bot: list[0].ID}}); blocked != "" {
		t.Fatalf("existing card blocked after removal: %q", blocked)
	}

	// Deleting a group refuses while cards are unfinished; with cancel it
	// cancels them and keeps the project and its folder.
	room, _ := a.GetRoom(r.ID)
	ws, err := a.Workspaces.Find(room.WorkspaceID)
	if err != nil || ws == nil {
		t.Fatal(err, ws)
	}
	if err := a.DeleteRoom(r.ID, false); err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("delete with open card: %v", err)
	}
	if _, ok, _ := a.roomByID(r.ID); !ok {
		t.Fatal("room removed despite refusal")
	}
	if err := a.DeleteRoom(r.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.roomByID(r.ID); ok {
		t.Fatal("room still there")
	}
	got, err := a.homeCardGet(c.ID)
	if err != nil || got.State != board.Cancelled {
		t.Fatalf("card after cancel-delete %+v %v", got, err)
	}
	if w, err := a.Workspaces.Find(ws.ID); err != nil || w == nil || w.Dir != ws.Dir {
		t.Fatalf("project removed with group %+v %v", w, err)
	}
	if fi, err := os.Stat(filepath.Join(scratch, "收尾组")); err != nil || !fi.IsDir() {
		t.Fatalf("project folder removed %v", err)
	}
}

func TestT9GroupAssignmentThroughBrain(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ScratchDir = scratch
	b1, err := a.NewContact(bots.DirectoryBot{Name: "甲", Soul: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := a.NewContact(bots.DirectoryBot{Name: "乙", Soul: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.CreateRoom("派发组", []string{b1.ID, b2.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "交付第一版"); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomRules(r.ID, "每次提交前先跑测试"); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "brain.log")
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_FAKE_BRAIN="+logPath, "GORACE=atexit_sleep_ms=0")
	if err := a.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Sidecars.StopAll(context.Background()) })
	c, err := a.CreateCard(t.Context(), CardInput{Title: "群任务", Assignee: b1.ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		got, err := a.homeCardGet(c.ID)
		if err == nil && got.State == board.Done {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(logPath)
			t.Fatalf("card not done: %+v %v\n%s", got, err, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"群目标", "交付第一版", "群约定", "每次提交前先跑测试"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("assignment missing %q:\n%s", want, b)
		}
	}
	stored, _ := a.homeCardGet(c.ID)
	room, _ := a.GetRoom(r.ID)
	if stored.RulesRev != room.RulesRev || stored.RulesRev == 0 {
		t.Fatalf("stored rules rev %d, room %d", stored.RulesRev, room.RulesRev)
	}
	if strings.Contains(stored.Body, "交付第一版") {
		t.Fatal("group goal was written into the stored card body")
	}
}

func TestT9R2TokenResumeBaselineAndRaiseLimit(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("花费组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "控制花费"); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomLimits(r.ID, bots.RoomLimits{Tokens: 1000}); err != nil {
		t.Fatal(err)
	}
	c, err := a.CreateCard(t.Context(), CardInput{Title: "花", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	setTokens := func(n int) {
		t.Helper()
		if _, err := a.Board.Update(c.ID, func(x *board.Card) error {
			x.Runs = []board.Run{{Device: a.Identity.ID, Started: a.now(), Tokens: n}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setTokens(1000)
	room, err := a.RoomOverview(r.ID)
	if err != nil || !room.Room.Paused || !room.Room.PausedByTokens {
		t.Fatalf("not paused at limit: %+v %v", room, err)
	}
	if n := t9GroupAlerts(a, "花费组"); n != 1 {
		t.Fatalf("alerts %d", n)
	}
	// Owner resumes: spending at resume is remembered and another full
	// limit must be spent before it pauses again.
	r2, err := a.ResumeRoom(r.ID)
	if err != nil || r2.Paused || r2.PausedByTokens || r2.TokenBaseline != 1000 {
		t.Fatalf("resume %+v %v", r2, err)
	}
	if ov, err := a.RoomOverview(r.ID); err != nil || ov.Room.Paused || t9GroupAlerts(a, "花费组") != 1 {
		t.Fatalf("re-paused right after resume: %+v %v", ov, err)
	}
	setTokens(1500)
	if ov, err := a.RoomOverview(r.ID); err != nil || ov.Room.Paused {
		t.Fatalf("paused before another limit: %+v %v", ov, err)
	}
	setTokens(2000)
	if ov, err := a.RoomOverview(r.ID); err != nil || !ov.Room.Paused || !ov.Room.PausedByTokens {
		t.Fatalf("not paused after another limit: %+v %v", ov, err)
	}
	if n := t9GroupAlerts(a, "花费组"); n != 2 {
		t.Fatalf("alerts after second pause %d", n)
	}
	// Raising the cap above spending clears the token pause and baseline.
	r3, err := a.SetRoomLimits(r.ID, bots.RoomLimits{Tokens: 3000})
	if err != nil || r3.Paused || r3.PausedByTokens || r3.TokenBaseline != 0 {
		t.Fatalf("raise limit %+v %v", r3, err)
	}
}

func TestT9R2PauseCausesIndependent(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("暂停组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "别互相覆盖"); err != nil {
		t.Fatal(err)
	}
	r, _ = a.AddRoomMilestone(r.ID, "初稿")
	mid := r.Milestones[0].ID
	c, err := a.CreateCard(t.Context(), CardInput{Title: "卡", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	setTokens := func(n int) {
		t.Helper()
		if _, err := a.Board.Update(c.ID, func(x *board.Card) error {
			x.Runs = []board.Run{{Device: a.Identity.ID, Started: a.now(), Tokens: n}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Manual pause + milestone: confirming the milestone keeps manual pause.
	if r, err = a.PauseRoom(r.ID, "整理资料"); err != nil || !r.PausedByOwner {
		t.Fatal(r, err)
	}
	if r, err = a.ReachRoomMilestone(r.ID, mid); err != nil || !r.Paused || !r.PausedByOwner {
		t.Fatalf("reach %+v %v", r, err)
	}
	if r, err = a.ConfirmRoomMilestone(r.ID, mid); err != nil || !r.Paused || !r.PausedByOwner || strings.Contains(r.PauseReason, "里程碑") {
		t.Fatalf("confirm cleared manual pause %+v %v", r, err)
	}
	if r, err = a.ResumeRoom(r.ID); err != nil || r.Paused {
		t.Fatalf("resume manual %+v %v", r, err)
	}
	// Token pause + milestone: confirming milestone keeps token pause.
	if _, err = a.SetRoomLimits(r.ID, bots.RoomLimits{Tokens: 100}); err != nil {
		t.Fatal(err)
	}
	setTokens(100)
	if ov, oerr := a.RoomOverview(r.ID); oerr != nil || !ov.Room.Paused || !ov.Room.PausedByTokens {
		t.Fatalf("token pause %+v %v", ov, oerr)
	}
	if r, err = a.ReachRoomMilestone(r.ID, mid); err != nil {
		t.Fatal(err)
	}
	// owner confirm milestone: token cause stays.
	if r, err = a.ConfirmRoomMilestone(r.ID, mid); err != nil || !r.Paused || !r.PausedByTokens || r.PausedByOwner {
		t.Fatalf("confirm cleared token pause %+v %v", r, err)
	}
	// Raise cap above spend clears token cause only; manual still stands.
	if r, err = a.PauseRoom(r.ID, "再看一眼"); err != nil {
		t.Fatal(err)
	}
	if r, err = a.SetRoomLimits(r.ID, bots.RoomLimits{Tokens: 500}); err != nil || !r.Paused || r.PausedByTokens || !r.PausedByOwner {
		t.Fatalf("raise cleared manual pause %+v %v", r, err)
	}
	if r, err = a.ResumeRoom(r.ID); err != nil || r.Paused || r.PausedByOwner || strings.Contains(r.PauseReason, "再看") {
		t.Fatalf("final resume %+v %v", r, err)
	}
}

func TestT9R2MemberMilestoneRulesAndLimits(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("节点组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "按节点走"); err != nil {
		t.Fatal(err)
	}
	svc := botsService{a}
	res, err := svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, By: list[1].ID, Action: "add", Title: "初稿"})
	if err != nil {
		t.Fatal(err)
	}
	ms := res.(map[string]any)["milestone"].(bots.Milestone)
	beforeAt := ms.At
	// Renaming an open milestone keeps At.
	res, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "rename", Title: "初稿改"})
	if err != nil {
		t.Fatal(err)
	}
	renamed := res.(map[string]any)["milestone"].(bots.Milestone)
	if renamed.Title != "初稿改" || !renamed.At.Equal(beforeAt) {
		t.Fatalf("rename refreshed At: before %v after %+v", beforeAt, renamed)
	}
	// Member marks open -> waiting; waiting/done are owner-only afterwards.
	if _, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "waiting"}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "rename", Title: "偷改"}); err == nil {
		t.Fatal("member renamed a waiting milestone")
	}
	if _, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "waiting"}); err == nil {
		t.Fatal("member re-marked a waiting milestone")
	}
	doneRoom, err := a.ConfirmRoomMilestone(r.ID, ms.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range doneRoom.Milestones {
		if m.ID == ms.ID && m.State != bots.MilestoneDone {
			t.Fatalf("not done %+v", m)
		}
	}
	if _, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "rename", Title: "改完成"}); err == nil {
		t.Fatal("member renamed a done milestone")
	}
	if _, err = svc.RoomMilestone(t.Context(), "@p", sidecar.RoomMilestoneRequest{RoomID: r.ID, MilestoneID: ms.ID, By: list[1].ID, Action: "waiting"}); err == nil {
		t.Fatal("member reopened a done milestone")
	}
	// Owner can still change the title; At stays when only the title changes.
	doneAt := doneRoom.Milestones[0].At
	updated, err := a.UpdateRoomMilestone(r.ID, ms.ID, "主持改名", "")
	if err != nil || updated.Milestones[0].Title != "主持改名" || !updated.Milestones[0].At.Equal(doneAt) {
		t.Fatalf("owner rename %+v %v", updated, err)
	}
	// Limits.
	if _, err := a.AddRoomMilestone(r.ID, strings.Repeat("长", bots.MaxMilestoneTitle+1)); err == nil {
		t.Fatal("long milestone title accepted")
	}
	for len(updated.Milestones) < bots.MaxRoomMilestones {
		updated, err = a.AddRoomMilestone(r.ID, fmt.Sprintf("节点%d", len(updated.Milestones)))
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.AddRoomMilestone(r.ID, "多一个"); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatalf("milestone count limit: %v", err)
	}
}

func TestT9R2RulesChangedDuringCardAssigned(t *testing.T) {
	a, _ := scheduledApp(t, t.TempDir())
	defer a.Close()
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ScratchDir = scratch
	b1, err := a.NewContact(bots.DirectoryBot{Name: "甲", Soul: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := a.NewContact(bots.DirectoryBot{Name: "乙", Soul: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.CreateRoom("竞态组", []string{b1.ID, b2.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "测试竞态"); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomRules(r.ID, "旧约定先这样"); err != nil {
		t.Fatal(err)
	}
	hold := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "brain.log")
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Env = append(a.Sidecars.Env,
		"ALCOVE_FAKE_BRAIN="+logPath,
		"ALCOVE_FAKE_BRAIN_HOLD_DIR="+hold,
		"ALCOVE_FAKE_BRAIN_ACCEPT=1",
		"GORACE=atexit_sleep_ms=0")
	if err := a.Sidecars.Start(t.Context(), sidecar.Spec{Name: "@test/brain", Version: "1.0.0", Exe: os.Args[0], Dir: t.TempDir(), Caps: []string{"bots"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Sidecars.StopAll(context.Background()) })
	c, err := a.CreateCard(t.Context(), CardInput{Title: "竞态卡", Assignee: b1.ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	assigned := filepath.Join(hold, "assigned-"+c.ID)
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(assigned); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("card was never delivered to brain")
		}
		time.Sleep(10 * time.Millisecond) // sleep: wait for fake brain to enter CardAssigned
	}
	// Change the rules while CardAssigned is in flight and Delivered is still false.
	if r, err = a.SetRoomRules(r.ID, "新约定必须告知"); err != nil || r.RulesRev != 2 {
		t.Fatal(r, err)
	}
	if got, _ := a.homeCardGet(c.ID); len(got.Comments) != 0 {
		t.Fatalf("queued card commented during dispatch: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(hold, "release-"+c.ID), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for {
		got, err := a.homeCardGet(c.ID)
		if err == nil && got.State == board.Done {
			if got.RulesRev != 2 {
				t.Fatalf("card rules rev %d, want 2", got.RulesRev)
			}
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(logPath)
			t.Fatalf("card not done: %+v %v\n%s", got, err, b)
		}
		time.Sleep(10 * time.Millisecond) // sleep: wait for card completion
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(logPath)
		if strings.Contains(string(b), "新约定必须告知") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("brain never received the new rules:\n%s", b)
		}
		time.Sleep(10 * time.Millisecond) // sleep: wait for brain to log onBotInput
	}
}

func TestT9R2RulesCommentLimitStillNotifies(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙")
	r, err := a.CreateRoom("评论满组", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "评论满了也要说"); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomRules(r.ID, "第一版"); err != nil {
		t.Fatal(err)
	}
	c, err := a.CreateCard(t.Context(), CardInput{Title: "满评论", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := a.now()
	comments := make([]board.Comment, 200)
	for i := range comments {
		comments[i] = board.Comment{ID: fmt.Sprintf("c-%d", i), Text: "旧消息", At: now}
	}
	if _, err := a.Board.Update(c.ID, func(x *board.Card) error {
		x.State, x.Delivered, x.Comments = board.Running, true, comments
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, err = a.SetRoomRules(r.ID, "满评论时的新约定"); err != nil || r.RulesRev != 2 {
		t.Fatal(r, err)
	}
	got, _ := a.homeCardGet(c.ID)
	if got.RulesRev != 2 || len(got.Comments) != 200 {
		t.Fatalf("rules rev/comments after full comments: %+v", got)
	}
	conv, err := a.BotConversation("", list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages {
		found = found || strings.Contains(m.Text, "满评论时的新约定")
	}
	if !found {
		t.Fatalf("new rules not told to brain when comments full: %+v", conv.Messages)
	}
}

func TestT9R2DeletePreflightAndCreateRecheck(t *testing.T) {
	a, list, _ := t9GroupApp(t, "甲", "乙", "丙")
	r, err := a.CreateRoom("删除组", []string{list[0].ID, list[1].ID, list[2].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r.ID, "收尾"); err != nil {
		t.Fatal(err)
	}
	c, err := a.CreateCard(t.Context(), CardInput{Title: "等待", Assignee: list[0].ID, Room: r.ID})
	if err != nil {
		t.Fatal(err)
	}
	// A reply in progress refuses before any card is cancelled.
	m := &a.bots.manager
	m.mu.Lock()
	if m.running == nil {
		m.running = map[string]bool{}
	}
	m.running[r.ID] = true
	m.mu.Unlock()
	if err := a.DeleteRoom(r.ID, true); err == nil || !strings.Contains(err.Error(), "回复") {
		t.Fatalf("delete during reply: %v", err)
	}
	m.mu.Lock()
	delete(m.running, r.ID)
	m.mu.Unlock()
	if got, _ := a.homeCardGet(c.ID); got.State == board.Cancelled {
		t.Fatal("card cancelled before the busy delete was refused")
	}
	if err := a.DeleteRoom(r.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.homeCardGet(c.ID); got.State != board.Cancelled {
		t.Fatalf("card not cancelled: %+v", got)
	}

	// Removing a member while createCard is between its check and store is
	// caught by the recheck right before storing.
	r2, err := a.CreateRoom("竞态删成员", []string{list[0].ID, list[1].ID, list[2].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r2.ID, "再检查"); err != nil {
		t.Fatal(err)
	}
	a.bots.roomProj.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := a.CreateCard(context.Background(), CardInput{Title: "别进来", Assignee: list[0].ID, Room: r2.ID})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // sleep: let createCard pass the group check and wait on roomProj
	if _, err := a.UpdateRoom(r2.ID, "竞态删成员", []string{list[1].ID, list[2].ID}, false); err != nil {
		a.bots.roomProj.Unlock()
		t.Fatal(err)
	}
	a.bots.roomProj.Unlock()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "成员") {
		t.Fatalf("card created for a removed member: %v", err)
	}
	for _, got := range a.roomCards(r2.ID) {
		if got.Room == r2.ID {
			t.Fatalf("card stored in room after removal: %+v", got)
		}
	}
	// Deleting the room while createCard waits on the project lock is caught too.
	r3, err := a.CreateRoom("竞态删群", []string{list[0].ID, list[1].ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.SetRoomGoal(r3.ID, "删除也检查"); err != nil {
		t.Fatal(err)
	}
	a.bots.roomProj.Lock()
	done = make(chan error, 1)
	go func() {
		_, err := a.CreateCard(context.Background(), CardInput{Title: "别进群", Assignee: list[0].ID, Room: r3.ID})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // sleep: let createCard pass the group check and wait on roomProj
	if err := a.DeleteRoom(r3.ID, false); err != nil {
		a.bots.roomProj.Unlock()
		t.Fatal(err)
	}
	a.bots.roomProj.Unlock()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "群") {
		t.Fatalf("card created in a deleted room: %v", err)
	}
}

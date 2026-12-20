package shell

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestGateNotice(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	var n app.NotificationSettings
	n.MuteProject(app.ProjectMuteKey("", "ws-1"), "示例", app.MuteUntil(app.MuteHour, now), now)
	n.MuteProject(app.ProjectMuteKey("dev-a", "ws-9"), "远程项目", time.Time{}, now)
	n.SetDeviceMuted("dev-off", "旧电脑", true)
	n.SetDeviceMuted("host", "常驻宿主", true)
	cfg := n.Resolve()

	cases := []struct {
		name            string
		cfg             app.ResolvedNotificationSettings
		cat             notifCategory
		src             noticeSource
		at              time.Time
		deliver, record bool
		reason          string
	}{
		{"plain", cfg, notifCategoryComplete, noticeSource{ws: "ws-2"}, now, true, true, ""},
		{"muted project", cfg, notifCategoryComplete, noticeSource{ws: "ws-1"}, now, false, true, "project-muted"},
		{"mute ran out", cfg, notifCategoryComplete, noticeSource{ws: "ws-1"}, now.Add(time.Hour + time.Second), true, true, ""},
		{"same id on another device", cfg, notifCategoryWaiting, noticeSource{device: "dev-a", ws: "ws-1"}, now, true, true, ""},
		{"remote project muted", cfg, notifCategoryWaiting, noticeSource{device: "dev-a", ws: "ws-9"}, now.AddDate(1, 0, 0), false, true, "project-muted"},
		{"device off", cfg, notifCategoryComplete, noticeSource{device: "dev-off", ws: "ws-2"}, now, false, false, "device-muted"},
		{"resident host is this computer", cfg, notifCategoryComplete, noticeSource{device: "host", ws: "ws-2"}, now, true, true, ""},
		{"category off", cfg, notifCategoryBell, noticeSource{ws: "ws-2"}, now, false, false, "source-disabled"},
		{"test bypasses history", cfg, notifCategoryTest, noticeSource{}, now, true, false, ""},
	}
	for _, tc := range cases {
		deliver, record, reason := gateNotice(tc.cfg, tc.cat, false, tc.src, "host", tc.at)
		if deliver != tc.deliver || record != tc.record || reason != tc.reason {
			t.Errorf("%s: got (%v, %v, %q), want (%v, %v, %q)", tc.name, deliver, record, reason, tc.deliver, tc.record, tc.reason)
		}
	}

	// In front, the window keeps it in the history without a banner.
	if deliver, record, reason := gateNotice(cfg, notifCategoryComplete, true, noticeSource{ws: "ws-2"}, "", now); deliver || !record || reason != "suppressed-focus" {
		t.Fatalf("focused = (%v, %v, %q)", deliver, record, reason)
	}
	// With notifications off, nothing shows, but the history still keeps it.
	off := app.NotificationSettings{Enabled: app.BoolPtr(false)}
	if deliver, record, _ := gateNotice(off.Resolve(), notifCategoryComplete, false, noticeSource{}, "", now); deliver || !record {
		t.Fatalf("disabled = (%v, %v)", deliver, record)
	}
}

// noticeShell is a window with one task in one project, and the system
// notifications it shows.
func noticeShell(t *testing.T) (*Shell, *ui.Tester, *wsView, func() []DesktopNotification, *time.Time) {
	t.Helper()
	s, tt := newShell(t)
	ws := workspace.Workspace{ID: "ws-1", Name: "示例项目"}
	tk := &taskView{meta: tasks.Task{ID: "chat-42", Title: "修登录问题"}, session: events.NewSession("chat-42"), open: map[string]bool{}}
	v := &wsView{ws: ws, tasks: map[string]*taskView{"chat-42": tk}}
	var mu sync.Mutex
	var got []DesktopNotification
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{ws}
	s.views = map[string]*wsView{ws.ID: v}
	s.index = map[string][]tasks.Task{ws.ID: {tk.meta}}
	s.page = PageTasks
	s.clock = func() time.Time { return now }
	s.Active = func() bool { return false }
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		return nil
	}
	s.notifications.playSoundFn = func(string, string, int) error { return nil }
	s.mu.Unlock()
	shown := func() []DesktopNotification {
		time.Sleep(100 * time.Millisecond) // dispatch is a goroutine's
		mu.Lock()
		defer mu.Unlock()
		return append([]DesktopNotification(nil), got...)
	}
	return s, tt, v, shown, &now
}

func TestMutedProjectIsQuietButKeptInHistory(t *testing.T) {
	s, _, v, shown, now := noticeShell(t)

	s.mu.Lock()
	s.muteProject(s.projectMuteKey("ws-1"), "示例项目", app.MuteHour)
	s.showTaskAlert(mesh.TaskAlert{ID: "a1", Kind: mesh.AlertDone, Session: "chat-42", Message: "本轮处理已结束"})
	items := s.notifications.history.items.Items
	s.mu.Unlock()
	if n := len(shown()); n != 0 {
		t.Fatalf("muted project showed %d notifications", n)
	}
	if len(items) != 1 || !items[0].Muted || items[0].Read || items[0].Session != "chat-42" || items[0].Title != "修登录问题" {
		t.Fatalf("history = %+v", items)
	}

	// An hour later the mute has run out.
	*now = now.Add(time.Hour + time.Minute)
	s.mu.Lock()
	s.showTaskAlert(mesh.TaskAlert{ID: "a2", Kind: mesh.AlertApproval, Session: "chat-42", Message: "有操作等你审批"})
	unread := s.unreadNotices()
	s.mu.Unlock()
	got := shown()
	if len(got) != 1 || unread != 2 {
		t.Fatalf("after the mute: %d shown, %d unread", len(got), unread)
	}

	// Clicking the system notification opens the task and marks its entry read.
	got[0].OnClick()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != pageWS+"ws-1" || v.current != "chat-42" {
		t.Fatalf("click opened %q / %q", s.page, v.current)
	}
	h := s.notifications.history.items
	if !h.Items[0].Read || h.Items[1].Read || s.unreadNotices() != 1 {
		t.Fatalf("after click: %+v", h.Items)
	}
}

func TestDeviceSwitchSilencesRemoteAlerts(t *testing.T) {
	s, _, _, shown, _ := noticeShell(t)
	alert := mesh.TaskAlert{ID: "r1", Kind: mesh.AlertDone, Session: "chat-7", Message: "本轮处理已结束"}

	s.mu.Lock()
	s.updateNotificationSettings(func(n *app.NotificationSettings) { n.SetDeviceMuted("dev-a", "办公室的Mac", true) })
	s.notifyTaskAlertFrom(alert, "dev-a")
	n := len(s.notifications.history.items.Items)
	s.mu.Unlock()
	if len(shown()) != 0 || n != 0 {
		t.Fatalf("switched-off device: %d shown, %d kept", len(shown()), n)
	}

	s.mu.Lock()
	s.updateNotificationSettings(func(n *app.NotificationSettings) { n.SetDeviceMuted("dev-a", "", false) })
	s.remote.activeName = "办公室的Mac"
	s.remote.activeID = "dev-a"
	s.notifyTaskAlertFrom(alert, "dev-a")
	items := s.notifications.history.items.Items
	s.mu.Unlock()
	if len(shown()) != 1 || len(items) != 1 || items[0].Device != "dev-a" || items[0].DeviceName != "办公室的Mac" {
		t.Fatalf("switched-on device: %d shown, history %+v", len(shown()), items)
	}
}

func TestNotificationHistoryOpenAndRead(t *testing.T) {
	s, _, v, _, _ := noticeShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	req := DesktopNotification{Title: "修登录问题", Body: "本轮处理已结束"}
	s.recordNotice(notifCategoryComplete, noticeSource{ws: "ws-1", session: "chat-42"}, false, &req)
	req2 := DesktopNotification{Title: "插件", Body: "等你选文件夹"}
	s.recordNotice(notifCategoryWaiting, noticeSource{plugin: waitingNote}, false, &req2)
	items := s.notifications.history.items.Items
	if len(items) != 2 || s.unreadNotices() != 2 {
		t.Fatalf("history = %+v", items)
	}
	taskID, waitID := items[1].ID, items[0].ID

	s.notifications.history.open = true
	s.openNotice(taskID)
	if s.page != pageWS+"ws-1" || v.current != "chat-42" || s.notifications.history.open {
		t.Fatalf("open task: page %q, current %q, list open %v", s.page, v.current, s.notifications.history.open)
	}
	s.openNotice(waitID)
	if s.page != PageWaiting || s.unreadNotices() != 0 {
		t.Fatalf("open waiting: page %q, unread %d", s.page, s.unreadNotices())
	}
	s.setNoticeRead(taskID, false)
	if s.unreadNotices() != 1 {
		t.Fatal("mark unread")
	}
	s.removeNotice(taskID)
	if len(s.notifications.history.items.Items) != 1 {
		t.Fatal("remove")
	}
	s.clearNotices()
	if len(s.notifications.history.items.Items) != 0 {
		t.Fatal("clear")
	}
}

func TestNotificationHistoryPersists(t *testing.T) {
	s, _, _, _, _ := noticeShell(t)
	s.loadNotificationHistory() // with no window queue, it merges at once
	s.mu.Lock()
	if !s.notifications.history.loaded {
		s.mu.Unlock()
		t.Fatal("history not loaded")
	}
	req := DesktopNotification{Title: "修登录问题"}
	s.recordNotice(notifCategoryComplete, noticeSource{ws: "ws-1", session: "chat-42"}, true, &req)
	s.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h, err := s.App.LoadNotificationHistory()
		if err == nil && len(h.Items) == 1 && h.Items[0].Title == "修登录问题" && h.Items[0].Muted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("saved history = %+v, %v", h, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNotificationBellListsAndOpens(t *testing.T) {
	s, tt, v, _, _ := noticeShell(t)
	s.mu.Lock()
	s.page = PageSettings
	req := DesktopNotification{Title: "修登录问题", Subtitle: "示例项目", Body: "本轮处理已结束"}
	s.recordNotice(notifCategoryComplete, noticeSource{ws: "ws-1", session: "chat-42"}, false, &req)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("通知记录 · 1 条未读"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("修登录问题") || !tt.HasText("全部已读") {
		t.Fatalf("list not shown: %v", tt.Texts())
	}
	if err := tt.Click("修登录问题"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != pageWS+"ws-1" || v.current != "chat-42" || s.unreadNotices() != 0 {
		t.Fatalf("after click: page %q, current %q, unread %d", s.page, v.current, s.unreadNotices())
	}
}

func TestProjectMenuMutesProject(t *testing.T) {
	s, tt, _, shown, _ := noticeShell(t)
	tt.Frame()
	if err := tt.RightClick("示例项目"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("通知静音", "今天内静音"); err != nil {
		t.Fatalf("%v; menu %v", err, tt.Menu())
	}
	tt.Frame()
	s.mu.Lock()
	m, ok := s.notificationSettings().ProjectMute("ws-1", s.nowTime())
	s.showTaskAlert(mesh.TaskAlert{ID: "a1", Kind: mesh.AlertDone, Session: "chat-42", Message: "本轮处理已结束"})
	kept := len(s.notifications.history.items.Items)
	s.mu.Unlock()
	if !ok || m.Name != "示例项目" || !m.End().Equal(app.MuteUntil(app.MuteToday, s.nowTime())) {
		t.Fatalf("mute = %+v, %v", m, ok)
	}
	if len(shown()) != 0 || kept != 1 {
		t.Fatalf("muted project: %d shown, %d kept", len(shown()), kept)
	}
	if err := tt.RightClick("示例项目"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("通知静音 · 今天内静音", "取消静音"); err != nil {
		t.Fatalf("%v; menu %v", err, tt.Menu())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.notificationSettings().ProjectMuted("ws-1", s.nowTime()) {
		t.Fatal("still muted")
	}
}

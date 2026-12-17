package shell

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestGeneralNotificationsFollowCategories(t *testing.T) {
	allOff := (app.NotificationSettings{
		AgentTaskComplete: app.BoolPtr(false),
		AgentNeedsInput:   app.BoolPtr(false),
		TerminalBell:      app.BoolPtr(false),
	}).Resolve()
	for _, cat := range []notifCategory{notifCategoryGeneral, notifCategoryComplete, notifCategoryWaiting, notifCategoryBell} {
		if ok, reason := shouldDeliverDesktopNotification(allOff, cat, false); ok || reason != "source-disabled" {
			t.Fatalf("all categories off allowed cat %d: (%v, %q)", cat, ok, reason)
		}
	}
	if ok, _ := shouldDeliverDesktopNotification(allOff, notifCategoryTest, false); !ok {
		t.Fatal("test notification should still work with categories off")
	}
	oneOn := (app.NotificationSettings{
		AgentTaskComplete: app.BoolPtr(false),
		AgentNeedsInput:   app.BoolPtr(false),
		TerminalBell:      app.BoolPtr(true),
	}).Resolve()
	if ok, reason := shouldDeliverDesktopNotification(oneOn, notifCategoryGeneral, false); !ok {
		t.Fatalf("general should follow enabled master when a category is on: %q", reason)
	}

	s, _ := newShell(t)
	notes := make(chan DesktopNotification, 4)
	s.mu.Lock()
	s.Active = func() bool { return false }
	s.DesktopNotify = func(req DesktopNotification) error {
		notes <- req
		return nil
	}
	s.settings.Notifications = app.NotificationSettings{
		AgentTaskComplete: app.BoolPtr(false),
		AgentNeedsInput:   app.BoolPtr(false),
		TerminalBell:      app.BoolPtr(false),
	}
	s.deliverPluginNotification(notifCategoryGeneral, "@precinct/daily", "日报", "", "有新的汇总", false)
	s.mu.Unlock()
	select {
	case got := <-notes:
		t.Fatalf("plugin general notification delivered with all categories off: %+v", got)
	case <-time.After(120 * time.Millisecond):
	}

	s.mu.Lock()
	s.settings.Notifications.AgentTaskComplete = app.BoolPtr(true)
	s.deliverPluginNotification(notifCategoryGeneral, "@precinct/daily", "日报", "", "有新的汇总", false)
	s.mu.Unlock()
	select {
	case got := <-notes:
		if got.Title != "日报" || got.Body != "有新的汇总" {
			t.Fatalf("plugin general notification = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("plugin general notification not delivered when a category is on")
	}
}

func TestUnavailableCustomSoundFallsBackToSystem(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "good.wav")
	wav, err := synthesizeNotificationWAV(app.NotificationSoundDing, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(valid, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "gone.wav")

	plays := 0
	play := func(string, string, int) error { plays++; return nil }
	var shown DesktopNotification
	show := func(req DesktopNotification) error { shown = req; return nil }

	cfg := (app.NotificationSettings{
		Sound:           app.NotificationSoundCustom,
		CustomSoundPath: missing,
		Volume:          app.IntPtr(100),
	}).Resolve()
	d := notificationDelivery{cfg: cfg, show: show, play: play}
	sent, err := d.send(DesktopNotification{Title: "任务完成"})
	if !sent || err != nil || shown.Silent || plays != 0 {
		t.Fatalf("missing custom fallback sent=%v err=%v silent=%v plays=%d", sent, err, shown.Silent, plays)
	}

	cfg.Volume = 0
	d.cfg = cfg
	shown = DesktopNotification{}
	sent, err = d.send(DesktopNotification{Title: "静音"})
	if !sent || err != nil || !shown.Silent || plays != 0 {
		t.Fatalf("muted missing custom sent=%v err=%v silent=%v plays=%d", sent, err, shown.Silent, plays)
	}

	cfg.Volume = 50
	cfg.CustomSoundPath = valid
	d.cfg = cfg
	shown = DesktopNotification{}
	sent, err = d.send(DesktopNotification{Title: "自定义"})
	if !sent || err != nil || !shown.Silent || plays != 1 {
		t.Fatalf("valid custom sent=%v err=%v silent=%v plays=%d", sent, err, shown.Silent, plays)
	}
}

func TestPickAudioRejectsUnplayableFile(t *testing.T) {
	s, _ := newShell(t)
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.wav")
	if err := os.WriteFile(broken, []byte("not audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good.wav")
	wav, err := synthesizeNotificationWAV(app.NotificationSoundBeep, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, wav, 0o644); err != nil {
		t.Fatal(err)
	}

	waitPick := func(t *testing.T, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			if ok {
				return
			}
		}
		t.Fatal("pick did not finish")
	}

	s.mu.Lock()
	s.PickAudio = func() (string, error) { return filepath.Join(dir, "missing.wav"), nil }
	s.notifications.playSoundFn = func(string, string, int) error { return errors.New("无法解码音频") }
	s.mu.Unlock()
	s.pickNotificationAudio()
	waitPick(t, func() bool {
		return !s.notifications.pickingAudio && s.notifications.testErr && s.notifications.testStatus != ""
	})
	s.mu.Lock()
	if got := s.notificationSettings(); got.Sound != app.NotificationSoundSystem || got.CustomSoundPath != "" {
		s.mu.Unlock()
		t.Fatalf("invalid path was kept: sound=%s path=%q", got.Sound, got.CustomSoundPath)
	}
	// A file that exists but cannot be played is kept: the path is valid,
	// and delivery falls back if playback fails then.
	s.notifications.testStatus, s.notifications.testErr = "", false
	s.PickAudio = func() (string, error) { return broken, nil }
	s.mu.Unlock()
	s.pickNotificationAudio()
	waitPick(t, func() bool {
		return !s.notifications.pickingAudio && s.notifications.testErr && strings.Contains(s.notifications.testStatus, "无法播放提示音")
	})
	s.mu.Lock()
	if got := s.notificationSettings(); got.Sound != app.NotificationSoundCustom || got.CustomSoundPath != broken {
		s.mu.Unlock()
		t.Fatalf("playable-path audio was not kept: sound=%s path=%q", got.Sound, got.CustomSoundPath)
	}
	s.notifications.testStatus, s.notifications.testErr = "", false
	s.PickAudio = func() (string, error) { return good, nil }
	s.notifications.playSoundFn = func(string, string, int) error { return nil }
	s.mu.Unlock()

	s.pickNotificationAudio()
	waitPick(t, func() bool {
		return !s.notifications.pickingAudio && s.notifications.testStatus == "" && !s.notifications.testErr &&
			s.notificationSettings().Sound == app.NotificationSoundCustom && s.notificationSettings().CustomSoundPath == good
	})
	s.saves.pending.Wait()
	loaded, err := s.App.Settings()
	if err != nil || loaded.Notifications.Sound != app.NotificationSoundCustom || loaded.Notifications.CustomSoundPath != good {
		t.Fatalf("saved notifications = %+v, err=%v", loaded.Notifications, err)
	}
}

func TestLongCustomSoundNotCutAtEightSeconds(t *testing.T) {
	wav, err := synthesizeNotificationWAV(app.NotificationSoundBeep, 100)
	if err != nil {
		t.Fatal(err)
	}
	// Slow the sample rate so the same data lasts well past the old 8s limit.
	binary.LittleEndian.PutUint32(wav[24:28], 20)
	path := filepath.Join(t.TempDir(), "long.wav")
	if err := os.WriteFile(path, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	d, ok := wavDuration(wav)
	if !ok || d <= 8*time.Second {
		t.Fatalf("duration = %v, ok=%v", d, ok)
	}
	if timeout := notificationSoundPlaybackTimeout(path); timeout <= 8*time.Second || timeout > 30*time.Second {
		t.Fatalf("real notification timeout = %v (duration %v), want >8s and <=30s", timeout, d)
	}
	if timeout := notificationSoundPreviewTimeout(path); timeout <= 8*time.Second || timeout > 10*time.Second {
		t.Fatalf("preview timeout = %v, want >8s and <=10s", timeout)
	}
	if !wavIsPCM16(wav) {
		t.Fatal("16-bit PCM WAV not recognized")
	}
	floatWAV := append([]byte(nil), wav...)
	binary.LittleEndian.PutUint16(floatWAV[20:22], 3)
	if wavIsPCM16(floatWAV) {
		t.Fatal("float WAV treated as PCM16")
	}
	wav24 := append([]byte(nil), wav...)
	binary.LittleEndian.PutUint16(wav24[34:36], 24)
	if wavIsPCM16(wav24) {
		t.Fatal("24-bit WAV treated as PCM16")
	}
}

func TestNotificationSettingsSaveSurvivesReloadAndStaleSave(t *testing.T) {
	s, _ := newShell(t)
	stale, err := s.App.Settings()
	if err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.updateNotificationSettings(func(n *app.NotificationSettings) {
		n.Enabled = app.BoolPtr(false)
	})
	s.mu.Unlock()

	// Reload immediately, before or while the save is in flight: memory must
	// keep the newer preference, not jump back to the old file value.
	s.reload()
	s.saves.pending.Wait()
	s.mu.Lock()
	enabled := s.notificationSettings().Enabled
	s.mu.Unlock()
	if enabled {
		t.Fatal("reload clobbered notification settings with the old disk value")
	}
	loaded, err := s.App.Settings()
	if err != nil || loaded.Notifications.Enabled == nil || *loaded.Notifications.Enabled {
		t.Fatalf("disk settings = %+v, err=%v", loaded.Notifications, err)
	}

	// A stale full-settings snapshot from before the notification change must
	// not write its old notification preferences back.
	s.saveSettings(stale)
	s.saves.pending.Wait()
	loaded, err = s.App.Settings()
	if err != nil || loaded.Notifications.Enabled == nil || *loaded.Notifications.Enabled {
		t.Fatalf("stale save overwrote notifications: %+v, err=%v", loaded.Notifications, err)
	}
	s.mu.Lock()
	enabled = s.notificationSettings().Enabled
	s.mu.Unlock()
	if enabled {
		t.Fatal("stale save reloaded old notification settings into memory")
	}
}

func TestRemoteTaskAlertClickStaysOnSourceDevice(t *testing.T) {
	for _, device := range []string{"host", "dev-b"} {
		t.Run(device, func(t *testing.T) {
			s, _ := newShell(t)
			ws := workspace.Workspace{ID: "ws-r", Name: "远程项目"}
			tk := &taskView{meta: tasks.Task{ID: "chat-r", Title: "远程任务"}, session: events.NewSession("chat-r"), open: map[string]bool{}}
			v := &wsView{ws: ws, tasks: map[string]*taskView{"chat-r": tk}}
			notes := make(chan DesktopNotification, 1)
			s.mu.Lock()
			s.workspaces = []workspace.Workspace{ws}
			s.views = map[string]*wsView{ws.ID: v}
			s.index = map[string][]tasks.Task{ws.ID: {tk.meta}}
			s.page = PageTasks
			s.Active = func() bool { return false }
			s.DesktopNotify = func(req DesktopNotification) error {
				notes <- req
				return nil
			}
			s.remote.activeID = device
			if device == "host" {
				s.hostID = device
			}
			s.remote.alerts = nil
			s.showTaskAlertFrom(mesh.TaskAlert{ID: "r1", Kind: mesh.AlertQuestion, Session: "chat-r", Message: "终端里的程序在等你处理"}, device)
			s.mu.Unlock()

			var req DesktopNotification
			select {
			case req = <-notes:
			case <-time.After(2 * time.Second):
				t.Fatal("no desktop notification")
			}
			if req.OnClick == nil {
				t.Fatal("missing click handler")
			}
			req.OnClick()
			s.mu.Lock()
			page, cur, active := s.page, v.current, s.remote.activeID
			s.mu.Unlock()
			if active != device || page != pageWS+ws.ID || cur != "chat-r" {
				t.Fatalf("click opened active=%q page=%q cur=%q, want %q/%q/chat-r", active, page, cur, device, pageWS+ws.ID)
			}
		})
	}
}

func TestRemoteTerminalWaitCountsInInboxAndDockBadge(t *testing.T) {
	s, _ := newShell(t)
	badges := make(chan string, 4)
	ws := workspace.Workspace{ID: "ws-r", Name: "主机项目"}
	tk := &taskView{meta: tasks.Task{ID: "term-r", Title: "主机终端"}, session: events.NewSession("term-r"), open: map[string]bool{}}
	v := &wsView{ws: ws, tasks: map[string]*taskView{"term-r": tk}}
	s.mu.Lock()
	s.workspaces = []workspace.Workspace{ws}
	s.views = map[string]*wsView{ws.ID: v}
	s.index = map[string][]tasks.Task{ws.ID: {tk.meta}}
	s.remote.activeID = "host"
	s.SetBadge = func(text string) { badges <- text }
	s.settings.Notifications.DockWaitingBadge = app.BoolPtr(true)
	s.remote.local = nil
	s.mu.Unlock()

	params, err := json.Marshal(mesh.TerminalUpdatePush{
		WorkspaceID: ws.ID, SessionID: "term-r",
		Info: mesh.TerminalSessionInfo{WorkspaceID: ws.ID, SessionID: "term-r", NeedsTerminal: true, Why: "在终端里确认计划"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.OnMeshNotification(mesh.RemoteNotification{DeviceID: "host", Method: mesh.NotifyTerminalUpdate, Params: params})

	s.mu.Lock()
	entries := s.inboxEntries()
	waiting := s.waitingSummary("").n
	s.syncDockBadge(false)
	s.mu.Unlock()
	if len(entries) != 1 || entries[0].kind != kindTerm || waiting != 1 {
		t.Fatalf("remote terminal wait entries=%+v waiting=%d", entries, waiting)
	}
	select {
	case got := <-badges:
		if got != "1" {
			t.Fatalf("dock badge = %q, want 1", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no dock badge update")
	}
}

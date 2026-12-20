package shell

import (
	"context"
	"encoding/binary"
	"errors"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	vterm "github.com/egoist/mygo/plugins/terminal"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func TestNotificationGatingMatrix(t *testing.T) {
	def := (app.NotificationSettings{}).Resolve()
	if ok, _ := shouldDeliverDesktopNotification(def, notifCategoryComplete, false); !ok {
		t.Fatal("default should allow task complete in background")
	}
	if ok, _ := shouldDeliverDesktopNotification(def, notifCategoryWaiting, false); !ok {
		t.Fatal("default should allow waiting in background")
	}
	if ok, reason := shouldDeliverDesktopNotification(def, notifCategoryBell, false); ok || reason != "source-disabled" {
		t.Fatalf("default bell = (%v, %q), want (false, source-disabled)", ok, reason)
	}
	if ok, reason := shouldDeliverDesktopNotification(def, notifCategoryComplete, true); ok || reason != "suppressed-focus" {
		t.Fatalf("focused complete = (%v, %q), want (false, suppressed-focus)", ok, reason)
	}
	if ok, _ := shouldDeliverDesktopNotification(def, notifCategoryTest, true); !ok {
		t.Fatal("test notification should bypass suppressWhenFocused")
	}

	off := (app.NotificationSettings{Enabled: app.BoolPtr(false)}).Resolve()
	for _, cat := range []notifCategory{notifCategoryGeneral, notifCategoryComplete, notifCategoryWaiting, notifCategoryBell, notifCategoryTest} {
		if ok, reason := shouldDeliverDesktopNotification(off, cat, false); ok || reason != "disabled" {
			t.Fatalf("disabled master allowed cat %d: (%v, %q)", cat, ok, reason)
		}
	}

	allowFocused := (app.NotificationSettings{
		AgentTaskComplete:   app.BoolPtr(false),
		AgentNeedsInput:     app.BoolPtr(true),
		TerminalBell:        app.BoolPtr(true),
		SuppressWhenFocused: app.BoolPtr(false),
	}).Resolve()
	if ok, reason := shouldDeliverDesktopNotification(allowFocused, notifCategoryComplete, true); ok || reason != "source-disabled" {
		t.Fatalf("complete disabled = (%v, %q)", ok, reason)
	}
	if ok, _ := shouldDeliverDesktopNotification(allowFocused, notifCategoryWaiting, true); !ok {
		t.Fatal("waiting should deliver when focused and suppressWhenFocused=false")
	}
	if ok, _ := shouldDeliverDesktopNotification(allowFocused, notifCategoryBell, true); !ok {
		t.Fatal("bell should deliver when enabled and suppressWhenFocused=false")
	}
}

func TestTaskAlertNotificationClickOpensTask(t *testing.T) {
	s, _ := newShell(t)
	ws := workspace.Workspace{ID: "ws-1", Name: "示例项目"}
	tk := &taskView{meta: tasks.Task{ID: "chat-42", Title: "修登录问题"}, session: events.NewSession("chat-42"), open: map[string]bool{}}
	v := &wsView{ws: ws, tasks: map[string]*taskView{"chat-42": tk}}

	var mu sync.Mutex
	var got []DesktopNotification
	var played []string
	focused := false

	s.mu.Lock()
	s.workspaces = []workspace.Workspace{ws}
	s.views = map[string]*wsView{ws.ID: v}
	s.index = map[string][]tasks.Task{ws.ID: {tk.meta}}
	s.page = PageTasks
	s.Active = func() bool { return focused }
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		return nil
	}
	s.notifications.playSoundFn = func(sound, _ string, volume int) error {
		mu.Lock()
		played = append(played, sound)
		mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	waitCount := func(want int) []DesktopNotification {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= want {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return append([]DesktopNotification(nil), got...)
	}

	// Default: system sound (Silent=false), background -> delivers and clicking opens chat-42.
	s.mu.Lock()
	s.showTaskAlert(mesh.TaskAlert{ID: "a1", Kind: mesh.AlertDone, Session: "chat-42", Message: "本轮处理已结束"})
	s.mu.Unlock()

	items := waitCount(1)
	if len(items) != 1 {
		t.Fatalf("got %d notifications, want 1", len(items))
	}
	if items[0].Title != "修登录问题" || items[0].Subtitle != "示例项目" || items[0].Silent {
		t.Fatalf("unexpected notification: %+v", items[0])
	}
	if items[0].OnClick == nil {
		t.Fatal("missing OnClick handler")
	}
	items[0].OnClick()
	s.mu.Lock()
	page, cur := s.page, v.current
	s.mu.Unlock()
	if page != pageWS+"ws-1" || cur != "chat-42" {
		t.Fatalf("OnClick opened page=%q cur=%q, want ws-1/chat-42", page, cur)
	}

	// Focused + suppressWhenFocused=true suppresses desktop notification.
	focused = true
	s.mu.Lock()
	s.showTaskAlert(mesh.TaskAlert{ID: "a2", Kind: mesh.AlertApproval, Session: "chat-42", Message: "有操作等你审批"})
	s.mu.Unlock()
	if items := waitCount(2); len(items) != 1 {
		t.Fatalf("focused alert was not suppressed: %d", len(items))
	}

	// Disable suppressWhenFocused + pick custom built-in sound -> delivers silent native banner + plays custom sound.
	s.mu.Lock()
	s.settings.Notifications.SuppressWhenFocused = app.BoolPtr(false)
	s.settings.Notifications.Sound = app.NotificationSoundDing
	s.settings.Notifications.Volume = app.IntPtr(75)
	s.showTaskAlert(mesh.TaskAlert{ID: "a3", Kind: mesh.AlertApproval, Session: "chat-42", Message: "有操作等你审批"})
	s.mu.Unlock()

	items = waitCount(2)
	if len(items) != 2 || !items[1].Silent {
		t.Fatalf("expected silent native banner with custom sound, got %+v", items)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		n := len(played)
		mu.Unlock()
		if n >= 1 {
			break
		}
	}
	mu.Lock()
	gotPlayed := append([]string(nil), played...)
	mu.Unlock()
	if len(gotPlayed) != 1 || gotPlayed[0] != app.NotificationSoundDing {
		t.Fatalf("played sounds = %v, want [ding]", gotPlayed)
	}
}

func TestTerminalBellNotificationAndCooldown(t *testing.T) {
	s, _ := newShell(t)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ws := workspace.Workspace{ID: "ws-b", Name: "构建项目"}
	tk := &taskView{meta: tasks.Task{ID: "term-1", Title: "后端构建"}, session: events.NewSession("term-1"), open: map[string]bool{}}
	tk.term = &termState{gen: 1, term: &vterm.Terminal{}}
	v := &wsView{ws: ws, tasks: map[string]*taskView{"term-1": tk}}

	var mu sync.Mutex
	var got []DesktopNotification

	s.mu.Lock()
	s.clock = func() time.Time { return now }
	s.workspaces = []workspace.Workspace{ws}
	s.views = map[string]*wsView{ws.ID: v}
	s.page = PageTasks
	s.Active = func() bool { return false }
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		return nil
	}
	// Default: terminal bell is off.
	s.notifyTerminalBell(v, tk, 1)
	s.mu.Unlock()

	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		mu.Unlock()
		t.Fatalf("bell fired while disabled: %+v", got)
	}
	mu.Unlock()

	// Enable terminal bell: first fires, second within 5s collapses, third after 6s fires.
	s.mu.Lock()
	s.settings.Notifications.TerminalBell = app.BoolPtr(true)
	s.notifyTerminalBell(v, tk, 1)
	now = now.Add(2 * time.Second)
	s.notifyTerminalBell(v, tk, 1)
	now = now.Add(6 * time.Second)
	s.notifyTerminalBell(v, tk, 1)
	s.mu.Unlock()

	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 {
			break
		}
	}
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	items := append([]DesktopNotification(nil), got...)
	mu.Unlock()
	if len(items) != 2 {
		t.Fatalf("got %d bell notifications, want 2 (1st + 3rd after cooldown)", len(items))
	}
	if items[0].OnClick == nil {
		t.Fatal("bell notification missing OnClick")
	}
	items[0].OnClick()
	s.mu.Lock()
	page, cur := s.page, v.current
	s.mu.Unlock()
	if page != pageWS+"ws-b" || cur != "term-1" {
		t.Fatalf("bell click opened page=%q cur=%q, want ws-b/term-1", page, cur)
	}
}

func TestDockBadgeIncludesWaitingWhenEnabled(t *testing.T) {
	s, _ := newShell(t)
	badges := make(chan string, 16)
	s.SetBadge = func(text string) { badges <- text }

	tasks := []app.PanelTask{
		{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t1", Title: "整理报表", State: "awaiting_start", Actions: []sidecar.PanelAction{{ID: "start", Label: "开工"}}}},
		{Plugin: "@precinct/daily", PanelTask: sidecar.PanelTask{ID: "t2", Title: "迁移接口", State: "waiting", Actions: []sidecar.PanelAction{{ID: "a", Label: "保留"}}}},
	}
	s.mu.Lock()
	s.panelTasks = func() []app.PanelTask { return tasks }
	s.chats = map[string]*chat{"@precinct/daily": {unread: 1}}
	s.badge()
	s.mu.Unlock()

	expectBadge := func(want string) {
		t.Helper()
		select {
		case got := <-badges:
			if got != want {
				t.Fatalf("badge = %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for badge %q", want)
		}
	}
	// Default DockWaitingBadge=false: only plugin unread (1).
	expectBadge("1")

	// Enable DockWaitingBadge: 1 unread + 2 waiting = 3.
	s.mu.Lock()
	s.settings.Notifications.DockWaitingBadge = app.BoolPtr(true)
	s.syncDockBadge(false)
	s.mu.Unlock()
	expectBadge("3")

	// Disable DockWaitingBadge: back to 1.
	s.mu.Lock()
	s.settings.Notifications.DockWaitingBadge = app.BoolPtr(false)
	s.syncDockBadge(false)
	s.mu.Unlock()
	expectBadge("1")

	// Clear plugin unread: badge clears.
	s.mu.Lock()
	s.chats["@precinct/daily"].unread = 0
	s.badge()
	s.mu.Unlock()
	expectBadge("")
}

func TestWindowsToastAndDarwinOsascriptCommands(t *testing.T) {
	cmd := windowsToastCommand(context.Background(), "Alcove <test>", "子标题", "消息 & \"内容\"", true)
	if !strings.HasSuffix(strings.ToLower(cmd.Path), "powershell.exe") && cmd.Args[0] != "powershell.exe" {
		t.Fatalf("unexpected command: %v", cmd.Args)
	}
	envMap := map[string]string{}
	for _, kv := range cmd.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["ALCOVE_NOTIFY_TITLE"] != "Alcove <test>" {
		t.Fatalf("title env = %q", envMap["ALCOVE_NOTIFY_TITLE"])
	}
	if envMap["ALCOVE_NOTIFY_BODY"] != "子标题\n消息 & \"内容\"" {
		t.Fatalf("body env = %q", envMap["ALCOVE_NOTIFY_BODY"])
	}
	if envMap["ALCOVE_NOTIFY_SILENT"] != "1" {
		t.Fatalf("silent env = %q, want 1", envMap["ALCOVE_NOTIFY_SILENT"])
	}
	joinedArgs := strings.Join(cmd.Args, " ")
	if !strings.Contains(joinedArgs, "SecurityElement") || !strings.Contains(joinedArgs, "NotifyIcon") {
		t.Fatalf("expected XML escaping and NotifyIcon fallback in script")
	}

	macLoud := darwinOsascriptCommand(context.Background(), "Alcove", "项目", "完成", false)
	if !strings.Contains(strings.Join(macLoud.Args, " "), `sound name "default"`) {
		t.Fatalf("expected default sound clause: %v", macLoud.Args)
	}
	macSilent := darwinOsascriptCommand(context.Background(), "Alcove", "", "完成", true)
	if strings.Contains(strings.Join(macSilent.Args, " "), `sound name`) {
		t.Fatalf("silent darwin command should omit sound name: %v", macSilent.Args)
	}
}

func TestSynthesizeAndScaleNotificationWAV(t *testing.T) {
	peak := func(wav []byte) int16 {
		var mx int16
		for i := 44; i+1 < len(wav); i += 2 {
			v := int16(binary.LittleEndian.Uint16(wav[i : i+2]))
			if v == math.MinInt16 {
				v = math.MaxInt16
			} else if v < 0 {
				v = -v
			}
			if v > mx {
				mx = v
			}
		}
		return mx
	}

	for _, opt := range app.BuiltInNotificationSounds() {
		if !app.UsesCustomNotificationSound(opt.ID) {
			continue
		}
		full, err := synthesizeNotificationWAV(opt.ID, 100)
		if err != nil {
			t.Fatalf("synth %s: %v", opt.ID, err)
		}
		if len(full) <= 44 || string(full[0:4]) != "RIFF" || string(full[8:12]) != "WAVE" {
			t.Fatalf("%s invalid wav header", opt.ID)
		}
		pFull := peak(full)
		if pFull < 1000 {
			t.Fatalf("%s peak too quiet: %d", opt.ID, pFull)
		}
		half, err := synthesizeNotificationWAV(opt.ID, 50)
		if err != nil {
			t.Fatalf("synth %s @50: %v", opt.ID, err)
		}
		pHalf := peak(half)
		if pHalf >= pFull || pHalf < pFull/3 {
			t.Fatalf("%s half volume peak=%d vs full=%d", opt.ID, pHalf, pFull)
		}
		silent, err := synthesizeNotificationWAV(opt.ID, 0)
		if err != nil {
			t.Fatalf("synth %s @0: %v", opt.ID, err)
		}
		if peak(silent) != 0 {
			t.Fatalf("%s @0 not silent", opt.ID)
		}
	}

	full, err := synthesizeNotificationWAV(app.NotificationSoundBeep, 100)
	if err != nil {
		t.Fatal(err)
	}
	scaled, ok := scaleWAVVolume(full, 25)
	if !ok {
		t.Fatal("scaleWAVVolume failed on valid wav")
	}
	if pFull, pQuarter := peak(full), peak(scaled); pQuarter == 0 || pQuarter > pFull/3 {
		t.Fatalf("scaled 25%% peak=%d vs full=%d", pQuarter, pFull)
	}
	if _, ok := scaleWAVVolume([]byte("not-a-wav"), 50); ok {
		t.Fatal("scaleWAVVolume accepted non-wav")
	}
}

func TestNotificationSettingsUI(t *testing.T) {
	s, tt := newShell(t)
	until(t, tt, s, func() bool { return s.page == PageSettings })

	dir := t.TempDir()
	customWAV := filepath.Join(dir, "custom.wav")
	wavBytes, err := synthesizeNotificationWAV(app.NotificationSoundDing, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customWAV, wavBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var notes []DesktopNotification
	var sounds []struct {
		sound, path string
		vol         int
	}
	s.mu.Lock()
	s.DesktopNotify = func(req DesktopNotification) error {
		mu.Lock()
		notes = append(notes, req)
		mu.Unlock()
		return nil
	}
	s.PickAudio = func() (string, error) { return customWAV, nil }
	s.notifications.playSoundFn = func(sound, customPath string, volume int) error {
		mu.Lock()
		sounds = append(sounds, struct {
			sound, path string
			vol         int
		}{sound, customPath, volume})
		mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	clickBetween(t, tt, "外观", "通用") // 通知, a name the rail has too
	tt.Frame()
	if s.prefs.tab != tabNotifications {
		t.Fatalf("tab = %d, want tabNotifications", s.prefs.tab)
	}
	labels := []string{"启用通知", "任务完成", "等你处理", "终端响铃", "应用在前台时不弹"}
	if runtime.GOOS == "darwin" {
		labels = append(labels, "Dock 角标计入等你处理")
	} else if tt.HasText("Dock 角标计入等你处理") {
		t.Fatal("Dock shown on non-macOS")
	}
	for _, label := range labels {
		if !tt.HasText(label) {
			t.Fatalf("missing label %q; texts=%v", label, tt.Texts())
		}
	}

	if dir := os.Getenv("ALCOVE_SCREENS"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "notifications.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("启用通知开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.notificationSettings().Enabled {
		t.Fatal("switch click did not disable notifications")
	}
	if err := tt.Click("终端响铃"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.notificationSettings().TerminalBell {
		t.Fatal("disabled switch toggled")
	}
	if err := tt.Click("启用通知"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !s.notificationSettings().Enabled {
		t.Fatal("label click did not enable notifications")
	}
	// Toggle 终端响铃 and Dock 角标计入等你处理, verify persisted to settings.json.
	if err := tt.Click("终端响铃"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if runtime.GOOS == "darwin" {
		if err := tt.Click("Dock 角标计入等你处理"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if got := s.notificationSettings(); !got.TerminalBell || got.DockWaitingBadge != (runtime.GOOS == "darwin") {
		t.Fatalf("after clicks: %+v", got)
	}
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		if err != nil {
			return false
		}
		res := st.Notifications.Resolve()
		return res.TerminalBell && res.DockWaitingBadge == (runtime.GOOS == "darwin")
	})

	// Exercise the menu and slider themselves, including the step and readout.
	reveal(t, tt, "选择提示音")
	if err := tt.Click("选择提示音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("双音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.notificationSettings().Sound != app.NotificationSoundTwoTone {
		t.Fatal("sound selection lost")
	}
	reveal(t, tt, "提示音音量")
	if err := tt.Click("提示音音量"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := s.notificationSettings().Volume; got != 50 || !tt.HasText("50%") {
		t.Fatalf("volume at midpoint = %d", got)
	}
	rect, _ := tt.Find("提示音音量")
	tt.ClickAt(rect.X+rect.W-1, rect.Y+rect.H/2)
	tt.Frame()

	// Pick custom audio file -> persists custom sound, previews it, shows volume control.
	reveal(t, tt, "选择音频…")
	if err := tt.Click("选择音频…"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		st, err := s.App.Settings()
		if err != nil {
			return false
		}
		res := st.Notifications.Resolve()
		return res.Sound == app.NotificationSoundCustom && res.CustomSoundPath == customWAV
	})
	tt.Frame()
	reveal(t, tt, "发送测试通知")
	if !tt.HasText("100%") {
		t.Fatalf("volume readout not shown for custom sound; texts=%v", tt.Texts())
	}

	// Send test notification -> triggers DesktopNotify (Silent=true) and custom sound playback.
	if err := tt.Click("发送测试通知"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		return s.notifications.testStatus == "已发送测试通知"
	})
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || !notes[0].Silent || notes[0].Title != "Alcove 通知已开启" {
		t.Fatalf("unexpected test notifications: %+v", notes)
	}
	if len(sounds) < 3 || sounds[len(sounds)-1].path != customWAV || sounds[len(sounds)-1].vol != 100 {
		t.Fatalf("expected preview + test sound playback, got %+v", sounds)
	}
}

func TestNotificationSoundRequiresAcceptedBanner(t *testing.T) {
	calls := 0
	d := notificationDelivery{cfg: app.ResolvedNotificationSettings{Sound: app.NotificationSoundDing, Volume: 80},
		show: func(n DesktopNotification) error {
			if !n.Silent {
				t.Fatal("system audio not muted")
			}
			return mygo.ErrNotificationsDenied
		},
		play: func(sound, path string, volume int) error { calls++; return errors.New("sound failed") }}
	if sent, err := d.send(DesktopNotification{}); sent || !errors.Is(err, mygo.ErrNotificationsDenied) || calls != 0 {
		t.Fatal("played after denial")
	}
	d.show = func(n DesktopNotification) error { return nil }
	if sent, err := d.send(DesktopNotification{}); !sent || err == nil || calls != 1 {
		t.Fatal("lost playback error")
	}
	d.cfg.Volume = 0
	if sent, err := d.send(DesktopNotification{}); !sent || err != nil || calls != 1 {
		t.Fatal("played at zero volume")
	}
}

func TestNotificationRapidEditsAndIndexedClick(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	for i := 100; i >= 0; i -= 5 {
		s.updateNotificationSettings(func(n *app.NotificationSettings) { n.Volume = app.IntPtr(i) })
	}
	s.updateNotificationSettings(func(n *app.NotificationSettings) { n.Sound = app.NotificationSoundBlip })
	s.workspaces = []workspace.Workspace{{ID: "cold"}}
	s.index = map[string][]tasks.Task{"cold": {{ID: "chat-cold", Title: "任务"}}}
	s.mu.Unlock()
	s.saves.pending.Wait()
	st, err := s.App.Settings()
	if err != nil || st.Notifications.Resolve().Volume != 0 || st.Notifications.Sound != app.NotificationSoundBlip {
		t.Fatalf("lost final slider change: %+v %v", st.Notifications, err)
	}
	s.OpenTaskSession("chat-cold")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page != pageWS+"cold" || s.views["cold"] == nil || s.views["cold"].current != "chat-cold" {
		t.Fatal("could not open task in unopened workspace")
	}
}

func TestMacFocusSilencesSound(t *testing.T) {
	const id = "com.precinct.alcove"
	active := `{"data":[{"storeAssertionRecords":[{"assertionDetails":{"assertionDetailsModeIdentifier":"work"}}]}]}`
	mode := func(conf string) string {
		return `{"data":[{"modeConfigurations":{"work":{"configuration":` + conf + `}}}]}`
	}
	secure := func(conf string) string {
		return `{"data":[{"secureModeConfigurations":{"work":{"secureConfiguration":` + conf + `}}}]}`
	}
	for name, c := range map[string]struct {
		assertions, modes, secure string
		want                      bool
	}{
		"unreadable":        {"", "", "", false},
		"malformed":         {"{", "", "", false},
		"no focus":          {`{"data":[{}]}`, "", "", false},
		"unknown mode":      {active, "", "", true},
		"allowed":           {active, mode(`{"applicationConfigurationType":0}`), secure(`{"allowedApplications":{"` + id + `":{"minimumBreakthroughUrgency":2}}}`), false},
		"allowed urgent":    {active, mode(`{"applicationConfigurationType":0}`), secure(`{"allowedApplications":{"` + id + `":{"minimumBreakthroughUrgency":1}}}`), true},
		"not allowed":       {active, mode(`{"applicationConfigurationType":0}`), secure(`{"allowedApplications":{}}`), true},
		"silenced":          {active, mode(`{"applicationConfigurationType":1}`), secure(`{"silencedApplications":[{"bundleID":"` + id + `"}]}`), true},
		"others silenced":   {active, mode(`{"applicationConfigurationType":1}`), secure(`{"silencedApplications":[{"bundleID":"x"}]}`), false},
		"unreadable entry":  {active, mode(`{"applicationConfigurationType":1}`), secure(`{"silencedApplications":[{}]}`), true},
		"no silence list":   {active, mode(`{"applicationConfigurationType":1}`), secure(`{}`), true},
		"intelligent":       {active, mode(`{"applicationConfigurationType":1,"allowIntelligentManagement":2}`), secure(`{"silencedApplications":[]}`), true},
		"no secure mode":    {active, mode(`{"applicationConfigurationType":0}`), "", true},
		"unknown list type": {active, mode(`{}`), secure(`{"silencedApplications":[]}`), true},
	} {
		dir := t.TempDir()
		for file, text := range map[string]string{"Assertions.json": c.assertions, "ModeConfigurations.json": c.modes, "ModeConfigurationsSecure.json": c.secure} {
			if text == "" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := macFocusSilences(dir, id); got != c.want {
			t.Errorf("%s: silenced = %v, want %v", name, got, c.want)
		}
	}
}

func TestTerminalWaitIsAnnouncedOnce(t *testing.T) {
	s, _ := newShell(t)
	got := make(chan DesktopNotification, 8)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	tk := &taskView{meta: tasks.Task{ID: "term-w", Title: "改计划"}, session: events.NewSession("term-w"), open: map[string]bool{}}
	tk.term = &termState{gen: 1, term: &vterm.Terminal{}}
	v := &wsView{ws: workspace.Workspace{ID: "ws-w", Name: "项目"}, tasks: map[string]*taskView{"term-w": tk}}
	count := func(want int, what string) {
		t.Helper()
		for range want {
			select {
			case <-got:
			case <-time.After(3 * time.Second):
				t.Fatalf("%s: no notification", what)
			}
		}
		select {
		case n := <-got:
			t.Fatalf("%s: extra notification %+v", what, n)
		case <-time.After(60 * time.Millisecond):
		}
	}
	step := func(fn func()) {
		s.mu.Lock()
		defer s.mu.Unlock()
		fn()
	}
	step(func() {
		s.clock = func() time.Time { return now }
		s.views = map[string]*wsView{v.ws.ID: v}
		s.settings.Notifications.TerminalBell = app.BoolPtr(true)
		s.DesktopNotify = func(n DesktopNotification) error { got <- n; return nil }
		// A bell alone leaves the wait unexplained: the notice after it counts.
		tk.term.needsTerminal = true
		s.notifyTerminalWaiting(tk)
		// The bell of the same news is not a second banner.
		s.notifyTerminalBell(v, tk, 1)
	})
	count(1, "first notice")
	step(func() {
		tk.term.why = "在终端里确认计划"
		now = now.Add(time.Minute)
		s.notifyTerminalWaiting(tk)
	})
	count(0, "same wait, later hook")
	step(func() {
		tk.term.needsTerminal, tk.term.why = false, ""
		s.notifyTerminalWaiting(tk)
	})
	count(1, "next wait")
}

package shell

import (
	"context"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/emulator"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// No test reads this computer's phones or asks for its permissions.
func init() {
	runComputerTool = func(context.Context, string) (computeruse.Result, error) { return computeruse.Result{}, nil }
	listEmulators = func(context.Context, emulator.Platform) ([]emulator.Device, error) { return nil, nil }
}

// The switches on the page say what the file has after them, and what they
// are about follows.
func TestMoreSettings(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 760)
	open := func(fold, label string) {
		t.Helper()
		s.mu.Lock()
		s.jumpSetting(tabOther, fold, label)
		s.mu.Unlock()
		for range 5 {
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; %v", err, tt.Texts())
		}
		tt.Frame()
		s.saves.pending.Wait()
	}
	saved := func() app.MoreOptions {
		t.Helper()
		st, err := s.App.Settings()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(st.More, s.more()) {
			t.Fatalf("the window has %+v, the file %+v", s.more(), st.More)
		}
		return st.More
	}
	until(t, tt, s, func() bool { return s.page == PageSettings })
	s.mu.Lock()
	s.agents.report = &agents.Report{}
	s.mu.Unlock()

	if f := s.newAutoDefaults(); f.grace != "720" || f.opts.Results != "chat" {
		t.Fatal(f)
	}
	open("other:automation", "结果发到")
	click("结果发到 系统通知")
	s.updateMore(func(o *app.MoreOptions) { o.AutoGrace = 60 })
	s.saves.pending.Wait()
	if o := saved(); o.AutoResults != "notify" || o.AutoGrace != 60 {
		t.Fatal(o)
	}
	s.mu.Lock()
	s.newAutomation("")
	if f := s.autos.editing; f.grace != "60" || f.opts.Results != "notify" {
		t.Fatal(f.autoEditor)
	}
	s.autos.editing = nil
	s.mu.Unlock()

	open("other:history", "history:claude")
	click(agentNamed("claude") + "开关")
	if o := saved(); !slices.Equal(o.HistorySkip, []string{"claude"}) {
		t.Fatal(o)
	}
	s.updateMore(func(o *app.MoreOptions) { o.HistoryDays = 7 })
	s.mu.Lock()
	s.scanHistory()
	if h := &s.history; h.days != 7 || !slices.Equal(h.scanner.Skip, []string{"claude"}) {
		t.Fatal(h.days, h.scanner.Skip)
	}
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !s.history.busy })
	open("other:history", "history:claude")
	click(agentNamed("claude") + "开关")
	if o := saved(); len(o.HistorySkip) != 0 {
		t.Fatal(o)
	}

	open("other:artifacts", "自动收进成果库")
	click("自动收进成果库开关")
	click("允许发布到网上开关")
	if o := saved(); !o.ArchiveOff || !o.PublishOff {
		t.Fatal(o)
	}

	if computeruse.Supported {
		open("other:computer", "允许使用电脑操作")
		click("允许使用电脑操作开关")
		if o := saved(); !o.ComputerOff {
			t.Fatal(o)
		}
	}

	open("other:advanced", "只用 HTTP/1.1")
	click("只用 HTTP/1.1开关")
	if o := saved(); !o.HTTP1 {
		t.Fatal(o)
	}
	// Another page saving the whole settings keeps them.
	s.mu.Lock()
	s.saveSettings(s.settings)
	s.mu.Unlock()
	s.saves.pending.Wait()
	if o := saved(); !o.HTTP1 || !o.PublishOff {
		t.Fatal(o)
	}
}

func TestArchiveSwitch(t *testing.T) {
	s, _ := newShell(t)
	sess := events.NewSession("x")
	sess.Entries = []*events.Entry{{Key: "a", Kind: events.Assistant, Text: "```html\n<html><body><h1>网页</h1><p>内容足够长的网页</p></body></html>\n```"}}
	v := &wsView{ws: workspace.Workspace{ID: "w", Dir: t.TempDir()}}
	tk := &taskView{meta: tasks.Task{ID: "x"}, session: sess}
	queued := func() bool {
		s.artifactQueue.mu.Lock()
		defer s.artifactQueue.mu.Unlock()
		return s.artifactQueue.tails != nil
	}
	s.updateMore(func(o *app.MoreOptions) { o.ArchiveOff = true })
	s.archiveTaskOutputs(v, tk)
	if queued() {
		t.Fatal("archived with the switch off")
	}
	s.updateMore(func(o *app.MoreOptions) { o.ArchiveOff = false })
	s.archiveTaskOutputs(v, tk)
	if !queued() {
		t.Fatal("not archived with the switch on")
	}
}

func TestEmulatorOpensChosenDevice(t *testing.T) {
	s, _ := newShell(t)
	p := s.newEmulatorPane()
	if want := map[bool]emulator.Platform{true: emulator.IOS, false: emulator.Android}[runtime.GOOS == "darwin"]; p.platform != want || p.want != "" {
		t.Fatal(p.platform, p.want)
	}
	avd := emulator.Device{Platform: emulator.Android, ID: "emulator-5554", Name: "Pixel", AVD: "Pixel_9", State: "device"}
	s.updateMore(func(o *app.MoreOptions) {
		o.Emulator = app.EmulatorOptions{Platform: string(emulator.Android), Device: emulatorKey(avd), Name: "Pixel"}
	})
	s.saves.pending.Wait()
	p = s.newEmulatorPane()
	if p.platform != emulator.Android || p.want != "avd:Pixel_9" {
		t.Fatal(p.platform, p.want)
	}
	p.ctx, p.cancel = context.WithCancel(t.Context())
	p.cancel() // what connecting does is not this test's
	p.devices = []emulator.Device{{Platform: emulator.Android, ID: "other", Name: "别的", State: "device"}, avd}
	p.connectWanted(s)
	if !strings.Contains(p.busy, "Pixel") || p.want != "" {
		t.Fatalf("%q %q", p.busy, p.want)
	}
	// Only once: after that the user picks.
	p.busy = ""
	p.connectWanted(s)
	if p.busy != "" {
		t.Fatal(p.busy)
	}
}

func TestDefaultsForAllAgents(t *testing.T) {
	s, _ := newShell(t)
	if got := s.initialAgentView("claude"); got == viewTerminal {
		t.Fatal(got)
	}
	s.updateMore(func(o *app.MoreOptions) { o.AgentSurface, o.AgentAutoUpdate = "terminal", true })
	if got := s.initialAgentView("claude"); got != viewTerminal {
		t.Fatal(got)
	}
	// One set by itself keeps its own.
	if err := s.App.AgentSettings().Save("claude", agents.LaunchOptions{Preferences: agents.Preferences{Surface: "chat"}}); err != nil {
		t.Fatal(err)
	}
	if got := s.initialAgentView("claude"); got == viewTerminal {
		t.Fatal(got)
	}
	r := &agents.Report{Agents: []agents.Status{{Path: "/bin/x"}}}
	if wantsAutoUpdate(r) || !s.agentReport(r).Agents[0].Pref.AutoUpdate || r.Agents[0].Pref.AutoUpdate {
		t.Fatal("the choice for all is not applied, or changed the report")
	}
}

func TestCacheTimer(t *testing.T) {
	s, _ := newShell(t)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = func() time.Time { return now }
	tk := &taskView{meta: tasks.Task{ID: "c", Terminal: &tasks.Terminal{Program: "claude"}}, session: events.NewSession("c")}
	s.views = map[string]*wsView{"w": {ws: workspace.Workspace{ID: "w"}, tasks: map[string]*taskView{"c": tk}, current: "c"}}
	s.curWS, s.page = "w", pageWS+"w"
	s.notifyTerminalTurn(tk, false)
	if _, ok := s.cacheBarLabel(); ok {
		t.Fatal("shown though off")
	}
	s.settings.More.CacheTimer = 5
	now = now.Add(56 * time.Second)
	if got, _ := s.cacheBarLabel(); got != "缓存 4:04" {
		t.Fatal(got)
	}
	tk.session.Status = "running"
	if _, ok := s.cacheBarLabel(); ok {
		t.Fatal("counts while Claude works")
	}
	tk.session.Status = "idle"
	now = now.Add(5 * time.Minute)
	if got, _ := s.cacheBarLabel(); got != "缓存已过期" {
		t.Fatal(got)
	}
	other := &taskView{meta: tasks.Task{ID: "o", Terminal: &tasks.Terminal{Program: "codex"}}, session: events.NewSession("o")}
	s.turnEnded(other)
	if len(s.turnEnds) != 1 {
		t.Fatal("counts for another agent")
	}
}

func TestDeviceNews(t *testing.T) {
	s, tt := newShell(t)
	var mu sync.Mutex
	var got []string
	now := time.Now()
	s.mu.Lock()
	s.clock = func() time.Time { return now }
	s.Active = func() bool { return false }
	s.DesktopNotify = func(r DesktopNotification) error {
		mu.Lock()
		got = append(got, r.Title+"|"+r.Body)
		mu.Unlock()
		return nil
	}
	s.watch.disk = func() (uint64, uint64) { return 3 << 30, 500 << 30 }
	s.watch.chat = func() int64 { return 3 << 30 }
	s.extraWeb = map[string]*browserTab{}
	s.mu.Unlock()
	look := func(want int) []string {
		t.Helper()
		s.mu.Lock()
		s.checkDevice()
		s.mu.Unlock()
		s.saves.pending.Wait()
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			tt.Frame()
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if want > 0 && n >= want {
				break
			}
			if want == 0 && time.Until(end) < 900*time.Millisecond {
				break
			}
		}
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}
	if out := look(0); len(out) != 0 {
		t.Fatal("news nobody asked for:", out)
	}
	s.mu.Lock()
	s.updateNotificationSettings(func(n *app.NotificationSettings) {
		n.DiskLow, n.ChatLarge, n.DeviceStatus = app.BoolPtr(true), app.BoolPtr(true), app.BoolPtr(true)
	})
	s.mu.Unlock()
	if out := look(2); len(out) != 2 || !strings.Contains(strings.Join(out, " "), "磁盘快满了") || !strings.Contains(strings.Join(out, " "), "聊天记录") {
		t.Fatal(out)
	}
	if out := look(0); len(out) != 0 {
		t.Fatal("said twice in a day:", out)
	}
	s.mu.Lock()
	now = now.Add(25 * time.Hour)
	s.watch.disk = func() (uint64, uint64) { return 100 << 30, 500 << 30 }
	s.mu.Unlock()
	if out := look(1); len(out) != 1 {
		t.Fatal(out)
	}
	if st, _ := s.App.Settings(); !st.Notifications.Resolve().DiskLow || st.Notifications.Resolve().HiddenTabs {
		t.Fatal("not in the file:", st.Notifications)
	}

	// Devices: silent while starting, then each change once.
	peer := func(on bool) []mesh.PeerStatus {
		return []mesh.PeerStatus{{Peer: mesh.TrustedPeer{DeviceID: "d", DeviceName: "书房"}, Connected: on},
			{Peer: mesh.TrustedPeer{DeviceID: "host", DeviceName: "宿主"}, Connected: true, Transport: mesh.TransportLocal}}
	}
	settle := func(on bool, want int) []string {
		t.Helper()
		s.mu.Lock()
		s.remote.peers = peer(on)
		s.settlePeers()
		s.mu.Unlock()
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= want {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}
	s.mu.Lock()
	s.watch.started = now
	s.mu.Unlock()
	if out := settle(true, 0); len(out) != 0 {
		t.Fatal("noise at the start:", out)
	}
	s.mu.Lock()
	now = now.Add(2 * time.Minute)
	s.mu.Unlock()
	if out := settle(true, 0); len(out) != 0 {
		t.Fatal(out)
	}
	if out := settle(false, 1); len(out) != 1 || !strings.Contains(out[0], "书房") || !strings.Contains(out[0], "已离线") {
		t.Fatal(out)
	}
	if out := settle(true, 1); len(out) != 1 || !strings.Contains(out[0], "已上线") {
		t.Fatal(out)
	}
}

func TestHiddenTabsCount(t *testing.T) {
	s := &Shell{}
	now := time.Now()
	s.clock = func() time.Time { return now }
	tab := &browserTab{view: new(mygo.WebView)}
	s.extraWeb = map[string]*browserTab{"w|1": tab, "w|2": {}}
	if n := s.hiddenTabs(); n != 0 {
		t.Fatal("a page just opened counts:", n)
	}
	now = now.Add(2 * time.Hour)
	if n := s.hiddenTabs(); n != 1 {
		t.Fatal(n)
	}
	tab.shown = now
	if n := s.hiddenTabs(); n != 0 {
		t.Fatal(n)
	}
}

// What the window saves next keeps the orchestration choices.
func TestOrchestrationChoicesStay(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	s.cliLimits = app.Orchestration{Workers: 3, Depth: 2, KeepWorkers: true, Approve: true}
	s.saveOrchestration()
	s.saveSettings(s.settings)
	s.mu.Unlock()
	s.saves.pending.Wait()
	if got := s.App.Orchestration(); got != s.cliLimits {
		t.Fatal(got)
	}
}

// A setting that gives more power away, or stops what is running, says so in
// a question before it changes anything; the way back does not ask.
func TestSettingsAskBeforeConsequences(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 2000)
	asked := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.ask != nil }
	serving := func() bool { _, on := s.App.WebClientInfo(); return on }

	s.mu.Lock()
	s.askWebCode(mesh.RoleFull, false)
	s.mu.Unlock()
	tt.Frame()
	if !asked() || serving() || !tt.HasText("可以执行命令、发送消息和审批") {
		t.Fatal("a code with full control did not ask", tt.Texts())
	}
	s.mu.Lock()
	s.ask = nil
	s.askWebCode(mesh.RoleReadOnly, true)
	s.mu.Unlock()
	tt.Frame()
	if !asked() || serving() || !tt.HasText("现在已登录的网页会立即断开") {
		t.Fatal("dropping the page signed in did not ask", tt.Texts())
	}

	s.mu.Lock()
	s.ask = nil
	s.page, s.prefs.tab = PageSettings, tabOther
	s.cliRead, s.cliLimits = true, app.Orchestration{Workers: 4, Depth: 2}
	s.setSectionOpen("other:cli", true)
	s.mu.Unlock()
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	approves := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cliLimits.Approve }
	const row = "主控可以替执行者审批开关"
	click(row)
	if !asked() || approves() {
		t.Fatal("letting the coordinator approve did not ask")
	}
	click("取消")
	if asked() || approves() {
		t.Fatal("giving up the question changed the setting")
	}
	click(row)
	click("允许")
	if !approves() {
		t.Fatal("the answer did not turn it on")
	}
	click(row)
	if asked() || approves() {
		t.Fatal("turning it off asked")
	}

	stopped := false
	s.mu.Lock()
	s.browserQueues = map[string]*browserQueue{"w1": {slot: make(chan struct{}, 1), stop: func() { stopped = true }}}
	s.mu.Unlock()
	agentOff := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.browserOpts().AgentOff }
	allow := func(on bool) {
		s.mu.Lock()
		s.askAgentBrowser(on)
		s.mu.Unlock()
		tt.Frame()
	}
	allow(false)
	if !asked() || agentOff() || stopped {
		t.Fatal("stopping the operation at work did not ask")
	}
	click("停止并关闭")
	if !agentOff() || !stopped {
		t.Fatal("the answer did not stop it")
	}
	allow(true)
	if asked() || agentOff() {
		t.Fatal("letting agents in again asked")
	}
	s.mu.Lock()
	s.browserQueues["w1"].stop = nil
	s.mu.Unlock()
	allow(false)
	if asked() || !agentOff() {
		t.Fatal("asked with nothing at work")
	}
	s.saves.pending.Wait()
}

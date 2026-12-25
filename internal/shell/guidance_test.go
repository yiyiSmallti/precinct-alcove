package shell

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

// guidanceShell has looked for coding agents already: no test asks this
// computer, or a registry, for them.
func guidanceShell(t *testing.T, width, height int) (*Shell, *ui.Tester) {
	t.Helper()
	s, _ := newShell(t)
	var found []agents.Status
	for _, a := range agents.Catalog {
		if slices.Contains([]string{"claude", "codex", "gemini", "agy"}, a.ID) {
			found = append(found, agents.Status{Agent: a, HasManager: true})
		}
	}
	found[0].Path, found[0].Version = "/somewhere/claude", "9.8.7"
	s.mu.Lock()
	s.agents.report = &agents.Report{Agents: found, At: time.Now()}
	s.mu.Unlock()
	return s, ui.NewTester(s.View, width, height)
}

// hold changes the shell as the UI thread would, and draws it.
func hold(tt *ui.Tester, s *Shell, change func()) {
	s.mu.Lock()
	change()
	s.mu.Unlock()
	tt.Frame()
}

func press(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v\n%q", err, tt.Texts())
	}
	tt.Frame()
}

func saved(s *Shell) app.Settings { st, _ := s.App.Settings(); return st }

// browser and clipboard stand-ins.
func catchIssue(t *testing.T, s *Shell) (opened, copied *string) {
	opened, copied = new(string), new(string)
	kept := openURL
	openURL = func(raw string) { *opened = raw }
	t.Cleanup(func() { openURL = kept })
	s.CopyText = func(text string) { *copied = text }
	return
}

func TestOnboardingWizard(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 900)
	s.Notify = func(_, _, _, _ string) {}
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open })
	if obStepCount != 3 || len(onboardingStepTitles) != 3 {
		t.Fatalf("steps: %d %v", obStepCount, onboardingStepTitles)
	}
	for _, want := range []string{"欢迎使用 Alcove", "连接模型服务", "模型服务", "外观主题", "桌面通知"} {
		if !tt.HasText(want) {
			t.Fatalf("no %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("新任务默认交给谁") || tt.HasText("添加第一个项目") {
		t.Fatalf("old step still shown: %q", tt.Texts())
	}
	shot(t, tt, "onboarding-model")
	// An endpoint of this computer; saving asks nothing of it.
	hold(tt, s, func() {
		s.onboarding.providerIdx = len(onboardingProviders) - 1
		s.onboarding.baseURL, s.onboarding.keyInput = "http://127.0.0.1:1/v1", "sk-onboard-test"
	})
	_ = tt.Click("保存") // no model named: not usable
	tt.Frame()
	if list, _ := s.App.Creds.List(); len(list) != 0 {
		t.Fatalf("saved without a model: %+v", list)
	}
	hold(tt, s, func() { s.onboarding.modelInput = "local-model" })
	press(t, tt, "保存")
	until(t, tt, s, func() bool { return len(s.creds) == 1 && saved(s).DefaultCredential == s.creds[0].ID })
	if s.onboarding.keyInput != "" {
		t.Fatal("the key stays in the field")
	}
	press(t, tt, "下一步")
	if !tt.HasText("选择外观主题") {
		t.Fatalf("theme step: %q", tt.Texts())
	}
	press(t, tt, "深色")
	until(t, tt, s, func() bool { return saved(s).Appearance.Mode == "dark" })
	press(t, tt, "下一步")
	if !tt.HasText("桌面通知") {
		t.Fatalf("notifications step: %q", tt.Texts())
	}
	press(t, tt, "显示桌面通知")
	until(t, tt, s, func() bool { return !saved(s).NotificationsOn() })
	if s.NotificationsEnabled() {
		t.Fatal("notifications still go out")
	}
	shot(t, tt, "onboarding-notifications")
	press(t, tt, "开始使用")
	until(t, tt, s, func() bool { return !s.onboarding.open && saved(s).Onboarding.Completed })

	// Not again at the next start.
	s.CheckStartupFlows()
	tt.Frame()
	if s.onboarding.open {
		t.Fatal("the wizard opened again")
	}
}

func TestOnboardingResumesAndSkips(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 900)
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open })
	if s.onboarding.step != obStepModel {
		t.Fatalf("started at step %d", s.onboarding.step)
	}
	// Quit at the first step; the next start goes on from there.
	hold(tt, s, func() { s.onboarding = onboardingUI{} })
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open && s.onboarding.step == obStepModel })
	press(t, tt, "下一步")
	until(t, tt, s, func() bool { return saved(s).Onboarding.Step == app.StepCustomizeAppearance })
	if got := saved(s).Onboarding.LastStep; got != 0 {
		t.Fatalf("new progress wrote old LastStep %d", got)
	}
	hold(tt, s, func() { s.onboarding = onboardingUI{} })
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open && s.onboarding.step == obStepTheme })
	// Every way to another step is kept, not only 下一步.
	press(t, tt, "上一步")
	until(t, tt, s, func() bool { return saved(s).Onboarding.Step == app.StepConnectModel })
	hold(tt, s, func() { s.onboarding = onboardingUI{} })
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open && s.onboarding.step == obStepModel })
	press(t, tt, "跳过此步")
	until(t, tt, s, func() bool { return saved(s).Onboarding.Step == app.StepCustomizeAppearance })
	hold(tt, s, func() { s.onboarding = onboardingUI{} })
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open && s.onboarding.step == obStepTheme })
	press(t, tt, "下一步")
	until(t, tt, s, func() bool { return saved(s).Onboarding.Step == app.StepConfigureNotif })
	hold(tt, s, func() { s.onboarding = onboardingUI{} })
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open && s.onboarding.step == obStepNotifications })
	// Esc asks before it skips the lot.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !s.onboarding.open || !tt.HasText("确定要跳过新手引导吗？") {
		t.Fatalf("esc: %q", tt.Texts())
	}
	press(t, tt, "继续引导")
	press(t, tt, "跳过引导")
	press(t, tt, "确认跳过")
	until(t, tt, s, func() bool { return !s.onboarding.open && saved(s).Onboarding.Skipped })
	if st := saved(s); st.DefaultRuntime != "" || st.Onboarding.Completed {
		t.Fatalf("skipping chose something: %+v", st.Onboarding)
	}
	s.CheckStartupFlows()
	tt.Frame()
	if s.onboarding.open {
		t.Fatal("opened after it was skipped")
	}
}

func TestOnboardingOldLastStep(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 900)
	for _, tc := range []struct {
		old  int
		want int
	}{
		{0, obStepModel},
		{1, obStepModel},
		{2, obStepTheme},
		{3, obStepNotifications},
		{4, obStepNotifications},
	} {
		hold(tt, s, func() {
			s.onboarding = onboardingUI{}
			s.settings.Onboarding = app.OnboardingSettings{Started: true, LastStep: tc.old}
			s.openOnboarding()
		})
		if !s.onboarding.open || s.onboarding.step != tc.want {
			t.Fatalf("old step %d: open %v step %d, want %d", tc.old, s.onboarding.open, s.onboarding.step, tc.want)
		}
	}
	// New progress names its step directly and wins over any old number.
	hold(tt, s, func() {
		s.onboarding = onboardingUI{}
		s.settings.Onboarding = app.OnboardingSettings{Started: true, LastStep: 4, Step: app.StepCustomizeAppearance}
		s.openOnboarding()
	})
	if s.onboarding.step != obStepTheme {
		t.Fatalf("new step: %d", s.onboarding.step)
	}
	// Completed and skipped never reopen.
	for _, o := range []app.OnboardingSettings{{Started: true, LastStep: 3, Completed: true}, {Started: true, LastStep: 2, Skipped: true}} {
		s.settings.Onboarding = o
		if app.ShouldShowOnboarding(s.settings, 0, 0, 0) {
			t.Fatalf("finished wizard opens: %+v", o)
		}
	}
}

func TestSetupGuide(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 860)
	hold(tt, s, func() { s.startupChecked, s.page = true, PageTasks })
	if !tt.HasText("0/6") {
		t.Fatalf("no progress: %q", tt.Texts())
	}
	press(t, tt, "设置清单")
	if !s.guide.open {
		t.Fatal("the list did not open")
	}
	shot(t, tt, "setup-guide")
	press(t, tt, "个性化外观与主题")
	press(t, tt, "保持现在这样")
	until(t, tt, s, func() bool { return slices.Contains(saved(s).Onboarding.Reviewed, app.StepCustomizeAppearance) })
	if p := s.setupGuideProgress(); p.DoneCount != 1 {
		t.Fatalf("progress %+v", p)
	}
	press(t, tt, "连接模型服务")
	press(t, tt, "配置模型服务")
	if s.guide.open || s.page != PageSettings || s.prefs.tab != tabModel {
		t.Fatalf("went to %q %d", s.page, s.prefs.tab)
	}
	hold(tt, s, func() { s.openSetupGuide() })
	press(t, tt, "从侧栏隐藏")
	until(t, tt, s, func() bool { return saved(s).Onboarding.GuideDismissed })
	hold(tt, s, func() { s.page = PageTasks })
	if tt.HasText("1/6") {
		t.Fatal("still in the sidebar")
	}
}

func TestContextualTipBanner(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 860)
	hold(tt, s, func() { s.tips.active, s.page = true, PageTasks })
	if !tt.HasText("全局任务看板") {
		t.Fatalf("no tip: %q", tt.Texts())
	}
	press(t, tt, "下一条")
	if !tt.HasText(keyHint("K", false)) || slices.ContainsFunc(tt.Texts(), func(x string) bool { return strings.Contains(x, "{K}") }) {
		t.Fatalf("shortcut: %q", tt.Texts())
	}
	press(t, tt, "知道了")
	until(t, tt, s, func() bool { return saved(s).Tips.IsDismissed("tip-tasks-board") })
	if tt.HasText("快捷命令面板") || saved(s).Tips.Disabled {
		t.Fatal("one tip dismissed is that one gone, the others not")
	}
	hold(tt, s, func() { s.page = PagePlugins })
	press(t, tt, "不再提示")
	until(t, tt, s, func() bool { return saved(s).Tips.Disabled })
	if tt.HasText("按需扩展能力") {
		t.Fatal("tips are off and one shows")
	}
	hold(tt, s, func() { s.resetTips(); s.page = PageTasks })
	if !tt.HasText("全局任务看板") {
		t.Fatal("reset does not bring it back")
	}
}

func writeLog(t *testing.T, s *Shell, name, text string) {
	t.Helper()
	p := filepath.Join(s.App.Layout.Root, "logs", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCrashReportAtStart(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 900)
	if _, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "hunter2-crash-secret", ""); err != nil {
		t.Fatal(err)
	}
	writeLog(t, s, "crash.log", "panic: boom with hunter2-crash-secret\n\ngoroutine 1 [running]:\n")
	writeLog(t, s, "alcove.log", "a line of the log\n")
	opened, copied := catchIssue(t, s)
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.crash.open })
	if s.onboarding.open || !tt.HasText("Alcove 上次意外退出了") || !tt.HasText("panic: boom") {
		t.Fatalf("dialog: %q", tt.Texts())
	}
	shot(t, tt, "crash-report")
	if *opened != "" || *copied != "" {
		t.Fatal("something left before a click")
	}
	press(t, tt, "复制报告")
	if !strings.Contains(*copied, "panic: boom") || strings.Contains(*copied, "hunter2") || strings.Contains(*copied, "a line of the log") {
		t.Fatalf("copied %q", *copied)
	}
	// What is shown is what goes: the log only once it is asked for.
	press(t, tt, "带上崩溃前后的运行日志")
	if !tt.HasText("a line of the log") {
		t.Fatalf("not in the preview: %q", tt.Texts())
	}
	press(t, tt, "在浏览器里打开")
	u, err := url.Parse(*opened)
	if err != nil || u.Host != "github.com" || !strings.Contains(u.Query().Get("body"), "a line of the log") || strings.Contains(*opened, "hunter2") {
		t.Fatalf("link %q %v", *opened, err)
	}
	press(t, tt, "关闭崩溃报告")
	if s.crash.open {
		t.Fatal("still open")
	}
	s.CheckStartupFlows()
	tt.Frame()
	if s.crash.open {
		t.Fatal("asked about the same crash twice")
	}
	hold(tt, s, func() { s.openLatestCrash() })
	until(t, tt, s, func() bool { return s.crash.open })
}

func TestFeedbackDialog(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 1000)
	if _, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "hunter2-log-secret", ""); err != nil {
		t.Fatal(err)
	}
	writeLog(t, s, "alcove.log", "line with hunter2-log-secret end\n")
	s.Version = "1.2.3"
	opened, copied := catchIssue(t, s)
	hold(tt, s, func() { s.page = PageTasks })
	openMore(t, tt, "反馈")
	press(t, tt, "提建议")
	press(t, tt, "在浏览器里打开")
	if *opened != "" || !tt.HasText("先写一点内容。") {
		t.Fatalf("opened an empty one: %q", *opened)
	}
	hold(tt, s, func() { s.feedback.description = "想要导出按钮" })
	if !tt.HasText("1.2.3") || tt.HasText("line with") {
		t.Fatalf("preview: %q", tt.Texts())
	}
	press(t, tt, "带上最近的运行日志")
	until(t, tt, s, func() bool { return s.feedback.log != "" })
	if !tt.HasText("line with") || tt.HasText("hunter2") {
		t.Fatalf("log in the preview: %q", tt.Texts())
	}
	shot(t, tt, "feedback")
	press(t, tt, "带上 Alcove 版本和系统")
	press(t, tt, "复制内容")
	if strings.Contains(*copied, "1.2.3") || !strings.Contains(*copied, "line with") {
		t.Fatalf("copied %q", *copied)
	}
	press(t, tt, "在浏览器里打开")
	u, err := url.Parse(*opened)
	if err != nil || u.Query().Get("labels") != "enhancement" || !strings.Contains(u.Query().Get("body"), "想要导出按钮") {
		t.Fatalf("link %q %v", *opened, err)
	}
	// A draft closed by mistake is there again, the log is not.
	hold(tt, s, func() { s.feedback.open = false; s.openFeedback() })
	if s.feedback.description == "" || s.feedback.addLog {
		t.Fatalf("draft %+v", s.feedback)
	}
}

func TestUpdateChannelDelayAndModes(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 2600)
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	s.clock = func() time.Time { return now }
	f := &fakeUpdater{}
	s.Version, s.Updater = "0.1.0", f
	hold(tt, s, func() { s.page, s.prefs.tab = PageSettings, tabOther })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartUpdates(ctx)
	until(t, tt, s, func() bool { return !s.updates.checked.IsZero() && !s.updates.checking })

	press(t, tt, "预发布")
	until(t, tt, s, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.prereleases && saved(s).UpdateChannel == update.ChannelPrerelease
	})
	hold(tt, s, func() { s.setUpdateDelayDays(7) })
	until(t, tt, s, func() bool { return saved(s).UpdateDelayDays == 7 && !s.updates.checking })
	f.mu.Lock()
	f.release = &update.Release{Version: "0.2.0-rc.1", Date: now.Add(-24 * time.Hour)}
	f.mu.Unlock()
	press(t, tt, "检查更新")
	until(t, tt, s, func() bool { return s.updates.delayed != nil })
	if s.updates.installed != "" || s.updates.installing || s.updates.release != nil {
		t.Fatal("downloaded within the delay")
	}
	press(t, tt, "立即下载")
	until(t, tt, s, func() bool { return s.updates.installed == "0.2.0-rc.1" })

	// 仅提示: a later one shows in the sidebar and is not downloaded.
	press(t, tt, "仅提示")
	hold(tt, s, func() { s.setUpdateDelayDays(0) })
	f.mu.Lock()
	f.release, f.installed = &update.Release{Version: "0.3.0", Date: now}, false
	f.mu.Unlock()
	until(t, tt, s, func() bool { return !s.updates.checking })
	press(t, tt, "检查更新")
	until(t, tt, s, func() bool { return s.updates.release != nil && s.updates.release.Version == "0.3.0" })
	f.mu.Lock()
	if f.installed {
		t.Error("downloaded in the 仅提示 mode")
	}
	f.mu.Unlock()

	press(t, tt, "未开启")
	until(t, tt, s, func() bool { return saved(s).UpdateMode == update.ModeOff })
	if tt.HasText("更新延迟") {
		t.Fatal("a delay with nothing to delay")
	}
}

// Changing one setting of this device leaves the others in the file alone,
// those the window does not know of too.
func TestDeviceSettingsChangeOnlyTheirOwn(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 2600)
	s.Version, s.Updater = "0.1.0", &fakeUpdater{}
	hold(tt, s, func() { s.page, s.prefs.tab = PageSettings, tabOther })
	press(t, tt, "有任务在跑时不睡眠")
	until(t, tt, s, func() bool { return saved(s).KeepAwake })
	// Behind the window's back, as another device or a bot's page does.
	st := saved(s)
	st.DefaultPermission = "readonly"
	if err := s.App.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	press(t, tt, "仅提示")
	until(t, tt, s, func() bool { return saved(s).UpdateMode == update.ModeNotify })
	hold(tt, s, func() { s.dismissTip("tip-tasks-board") })
	until(t, tt, s, func() bool { return saved(s).Tips.IsDismissed("tip-tasks-board") })
	until(t, tt, s, func() bool { return s.settings.DefaultPermission == "readonly" })
	// A page that saves all the window holds.
	hold(tt, s, func() { ap := s.settings.Appearance; ap.Mode = "dark"; s.setAppearance(ap) })
	until(t, tt, s, func() bool { return saved(s).Appearance.Mode == "dark" })
	if st := saved(s); !st.KeepAwake || st.DefaultPermission != "readonly" || st.UpdateMode != update.ModeNotify {
		t.Fatalf("put back: keep awake %v, permission %q, mode %q", st.KeepAwake, st.DefaultPermission, st.UpdateMode)
	}
	if tt.HasText("镜像上只有最新一版") {
		t.Fatal("a mirror's limit without a mirror")
	}
	hold(tt, s, func() { s.settings.UpdateSource = "https://mirror.example.com" })
	if !tt.HasText("镜像上只有最新一版") {
		t.Fatalf("nothing about the mirror: %q", tt.Texts())
	}
}

func TestUninstallCleanup(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 2600)
	home := t.TempDir()
	script := filepath.Join(home, "Alcove", "terminal", "hook.cjs")
	talk := filepath.Join(home, "Alcove", "index", "c.json")
	logFile := filepath.Join(home, "Alcove", "logs", "alcove.log")
	for _, p := range []string{script, talk, logFile} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	there := func(p string) bool { _, err := os.Stat(p); return err == nil }
	hold(tt, s, func() {
		s.cleanup.env = func() app.UninstallEnv {
			return app.UninstallEnv{GOOS: "darwin", HomeDir: home, DataDir: filepath.Join(home, "Alcove"), Started: time.Now(), Now: time.Now,
				Run: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }}
		}
		s.page, s.prefs.tab = PageSettings, tabOther
		s.setSectionOpen("other:uninstall", true)
	})
	until(t, tt, s, func() bool { return s.cleanup.loaded })
	if len(s.cleanup.plan.Items) != 2 || !tt.HasText("终端会话的钩子脚本") {
		t.Fatalf("plan %+v", s.cleanup.plan.Items)
	}
	shot(t, tt, "uninstall")
	press(t, tt, "移除") // the first: the script
	if !there(script) || !tt.HasText("确认移除") {
		t.Fatal("gone without a second click")
	}
	press(t, tt, "取消")
	press(t, tt, "移除")
	press(t, tt, "确认移除")
	until(t, tt, s, func() bool { return s.cleanup.busyID == "" && !there(script) })
	if b, _ := os.ReadFile(logFile); string(b) != "x" {
		t.Fatal("removed more than the one")
	}
	press(t, tt, "全部移除（1 项）")
	if b, _ := os.ReadFile(logFile); string(b) != "x" {
		t.Fatal("all without a second click")
	}
	press(t, tt, "确认全部移除")
	until(t, tt, s, func() bool { b, _ := os.ReadFile(logFile); return s.cleanup.busyID == "" && len(b) == 0 })
	if !there(talk) {
		t.Fatal("a conversation was deleted")
	}
}

func TestNotificationControl(t *testing.T) {
	s, tt := guidanceShell(t, 1100, 2600)
	var mu sync.Mutex
	sent := 0
	plugin := ""
	s.Notify = func(p, _, _, _ string) { mu.Lock(); sent++; plugin = p; mu.Unlock() }
	hold(tt, s, func() {
		s.page, s.prefs.tab = PageSettings, tabOther
		s.setSectionOpen("other:guidance", true)
	})
	if !s.NotificationsEnabled() {
		t.Fatal("off by default")
	}
	press(t, tt, "发一条试试")
	until(t, tt, s, func() bool { mu.Lock(); defer mu.Unlock(); return sent == 1 })
	// A click on it leads back to where it is set.
	hold(tt, s, func() { s.page = PageTasks; s.setSectionOpen("other:guidance", false) })
	s.OpenInbox(plugin)
	until(t, tt, s, func() bool { return s.page == PageSettings && tt.HasText("发一条试试") })
	hold(tt, s, func() { s.setNotificationsEnabled(false) })
	until(t, tt, s, func() bool { return !saved(s).NotificationsOn() })
	if s.NotificationsEnabled() || tt.HasText("发一条试试") {
		t.Fatal("still on")
	}
	// Another start reads it back.
	s.notifOff.Store(false)
	s.reload()
	until(t, tt, s, func() bool { return !s.NotificationsEnabled() })
}

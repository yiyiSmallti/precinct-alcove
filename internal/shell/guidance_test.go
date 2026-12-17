package shell

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/update"
)

func TestOnboardingWizardFlowAndSkip(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 860)

	// Startup flow auto-opens onboarding on a fresh install.
	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.onboarding.open })
	if !tt.HasText("欢迎使用 Alcove") || !tt.HasText("选择默认执行者") {
		t.Fatalf("onboarding executor step not shown: %v", tt.Texts())
	}

	// Step 1 -> Step 2 (Model): add DeepSeek key inline.
	if err := tt.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("连接模型服务") {
		t.Fatalf("model step not shown: %v", tt.Texts())
	}
	s.mu.Lock()
	s.onboarding.labelInput = "测试 DeepSeek"
	s.onboarding.keyInput = "sk-onboard-test-123456"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存凭据"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.creds) == 1 && s.settings.DefaultCredential != "" })

	// Step 2 -> Step 3 (Theme): pick dark mode.
	if err := tt.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("深色"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.Appearance.Mode == "dark" })

	// Step 3 -> Step 4 (Notifications): toggle notifications off.
	if err := tt.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("启用桌面通知"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !st.NotificationsOn() })
	if s.NotificationsEnabled() {
		t.Fatal("NotificationsEnabled should be false after toggling off")
	}

	// Step 4 -> Step 5 (Project): add a real folder via manual path.
	if err := tt.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	projDir := t.TempDir()
	s.mu.Lock()
	s.onboarding.manualDir = projDir
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("添加路径"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return len(s.projects()) == 1 })

	// Finish wizard.
	if err := tt.Click("开始使用"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !s.onboarding.open && st.Onboarding.Completed })

	// Skip confirmation flow when reopened.
	s.mu.Lock()
	s.openOnboarding()
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("跳过引导"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确定要跳过新手引导吗？") {
		t.Fatalf("skip confirmation not shown: %v", tt.Texts())
	}
	if err := tt.Click("确认跳过"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return !s.onboarding.open && st.Onboarding.Skipped })
}

func TestSetupGuideProgressAndNavigation(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 860)

	s.mu.Lock()
	s.startupChecked = true
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	// Sidebar entry appears and opens the modal.
	if err := tt.Click("设置清单"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !s.guide.open || !tt.HasText("选择默认执行者") {
		t.Fatalf("setup guide modal did not open: %v", tt.Texts())
	}

	// Select model step and click its action -> navigates to tabModel.
	if err := tt.Click("连接模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("配置模型服务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.guide.open || s.page != PageSettings || s.prefs.tab != tabModel {
		t.Fatalf("expected navigation to model settings, got open=%v page=%q tab=%d", s.guide.open, s.page, s.prefs.tab)
	}

	// Hide checklist from sidebar persists GuideDismissed.
	s.mu.Lock()
	s.openSetupGuide()
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("从侧栏隐藏"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.Onboarding.GuideDismissed })
}

func TestContextualTipsDisplayDismissAndDisable(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.tips.active = true
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("全局任务看板") {
		t.Fatalf("tasks contextual tip not shown: %v", tt.Texts())
	}
	if err := tt.Click("下一条"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("快捷命令面板") {
		t.Fatalf("second step of tip not shown: %v", tt.Texts())
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.Tips.IsDismissed("tip-tasks-board") })
	if tt.HasText("全局任务看板") || tt.HasText("快捷命令面板") {
		t.Fatal("dismissed tip still visible")
	}

	// Disable all tips globally from another screen.
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("可控的更新策略") {
		t.Fatalf("settings tip not shown: %v", tt.Texts())
	}
	if err := tt.Click("关闭提示"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.Tips.Disabled })
	if tt.HasText("可控的更新策略") {
		t.Fatal("disabled tip still visible")
	}
}

func TestCrashReportStartupDialogCopyAndIssue(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 860)

	if _, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "sk-crash-secret-987654", ""); err != nil {
		t.Fatal(err)
	}
	logsDir := s.App.Layout.Logs()
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	crashText := "panic: boom in shell\nkey=sk-crash-secret-987654\n"
	if err := os.WriteFile(filepath.Join(logsDir, "crash.log"), []byte(crashText), 0o600); err != nil {
		t.Fatal(err)
	}

	var copied string
	s.CopyText = func(txt string) { copied = txt }
	var opened string
	oldOpen := openURL
	openURL = func(raw string) { opened = raw }
	t.Cleanup(func() { openURL = oldOpen })

	s.CheckStartupFlows()
	until(t, tt, s, func() bool { return s.crash.open })
	if !tt.HasText("上次运行意外退出") || !tt.HasText("panic: boom in shell") {
		t.Fatalf("crash dialog missing content: %v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "sk-crash-secret-987654") {
			t.Fatalf("secret leaked onto crash dialog UI: %q", txt)
		}
	}

	if err := tt.Click("复制报告"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(copied, "panic: boom in shell") || strings.Contains(copied, "sk-crash-secret-987654") {
		t.Fatalf("copied crash report invalid: %q", copied)
	}

	if err := tt.Click("在浏览器打开 GitHub Issue"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.crash.open {
		t.Fatal("crash dialog should close after opening issue")
	}
	u, err := url.Parse(opened)
	if err != nil || u.Host != "github.com" || !strings.Contains(u.Query().Get("title"), "panic: boom in shell") {
		t.Fatalf("unexpected crash issue url: %q (err=%v)", opened, err)
	}

	// Next startup must not re-open the same acknowledged crash.
	until(t, tt, s, func() bool {
		rep, _ := s.App.DetectPendingCrash()
		return rep == nil
	})
}

func TestInAppFeedbackDialogPrefillIssue(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 860)

	var opened string
	oldOpen := openURL
	openURL = func(raw string) { opened = raw }
	t.Cleanup(func() { openURL = oldOpen })

	// Open via rail button.
	if err := tt.Click("发送反馈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !s.feedback.open || !tt.HasText("发送反馈") {
		t.Fatalf("feedback dialog not opened: %v", tt.Texts())
	}
	if err := tt.Click("功能建议"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.feedback.title = "增加导出日志按钮"
	s.feedback.description = "希望在设置页可以一键导出脱敏日志。"
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("打开 GitHub Issue"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.feedback.open {
		t.Fatal("feedback dialog should close after opening issue")
	}
	u, err := url.Parse(opened)
	if err != nil || u.Host != "github.com" {
		t.Fatalf("unexpected feedback url: %q", opened)
	}
	if u.Query().Get("labels") != "enhancement" || !strings.Contains(u.Query().Get("body"), "一键导出脱敏日志") {
		t.Fatalf("feedback issue query mismatch: %s", u.RawQuery)
	}
}

func TestUpdatesChannelModeAndDelay(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 2400)
	baseNow := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	s.clock = func() time.Time { return baseNow }

	f := &fakeUpdater{}
	s.Version, s.Updater = "0.1.0", f
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.StartUpdates(ctx)
	until(t, tt, s, func() bool { return !s.updates.checked.IsZero() })

	// Switch to prerelease channel.
	if err := tt.Click("预发布"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		st, _ := s.App.Settings()
		f.mu.Lock()
		pre := f.prereleases
		f.mu.Unlock()
		return st.UpdateChannel == update.ChannelPrerelease && pre
	})

	// Set a 7-day update delay and publish a release dated 1 day ago: it should be delayed, not installed.
	s.mu.Lock()
	s.setUpdateDelayDays(7)
	s.mu.Unlock()
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.UpdateDelayDays == 7 })

	f.mu.Lock()
	f.release = &update.Release{Version: "0.2.0-rc.1", Date: baseNow.Add(-24 * time.Hour)}
	f.mu.Unlock()
	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.delayed != nil && s.updates.delayed.Version == "0.2.0-rc.1" })
	if s.updates.installed != "" || !tt.HasText("立即下载") {
		t.Fatalf("delayed release should wait and offer 立即下载; installed=%q texts=%v", s.updates.installed, tt.Texts())
	}

	// Clicking 立即下载 bypasses delay and installs.
	if err := tt.Click("立即下载"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.updates.installed == "0.2.0-rc.1" })

	// Turning update mode to 关闭 hides delay row and saves mode="off".
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { st, _ := s.App.Settings(); return st.UpdateMode == update.ModeOff })
	if tt.HasText("更新延迟") {
		t.Fatal("update delay row should be hidden when update mode is off")
	}
}

func TestUninstallCleanupPageTwoStepConfirm(t *testing.T) {
	s, _ := newShell(t)
	tt := ui.NewTester(s.View, 1100, 1800)

	// Seed a hook script and log file inside this test shell's isolated data dir.
	hookPath := filepath.Join(s.App.Layout.Root, "terminal", "hook.cjs")
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hookPath, []byte("// alcove hook"), 0o600); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabOther
	s.setSectionOpen("other:uninstall", true)
	s.cleanup.loaded = true
	s.cleanup.plan = app.BuildUninstallPlanWithEnv(t.Context(), app.UninstallEnv{
		GOOS:    "darwin",
		DataDir: s.App.Layout.Root,
	})
	s.mu.Unlock()
	tt.Frame()

	if !tt.HasText("Alcove 终端钩子脚本") {
		t.Fatalf("hook script item not listed: %v", tt.Texts())
	}

	// First click arms confirmation without deleting file.
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, err := os.Stat(hookPath); err != nil {
		t.Fatalf("file was deleted before second confirmation click: %v", err)
	}
	if !tt.HasText("确认移除") {
		t.Fatalf("confirmation button not shown: %v", tt.Texts())
	}

	// Second click removes file.
	if err := tt.Click("确认移除"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		_, err := os.Stat(hookPath)
		return os.IsNotExist(err)
	})
	if !tt.HasText("已移除") {
		t.Fatalf("removed state not shown: %v", tt.Texts())
	}
}

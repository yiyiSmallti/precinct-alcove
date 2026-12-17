package app

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
)

type testSecrets struct {
	m map[string][]byte
}

func (s *testSecrets) Set(k string, v []byte) error {
	if s.m == nil {
		s.m = map[string][]byte{}
	}
	s.m[k] = append([]byte(nil), v...)
	return nil
}

func (s *testSecrets) Get(k string) ([]byte, error) {
	v, ok := s.m[k]
	if !ok {
		return nil, credentials.ErrNotFound
	}
	return v, nil
}

func (s *testSecrets) Delete(k string) error {
	delete(s.m, k)
	return nil
}

func newTestApp(t *testing.T) *App {
	t.Helper()
	data := t.TempDir()
	idx := filepath.Join(t.TempDir(), "index.js")
	if err := os.WriteFile(idx, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{
		DataDir:       data,
		AlcoveVersion: "0.1.99",
		IndexBin:      idx,
		Secrets:       &testSecrets{m: map[string][]byte{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestOnboardingAndSetupGuideLogic(t *testing.T) {
	var empty Settings
	if !ShouldShowOnboarding(empty, 0, 0) {
		t.Fatal("fresh install should show onboarding")
	}
	if ShouldShowOnboarding(empty, 1, 0) || ShouldShowOnboarding(empty, 0, 1) {
		t.Fatal("existing install with project or credential should not auto-show onboarding")
	}
	if ShouldShowOnboarding(Settings{Onboarding: OnboardingSettings{Skipped: true}}, 0, 0) {
		t.Fatal("skipped onboarding should not auto-show")
	}
	if ShouldShowOnboarding(Settings{Onboarding: OnboardingSettings{Completed: true}}, 0, 0) {
		t.Fatal("completed onboarding should not auto-show")
	}

	p0 := EvaluateSetupGuide(SetupGuideInput{})
	if p0.DoneCount != 0 || p0.AllDone || p0.NextStepID != StepChooseExecutor {
		t.Fatalf("empty progress: %+v", p0)
	}

	pFull := EvaluateSetupGuide(SetupGuideInput{
		Settings: Settings{
			DefaultRuntime:       "index",
			NotificationsEnabled: BoolPtr(true),
			Appearance:           Appearance{Mode: "dark"},
		},
		CredentialCount: 1,
		ProjectCount:    2,
		TaskCount:       2,
	})
	if !pFull.AllDone || pFull.Percent != 100 || pFull.DoneCount != pFull.TotalCount {
		t.Fatalf("full progress expected 100%%: %+v", pFull)
	}
}

func TestContextualTipsMatchAndDismiss(t *testing.T) {
	var tips TipsSettings
	tip := MatchContextualTip("tasks", tips)
	if tip == nil || tip.ID != "tip-tasks-board" {
		t.Fatalf("expected tasks tip, got %+v", tip)
	}
	tips = tips.WithDismissed(tip.ID)
	if MatchContextualTip("tasks", tips) != nil {
		t.Fatal("dismissed tip should not match again")
	}
	tips.Disabled = true
	if MatchContextualTip("workspace-home", tips) != nil {
		t.Fatal("disabled tips should never match")
	}
}

func TestCrashReportDetectRedactAndAcknowledge(t *testing.T) {
	a := newTestApp(t)
	if _, err := a.Creds.Add("DeepSeek", "deepseek-official", "", "sk-super-secret-token-9999", ""); err != nil {
		t.Fatal(err)
	}
	// No crash file yet.
	rep, err := a.DetectPendingCrash()
	if err != nil || rep != nil {
		t.Fatalf("expected no crash, got %+v err=%v", rep, err)
	}

	home, _ := os.UserHomeDir()
	logsDir := a.Layout.Logs()
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	crashContent := "panic: nil pointer dereference\n\ngoroutine 1 [running]:\n" +
		"key=sk-super-secret-token-9999\n" +
		"Authorization: Bearer abcdef1234567890\n" +
		"path=" + filepath.Join(home, "secret-proj", "main.go") + "\n"
	if err := os.WriteFile(filepath.Join(logsDir, "crash.log"), []byte(crashContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "alcove.log"), []byte("2026/01/01 started with token=ghp_123456789012345678901234\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err = a.DetectPendingCrash()
	if err != nil || rep == nil {
		t.Fatalf("expected pending crash, got %+v err=%v", rep, err)
	}
	if rep.Summary != "panic: nil pointer dereference" {
		t.Fatalf("unexpected summary: %q", rep.Summary)
	}
	for _, leaked := range []string{"sk-super-secret-token-9999", "abcdef1234567890", "ghp_123456789012345678901234"} {
		if strings.Contains(rep.RedactedCrash, leaked) || strings.Contains(rep.RedactedAppLog, leaked) {
			t.Fatalf("secret %q leaked into crash report", leaked)
		}
	}
	if home != "" && len(home) > 1 && strings.Contains(rep.RedactedCrash, home) {
		t.Fatalf("home directory %q leaked into crash report", home)
	}
	if rep.Redactions < 3 {
		t.Fatalf("expected >=3 redactions, got %d", rep.Redactions)
	}

	// Build GitHub issue URL and check prefilled parameters.
	issueURL, truncated := BuildCrashIssueURL("", *rep, "点击设置按钮后崩溃", true)
	if truncated {
		t.Fatal("small crash report should not be truncated")
	}
	u, err := url.Parse(issueURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "github.com" || !strings.HasSuffix(u.Path, "/issues/new") {
		t.Fatalf("unexpected url: %s", issueURL)
	}
	if !strings.Contains(u.Query().Get("title"), "panic: nil pointer dereference") {
		t.Fatalf("title missing summary: %q", u.Query().Get("title"))
	}
	if !strings.Contains(u.Query().Get("body"), "点击设置按钮后崩溃") {
		t.Fatalf("body missing user notes")
	}

	// Acknowledge -> should no longer appear as pending, but LatestCrashReport still finds it.
	if err := a.AcknowledgeCrashReport(*rep); err != nil {
		t.Fatal(err)
	}
	again, err := a.DetectPendingCrash()
	if err != nil || again != nil {
		t.Fatalf("acknowledged crash reappeared: %+v err=%v", again, err)
	}
	latest, err := a.LatestCrashReport()
	if err != nil || latest == nil || latest.ID != rep.ID {
		t.Fatalf("LatestCrashReport failed: %+v err=%v", latest, err)
	}
}

func TestFeedbackIssuePrefillAndTruncation(t *testing.T) {
	a := newTestApp(t)
	env := a.CollectFeedbackEnv("0.1.99")
	draft := FeedbackDraft{
		Category:     FeedbackFeature,
		Title:        "支持自定义快捷键",
		Description:  strings.Repeat("这是一条详细反馈内容。", 600),
		IncludeEnv:   true,
		IncludeLogs:  false,
		Env:          env,
	}
	rawURL, truncated := BuildFeedbackIssueURL("", draft)
	if !truncated {
		t.Fatal("oversized feedback should be truncated for URL safety")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("labels") != "enhancement" {
		t.Fatalf("expected enhancement label, got %q", u.Query().Get("labels"))
	}
	if !strings.HasPrefix(u.Query().Get("title"), "[功能建议] ") {
		t.Fatalf("unexpected title: %q", u.Query().Get("title"))
	}
}

func TestUninstallCleanupPreservesUnknownFieldsAndBacksUp(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	binDir := filepath.Join(home, ".local", "bin")

	// 1. Hook script & Claude settings.json with both Alcove hook, user hook, and unknown fields.
	hookScript := filepath.Join(dataDir, "terminal", "hook.cjs")
	if err := os.MkdirAll(filepath.Dir(hookScript), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(hookScript, []byte("// alcove hook"), 0o600)

	claudeCfg := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0o700)
	claudeJSON := `{
  "theme": "dark",
  "customUserSetting": {"nested": true, "count": 42},
  "hooks": {
    "PreToolUse": [
      {"matcher": "*", "hooks": [
        {"type": "command", "command": "node ` + filepath.ToSlash(hookScript) + `"},
        {"type": "command", "command": "echo keep-user-hook"}
      ]}
    ],
    "Stop": [
      {"type": "command", "command": "node /tmp/alcove-hook.cjs"}
    ]
  }
}`
	_ = os.WriteFile(claudeCfg, []byte(claudeJSON), 0o600)

	// 2. CLI shims: one Alcove-owned, one unrelated binary that must NOT be listed.
	_ = os.MkdirAll(binDir, 0o700)
	alcoveBin := filepath.Join(binDir, "alcove")
	_ = os.WriteFile(alcoveBin, []byte("#!/bin/sh\nexec /Applications/Alcove.app/Contents/MacOS/Alcove \"$@\"\n"), 0o755)

	// 3. macOS LaunchAgent plist & host endpoint.
	plist := filepath.Join(home, "Library", "LaunchAgents", "com.precinct.alcove.host.plist")
	_ = os.MkdirAll(filepath.Dir(plist), 0o700)
	_ = os.WriteFile(plist, []byte("<plist/>"), 0o600)
	ep := filepath.Join(dataDir, "host", "endpoint.json")
	_ = os.MkdirAll(filepath.Dir(ep), 0o700)
	_ = os.WriteFile(ep, []byte(`{"port":1234}`), 0o600)

	// 4. Cache files & protected user files (credentials.json).
	_ = os.MkdirAll(filepath.Join(dataDir, "logs"), 0o700)
	_ = os.WriteFile(filepath.Join(dataDir, "logs", "alcove.log"), []byte("log data"), 0o600)
	_ = os.MkdirAll(filepath.Join(cacheDir, "Alcove"), 0o700)
	_ = os.WriteFile(filepath.Join(cacheDir, "Alcove", "tmp.bin"), []byte("123456"), 0o600)
	credFile := filepath.Join(dataDir, "credentials.json")
	_ = os.WriteFile(credFile, []byte(`[]`), 0o600)

	var cmds []string
	env := UninstallEnv{
		GOOS:     "darwin",
		HomeDir:  home,
		DataDir:  dataDir,
		CacheDir: cacheDir,
		BinDirs:  []string{binDir},
		UID:      501,
		Now:      func() time.Time { return time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC) },
		RunCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
			cmds = append(cmds, name+" "+strings.Join(args, " "))
			return nil, nil
		},
	}

	plan := BuildUninstallPlanWithEnv(context.Background(), env)
	if len(plan.Items) < 6 {
		t.Fatalf("expected >=6 cleanup items, got %d: %+v", len(plan.Items), plan.Items)
	}

	// Remove every item one by one.
	for _, it := range plan.Items {
		res := RemoveUninstallItemWithEnv(context.Background(), env, it)
		if res.State != UninstallRemoved {
			t.Fatalf("failed removing %s: state=%s detail=%s", it.ID, res.State, res.Detail)
		}
		if it.ID == "hook:claude" && res.BackupPath == "" {
			t.Fatal("modifying ~/.claude/settings.json must create a backup")
		}
	}

	// Verify Claude config kept unknown fields and user hook, stripped Alcove hooks, and wrote backup.
	b, err := os.ReadFile(claudeCfg)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["theme"] != "dark" {
		t.Fatalf("theme lost: %+v", parsed)
	}
	if _, ok := parsed["customUserSetting"]; !ok {
		t.Fatalf("customUserSetting lost: %+v", parsed)
	}
	if strings.Contains(string(b), "hook.cjs") || strings.Contains(string(b), "alcove-hook") {
		t.Fatalf("alcove hook still present in %s", string(b))
	}
	if !strings.Contains(string(b), "keep-user-hook") {
		t.Fatalf("non-alcove hook was deleted: %s", string(b))
	}
	baks, _ := filepath.Glob(claudeCfg + ".alcove.bak.*")
	if len(baks) != 1 {
		t.Fatalf("expected 1 backup file, got %v", baks)
	}

	// Verify launchctl bootout ran and plist/CLI/endpoint/caches are gone while credentials.json stayed.
	if len(cmds) == 0 || !strings.Contains(cmds[0], "launchctl bootout gui/501") {
		t.Fatalf("expected launchctl bootout, got %v", cmds)
	}
	for _, gone := range []string{hookScript, alcoveBin, plist, ep, filepath.Join(dataDir, "logs", "alcove.log")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s should have been removed", gone)
		}
	}
	if _, err := os.Stat(credFile); err != nil {
		t.Fatalf("credentials.json must never be deleted by cache cleanup: %v", err)
	}
}

func TestUninstallCleanupWindows(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "Users", "yi")
	appData := filepath.Join(home, "AppData", "Roaming")
	localApp := filepath.Join(home, "AppData", "Local")
	binDir := filepath.Join(localApp, "Alcove", "bin")
	startup := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")

	_ = os.MkdirAll(binDir, 0o700)
	_ = os.MkdirAll(startup, 0o700)
	cliShim := filepath.Join(binDir, "alcove.cmd")
	_ = os.WriteFile(cliShim, []byte("@echo off\r\n\"%LOCALAPPDATA%\\Alcove\\Alcove.exe\" %*\r\n"), 0o600)
	lnk := filepath.Join(startup, "Alcove.lnk")
	_ = os.WriteFile(lnk, []byte("shortcut"), 0o600)

	var ran []string
	env := UninstallEnv{
		GOOS:     "windows",
		HomeDir:  home,
		DataDir:  filepath.Join(localApp, "Alcove"),
		AppData:  appData,
		LocalApp: localApp,
		RunCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return []byte("OK"), nil
		},
	}

	plan := BuildUninstallPlanWithEnv(context.Background(), env)
	if !strings.Contains(plan.RemoveHint, "已安装的应用") {
		t.Fatalf("expected windows removal hint, got %q", plan.RemoveHint)
	}
	foundCLI, foundStartup, foundTask := false, false, false
	for _, it := range plan.Items {
		switch it.kind {
		case "cli-file":
			foundCLI = true
		case "service-file":
			foundStartup = true
		case "service-task":
			foundTask = true
		}
		res := RemoveUninstallItemWithEnv(context.Background(), env, it)
		if res.State != UninstallRemoved {
			t.Fatalf("failed removing %s: %s", it.ID, res.Detail)
		}
	}
	if !foundCLI || !foundStartup || !foundTask {
		t.Fatalf("missing windows items: cli=%v startup=%v task=%v", foundCLI, foundStartup, foundTask)
	}
	foundDelete := false
	for _, c := range ran {
		if strings.Contains(c, "schtasks /Delete /TN AlcoveHost /F") {
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Fatalf("expected schtasks /Delete, got %v", ran)
	}
}

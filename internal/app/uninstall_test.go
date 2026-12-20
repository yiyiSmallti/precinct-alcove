package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type cleanupEnv struct {
	UninstallEnv
	t     *testing.T
	calls []string
	reply func(line string) ([]byte, error)
}

func newCleanupEnv(t *testing.T, goos string) *cleanupEnv {
	t.Helper()
	home := t.TempDir()
	e := &cleanupEnv{t: t}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	e.UninstallEnv = UninstallEnv{
		GOOS: goos, HomeDir: home, DataDir: filepath.Join(home, "data", "Alcove"), CacheDir: filepath.Join(home, "Caches"),
		AppData: filepath.Join(home, "AppData"), ClaudeDir: filepath.Join(home, ".claude"), CodexDir: filepath.Join(home, ".codex"),
		Exe: "/opt/tools/alcove-app/alcove", BinDirs: []string{filepath.Join(home, "bin")}, UID: 501,
		Started: time.Now(), Now: func() time.Time { return now },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			line := name + " " + strings.Join(args, " ")
			e.calls = append(e.calls, line)
			if e.reply != nil {
				return e.reply(line)
			}
			return nil, nil
		},
	}
	return e
}

func (e *cleanupEnv) write(mode os.FileMode, text string, elem ...string) string {
	e.t.Helper()
	p := filepath.Join(append([]string{e.HomeDir}, elem...)...)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *cleanupEnv) removeAll() []UninstallItem {
	e.t.Helper()
	items := e.Plan(context.Background()).Items
	for i, it := range items {
		items[i] = e.Remove(context.Background(), it)
		if items[i].State != UninstallRemoved {
			e.t.Errorf("%s: %s", it.ID, items[i].Detail)
		}
	}
	return items
}

func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gone(p string) bool { _, err := os.Lstat(p); return errors.Is(err, os.ErrNotExist) }

func TestUninstallKeepsWhatIsTheUsers(t *testing.T) {
	e := newCleanupEnv(t, "darwin")
	keep := []string{
		e.write(0o600, "{}", "data", "Alcove", "index", "c1.json"),
		e.write(0o600, "{}", "data", "Alcove", "tasks.json"),
		e.write(0o600, "{}", "data", "Alcove", "credentials.json"),
		e.write(0o600, "x", "data", "Alcove", "logs", "decisions.jsonl"),
		e.write(0o600, "x", "data", "Alcove", "logs", "bot-hands.jsonl"),
		e.write(0o600, "x", "data", "Alcove", "run", "notes.md"),
		e.write(0o600, "x", "Caches", "com.other.app", "c"),
		e.write(0o755, "#!/bin/sh\necho my own alcove tool\n", "bin", "alcove"),
		e.write(0o600, "<plist><string>/bin/backup alcove</string></plist>", "Library", "LaunchAgents", "me.backup.plist"),
		e.write(0o600, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"notify alcove hook.cjs"}]}]}}`, ".codex", "hooks.json"),
	}
	before := map[string]string{}
	for _, p := range keep {
		before[p] = readText(t, p)
	}
	logs := []string{
		e.write(0o600, "log", "data", "Alcove", "logs", "alcove.log"),
		e.write(0o600, "boom", "data", "Alcove", "logs", "crash.log"),
	}
	soul := e.write(0o600, "persona", "data", "Alcove", "run", "soul-old.md")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(soul, old, old); err != nil {
		t.Fatal(err)
	}
	live := e.write(0o600, "persona", "data", "Alcove", "run", "soul-live.md")
	later := e.Started.Add(time.Minute)
	if err := os.Chtimes(live, later, later); err != nil {
		t.Fatal(err)
	}
	web := e.write(0o600, "img", "Caches", "com.precinct.alcove", "WebKit", "a")

	var ids []string
	for _, it := range e.removeAll() {
		ids = append(ids, it.ID)
	}
	if got := strings.Join(ids, " "); got != "cache:logs cache:run cache:web" {
		t.Fatalf("removed %s", got)
	}
	for p, want := range before {
		if got := readText(t, p); got != want {
			t.Errorf("%s changed: %q", p, got)
		}
	}
	for _, p := range logs {
		if readText(t, p) != "" {
			t.Errorf("%s not emptied", p)
		}
	}
	if !gone(soul) || gone(live) || !gone(web) {
		t.Errorf("soul %v live %v web %v", gone(soul), gone(live), gone(web))
	}
	if len(e.calls) != 0 {
		t.Errorf("ran %v", e.calls)
	}
	if again := e.Plan(context.Background()).Items; len(again) != 0 {
		t.Errorf("still found %+v", again)
	}
}

func TestUninstallHooks(t *testing.T) {
	e := newCleanupEnv(t, "darwin")
	script := e.write(0o600, "//", "data", "Alcove", "terminal", "hook.cjs")
	config := `{
  "zeta": 12345678901234567890,
  "env": {"A": "x && y < z"},
  "hooks": {
    "Stop": [
      {"matcher": "*", "hooks": [
        {"type": "command", "command": "node '` + script + `' Stop"},
        {"type": "command", "command": "say done && echo <ok>"}
      ]}
    ],
    "Notification": [{"hooks": [{"type": "command", "command": "node \"/Users/a b/Library/Application Support/Alcove/terminal/hook.cjs\""}]}]
  },
  "alpha": true
}`
	// Kept in a dotfiles folder, as many do.
	real := e.write(0o640, config, "dotfiles", "claude.json")
	link := filepath.Join(e.ClaudeDir, "settings.json")
	if err := os.MkdirAll(e.ClaudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks here:", err)
	}

	items := e.Plan(context.Background()).Items
	if len(items) != 2 || items[1].ID != "hook:script" {
		t.Fatalf("items %+v", items)
	}
	// Not the script while a configuration calls it, nor while a terminal
	// session does.
	if it := e.Remove(context.Background(), items[1]); it.State != UninstallError || gone(script) {
		t.Fatalf("script went first: %+v", it)
	}
	cfg := e.Remove(context.Background(), items[0])
	if cfg.State != UninstallRemoved || !strings.Contains(cfg.Detail, "alcove-backup") {
		t.Fatalf("config: %+v", cfg)
	}
	out := readText(t, real)
	for _, want := range []string{"12345678901234567890", "x && y < z", "say done && echo <ok>", `"alpha": true`} {
		if !strings.Contains(out, want) {
			t.Errorf("%q lost:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hook.cjs") || strings.Contains(out, "Notification") || strings.Index(out, "zeta") > strings.Index(out, "alpha") {
		t.Errorf("config:\n%s", out)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced", err)
	}
	if fi, _ := os.Stat(real); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	backups, _ := filepath.Glob(real + ".alcove-backup-*")
	if len(backups) != 1 || readText(t, backups[0]) != config {
		t.Errorf("backups %v", backups)
	}
	e.Terminals = func() int { return 2 }
	if it := e.Remove(context.Background(), items[1]); it.State != UninstallError || gone(script) {
		t.Fatalf("under a running session: %+v", it)
	}
	e.Terminals = nil
	if it := e.Remove(context.Background(), items[1]); it.State != UninstallRemoved || !gone(script) {
		t.Fatalf("script: %+v", it)
	}
}

func TestUninstallLeavesUnreadableConfig(t *testing.T) {
	e := newCleanupEnv(t, "linux")
	p := e.write(0o600, `{"hooks": /Alcove/terminal/hook.cjs`, ".claude", "settings.json")
	if items := e.Plan(context.Background()).Items; len(items) != 0 {
		t.Fatalf("items %+v", items)
	}
	if _, err := e.stripHooks(p); err == nil || !strings.Contains(err.Error(), "没有改动") {
		t.Fatal(err)
	}
}

func TestUninstallServicesMac(t *testing.T) {
	e := newCleanupEnv(t, "darwin")
	cli := e.write(0o755, "#!/bin/sh\nexec /Applications/Alcove.app/Contents/MacOS/alcove \"$@\"\n", "bin", "alcove")
	plist := `<plist><dict><key>Label</key><string>me.alcove.host</string><string>/Applications/Alcove.app/Contents/MacOS/alcove</string></dict></plist>`
	p := e.write(0o600, plist, "Library", "LaunchAgents", "alcove-host.plist")
	fail := true
	e.reply = func(line string) ([]byte, error) {
		if fail && strings.Contains(line, "bootout") {
			return []byte("denied"), errors.New("exit 1")
		}
		return nil, nil
	}
	items := e.Plan(context.Background()).Items
	if len(items) != 2 {
		t.Fatalf("items %+v", items)
	}
	if it := e.Remove(context.Background(), items[1]); it.State != UninstallError || !strings.Contains(it.Detail, "denied") || gone(p) {
		t.Fatalf("still running, yet %+v", it)
	}
	fail = false
	e.removeAll()
	if !gone(p) || !gone(cli) || !strings.Contains(strings.Join(e.calls, "\n"), "launchctl bootout gui/501/me.alcove.host") {
		t.Fatalf("calls %v", e.calls)
	}
	backups, _ := filepath.Glob(filepath.Join(e.DataDir, "uninstall-backups", "*"))
	if len(backups) != 2 {
		t.Fatalf("backups %v", backups)
	}
}

func TestUninstallServicesLinux(t *testing.T) {
	e := newCleanupEnv(t, "linux")
	p := e.write(0o600, "[Service]\nExecStart=/opt/tools/alcove-app/alcove --host\n", ".config", "systemd", "user", "alcove.service")
	e.removeAll()
	if !gone(p) || len(e.calls) != 1 || e.calls[0] != "systemctl --user disable --now alcove.service" {
		t.Fatalf("calls %v", e.calls)
	}
}

func TestUninstallServicesWindows(t *testing.T) {
	e := newCleanupEnv(t, "windows")
	e.Exe = `C:\Program Files\Alcove\alcove.exe`
	utf16 := func(s string) string { return strings.Join(strings.Split(s, ""), "\x00") + "\x00" }
	startup := []string{"AppData", "Microsoft", "Windows", "Start Menu", "Programs", "Startup"}
	link := e.write(0o600, "L\x00"+utf16(e.Exe), append(startup, "Alcove.lnk")...)
	other := e.write(0o600, utf16(`C:\Other\other.exe`), append(startup, "Other.lnk")...)
	cmd := e.write(0o600, "@\""+e.Exe+"\" %*\r\n", "bin", "alcove.cmd")
	e.reply = func(line string) ([]byte, error) {
		switch {
		case strings.Contains(line, "/Query /TN Alcove "):
			return []byte(utf16("<Command>" + e.Exe + "</Command>")), nil
		case strings.Contains(line, "/Query"):
			return nil, errors.New("not found")
		}
		return nil, nil
	}
	if items := e.removeAll(); len(items) != 3 {
		t.Fatalf("items %+v", items)
	}
	if strings.Contains(strings.Join(e.calls, "\n"), "/End") {
		t.Errorf("ended what the task runs, this window maybe: %v", e.calls)
	}
	if !gone(link) || gone(other) || !gone(cmd) || e.calls[len(e.calls)-1] != "schtasks /Delete /TN Alcove /F" {
		t.Fatalf("calls %v", e.calls)
	}
}

// A login item that runs this very window goes without ending it.
func TestUninstallServiceThatRunsThisWindow(t *testing.T) {
	const plist = `<plist><dict><key>Label</key><string>me.alcove</string><string>/Applications/Alcove.app/Contents/MacOS/alcove</string></dict></plist>`
	for _, how := range []string{"pid", "label"} {
		e := newCleanupEnv(t, "darwin")
		p := e.write(0o600, plist, "Library", "LaunchAgents", "alcove.plist")
		e.PIDs, e.Service = []int{4242, 1}, "application.other"
		if how == "label" {
			e.PIDs, e.Service = nil, "me.alcove"
		}
		e.reply = func(line string) ([]byte, error) { return []byte("me.alcove = {\n\tpid = 4242\n}\n"), nil }
		items := e.removeAll()
		if !gone(p) || len(items) != 1 || !strings.Contains(items[0].Detail, "没有停掉") || strings.Contains(strings.Join(e.calls, "\n"), "bootout") {
			t.Errorf("%s: %+v, calls %v", how, items, e.calls)
		}
	}

	// Another process's: the file goes before the job does.
	e := newCleanupEnv(t, "darwin")
	p := e.write(0o600, plist, "Library", "LaunchAgents", "alcove.plist")
	e.PIDs = []int{424}
	stopped := false
	e.reply = func(line string) ([]byte, error) {
		if strings.Contains(line, "bootout") {
			stopped = true
			if !gone(p) {
				t.Error("ended while it would start again")
			}
		}
		return []byte("\tpid = 4242\n"), nil
	}
	if e.removeAll(); !stopped {
		t.Error("not stopped")
	}

	e = newCleanupEnv(t, "linux")
	p = e.write(0o600, "ExecStart=/opt/tools/alcove-app/alcove\n", ".config", "systemd", "user", "alcove.service")
	e.Service = "0::/user.slice/user-501.slice/user@501.service/app.slice/alcove.service\n"
	items := e.removeAll()
	if !gone(p) || len(e.calls) != 1 || e.calls[0] != "systemctl --user disable alcove.service" || !strings.Contains(items[0].Detail, "没有停掉") {
		t.Errorf("%+v, calls %v", items, e.calls)
	}
}

func TestUninstallWebCache(t *testing.T) {
	big := strings.Repeat("x", 2<<20)
	e := newCleanupEnv(t, "windows")
	profile := []string{"Caches", "Alcove", "WebView2", "EBWebView", "abc"}
	cached := e.write(0o600, big, append(profile, "Cache", "Cache_Data", "f_1")...)
	login := e.write(0o600, big, append(profile, "Network", "Cookies")...)
	if items := e.Plan(t.Context()).Items; len(items) != 0 {
		t.Fatalf("offered with nothing to clear it: %+v", items)
	}
	fail := true
	e.ClearWeb = func() error {
		if fail {
			return errors.New("no runtime")
		}
		return os.Truncate(cached, 100)
	}
	items := e.Plan(t.Context()).Items
	if len(items) != 1 || items[0].ID != "cache:web" || items[0].SizeBytes != 2<<20 {
		t.Fatalf("items %+v", items)
	}
	if it := e.Remove(t.Context(), items[0]); it.State != UninstallError || it.Detail != "no runtime" {
		t.Fatalf("%+v", it)
	}
	fail = false
	if e.removeAll(); gone(login) || len(e.Plan(t.Context()).Items) != 0 {
		t.Fatal("still listed, or the sign-in went")
	}

	e = newCleanupEnv(t, "linux")
	cached = e.write(0o600, "x", "Caches", "Alcove", "Sessions", "abc", "WebKitCache", "f")
	other := e.write(0o600, "x", "Caches", "Alcove", "other")
	if items := e.removeAll(); len(items) != 1 || !gone(cached) || gone(other) {
		t.Fatalf("items %+v", items)
	}
}

func TestUninstallStopsResidentHost(t *testing.T) {
	a := guidanceApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan struct{})
	a.StopResident = func() { cancel(); close(served) }
	if err := a.ServeWindows(ctx); err != nil {
		t.Skip("no local endpoint here:", err)
	}
	e := newCleanupEnv(t, runtime.GOOS)
	e.DataDir = a.Layout.Root
	e.HostAlive = func(ctx context.Context) bool { return hostAnswers(ctx, e.DataDir) }
	e.HostStop = func(ctx context.Context) error { return StopHost(ctx, e.DataDir) }
	var host UninstallItem
	for _, it := range e.Plan(context.Background()).Items {
		if it.ID == "svc:host" {
			host = it
		}
	}
	if host.ID == "" {
		t.Fatal("the resident host is not listed")
	}
	if it := e.Remove(context.Background(), host); it.State != UninstallRemoved {
		t.Fatalf("stop: %+v", it)
	}
	<-served
	if hostAnswers(context.Background(), e.DataDir) {
		t.Fatal("it still answers")
	}
}

// A host with no way to end itself says so instead of pretending.
func TestStopHostRefused(t *testing.T) {
	a := guidanceApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.ServeWindows(ctx); err != nil {
		t.Skip("no local endpoint here:", err)
	}
	if err := StopHost(ctx, a.Layout.Root); !errors.Is(err, errHostStays) {
		t.Fatal(err)
	}
}

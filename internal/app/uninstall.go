package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// The cleanup before Alcove is uninstalled. It lists by name what Alcove, or
// someone setting it up, can have left on the computer and what can be made
// again, and removes one thing at a time. What is the user's is not on any
// list: conversations (<data>/index is where Index keeps them), tasks,
// workspaces, credentials, bots, and the records of what was approved
// (logs/decisions.jsonl, logs/bot-hands.jsonl).

// UninstallCategory groups cleanup items on the page.
type UninstallCategory string

const (
	UninstallHooks   UninstallCategory = "hooks"
	UninstallCLI     UninstallCategory = "cli"
	UninstallService UninstallCategory = "service"
	UninstallCache   UninstallCategory = "cache"
)

// UninstallState is how far an item's removal is.
type UninstallState string

const (
	UninstallPresent UninstallState = "present"
	UninstallRemoved UninstallState = "removed"
	UninstallError   UninstallState = "error"
)

// UninstallItem is one thing the cleanup found.
type UninstallItem struct {
	ID          string
	Category    UninstallCategory
	Title       string
	Description string
	DisplayPath string
	SizeBytes   int64
	State       UninstallState
	Detail      string // what went wrong, or where the backup is

	path   string
	remove func(ctx context.Context, e *UninstallEnv) (detail string, err error)
}

// UninstallPlan is what the cleanup found, in the order it is removed.
type UninstallPlan struct {
	Items      []UninstallItem
	RemoveHint string // how the app itself goes
}

// UninstallEnv is the computer being cleaned: the real one
// (App.UninstallEnv), or a test's.
type UninstallEnv struct {
	GOOS      string
	HomeDir   string
	DataDir   string // <数据目录>, the resident host's when there is one
	CacheDir  string // os.UserCacheDir
	AppData   string // %APPDATA%
	ClaudeDir string
	CodexDir  string
	Exe       string // the running Alcove
	BinDirs   []string
	UID       int
	PIDs      []int     // this process and the one that started it
	Service   string    // what the system's service manager runs this process as
	Started   time.Time // when this process started
	Now       func() time.Time
	// Run runs a system command (launchctl, schtasks, systemctl).
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// HostStop asks the resident host to end and waits for it; HostAlive
	// asks whether one answers.
	HostAlive func(ctx context.Context) bool
	HostStop  func(ctx context.Context) error
	// Terminals counts the terminal sessions running here.
	Terminals func() int
	// ClearWeb has the running web view empty its cache: on Windows its
	// files are locked.
	ClearWeb func() error
}

// processStart tells what an earlier run left from what this one uses.
var processStart = time.Now()

// UninstallEnv is this computer.
func (a *App) UninstallEnv() UninstallEnv {
	home, _ := os.UserHomeDir()
	cache, _ := os.UserCacheDir()
	exe, _ := os.Executable()
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	data := a.sharedRoot()
	e := UninstallEnv{
		GOOS: runtime.GOOS, HomeDir: home, DataDir: data, CacheDir: cache, AppData: os.Getenv("APPDATA"),
		ClaudeDir: termsess.ClaudeHome(), CodexDir: termsess.CodexHome(),
		Exe: exe, UID: os.Getuid(), PIDs: []int{os.Getpid(), os.Getppid()}, Service: ownService(), Started: processStart, Now: time.Now,
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			hideConsole(cmd)
			return cmd.CombinedOutput()
		},
		HostAlive: func(ctx context.Context) bool { return hostAnswers(ctx, data) },
		HostStop:  func(ctx context.Context) error { return StopHost(ctx, data) },
	}
	if home != "" {
		e.BinDirs = []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin")}
	}
	if runtime.GOOS != "windows" {
		e.BinDirs = append(e.BinDirs, "/usr/local/bin", "/opt/homebrew/bin")
	}
	return e
}

// ownService names the service this process runs in: launchd passes the
// job's label on, systemd puts the unit in the control group.
func ownService() string {
	if runtime.GOOS == "linux" {
		b, _ := os.ReadFile("/proc/self/cgroup")
		return string(b)
	}
	return os.Getenv("XPC_SERVICE_NAME")
}

// Plan looks for what can be cleaned; it changes nothing.
func (e *UninstallEnv) Plan(ctx context.Context) UninstallPlan {
	p := UninstallPlan{RemoveHint: removeHint(e.GOOS)}
	p.Items = append(p.Items, e.hookItems()...)
	p.Items = append(p.Items, e.cliItems()...)
	p.Items = append(p.Items, e.serviceItems(ctx)...)
	p.Items = append(p.Items, e.cacheItems(ctx)...)
	for i := range p.Items {
		it := &p.Items[i]
		it.State = UninstallPresent
		if it.DisplayPath == "" {
			it.DisplayPath = e.display(it.path)
		}
	}
	return p
}

// Remove removes one item and returns it as it is then.
func (e *UninstallEnv) Remove(ctx context.Context, it UninstallItem) UninstallItem {
	if it.State == UninstallRemoved || it.remove == nil {
		return it
	}
	detail, err := it.remove(ctx, e)
	if err != nil {
		it.State, it.Detail = UninstallError, err.Error()
		return it
	}
	it.State, it.Detail = UninstallRemoved, detail
	return it
}

func removeHint(goos string) string {
	switch goos {
	case "darwin":
		return "清理完后退出 Alcove，在「应用程序」里把它移到废纸篓。"
	case "windows":
		return "清理完后退出 Alcove，在系统「设置 › 应用 › 已安装的应用」里卸载它。"
	default:
		return "清理完后退出 Alcove，删掉它的程序文件夹。"
	}
}

// --- hooks

func (e *UninstallEnv) hookScript() string { return filepath.Join(e.DataDir, "terminal", "hook.cjs") }

// hookConfigs are the configuration files of coding agents that can call
// Alcove's hook script.
func (e *UninstallEnv) hookConfigs() []struct{ title, path string } {
	var out []struct{ title, path string }
	add := func(title, dir string, file ...string) {
		if dir != "" {
			out = append(out, struct{ title, path string }{title, filepath.Join(append([]string{dir}, file...)...)})
		}
	}
	add("Claude Code", e.ClaudeDir, "settings.json")
	add("Codex", e.CodexDir, "hooks.json")
	if e.HomeDir != "" {
		add("Gemini CLI", e.HomeDir, ".gemini", "settings.json")
	}
	return out
}

func (e *UninstallEnv) hookItems() []UninstallItem {
	var out []UninstallItem
	for _, c := range e.hookConfigs() {
		if !e.callsHook(c.path) {
			continue
		}
		path := c.path
		out = append(out, UninstallItem{ID: "hook:" + path, Category: UninstallHooks, Title: c.title + " 里的 Alcove 钩子",
			Description: "只去掉调用 Alcove 脚本的那几条，其它配置原样保留，改之前先备份。", path: path,
			remove: func(_ context.Context, e *UninstallEnv) (string, error) { return e.stripHooks(path) }})
	}
	// After the configurations that call it.
	if st, err := os.Lstat(e.hookScript()); err == nil && st.Mode().IsRegular() {
		out = append(out, UninstallItem{ID: "hook:script", Category: UninstallHooks, Title: "终端会话的钩子脚本", SizeBytes: st.Size(),
			Description: "终端会话靠它报告进度和等你确认。再开终端会话时会重新生成。", path: e.hookScript(), remove: removeHookScript})
	}
	return out
}

// hookPath is the hook script in a command line, however the folder before
// it is written and quoted.
var hookPath = regexp.MustCompile(`(?i)/alcove/terminal/hook\.cjs\b`)

// ownHook reports whether a hook's command runs Alcove's hook script. A
// command that merely mentions Alcove is the user's.
func (e *UninstallEnv) ownHook(command string) bool {
	norm := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, `\ `, " "), `\`, "/") }
	c := norm(command)
	return hookPath.MatchString(c) || e.DataDir != "" && strings.Contains(c, norm(e.hookScript()))
}

func (e *UninstallEnv) callsHook(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, n, err := stripHooks(b, e.ownHook)
	return err == nil && n > 0
}

func (e *UninstallEnv) stripHooks(path string) (string, error) {
	// A settings file kept in a dotfiles repository is a link: write the
	// file it leads to, not over the link.
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	old, err := os.ReadFile(real)
	if err != nil {
		return "", err
	}
	out, n, err := stripHooks(old, e.ownHook)
	if err != nil {
		return "", fmt.Errorf("读不懂这个配置文件，没有改动：%w", err)
	}
	if n == 0 {
		return "", nil
	}
	backup := unusedPath(real + ".alcove-backup-" + e.Now().Format("20060102-150405"))
	if err := fsutil.WriteFile(backup, old, st.Mode().Perm()); err != nil {
		return "", fmt.Errorf("备份失败，没有改动：%w", err)
	}
	if err := fsutil.WriteFile(real, out, st.Mode().Perm()); err != nil {
		return "", fmt.Errorf("写不进去，没有改动：%w", err)
	}
	return "原来的配置备份在 " + e.display(backup), nil
}

func removeHookScript(_ context.Context, e *UninstallEnv) (string, error) {
	if e.Terminals != nil {
		if n := e.Terminals(); n > 0 {
			return "", fmt.Errorf("有 %d 个终端会话正在用它，先结束它们", n)
		}
	}
	for _, c := range e.hookConfigs() {
		if e.callsHook(c.path) {
			return "", fmt.Errorf("%s 的配置还在调用它，先移除那一项", c.title)
		}
	}
	if err := removeIfThere(e.hookScript()); err != nil {
		return "", err
	}
	_ = os.Remove(filepath.Dir(e.hookScript())) // only when empty
	return "", nil
}

// --- command line

func (e *UninstallEnv) cliItems() []UninstallItem {
	names := []string{"alcove"}
	if e.GOOS == "windows" {
		names = []string{"alcove.cmd", "alcove.bat", "alcove.ps1"}
	}
	var out []UninstallItem
	for _, dir := range e.BinDirs {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if !e.ownCommand(p) {
				continue
			}
			out = append(out, UninstallItem{ID: "cli:" + p, Category: UninstallCLI, Title: "命令 " + name,
				Description: "在终端里打开 Alcove 的命令，不影响应用本身。", path: p,
				remove: func(_ context.Context, e *UninstallEnv) (string, error) {
					if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
						return "", nil
					}
					if !e.ownCommand(p) {
						return "", errors.New("这个文件已经不是打开 Alcove 的命令了，没有动它")
					}
					return e.setAside(p)
				}})
		}
	}
	return out
}

// ownCommand reports whether the command at p opens Alcove: a link into the
// app, or a short script that runs it. Anything else named alcove is not
// Alcove's to remove.
func (e *UninstallEnv) ownCommand(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(p), target)
		}
		return e.namesApp(target)
	}
	return fi.Mode().IsRegular() && fi.Size() <= 16<<10 && e.fileNamesApp(p)
}

// namesApp reports whether text names Alcove's program: the running one, or
// one in an Alcove.app.
func (e *UninstallEnv) namesApp(text string) bool {
	return strings.Contains(text, "/Alcove.app/Contents/") || e.Exe != "" && strings.Contains(text, e.Exe)
}

func (e *UninstallEnv) fileNamesApp(p string) bool {
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	// Shortcuts and task definitions of Windows are UTF-16 in places.
	return e.namesApp(string(b)) || e.namesApp(strings.ReplaceAll(string(b), "\x00", ""))
}

// --- services

// Alcove registers no service by itself; `alcove --host` is kept running by
// what its user set up. These are the usual places, and only entries that
// start Alcove count.
func (e *UninstallEnv) serviceItems(ctx context.Context) []UninstallItem {
	var out []UninstallItem
	file := func(dir, pattern, title, description string, remove func(ctx context.Context, e *UninstallEnv, p string) (string, error)) {
		found, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, p := range found {
			fi, err := os.Lstat(p)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() > 256<<10 || !e.fileNamesApp(p) {
				continue
			}
			out = append(out, UninstallItem{ID: "svc:" + p, Category: UninstallService, Title: title + " " + filepath.Base(p),
				Description: description, path: p,
				remove: func(ctx context.Context, e *UninstallEnv) (string, error) {
					if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
						return "", nil
					}
					return remove(ctx, e, p)
				}})
		}
	}
	const stops = "停掉它，登录后不再自动启动 Alcove。正在它里面跑的任务会中断。"
	switch e.GOOS {
	case "darwin":
		file(filepath.Join(e.HomeDir, "Library", "LaunchAgents"), "*.plist", "登录启动项", stops, removeLaunchAgent)
	case "windows":
		if e.AppData != "" {
			file(filepath.Join(e.AppData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup"), "*", "开机启动项", "登录后不再自动启动 Alcove。已经在跑的不受影响。",
				func(_ context.Context, e *UninstallEnv, p string) (string, error) { return e.setAside(p) })
		}
		for _, task := range []string{"Alcove", "AlcoveHost"} {
			xml, err := e.Run(ctx, "schtasks", "/Query", "/TN", task, "/XML")
			if err != nil || !e.namesApp(strings.ReplaceAll(string(xml), "\x00", "")) {
				continue
			}
			out = append(out, UninstallItem{ID: "svc:task:" + task, Category: UninstallService, Title: "计划任务 " + task,
				Description: "删掉它，不再自动启动 Alcove。已经在跑的不受影响，常驻的 Alcove 要在下面单独停。", DisplayPath: `任务计划程序\` + task,
				remove: func(ctx context.Context, e *UninstallEnv) (string, error) {
					// Not /End: what it runs can be this window, gone then
					// before the task is deleted and with no word about the
					// tasks in it.
					if b, err := e.Run(ctx, "schtasks", "/Delete", "/TN", task, "/F"); err != nil {
						return "", commandError("删不掉计划任务", b, err)
					}
					return "", nil
				}})
		}
	default:
		file(filepath.Join(e.HomeDir, ".config", "systemd", "user"), "*.service", "用户服务", stops, removeSystemdUnit)
	}
	endpoint := endpointFile(e.DataDir)
	if _, err := os.Stat(endpoint); err == nil {
		it := UninstallItem{ID: "svc:host", Category: UninstallService, Title: "常驻的 Alcove（alcove --host）", path: endpoint,
			Description: "停掉它。正在它里面跑的任务和终端会话会中断，对话都已保存。"}
		if e.HostAlive != nil && e.HostAlive(ctx) {
			it.remove = func(ctx context.Context, e *UninstallEnv) (string, error) { return "", e.HostStop(ctx) }
		} else {
			it.Title, it.Description = "常驻的 Alcove 留下的连接记录", "它已经不在运行，这个文件没有用了。"
			it.remove = func(ctx context.Context, e *UninstallEnv) (string, error) {
				if e.HostAlive != nil && e.HostAlive(ctx) {
					return "", errors.New("常驻的 Alcove 又启动了，重新扫描后再停掉它")
				}
				return "", removeIfThere(endpoint)
			}
		}
		out = append(out, it)
	}
	return out
}

var plistLabel = regexp.MustCompile(`<key>Label</key>\s*<string>([^<]+)</string>`)

var jobPID = regexp.MustCompile(`(?m)^\s*pid = (\d+)\s*$`)

// ownRunning is what is said of a service this very window runs in: ending
// it would end the window, and the tasks in it, without asking.
const ownRunning = "现在这个 Alcove 就是它启动的，所以没有停掉；注销或重启电脑后就不再自动启动。"

// removeLaunchAgent takes the file away before it ends the job: should the
// job be this window after all, it is at least not started again.
func removeLaunchAgent(ctx context.Context, e *UninstallEnv, p string) (string, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	mode := fi.Mode().Perm()
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	label := strings.TrimSuffix(filepath.Base(p), ".plist")
	if m := plistLabel.FindSubmatch(b); m != nil {
		label = string(m[1])
	}
	service := fmt.Sprintf("gui/%d/%s", e.UID, label)
	job, err := e.Run(ctx, "launchctl", "print", service)
	loaded := err == nil
	own := e.Service == label
	if m := jobPID.FindSubmatch(job); m != nil {
		own = own || slices.ContainsFunc(e.PIDs, func(pid int) bool { return strconv.Itoa(pid) == string(m[1]) })
	}
	backup, err := e.moveAside(p)
	if err != nil {
		return "", err
	}
	done := "备份在 " + e.display(backup)
	switch {
	case !loaded:
		return done, nil
	case own:
		return done + "。" + ownRunning, nil
	}
	if out, err := e.Run(ctx, "launchctl", "bootout", service); err != nil {
		err = commandError("停不掉登录启动项", out, err)
		back := fsutil.WriteFile(p, b, mode)
		if back != nil {
			return "", fmt.Errorf("%w；文件已经移到 %s，没能放回去：%w", err, e.display(backup), back)
		}
		_ = os.Remove(backup)
		return "", err
	}
	return done, nil
}

func removeSystemdUnit(ctx context.Context, e *UninstallEnv, p string) (string, error) {
	unit := filepath.Base(p)
	args := []string{"--user", "disable", "--now", unit}
	own := slices.ContainsFunc(strings.Split(strings.TrimSpace(e.Service), "/"), func(part string) bool { return part == unit })
	if own {
		args = []string{"--user", "disable", unit}
	}
	if out, err := e.Run(ctx, "systemctl", args...); err != nil {
		return "", commandError("停不掉用户服务", out, err)
	}
	done, err := e.setAside(p)
	if err == nil && own {
		done += "。" + ownRunning
	}
	return done, err
}

func commandError(what string, out []byte, err error) error {
	if s := strings.TrimSpace(strings.ToValidUTF8(string(out), "")); s != "" {
		return fmt.Errorf("%s：%s", what, truncateRunes(s, 200))
	}
	return fmt.Errorf("%s：%w", what, err)
}

// --- caches

// cleanLogs are the logs that only say how Alcove ran. The other files
// beside them are records of what the user approved.
var cleanLogs = []string{"alcove.log", "alcove.log.1", "crash.log", "plugins.log"}

func (e *UninstallEnv) cacheItems(ctx context.Context) []UninstallItem {
	var out []UninstallItem
	logs := filepath.Join(e.DataDir, "logs")
	var size int64
	for _, n := range cleanLogs {
		if fi, err := os.Lstat(filepath.Join(logs, n)); err == nil && fi.Mode().IsRegular() {
			size += fi.Size()
		}
	}
	if size > 0 {
		out = append(out, UninstallItem{ID: "cache:logs", Category: UninstallCache, Title: "运行日志和崩溃日志", SizeBytes: size,
			Description: "清空后就不能再用它们反馈问题了。批准和拒绝的记录不在内，会保留。", path: logs,
			remove: func(_ context.Context, e *UninstallEnv) (string, error) {
				var errs []error
				for _, n := range cleanLogs {
					// Emptied, not deleted: the running Alcove has them open.
					p := filepath.Join(logs, n)
					if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
						continue
					}
					err := os.Truncate(p, 0)
					if err == nil && n == "crash.log" {
						err = forgetCrashOffset(filepath.Join(logs, "crash-state.json"))
					}
					errs = append(errs, err)
				}
				return "", errors.Join(errs...)
			}})
	}
	if stale := e.staleSouls(ctx); len(stale) > 0 {
		var size int64
		for _, p := range stale {
			if fi, err := os.Lstat(p); err == nil {
				size += fi.Size()
			}
		}
		out = append(out, UninstallItem{ID: "cache:run", Category: UninstallCache, Title: "以前运行留下的临时文件", SizeBytes: size,
			Description: fmt.Sprintf("%d 个没来得及清掉的临时文件，现在没有任务在用。", len(stale)), path: filepath.Join(e.DataDir, "run"),
			remove: func(ctx context.Context, e *UninstallEnv) (string, error) {
				var errs []error
				for _, p := range e.staleSouls(ctx) {
					errs = append(errs, removeIfThere(p))
				}
				return "", errors.Join(errs...)
			}})
	}
	if it, ok := e.webCache(); ok {
		out = append(out, it)
	}
	return out
}

// webCache is what the browser's pages downloaded. Their sign-ins and site
// data are elsewhere and stay.
func (e *UninstallEnv) webCache() (UninstallItem, bool) {
	it := UninstallItem{ID: "cache:web", Category: UninstallCache, Title: "网页缓存",
		Description: "内置浏览器下载过的图片和脚本，用到时会重新下载。网站的登录不受影响。"}
	if e.CacheDir == "" {
		return it, false
	}
	switch e.GOOS {
	case "windows":
		// Profiles, each with its caches beside its cookies; the browser's
		// is not the default one.
		// The running browser locks the files: it empties them itself, and
		// leaves empty indexes, which are not worth a line.
		it.path = filepath.Join(e.CacheDir, "Alcove", "WebView2", "EBWebView")
		for _, name := range []string{"Cache", "Code Cache"} {
			found, _ := filepath.Glob(filepath.Join(it.path, "*", name))
			for _, dir := range found {
				if filepath.Base(filepath.Dir(dir)) != "Default" {
					it.SizeBytes += dirSize(dir)
				}
			}
		}
		it.remove = func(_ context.Context, e *UninstallEnv) (string, error) { return "", e.ClearWeb() }
		return it, e.ClearWeb != nil && it.SizeBytes >= 1<<20
	case "darwin":
		// By the system's own rules an app's folder there can be emptied at
		// any time.
		it.path = filepath.Join(e.CacheDir, "com.precinct.alcove")
	default:
		it.path = filepath.Join(e.CacheDir, "Alcove", "Sessions")
	}
	it.SizeBytes = dirSize(it.path)
	dir := it.path
	it.remove = func(context.Context, *UninstallEnv) (string, error) { return "", emptyDir(dir) }
	return it, it.SizeBytes > 0
}

// staleSouls are the persona files of runs before this one (runtimes read
// one each, and it goes with them). While a resident host runs, they may be
// its own.
func (e *UninstallEnv) staleSouls(ctx context.Context) []string {
	if e.HostAlive != nil && e.HostAlive(ctx) {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(e.DataDir, "run", "soul-*.md"))
	var out []string
	for _, p := range found {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && fi.ModTime().Before(e.Started) {
			out = append(out, p)
		}
	}
	return out
}

// --- files

// setAside takes the file at p out of its place. A link is only deleted; a
// file someone may have written goes to <data>/uninstall-backups.
func (e *UninstallEnv) setAside(p string) (string, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", os.Remove(p)
	}
	backup, err := e.moveAside(p)
	if err != nil {
		return "", err
	}
	return "备份在 " + e.display(backup), nil
}

// moveAside moves the file at p to <data>/uninstall-backups.
func (e *UninstallEnv) moveAside(p string) (backup string, err error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	backup = unusedPath(filepath.Join(e.DataDir, "uninstall-backups", e.Now().Format("20060102-150405")+"-"+filepath.Base(p)))
	if err := fsutil.WriteFile(backup, b, fi.Mode().Perm()); err != nil {
		return "", fmt.Errorf("备份失败，没有删除：%w", err)
	}
	if err := os.Remove(p); err != nil {
		return "", err
	}
	return backup, nil
}

func unusedPath(want string) string {
	p := want
	for n := 2; ; n++ {
		if _, err := os.Lstat(p); err != nil {
			return p
		}
		p = fmt.Sprintf("%s-%d", want, n)
	}
}

func removeIfThere(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// emptyDir deletes what is in dir; dir itself must be a real folder, not a
// link to one elsewhere.
func emptyDir(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("这里不是文件夹，没有动它")
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range list {
		errs = append(errs, os.RemoveAll(filepath.Join(dir, f.Name())))
	}
	return errors.Join(errs...)
}

func dirSize(dir string) int64 {
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return 0
	}
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// display writes a path with ~ for the home folder.
func (e *UninstallEnv) display(p string) string {
	if rest, ok := strings.CutPrefix(p, e.HomeDir); ok && e.HomeDir != "" && rest != "" && os.IsPathSeparator(rest[0]) {
		return "~" + rest
	}
	return p
}

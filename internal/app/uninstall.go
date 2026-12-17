package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fsutil"
)

// UninstallCategory groups cleanup items on the uninstall maintenance page.
type UninstallCategory string

const (
	UninstallHooks   UninstallCategory = "hooks"
	UninstallCLI     UninstallCategory = "cli"
	UninstallService UninstallCategory = "service"
	UninstallCache   UninstallCategory = "cache"
)

// UninstallState describes the lifecycle of one cleanup item.
type UninstallState string

const (
	UninstallPresent UninstallState = "present"
	UninstallRemoved UninstallState = "removed"
	UninstallError   UninstallState = "error"
)

// UninstallItem is one concrete artifact Alcove can inspect and remove.
type UninstallItem struct {
	ID          string            `json:"id"`
	Category    UninstallCategory `json:"category"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Path        string            `json:"path"`
	DisplayPath string            `json:"displayPath"`
	SizeBytes   int64             `json:"sizeBytes,omitempty"`
	State       UninstallState    `json:"state"`
	Detail      string            `json:"detail,omitempty"`
	BackupPath  string            `json:"backupPath,omitempty"`

	// Internal execution metadata.
	kind string // "hook-script", "hook-json", "cli-file", "service-file", "service-task", "host-state", "cache-dir"
	meta string // e.g. task name or service unit name
}

// UninstallPlan is the read-only inventory of removable Alcove artifacts.
type UninstallPlan struct {
	Platform   string          `json:"platform"`
	Items      []UninstallItem `json:"items"`
	RemoveHint string          `json:"removeHint"`
}

// UninstallCommandRunner executes OS service management commands (launchctl, schtasks, systemctl).
type UninstallCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// UninstallEnv parameterizes paths and OS commands for cross-platform cleanup and testing.
type UninstallEnv struct {
	GOOS     string
	HomeDir  string
	DataDir  string
	CacheDir string
	AppData  string // Windows %APPDATA%
	LocalApp string // Windows %LOCALAPPDATA%
	BinDirs  []string
	UID      int
	Now      func() time.Time
	RunCmd   UninstallCommandRunner
}

// DefaultUninstallEnv constructs an UninstallEnv for the running platform and App.
func (a *App) DefaultUninstallEnv() UninstallEnv {
	home, _ := os.UserHomeDir()
	cacheDir, _ := os.UserCacheDir()
	env := UninstallEnv{
		GOOS:     runtime.GOOS,
		HomeDir:  home,
		DataDir:  a.Layout.Root,
		CacheDir: cacheDir,
		AppData:  os.Getenv("APPDATA"),
		LocalApp: os.Getenv("LOCALAPPDATA"),
		UID:      os.Getuid(),
		Now:      time.Now,
		RunCmd: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
	}
	env.BinDirs = defaultCLIBinDirs(env)
	return env
}

// BuildUninstallPlan scans the system read-only for Alcove hooks, CLI shims,
// background services, and rebuildable cache directories.
func (a *App) BuildUninstallPlan(ctx context.Context) UninstallPlan {
	return BuildUninstallPlanWithEnv(ctx, a.DefaultUninstallEnv())
}

// RemoveUninstallItem removes a single item from plan and returns the updated item.
func (a *App) RemoveUninstallItem(ctx context.Context, item UninstallItem) UninstallItem {
	return RemoveUninstallItemWithEnv(ctx, a.DefaultUninstallEnv(), item)
}

// BuildUninstallPlanWithEnv performs the read-only scan using env.
func BuildUninstallPlanWithEnv(ctx context.Context, env UninstallEnv) UninstallPlan {
	if env.GOOS == "" {
		env.GOOS = runtime.GOOS
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if len(env.BinDirs) == 0 {
		env.BinDirs = defaultCLIBinDirs(env)
	}
	plan := UninstallPlan{
		Platform:   env.GOOS,
		RemoveHint: appRemovalHint(env.GOOS),
	}
	plan.Items = append(plan.Items, scanHookItems(env)...)
	plan.Items = append(plan.Items, scanCLIItems(env)...)
	plan.Items = append(plan.Items, scanServiceItems(ctx, env)...)
	plan.Items = append(plan.Items, scanCacheItems(env)...)
	return plan
}

// RemoveUninstallItemWithEnv removes one item cleanly, backing up any user
// CLI config file before editing and preserving unknown JSON keys.
func RemoveUninstallItemWithEnv(ctx context.Context, env UninstallEnv, item UninstallItem) UninstallItem {
	if item.State == UninstallRemoved {
		return item
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.RunCmd == nil {
		env.RunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	var err error
	var backup string
	switch item.kind {
	case "hook-script":
		err = removeHookScript(item.Path)
	case "hook-json":
		backup, err = removeAlcoveHooksFromJSON(item.Path, env.DataDir, env.Now())
	case "cli-file":
		err = removeOwnedCLIFile(item.Path)
	case "service-file":
		err = removeServiceFile(ctx, env, item)
	case "service-task":
		err = removeServiceTask(ctx, env, item)
	case "host-state":
		err = removeFileIfExists(item.Path)
	case "cache-dir":
		err = clearDirectoryContents(item.Path)
	default:
		err = fmt.Errorf("未知的清理项类型：%s", item.kind)
	}
	if backup != "" {
		item.BackupPath = backup
	}
	if err != nil {
		item.State = UninstallError
		item.Detail = err.Error()
		return item
	}
	item.State = UninstallRemoved
	item.Detail = ""
	if backup != "" {
		item.Detail = "已备份原配置到 " + collapseHome(backup, env.HomeDir)
	}
	return item
}

func defaultCLIBinDirs(env UninstallEnv) []string {
	var dirs []string
	if env.GOOS == "windows" {
		if env.LocalApp != "" {
			dirs = append(dirs, filepath.Join(env.LocalApp, "Alcove", "bin"))
		}
		if env.HomeDir != "" {
			dirs = append(dirs, filepath.Join(env.HomeDir, ".local", "bin"))
		}
		return dirs
	}
	if env.HomeDir != "" {
		dirs = append(dirs,
			filepath.Join(env.HomeDir, ".local", "bin"),
			filepath.Join(env.HomeDir, "bin"),
		)
	}
	dirs = append(dirs, "/usr/local/bin", "/opt/homebrew/bin")
	return dirs
}

func appRemovalHint(goos string) string {
	switch goos {
	case "darwin":
		return "清理完以上条目后，可在「应用程序」文件夹中将 Alcove.app 移至废纸篓以卸载应用本体。"
	case "windows":
		return "清理完以上条目后，可在系统「设置 › 应用 › 已安装的应用」中卸载 Alcove 本体。"
	default:
		return "清理完以上条目后，可直接删除 Alcove 可执行文件或安装包以完成卸载。"
	}
}

func scanHookItems(env UninstallEnv) []UninstallItem {
	var out []UninstallItem
	if env.DataDir != "" {
		script := filepath.Join(env.DataDir, "terminal", "hook.cjs")
		if st, err := os.Stat(script); err == nil && !st.IsDir() {
			out = append(out, UninstallItem{
				ID:          "hook:script",
				Category:    UninstallHooks,
				Title:       "Alcove 终端钩子脚本",
				Description: "终端会话用于向 Alcove 汇报状态与审批请求的辅助脚本。",
				Path:        script,
				DisplayPath: collapseHome(script, env.HomeDir),
				SizeBytes:   st.Size(),
				State:       UninstallPresent,
				kind:        "hook-script",
			})
		}
	}
	if env.HomeDir == "" {
		return out
	}
	configs := []struct {
		id    string
		title string
		path  string
	}{
		{"hook:claude", "Claude Code 钩子配置", filepath.Join(env.HomeDir, ".claude", "settings.json")},
		{"hook:codex", "Codex 钩子配置", filepath.Join(env.HomeDir, ".codex", "hooks.json")},
		{"hook:gemini", "Gemini CLI 钩子配置", filepath.Join(env.HomeDir, ".gemini", "settings.json")},
	}
	for _, cfg := range configs {
		if hasAlcoveHookInJSON(cfg.path, env.DataDir) {
			out = append(out, UninstallItem{
				ID:          cfg.id,
				Category:    UninstallHooks,
				Title:       cfg.title,
				Description: "仅移除指向 Alcove 的钩子条目，先自动备份原文件并保留其它配置。",
				Path:        cfg.path,
				DisplayPath: collapseHome(cfg.path, env.HomeDir),
				State:       UninstallPresent,
				kind:        "hook-json",
			})
		}
	}
	return out
}

func scanCLIItems(env UninstallEnv) []UninstallItem {
	var out []UninstallItem
	names := []string{"alcove"}
	if env.GOOS == "windows" {
		names = []string{"alcove.cmd", "alcove.bat", "alcove.ps1", "alcove.exe"}
	}
	seen := map[string]bool{}
	for _, dir := range env.BinDirs {
		if dir == "" {
			continue
		}
		for _, name := range names {
			p := filepath.Join(dir, name)
			if seen[p] {
				continue
			}
			seen[p] = true
			if !isOwnedCLIFile(p) {
				continue
			}
			out = append(out, UninstallItem{
				ID:          "cli:" + p,
				Category:    UninstallCLI,
				Title:       "命令行快捷入口 (" + name + ")",
				Description: "移除注册在 PATH 中的 Alcove 命令行链接或启动脚本。",
				Path:        p,
				DisplayPath: collapseHome(p, env.HomeDir),
				State:       UninstallPresent,
				kind:        "cli-file",
			})
		}
	}
	return out
}

func scanServiceItems(ctx context.Context, env UninstallEnv) []UninstallItem {
	var out []UninstallItem
	switch env.GOOS {
	case "darwin":
		if env.HomeDir != "" {
			dir := filepath.Join(env.HomeDir, "Library", "LaunchAgents")
			matches, _ := filepath.Glob(filepath.Join(dir, "com.precinct.alcove*.plist"))
			slices.Sort(matches)
			for _, m := range matches {
				out = append(out, UninstallItem{
					ID:          "svc:" + filepath.Base(m),
					Category:    UninstallService,
					Title:       "macOS 后台服务 (" + filepath.Base(m) + ")",
					Description: "停止并移除登录自启的 LaunchAgent 配置文件。",
					Path:        m,
					DisplayPath: collapseHome(m, env.HomeDir),
					State:       UninstallPresent,
					kind:        "service-file",
					meta:        filepath.Base(m),
				})
			}
		}
	case "windows":
		if env.AppData != "" {
			startup := filepath.Join(env.AppData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
			matches, _ := filepath.Glob(filepath.Join(startup, "Alcove*"))
			slices.Sort(matches)
			for _, m := range matches {
				out = append(out, UninstallItem{
					ID:          "svc:startup:" + filepath.Base(m),
					Category:    UninstallService,
					Title:       "Windows 开机自启项 (" + filepath.Base(m) + ")",
					Description: "移除启动文件夹中的 Alcove 自启快捷方式。",
					Path:        m,
					DisplayPath: collapseHome(m, env.HomeDir),
					State:       UninstallPresent,
					kind:        "service-file",
				})
			}
		}
		if env.RunCmd != nil {
			if _, err := env.RunCmd(ctx, "schtasks", "/Query", "/TN", "AlcoveHost"); err == nil {
				out = append(out, UninstallItem{
					ID:          "svc:schtasks:AlcoveHost",
					Category:    UninstallService,
					Title:       "Windows 计划任务 (AlcoveHost)",
					Description: "停止并移除常驻后台服务计划任务。",
					Path:        "AlcoveHost",
					DisplayPath: "任务计划程序 \\AlcoveHost",
					State:       UninstallPresent,
					kind:        "service-task",
					meta:        "AlcoveHost",
				})
			}
		}
	default:
		if env.HomeDir != "" {
			dir := filepath.Join(env.HomeDir, ".config", "systemd", "user")
			matches, _ := filepath.Glob(filepath.Join(dir, "alcove*.service"))
			slices.Sort(matches)
			for _, m := range matches {
				out = append(out, UninstallItem{
					ID:          "svc:" + filepath.Base(m),
					Category:    UninstallService,
					Title:       "systemd 用户服务 (" + filepath.Base(m) + ")",
					Description: "停止并移除 systemd 用户级后台服务单元。",
					Path:        m,
					DisplayPath: collapseHome(m, env.HomeDir),
					State:       UninstallPresent,
					kind:        "service-file",
					meta:        filepath.Base(m),
				})
			}
		}
	}
	if env.DataDir != "" {
		ep := filepath.Join(env.DataDir, "host", "endpoint.json")
		if _, err := os.Stat(ep); err == nil {
			out = append(out, UninstallItem{
				ID:          "svc:host-endpoint",
				Category:    UninstallService,
				Title:       "常驻宿主连接记录",
				Description: "移除后台常驻宿主写入的本地连接端点文件。",
				Path:        ep,
				DisplayPath: collapseHome(ep, env.HomeDir),
				State:       UninstallPresent,
				kind:        "host-state",
			})
		}
	}
	return out
}

func scanCacheItems(env UninstallEnv) []UninstallItem {
	type cand struct {
		id, title, desc, dir string
	}
	var cands []cand
	if env.DataDir != "" {
		cands = append(cands,
			cand{"cache:logs", "运行与崩溃日志", "清理本地日志与崩溃记录文件，不影响任务与设置。", filepath.Join(env.DataDir, "logs")},
			cand{"cache:run", "运行时临时文件", "清理运行时生成的临时套接字与中间文件。", filepath.Join(env.DataDir, "run")},
			cand{"cache:index", "本地搜索索引缓存", "清理可自动重建的本地索引缓存。", filepath.Join(env.DataDir, "index")},
			cand{"cache:data", "应用缓存目录", "清理下载与渲染产生的临时缓存文件。", filepath.Join(env.DataDir, "cache")},
		)
	}
	if env.CacheDir != "" {
		cands = append(cands, cand{
			"cache:os", "系统缓存目录", "清理系统缓存目录中的 Alcove 临时缓存。", filepath.Join(env.CacheDir, "Alcove"),
		})
	}
	var out []UninstallItem
	for _, c := range cands {
		sz, count := dirSizeAndFiles(c.dir)
		if count == 0 {
			continue
		}
		out = append(out, UninstallItem{
			ID:          c.id,
			Category:    UninstallCache,
			Title:       c.title,
			Description: c.desc,
			Path:        c.dir,
			DisplayPath: collapseHome(c.dir, env.HomeDir),
			SizeBytes:   sz,
			State:       UninstallPresent,
			kind:        "cache-dir",
		})
	}
	return out
}

func isAlcoveHookCommand(cmd, dataDir string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if dataDir != "" && strings.Contains(lower, strings.ToLower(filepath.Join(dataDir, "terminal", "hook.cjs"))) {
		return true
	}
	if strings.Contains(lower, "alcove") && (strings.Contains(lower, "hook") || strings.Contains(lower, "terminal")) {
		return true
	}
	return false
}

// hasAlcoveHookInJSON checks whether path is a JSON file containing a top-level
// "hooks" object with any entry referencing Alcove.
func hasAlcoveHookInJSON(path, dataDir string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, removed, err := stripAlcoveHooksJSON(b, dataDir)
	return err == nil && removed > 0
}

// removeAlcoveHooksFromJSON backs up path before modifying it, strips only
// Alcove-owned hook entries, and preserves every other top-level and nested field.
func removeAlcoveHooksFromJSON(path, dataDir string, now time.Time) (string, error) {
	orig, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	updated, removed, err := stripAlcoveHooksJSON(orig, dataDir)
	if err != nil {
		return "", err
	}
	if removed == 0 {
		return "", nil
	}
	backup := fmt.Sprintf("%s.alcove.bak.%s", path, now.UTC().Format("20060102-150405"))
	if err := fsutil.WriteFile(backup, orig, 0o600); err != nil {
		return "", fmt.Errorf("备份原配置文件失败：%w", err)
	}
	if err := fsutil.WriteFile(path, updated, 0o600); err != nil {
		return backup, fmt.Errorf("写入配置文件失败（已备份）：%w", err)
	}
	return backup, nil
}

// stripAlcoveHooksJSON removes Alcove-managed hook entries from the top-level
// "hooks" map while preserving every unknown field in the JSON object.
func stripAlcoveHooksJSON(src []byte, dataDir string) ([]byte, int, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(src, &top); err != nil {
		return nil, 0, fmt.Errorf("解析 JSON 配置失败：%w", err)
	}
	rawHooks, ok := top["hooks"]
	if !ok {
		return src, 0, nil
	}
	var hooksMap map[string]json.RawMessage
	if err := json.Unmarshal(rawHooks, &hooksMap); err != nil {
		return src, 0, nil
	}
	removed := 0
	for event, rawVal := range hooksMap {
		var entries []json.RawMessage
		if err := json.Unmarshal(rawVal, &entries); err != nil {
			continue
		}
		var kept []json.RawMessage
		for _, entry := range entries {
			nextEntry, n := filterHookEntry(entry, dataDir)
			removed += n
			if nextEntry != nil {
				kept = append(kept, nextEntry)
			}
		}
		if len(kept) == 0 {
			delete(hooksMap, event)
		} else {
			enc, err := json.Marshal(kept)
			if err != nil {
				return nil, 0, err
			}
			hooksMap[event] = enc
		}
	}
	if removed == 0 {
		return src, 0, nil
	}
	if len(hooksMap) == 0 {
		delete(top, "hooks")
	} else {
		enc, err := json.Marshal(hooksMap)
		if err != nil {
			return nil, 0, err
		}
		top["hooks"] = enc
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	out = append(out, '\n')
	return out, removed, nil
}

// filterHookEntry handles both flat hook objects ({"command": "..."}) and
// Claude-style grouped hook objects ({"matcher": "...", "hooks": [{"command": "..."}]}).
func filterHookEntry(entry json.RawMessage, dataDir string) (json.RawMessage, int) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(entry, &obj); err != nil {
		return entry, 0
	}
	if rawCmd, ok := obj["command"]; ok {
		var cmd string
		if json.Unmarshal(rawCmd, &cmd) == nil && isAlcoveHookCommand(cmd, dataDir) {
			return nil, 1
		}
	}
	rawNested, ok := obj["hooks"]
	if !ok {
		return entry, 0
	}
	var nested []json.RawMessage
	if err := json.Unmarshal(rawNested, &nested); err != nil {
		return entry, 0
	}
	removed := 0
	var kept []json.RawMessage
	for _, sub := range nested {
		var subObj map[string]json.RawMessage
		if json.Unmarshal(sub, &subObj) == nil {
			if rawCmd, hasCmd := subObj["command"]; hasCmd {
				var cmd string
				if json.Unmarshal(rawCmd, &cmd) == nil && isAlcoveHookCommand(cmd, dataDir) {
					removed++
					continue
				}
			}
		}
		kept = append(kept, sub)
	}
	if removed == 0 {
		return entry, 0
	}
	if len(kept) == 0 {
		return nil, removed
	}
	enc, err := json.Marshal(kept)
	if err != nil {
		return entry, 0
	}
	obj["hooks"] = enc
	rebuilt, err := json.Marshal(obj)
	if err != nil {
		return entry, 0
	}
	return rebuilt, removed
}

func isOwnedCLIFile(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return false
		}
		return strings.Contains(strings.ToLower(target), "alcove")
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64<<10 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	lower := bytes.ToLower(b)
	return bytes.Contains(lower, []byte("alcove"))
}

func removeOwnedCLIFile(path string) error {
	if !isOwnedCLIFile(path) {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("目标文件并非由 Alcove 创建，已跳过以避免误删")
	}
	return os.Remove(path)
}

func removeHookScript(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Remove parent terminal/ directory only if empty.
	dir := filepath.Dir(path)
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
	return nil
}

func removeServiceFile(ctx context.Context, env UninstallEnv, item UninstallItem) error {
	switch env.GOOS {
	case "darwin":
		if env.RunCmd != nil {
			domain := fmt.Sprintf("gui/%d", env.UID)
			_, _ = env.RunCmd(ctx, "launchctl", "bootout", domain, item.Path)
		}
		return removeFileIfExists(item.Path)
	case "windows":
		return removeFileIfExists(item.Path)
	default:
		if env.RunCmd != nil && item.meta != "" {
			_, _ = env.RunCmd(ctx, "systemctl", "--user", "disable", "--now", item.meta)
		}
		return removeFileIfExists(item.Path)
	}
}

func removeServiceTask(ctx context.Context, env UninstallEnv, item UninstallItem) error {
	if env.RunCmd == nil {
		return errors.New("无法调用系统计划任务命令")
	}
	out, err := env.RunCmd(ctx, "schtasks", "/Delete", "/TN", item.meta, "/F")
	if err != nil {
		return fmt.Errorf("移除计划任务失败：%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeFileIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func clearDirectoryContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func dirSizeAndFiles(dir string) (int64, int) {
	var total int64
	count := 0
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return nil
		}
		count++
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, count
}

func collapseHome(path, home string) string {
	if home == "" || path == "" {
		return path
	}
	cleanHome := filepath.Clean(home)
	cleanPath := filepath.Clean(path)
	if cleanPath == cleanHome {
		return "~"
	}
	sep := string(filepath.Separator)
	if strings.HasPrefix(cleanPath, cleanHome+sep) {
		return "~" + cleanPath[len(cleanHome):]
	}
	return path
}

// FormatByteSize formats bytes into a human-readable Chinese-friendly size string.
func FormatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

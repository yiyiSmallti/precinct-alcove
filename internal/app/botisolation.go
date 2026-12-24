package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type botExecutorKey struct{}

// botBrainRoots are the folders bots think in: Index's, the organisation's
// Index's and bots', and the owner's bots'. The runtime keeps its own folder
// open, and of the roots inside it (bot-org/bots for the organisation's
// Index) none. An Index brain is also sealed off from the rest of Alcove's
// data folder (sealBrain).
func (a *App) botBrainRoots() []string {
	root := a.Layout.Root
	return []string{filepath.Join(root, "bot"), filepath.Join(root, OrgBotDir), filepath.Join(root, OrgBotDir, "bots"), filepath.Join(root, "bots")}
}

func (a *App) botMemoryPolicy(ctx context.Context, settings Settings, cwd string, brain bool) alrt.BotMemoryPolicy {
	roots := a.botBrainRoots()
	memory := alrt.BotMemoryPolicy{Roots: roots, Shared: settings.Bots.Memory == BotMemoryShared}
	if brain {
		cwd = filepath.Clean(cwd)
		for _, root := range roots {
			if within(cwd, root) {
				if cwd != filepath.Join(a.Layout.Root, "bots") && cwd != filepath.Join(a.Layout.Root, OrgBotDir, "bots") {
					memory.Own = cwd
				}
				return memory
			}
		}
	}
	if botExecutor(ctx) {
		return memory
	}
	return alrt.BotMemoryPolicy{}
}

func botExecutor(ctx context.Context) bool {
	executor, _ := ctx.Value(botExecutorKey{}).(bool)
	return executor
}

func (a *App) checkBotWorkspace(ctx context.Context, dir string) error {
	if !botExecutor(ctx) {
		return nil
	}
	realDir, dirErr := filepath.EvalSymlinks(dir)
	for _, root := range a.botBrainRoots() {
		if within(dir, root) || within(root, dir) {
			return errors.New("bot 的执行者需要使用与 bot 记忆分开的工作区")
		}
		realRoot, rootErr := filepath.EvalSymlinks(root)
		if dirErr == nil && rootErr == nil && (within(realDir, realRoot) || within(realRoot, realDir)) {
			return errors.New("bot 的执行者需要使用与 bot 记忆分开的工作区")
		}
	}
	return nil
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// sealBrain keeps an Index brain with a folder of its own out of the rest
// of Alcove's data folder, in either memory mode: the owner's conversations
// with every bot and task, the settings, the control socket's token (ADR
// 0012 第 5 节). It still reads, never writes, the packages of the plugins
// it runs (their MCP servers' code), their skill folders, and the personal
// home it is given.
func (a *App) sealBrain(memory alrt.BotMemoryPolicy, kind string, reads ...string) alrt.BotMemoryPolicy {
	if memory.Own == "" || kind != alrt.KindIndex {
		return memory
	}
	memory.Sealed = []string{a.Layout.Root}
	memory.Reads = nil
	for _, list := range reads {
		for _, dir := range filepath.SplitList(list) {
			if dir != "" && filepath.IsAbs(dir) && !slices.Contains(memory.Reads, dir) {
				memory.Reads = append(memory.Reads, dir)
			}
		}
	}
	return memory
}

type isolatedSessionKey struct{}

const isolatedState = "isolated-tasks"

// Only runtime state lives here. Project files remain in the workspace.
func (a *App) removeIsolatedState(w *workspace.Workspace) {
	if w.Isolation == nil || !filepath.IsLocal(w.ID) || filepath.Base(w.ID) != w.ID || w.ID == "." {
		return
	}
	root, err := os.OpenRoot(a.Layout.Root)
	if err == nil {
		defer root.Close()
		err = root.RemoveAll(filepath.Join(isolatedState, w.ID))
	}
	if err != nil && !os.IsNotExist(err) {
		a.pluginLog("host", "warn", "清理隔离任务运行目录："+err.Error())
	}
}

// Rebuild the allowlist at every launch, independent of global memory
// sharing and of the bot's current workspace preference.
func (a *App) taskIsolation(w *workspace.Workspace) (*alrt.BotMemoryPolicy, error) {
	b, ok := a.localBot(w.Isolation.Bot)
	if !ok || b.Home != a.Identity.ID || b.Source != bots.SourceSelf {
		return nil, errors.New("隔离任务的 Bot 已不可用")
	}
	real, err := filepath.EvalSymlinks(w.Dir)
	if err != nil || real != w.Dir {
		return nil, errors.New("隔离工作区已被移动或替换")
	}
	root, err := filepath.EvalSymlinks(a.Layout.Root)
	if err != nil {
		return nil, err
	}
	home := filepath.Join(root, isolatedState, w.ID)
	if err = os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	if real, err = filepath.EvalSymlinks(home); err != nil || real != home {
		return nil, errors.New("隔离任务的运行目录无效")
	}
	p := &alrt.BotMemoryPolicy{TaskHome: home, Own: w.Dir, Roots: a.botBrainRoots(), Sealed: []string{root}}
	for _, name := range []string{"skills", "scripts"} {
		path := filepath.Join(root, "bots", b.ID, name)
		fi, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || !fi.IsDir() || real != path || strings.ContainsRune(path, os.PathListSeparator) {
			return nil, errors.New("隔离任务的技能或脚本目录无效")
		}
		p.Reads = append(p.Reads, path)
	}
	return p, nil
}

// A coordinating bot must not bypass its workers by reading previous
// output folders directly. Protect the parent as well as projects created
// before the default location changed, even when bot memory is shared.
func (a *App) sealIsolatedBot(p *alrt.BotMemoryPolicy, kind string) error {
	if p.Own == "" || a.Bots == nil || filepath.Dir(p.Own) != a.Bots.Dir {
		return nil
	}
	b, err := a.Bots.Get(filepath.Base(p.Own))
	if errors.Is(err, bots.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.Hands.Workspaces != bots.WorkspaceIsolated {
		return nil
	}
	if kind != alrt.KindIndex {
		return errors.New("隔离模式需要使用内置 Index")
	}
	p.Shared = false
	parent := a.ScratchDir()
	if filepath.IsAbs(parent) {
		p.Sealed = append(p.Sealed, parent)
	}
	list, err := a.Workspaces.All()
	if err != nil {
		return err
	}
	for _, w := range list {
		if !within(w.Dir, parent) {
			p.Sealed = append(p.Sealed, w.Dir)
		}
	}
	return nil
}

// Daily normally hands a worker a mirrored copy under bot-skills/<id>.
// The isolated worker can only see the installed bot's own skills and
// scripts. Derive its instructions from the same checked paths the OS and
// Index received. Never grant access to a path taken from the prompt.
func (a *App) isolatedWorkerPrompt(text string, memory alrt.BotMemoryPolicy) string {
	if memory.TaskHome == "" {
		return text
	}
	var resources []string
	for _, dir := range memory.Reads {
		switch filepath.Base(dir) {
		case "skills":
			id := filepath.Base(filepath.Dir(dir))
			sep := string(filepath.Separator)
			for _, root := range append([]string{a.Layout.Root}, memory.Sealed...) {
				mirror := filepath.Join(root, "bot-skills", id) + sep
				text = strings.ReplaceAll(text, mirror, dir+sep)
			}
			resources = append(resources, "技能目录 "+dir)
		case "scripts":
			resources = append(resources, "工具脚本目录 "+dir)
		}
	}
	if len(resources) == 0 {
		return text
	}
	return text + "\n\n本次隔离任务只读使用以下助手资源，以这里的路径为准。直接按绝对路径读取技能、调用脚本，路径含空格时请加引号。项目文件写在当前工作区内。\n" + strings.Join(resources, "\n")
}

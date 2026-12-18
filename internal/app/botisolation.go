package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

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

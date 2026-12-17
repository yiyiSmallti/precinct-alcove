package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type botExecutorKey struct{}

// botBrainRoots are the folders bots think in: Index's, the organisation's
// Index's and bots', and the contacts'. The runtime keeps its own folder
// open, and of the roots inside it (bot-org/bots for the organisation's
// Index) none.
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

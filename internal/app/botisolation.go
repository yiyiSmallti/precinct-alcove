package app

import (
	"os"
	"path/filepath"
	"strings"
)

// DenyDirsEnv lists the folders a bot's brain may neither read nor write,
// its own folder excepted: the other bots' memory stays theirs. The Index
// runtime (precinct-index) enforces it in its file tools and, on macOS, in
// the sandbox of every command. Unset when the owner made the bots' memory
// shared (BotsSettings.Memory), so a bot then reads the others' folders.
const DenyDirsEnv = "ALCOVE_DENY_DIRS"

// botBrainRoots are the folders bots think in: Index's, the organisation's
// Index's and bots', and the contacts'. The runtime keeps its own folder
// open, and of the roots inside it (bot-org/bots for the organisation's
// Index) none.
func (a *App) botBrainRoots() []string {
	root := a.Layout.Root
	return []string{filepath.Join(root, "bot"), filepath.Join(root, OrgBotDir), filepath.Join(root, OrgBotDir, "bots"), filepath.Join(root, "bots")}
}

// botDenyEnv is DenyDirsEnv for a runtime started in cwd: none unless cwd
// is a bot's folder, and none when the owner made the bots' memory shared
// (BotsSettings.Memory). Settings it cannot read keep the bots apart.
func (a *App) botDenyEnv(cwd string) []string {
	if s, err := a.Settings(); err == nil && s.Bots.Memory == BotMemoryShared {
		return nil
	}
	roots := a.botBrainRoots()
	for _, r := range roots {
		if within(cwd, r) {
			return []string{DenyDirsEnv + "=" + strings.Join(roots, string(os.PathListSeparator))}
		}
	}
	return nil
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

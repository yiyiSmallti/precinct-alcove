package app

import (
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// indexCommands are the commands Index runs itself instead of a model turn
// (precinct-index lib/server.js and lib/forget.js).
var indexCommands = []termsess.Command{
	{Name: "compact", Description: "压缩上下文，可附带要保留的重点"},
	{Name: "forget", Description: "忘掉某一天的对话：/forget YYYY-MM-DD"},
}

// RuntimeCommands are the 「/」 commands of a task of runtime kind in
// workspace wsID that runs in dir: Index's own, then the skills a `/name`
// loads for the turn. Index and the managed runtimes' adapters look for
// those where their launch points them (openOnce, launchWith): dir's
// .agents/skills, the personal context in a personal workspace, then the
// skill folders of the plugins enabled there; a native runtime has only
// dir's. A dsh task (dsh has commands of its own) or a runtime not
// installed has none.
func (a *App) RuntimeCommands(wsID, kind, dir string) []termsess.Command {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil
	}
	kind = alrt.NormalizeKind(kind)
	native := false
	var out []termsess.Command
	switch kind {
	case alrt.KindIndex:
		out = append(out, indexCommands...)
	case "dsh":
		return nil
	default:
		prov, ok := a.Runtimes.Provider(kind)
		if !ok {
			return nil
		}
		native = prov.Mode == "native"
	}
	roots := []string{filepath.Join(dir, ".agents", "skills")}
	if !native {
		if w.OwnerName() == workspace.Personal {
			roots = append(roots, filepath.Join(a.Layout.PersonalHome(), "skills"))
		}
		plugins, _ := a.pluginSkillDirList(w.Profile, false)
		roots = append(roots, plugins...)
	}
	return append(out, termsess.RuntimeSkills(roots...)...)
}

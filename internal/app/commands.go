package app

import (
	"os"
	"path/filepath"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

// indexCommands are the commands Index runs itself instead of a model turn
// (precinct-index lib/server.js and lib/forget.js).
var indexCommands = []termsess.Command{
	{Name: "compact", Description: "压缩上下文，可附带要保留的重点"},
	{Name: "forget", Description: "忘掉某一天的对话：/forget YYYY-MM-DD"},
}

// RuntimeCommands are the 「/」 commands of task sid of workspace wsID
// (sid "": a task not started yet, on runtime kind; a saved task's own
// runtime wins): Index's own, then the skills a `/name` loads for the turn.
// Index and the managed runtimes' adapters look for those where their
// launch points them (openOnce, launchWith): the .agents/skills of the
// folder the task runs in (commandDir), the personal context in a personal
// workspace, then the skill folders of the plugins enabled there; a native
// runtime has only the folder's. A dsh task (dsh has commands of its own),
// a terminal session (termsess lists its program's) or a runtime not
// installed has none.
func (a *App) RuntimeCommands(wsID, sid, kind string) []termsess.Command {
	w, err := a.Workspaces.Find(wsID)
	if err != nil {
		return nil
	}
	dir := w.Dir
	if sid != "" {
		var wt *worktree.Info
		if task, ok := a.Tasks.Get(wsID, sid); ok {
			if task.IsTerminal() {
				return nil
			}
			kind, wt = task.RuntimeKind(), task.Worktree
		}
		dir = a.commandDir(w, sid, wt)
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
		plugins, _ := a.pluginSkillDirList(w.Profile, false, false)
		roots = append(roots, plugins...)
	} else if own, err := a.builtinSkillDir(w.Profile); err == nil && own != "" {
		// A native executor loads it on its name, as it does a plugin's.
		roots = append(roots, own)
	}
	return append(out, termsess.RuntimeSkills(roots...)...)
}

// commandDir is the folder task sid's runtime runs in, as
// OpenSessionRuntime launches it: its worktree; else its session layer's
// mount (ADR 0015), which holds what the session made and has not merged
// back; else the workspace folder (a layer not mounted now gets the
// folder's changes when its next turn opens it).
func (a *App) commandDir(w *workspace.Workspace, sid string, wt *worktree.Info) string {
	if wt != nil {
		return wt.Dir()
	}
	if a.Layers != nil {
		if s, ok := a.Layers.Get(w.ID, sid); ok && s.Mount != "" {
			if fi, err := os.Stat(s.Mount); err == nil && fi.IsDir() {
				return s.Mount
			}
		}
	}
	return w.Dir
}

// BotCommands are the 「/」 commands of the conversation with bot id whose
// home is home: the skills a `/name` in the owner's message loads into its
// brain's turn, found where its launch points Index (ensureForPlugin, in
// the daily profile its plugin starts it in): the .agents/skills of the
// bot's folder, then the skill folders of the plugins enabled there,
// pstack's when it gives out coding work. Index's own commands are none of
// them: its brain gets the owner's words under a header line, never as a
// message that starts with one. A bot whose brain runs on another device
// has none here.
//
// While cloister runs, /issue comes first: the brain's plugin files what
// follows it as a 连廊 Issue in the person's name instead of handing it to
// the bot (dovetail's daily chatissue.go).
func (a *App) BotCommands(home, id string) []termsess.Command {
	if home != a.Identity.ID {
		return nil
	}
	b, ok := a.localBot(id)
	if !ok || b.Dir == "" {
		return nil
	}
	var out []termsess.Command
	if a.Sidecars != nil {
		if st, ok := a.Sidecars.Status(CloisterOwner); ok && st.State == sidecar.Running {
			out = append(out, chatIssueCommand)
		}
	}
	roots := []string{filepath.Join(b.Dir, ".agents", "skills")}
	plugins, _ := a.pluginSkillDirList("daily", false, a.givesOutCode(b.Dir))
	return append(out, termsess.RuntimeSkills(append(roots, plugins...)...)...)
}

// chatIssueCommand is /issue in a bot's box.
var chatIssueCommand = termsess.Command{Name: "issue", Description: "在连廊新建 Issue：/issue 标题，换行后写说明"}

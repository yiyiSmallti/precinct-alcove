package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

// wsKind is what kind of place a workspace is to the person: a folder of
// their own, 默认文件夹 (the tasks outside any folder they added), or a
// folder their organization shares.
type wsKind int

const (
	wsFolder wsKind = iota
	wsDefault
	wsOrg
)

// wsKinds is the one table of what each kind is called and how it is
// drawn. The sidebar's groups, a task's crumb, the composer's chip, the
// overview, the pickers and the command palette all read it, so a place
// has one noun and one mark wherever it shows. 项目 is the organization's
// board of Issues, never a folder; 工作区 is the word for any of the three
// (工作区内放行).
var wsKinds = [...]struct {
	noun string
	icon *ui.SVG
}{
	wsFolder:  {"文件夹", icFolder},
	wsDefault: {scratchName, icHome},
	wsOrg:     {"组织文件夹", icCloud},
}

func (s *Shell) wsKind(w workspace.Workspace) wsKind {
	switch {
	case w.ID != "" && w.ID == s.scratchID:
		return wsDefault
	case w.OwnerName() != workspace.Personal:
		return wsOrg
	}
	return wsFolder
}

// wsIcon is a workspace's one mark, the same in the sidebar, page headers,
// pickers and lists.
func (s *Shell) wsIcon(w workspace.Workspace) *ui.SVG { return wsKinds[s.wsKind(w)].icon }

// wsNoun is what kind of place the workspace is, in a word.
func (s *Shell) wsNoun(w workspace.Workspace) string { return wsKinds[s.wsKind(w)].noun }

// addOrgFolder is the way to give the organization's work a folder on this
// computer, wherever it is offered.
var addOrgFolder = "添加" + wsKinds[wsOrg].noun + "…"

// pluginIcon is the mark of a plugin's own page where it has no picture of
// its own: the organization's projects are a board of Issues, never the
// cloud of a folder it shares.
func pluginIcon(plugin string) *ui.SVG {
	if plugin == cloisterPluginName {
		return icBoard
	}
	return icPuzzle
}

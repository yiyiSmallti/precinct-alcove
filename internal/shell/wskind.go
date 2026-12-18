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
// pickers and lists: the one chosen for the project, else its kind's.
func (s *Shell) wsIcon(w workspace.Workspace) *ui.SVG {
	if ic := projectIcon(s.settings.Project(w.ID).Icon); ic != nil {
		return ic
	}
	return wsKinds[s.wsKind(w)].icon
}

// wsNoun is what kind of place the workspace is, in a word.
func (s *Shell) wsNoun(w workspace.Workspace) string { return tx(wsKinds[s.wsKind(w)].noun) }

// addOrgFolder is the way to back a folder of this computer up to the
// organization, wherever it is offered: an organization backup folder,
// which takes no tasks (an organization workspace is made in the
// organization's settings).
const addOrgFolder = "添加组织备份文件夹…"

// pluginIcon is the mark of a plugin's own page where it has no picture of
// its own: the organization's projects are a board of Issues, never the
// cloud of a folder it shares.
func pluginIcon(plugin string) *ui.SVG {
	if plugin == cloisterPluginName {
		return icOrgBoard
	}
	return icPuzzle
}

package shell

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Choosing several items of the file tree: a ⌘-click (Ctrl elsewhere) adds
// one or takes it out, a Shift-click or Shift with the keys chooses all from
// the anchor on. What is done to one of the chosen is done to them all.

// choose makes path the only item chosen, or none for "".
func (t *treeState) choose(path string) { t.sel, t.anchor, t.many = path, path, nil }

// chooseAll chooses paths, the keys acting on the last, and scrolls to it.
func (t *treeState) chooseAll(paths []string) {
	if len(paths) == 0 {
		return
	}
	last := paths[len(paths)-1]
	t.choose(last)
	t.reveal = last
	if len(paths) > 1 {
		t.many = map[string]bool{}
		for _, p := range paths {
			t.many[p] = true
		}
	}
}

// chosen reports whether path is chosen. The set holds only while the item
// the keys act on is in it.
func (t *treeState) chosen(path string) bool {
	return path != "" && path == t.sel || t.many[t.sel] && t.many[path]
}

// chosenSet is a copy of what is chosen.
func (t *treeState) chosenSet() map[string]bool {
	set := map[string]bool{}
	if t.many[t.sel] {
		for p := range t.many {
			set[p] = true
		}
	}
	if t.sel != "" {
		set[t.sel] = true
	}
	return set
}

// toggle adds path to the items chosen, or takes it out.
func (t *treeState) toggle(rows []treeRow, path string) {
	set := t.chosenSet()
	if set[path] {
		delete(set, path)
		path = ""
		for _, r := range rows {
			if set[r.path] {
				path = r.path
				break
			}
		}
	} else {
		set[path] = true
	}
	t.sel, t.anchor, t.many = path, path, set
}

// extend chooses the rows from the anchor to path, besides those chosen when
// add.
func (t *treeState) extend(rows []treeRow, path string, add bool) {
	index := func(p string) int {
		return slices.IndexFunc(rows, func(r treeRow) bool { return r.path == p })
	}
	set := map[string]bool{path: true}
	if add {
		set = t.chosenSet()
		set[path] = true
	}
	to, from := index(path), index(t.anchor)
	if from < 0 {
		from = index(t.sel)
	}
	if from < 0 {
		from = to
	}
	if to >= 0 {
		t.anchor = rows[from].path
		for _, r := range rows[min(from, to) : max(from, to)+1] {
			if r.name != "" {
				set[r.path] = true
			}
		}
	}
	t.sel, t.many = path, set
}

// clickRow is a click on path with the keys held; it reports whether it only
// chose the item, instead of opening it.
func (t *treeState) clickRow(rows []treeRow, path string, mods ui.Modifiers) bool {
	switch {
	case mods&ui.Shift != 0:
		t.extend(rows, path, mods&ui.Cmd != 0)
	case mods&ui.Cmd != 0:
		t.toggle(rows, path)
	default:
		t.choose(path)
		return false
	}
	return true
}

// layPicks notes the rows chosen, in the tree's order: only what the tree
// lists, so nothing out of sight is ever changed.
func (t *treeState) layPicks(rows []treeRow) {
	t.picks, t.drag = nil, nil
	if len(t.many) < 2 || !t.many[t.sel] {
		return
	}
	for _, r := range rows {
		if r.name != "" && t.many[r.path] {
			t.picks = append(t.picks, r)
		}
	}
	t.drag = topPaths(t.picks)
}

// dragOf are the paths that dragging row moves.
func (t *treeState) dragOf(row treeRow) []string {
	if len(t.picks) > 1 && t.chosen(row.path) {
		return t.drag
	}
	return []string{row.path}
}

// actOn are the rows an action on row is for: all those chosen when it is one
// of them, else itself.
func (t *treeState) actOn(row treeRow) []treeRow {
	if len(t.picks) > 1 && t.chosen(row.path) {
		return t.picks
	}
	return []treeRow{row}
}

// topRows leaves out the rows in a folder that is itself among rows, which
// are in the tree's order: they go with it.
func topRows(rows []treeRow) []treeRow {
	top := make([]treeRow, 0, len(rows))
	folder := ""
	for _, r := range rows {
		if folder != "" && pathWithin(r.path, folder) {
			continue
		}
		if r.dir {
			folder = r.path
		}
		top = append(top, r)
	}
	return top
}

func topPaths(rows []treeRow) []string { return rowPaths(topRows(rows)) }

func rowPaths(rows []treeRow) []string {
	paths := make([]string, len(rows))
	for i, r := range rows {
		paths[i] = r.path
	}
	return paths
}

// itemsText is a message about items: one with the name of the only one, or
// many with how many they are, then rest.
func itemsText(paths []string, one, many string, rest ...any) string {
	if len(paths) == 1 {
		return fmt.Sprintf(one, append([]any{filepath.Base(paths[0])}, rest...)...)
	}
	return fmt.Sprintf(many, append([]any{len(paths)}, rest...)...)
}

// manyMenu is the context menu of several items chosen.
func (s *Shell) manyMenu(m *ui.Menu, v *wsView, root string, row treeRow, rows []treeRow, writable bool) {
	n := len(rows)
	if m.Item(fmt.Sprintf(tx("剪切 %d 项"), n)).Disabled(!writable).Shortcut(ui.Cmd, ui.KeyX).Chosen() {
		s.files.clip = fileClip{paths: topPaths(rows), cut: true}
	}
	if m.Item(fmt.Sprintf(tx("复制 %d 项"), n)).Shortcut(ui.Cmd, ui.KeyC).Chosen() {
		s.files.clip = fileClip{paths: topPaths(rows)}
	}
	if m.Item(tx("粘贴")).Disabled(!writable || len(s.files.clip.paths) == 0).Shortcut(ui.Cmd, ui.KeyV).Chosen() {
		s.pasteFiles(v, root, row)
	}
	if m.Item(tx("创建副本")).Disabled(!writable).Chosen() {
		s.copyFiles(v, root, topPaths(rows), "")
	}
	m.Separator()
	if s.CopyText != nil {
		if m.Item(tx("复制路径")).Chosen() {
			s.CopyText(strings.Join(rowPaths(rows), "\n"))
		}
		if m.Item(tx("复制相对路径")).Chosen() {
			s.CopyText(strings.Join(relPaths(root, rowPaths(rows)), "\n"))
		}
		m.Separator()
	}
	if m.Item(fmt.Sprintf(tx("把 %d 项移到%s…"), n, tx(trashName()))).Disabled(!writable || s.Trash == nil).Chosen() {
		s.askTrash(v, root, rows)
	}
}

// relPaths are paths as seen from root, with slashes.
func relPaths(root string, paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p
		if rel, err := filepath.Rel(root, p); err == nil {
			out[i] = filepath.ToSlash(rel)
		}
	}
	return out
}

// chooseRows chooses every item among rows, the keys staying where they are.
func (t *treeState) chooseRows(rows []treeRow) {
	set := map[string]bool{}
	first := ""
	for _, r := range rows {
		if r.name != "" {
			set[r.path] = true
			if first == "" {
				first = r.path
			}
		}
	}
	if !set[t.sel] {
		t.sel, t.anchor = first, first
	}
	t.many = set
}

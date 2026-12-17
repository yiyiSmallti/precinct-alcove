package shell

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type diffNode struct {
	name        string
	file, depth int
}

func diffExtension(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if len(ext) <= 1 || len(ext) == len(path.Base(name)) {
		return "无扩展名"
	}
	return ext
}

func (v *diffBrowser) treeRows() []diffNode {
	var files []int
	query := strings.ToLower(strings.TrimSpace(v.query))
	if len(query) > 2048 {
		return nil
	}
	for i, f := range v.index.Files {
		if v.unseen && v.parts[i].viewed || v.excluded[diffExtension(f.Path)] {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(diffFileTitle(f)+" "+f.Status+" "+diffStatusLabels[f.Status]), query) {
			continue
		}
		files = append(files, i)
	}
	slices.SortFunc(files, func(a, b int) int { return strings.Compare(v.index.Files[a].Path, v.index.Files[b].Path) })
	seen := map[string]bool{}
	var rows []diffNode
	for _, i := range files {
		name := v.index.Files[i].Path
		depth := 0
		hidden := false
		for j, ch := range name {
			if ch != '/' {
				continue
			}
			folder := name[:j]
			if !seen[folder] {
				rows = append(rows, diffNode{folder, -1, depth})
				seen[folder] = true
			}
			if v.folders[folder] && query == "" {
				hidden = true
				break
			}
			depth++
		}
		if !hidden {
			rows = append(rows, diffNode{name, i, depth})
		}
	}
	return rows
}

func (v *diffBrowser) fileTree(c *ui.Context, pal *palette) {
	ui.Column(c).Width(256).MaxWidthPercent(42).Padding(8).Gap(4).BorderWidth(0, 1, 0, 0).BorderColor(pal.hairline).Children(func() {
		textField(c, pal, &v.query, btnS, true).Placeholder(tx("筛选路径或状态")).Label(tx("筛选改动文件"))
		ui.Row(c).Gap(4).Children(func() {
			diffOption(c, tx("仅未看"), &v.unseen)
			smallButton(c, btnGhost, tx("扩展名")).PopoverMenuButton(func(m *ui.Menu) {
				var names []string
				found := map[string]bool{}
				for _, f := range v.index.Files {
					ext := diffExtension(f.Path)
					if !found[ext] {
						found[ext] = true
						names = append(names, ext)
					}
				}
				slices.Sort(names)
				if m.Item(tx("显示全部")).Chosen() {
					clear(v.excluded)
				}
				for _, name := range names {
					if m.Item(tx(name)).Checked(!v.excluded[name]).Chosen() {
						v.excluded[name] = !v.excluded[name]
					}
				}
			})
		})
		rows := v.treeRows()
		if len(rows) == 0 {
			label := tx("没有匹配的文件")
			if len(v.query) > 2048 {
				label = tx("筛选内容过长")
			}
			ui.Text(c, label).FontSize(12).TextColor(pal.subtle)
			return
		}
		active := v.activePath()
		ui.List(c, &v.tree, len(rows)).Grow(1).MinHeight(0).ItemKey(func(i int) any { return rows[i] }).Rows(func(r ui.ListRow) {
			c, n := r.Context, rows[r.Index]
			if listRow(c, pal, n.name, n.name, n.name == active, func() {
				if n.depth > 0 {
					ui.Box(c).Width(float32(min(5, n.depth) * 8))
				}
				if n.file < 0 {
					ui.Icon(c, icFolder).Size(14, 14).TextColor(pal.subtle)
				} else if v.parts[n.file].viewed {
					ui.Icon(c, icCheck).Size(14, 14).TextColor(pal.done)
				} else {
					fileTypeIcon(c, pal, n.name, 14)
				}
				title := path.Base(n.name)
				if n.file < 0 && v.folders[n.name] && v.query == "" {
					title += " …"
				}
				ui.Text(c, title).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(n.name)
				if n.file >= 0 {
					f := v.index.Files[n.file]
					ui.Text(c, diffStatusLabels[f.Status]).FontSize(11.5).TextColor(pal.subtle)
					changeStat(c, pal, pal.content, f.Added, f.Removed)
				}
			}) {
				if n.file < 0 {
					v.folders[n.name] = !v.folders[n.name]
				} else {
					v.target, v.direction = n.file, 0
					v.parts[n.file].collapsed = false
					v.dirty = true
				}
			}
		})
	})
}

func diffOption(c *ui.Context, label string, on *bool) {
	level := btnGhost
	if *on {
		level = btnSecondary
	}
	if pushButtonBody(c, level, btnS, label, true, tintNone, func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if *on {
				ui.Icon(c, icCheck).Size(12, 12).TextColor(c.Theme().Accent)
			}
			ui.Text(c, label).FontSize(btnS.font).SingleLine()
		})
	}).Clicked() {
		*on = !*on
	}
}

func (s *Shell) diffBrowserView(c *ui.Context, pal *palette, d *diffState, uncommitted string) {
	v := d.browser
	ui.Row(c).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		if d.info.Branch != "" {
			tag(c, pal, d.info.Branch)
		}
		from := tx("基线 ")
		if d.since != "" {
			from = fmt.Sprintf(tx("上游 %s · "), d.since)
		}
		ui.Text(c, from+d.res.BaseShort+" · "+uncommitted).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().MinWidth(0).Grow(1)
		if len(d.comments) > 0 {
			if smallButton(c, btnSecondary, fmt.Sprintf(tx("评审（%d）"), len(d.comments))).Clicked() {
				v.reviewOpen = !v.reviewOpen
			}
		}
	})
	if d.selFile == "" && d.draft != "" {
		ui.Text(c, tx("已保留评论草稿，请重新选行")).Padding(4, 12).FontSize(12).TextColor(pal.subtle)
	}
	if len(d.res.Files) == 0 {
		if len(d.comments) > 0 || d.reviewErr != "" {
			ui.Scroll(c).Grow(1).Children(func() { s.reviewPanel(c, pal, d) })
		}
		ui.Text(c, tx("没有改动")).Padding(12).FontSize(13).TextColor(pal.subtle)
		return
	}
	prev := v.prefs
	ui.Row(c).Wrap().Padding(4, 12).Gap(4).AlignItems(ui.Center).Children(func() {
		diffOption(c, fmt.Sprintf(tx("文件树（%d）"), len(v.parts)), &v.prefs.Tree)
		mode := tx("单列")
		if v.prefs.Split {
			mode = tx("并排")
		}
		if smallButton(c, btnSecondary, mode).Tooltip(tx("切换并排和单列")).Clicked() {
			v.prefs.Split = !v.prefs.Split
		}
		ignore := !v.prefs.Spaces
		diffOption(c, tx("忽略空白"), &ignore)
		v.prefs.Spaces = !ignore
		diffOption(c, tx("自动换行"), &v.prefs.Wrap)
		diffOption(c, tx("折叠未改动"), &v.prefs.Fold)
		smallButton(c, btnGhost, fmt.Sprintf(tx("编码：%s"), diffEncodingName(v.prefs.Encoding))).Tooltip(tx("怎么读不是 UTF-8 的文件")).PopoverMenuButton(func(m *ui.Menu) {
			for _, e := range diffEncodings {
				if m.Item(tx(e.name)).Radio(e.id == v.prefs.Encoding).Chosen() {
					v.prefs.Encoding = e.id
				}
			}
		})
		if smallButton(c, btnGhost, tx("上一处")).Tooltip(tx("上一处改动（Shift+F7）")).Clicked() || c.Shortcut(ui.Shift, ui.KeyF7) {
			v.step(-1)
		}
		if smallButton(c, btnGhost, tx("下一处")).Tooltip(tx("下一处改动（F7）")).Clicked() || c.Shortcut(0, ui.KeyF7) {
			v.step(1)
		}
	})
	if prev != v.prefs {
		v.prefsChanged(prev)
		if prev.Encoding != v.prefs.Encoding {
			d.clearDiffSelection()
		}
		s.saveDiffPrefs(v.prefs)
	}
	for _, msg := range []string{v.prefErr, v.openErr, v.selectionErr} {
		if msg != "" {
			ui.Text(c, msg).FontSize(12).TextColor(c.Theme().Danger)
		}
	}
	if v.reviewOpen || d.reviewErr != "" {
		ui.Scroll(c).MaxHeight(180).Children(func() { s.reviewPanel(c, pal, d) })
	} else if len(d.comments) == 0 {
		ui.Column(c).Padding(4, 12).Children(func() { s.reviewPanel(c, pal, d) })
	}
	s.syncDiffList(d, v)
	ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		if v.prefs.Tree {
			v.fileTree(c, pal)
		}
		s.diffList(c, pal, d, v)
	})
	if d.selFile != "" && !v.list.DragSelecting() {
		before := len(d.comments)
		s.commentBox(c, pal, d)
		if d.selFile == "" {
			v.chosen.Clear()
		}
		if len(d.comments) > before {
			v.reviewOpen = true
		}
	}
}

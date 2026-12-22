package shell

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
)

// Quick Open (⌘P): a file of the workspace by a few letters of its path, with
// :行号 to open it at a line, or with @ a symbol by its name.

const symbolDelay = 150 * time.Millisecond

type quickState struct {
	open   bool
	query  string
	sel    int
	top    bool // the list is to start from its first row
	list   ui.ListState
	ws     string
	dir    string
	active string // the file in front when it opened: :42 and @ are about it

	files   []string // those of dir, with slashes
	listed  bool
	cut     bool
	items   []quickItem
	seq     uint64
	cancel  context.CancelFunc // of the matching
	stop    context.CancelFunc // of the listing
	running bool
	err     string
	// remote is set while it opens the files of the device the window shows.
	remote bool
}

// quickItem is one thing to open.
type quickItem struct {
	path      string
	title     string
	sub, note string
	line      int
}

// fileShortcuts are the window's keys for files; each is asked for in every
// frame.
func (s *Shell) fileShortcuts(c *ui.Context) bool {
	quick, search := c.Shortcut(ui.Cmd, ui.KeyP), c.Shortcut(ui.Cmd|ui.Alt, ui.KeyF)
	switch {
	case quick:
		s.openQuick()
	case search:
		s.openSearch()
	}
	return quick || search
}

// fileCommands are the palette's lines for files.
func (s *Shell) fileCommands() []command {
	v := s.pageView()
	if v == nil || !s.localFiles() && s.remoteFilesWhy(v) != "" {
		return nil
	}
	sub := tx("在「") + s.wsName(v.ws) + tx("」里")
	return []command{
		{key: "quick-open", icon: icFile, title: tx("打开文件…"), sub: sub, hint: keyHint("P", false), run: s.openQuick},
		{key: "search-files", icon: icSearch, title: tx("搜索文件内容"), sub: sub, run: s.openSearch},
	}
}

// openSearch shows the search in the column of the workspace at hand.
func (s *Shell) openSearch() {
	v := s.pageView()
	if v == nil {
		return
	}
	if !s.localFiles() {
		s.openRemoteSearch(v)
		return
	}
	s.diff = nil
	s.page = pageWS + v.ws.ID
	was := s.browsing(v)
	if st := s.sideOf(v); st != nil {
		st.folded, st.treeOn = false, true
		st.float = st.narrow
	}
	s.sideChanged(v, was)
	dir := s.filesDir(v)
	if s.files.tree.dir != dir {
		s.files.tree.dir = dir
		s.searchDirChanged(dir)
	}
	s.files.search.focus = true
	if !s.files.search.on {
		s.toggleSearch(dir, "")
	}
}

func (s *Shell) openQuick() {
	v := s.pageView()
	if v == nil {
		return
	}
	if !s.localFiles() {
		s.openRemoteQuick(v)
		return
	}
	s.stopQuick()
	was := s.files.quick
	q := &s.files.quick
	*q = quickState{open: true, ws: v.ws.ID, dir: s.filesDir(v), seq: was.seq + 1}
	if fp := s.previewOf(v); fp != nil && !fp.plugin {
		q.active = fp.path
	}
	if was.dir == q.dir {
		// Those of last time, until they are listed again.
		q.files, q.cut = was.files, was.cut
	}
	ctx, stop := context.WithCancel(context.Background())
	q.stop = stop
	dir, seq := q.dir, q.seq
	go func() {
		defer stop()
		files, cut, err := fileops.ListWorkspaceFiles(ctx, dir)
		if ctx.Err() != nil {
			return
		}
		s.post(func() {
			if !q.open || q.dir != dir || q.seq < seq || q.listed {
				return
			}
			q.listed, q.stop = true, nil
			if err != nil {
				q.err = tx("读不了这个文件夹：") + describe(err)
				return
			}
			q.files, q.cut = files, cut
			s.matchQuick()
		})
	}()
	s.matchQuick()
}

// stopQuick ends what Quick Open has running.
func (s *Shell) stopQuick() {
	q := &s.files.quick
	q.seq++
	q.running = false
	if q.cancel != nil {
		q.cancel()
		q.cancel = nil
	}
	if q.stop != nil {
		q.stop()
		q.stop = nil
	}
}

// matchQuick finds what the line typed means, in the background: a large
// workspace has hundreds of thousands of files.
func (s *Shell) matchQuick() {
	q := &s.files.quick
	if q.cancel != nil {
		q.cancel()
	}
	q.seq++
	seq := q.seq
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel, q.running = cancel, true
	ask := fileops.ParseQuickOpenQuery(q.query)
	files, dir, active := q.files, q.dir, q.active
	if q.remote && ask.Mode == fileops.QuickOpenSymbols {
		// Symbols are looked up in this computer's files only.
		q.running, q.cancel, q.items, q.err = false, nil, nil, tx("另一台设备上的文件不能按符号查找")
		cancel()
		return
	}
	var recent []string
	for _, p := range s.files.recent[q.ws] {
		if rel, err := filepath.Rel(dir, p); err == nil && filepath.IsLocal(rel) {
			recent = append(recent, filepath.ToSlash(rel))
		}
	}
	go func() {
		defer cancel()
		items, err := findQuick(ctx, dir, active, files, recent, ask)
		if ctx.Err() != nil {
			return
		}
		s.post(func() {
			if q.seq != seq {
				return
			}
			q.running, q.cancel, q.items, q.err = false, nil, items, ""
			if err != nil {
				q.err = describe(err)
			}
			q.sel = 0
			q.top = true
		})
	}()
}

func findQuick(ctx context.Context, dir, active string, files, recent []string, ask fileops.QuickOpenQuery) ([]quickItem, error) {
	if ask.Mode == fileops.QuickOpenSymbols {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(symbolDelay):
		}
		limit := fileops.QuickOpenResultLimit
		if ask.SymbolTerm == "" {
			limit = 1000 // the whole outline of the file in front
		}
		symbols, err := fileops.SearchSymbols(ctx, dir, active, ask.SymbolTerm, limit)
		var items []quickItem
		for _, y := range symbols {
			items = append(items, quickItem{path: y.Path, title: y.Name, sub: fmt.Sprintf("%s:%d", y.RelPath, y.Line), note: symbolWord(y.Kind), line: y.Line})
		}
		return items, err
	}
	if ask.PathQuery == "" && ask.Line > 0 {
		if active == "" {
			return nil, nil
		}
		return []quickItem{{path: active, title: fmt.Sprintf(tx("转到第 %d 行"), ask.Line), sub: filepath.Base(active), line: ask.Line}}, nil
	}
	var items []quickItem
	for _, m := range fileops.FuzzyMatchFiles(ctx, files, ask.PathQuery, recent, 0) {
		it := quickItem{path: filepath.Join(dir, filepath.FromSlash(m.RelPath)), title: m.Name, sub: path.Dir(m.RelPath), line: ask.Line}
		if it.sub == "." {
			it.sub = ""
		}
		if m.Recent {
			it.note = tx("最近")
		}
		items = append(items, it)
	}
	return items, nil
}

func symbolWord(kind string) string {
	if w := map[string]string{
		"fn": "函数", "method": "方法", "class": "类", "iface": "接口", "struct": "结构", "type": "类型",
		"enum": "枚举", "const": "常量", "var": "变量", "mod": "模块", "heading": "标题",
	}[kind]; w != "" {
		return tx(w)
	}
	return kind
}

// quickDialog is Quick Open over the window.
func (s *Shell) quickDialog(c *ui.Context, pal *palette) {
	q := &s.files.quick
	if !q.open {
		return
	}
	t := c.Theme()
	pick := -1
	ui.DialogBase(c, &q.open, func(backdrop, panel ui.Element) {
		backdrop.Background(black.Alpha(0.18)).Justify(ui.Start).Padding(96, 0, 0)
		floatSurface(c, pal, panel.Key("quick-open").Width(600).MaxWidthPercent(90)).Clip().Label(tx("打开文件"))
		ui.Row(c).Height(52).Padding(0, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
			ui.Icon(c, icSearch).Size(16, 16).TextColor(t.TextMuted)
			in := bareField(c, &q.query, 15).Placeholder(tx("文件名，加 :行号 到那一行，@ 找符号")).Label(tx("要打开的文件")).Grow(1).AutoFocus()
			down, up := in.Shortcut(0, ui.KeyDown), in.Shortcut(0, ui.KeyUp)
			switch {
			case in.Changed():
				s.matchQuick()
			case down:
				q.sel = min(q.sel+1, len(q.items)-1)
				q.list.ScrollIntoView(q.sel)
			case up:
				q.sel = max(q.sel-1, 0)
				q.list.ScrollIntoView(q.sel)
			}
			// What shows until the matching is done answers what was typed
			// before: ↵ waits for it.
			if in.Submitted() && !q.running && q.sel < len(q.items) {
				pick = q.sel
			}
			if q.running || !q.listed {
				ui.Spinner(c).Size(14, 14)
			}
		})
		items := q.items
		if q.top {
			q.top = false
			q.list.ScrollTo(0, ui.Start)
		}
		if len(items) == 0 {
			text := tx("没有匹配的文件")
			switch {
			case q.err != "":
				text = q.err
			case q.running || !q.listed:
				text = tx("正在查找")
			case fileops.ParseQuickOpenQuery(q.query).Mode == fileops.QuickOpenSymbols:
				text = tx("没有匹配的符号")
				if len(q.query) <= 1 {
					text = tx("输入要找的函数、类型或标题的名字")
				}
			}
			ui.Text(c, text).FontSize(13).TextColor(t.TextMuted).Padding(12, 16)
		} else {
			s.fileList(c, &q.list, len(items), func(i int) {
				if s.quickRow(c, pal, items[i], i == q.sel) {
					pick = i
				}
			}).Height(float32(min(len(items), 10)*36 + 8)).Padding(4)
		}
		ui.Row(c).Height(32).Padding(0, 12).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
			for _, h := range []string{"↑↓ 选择", "↵ 打开", "Esc 关闭"} {
				ui.Text(c, tx(h)).FontSize(11).TextColor(pal.subtle)
			}
			ui.Spacer(c)
			if q.cut {
				ui.Text(c, txn("文件太多，只列出了前 %d 个", len(q.files))).FontSize(11).TextColor(pal.subtle)
			}
		})
	})
	if pick >= 0 {
		it := q.items[pick]
		v := s.views[q.ws]
		q.open = false
		if v != nil && q.remote {
			s.pickRemoteQuick(v, filepath.ToSlash(it.path), it.line)
		} else if v != nil {
			s.diff = nil
			s.page = pageWS + q.ws
			s.openAt(v, it.path, it.line)
		}
	}
	if !q.open {
		s.stopQuick()
	}
}

func (s *Shell) quickRow(c *ui.Context, pal *palette, it quickItem, sel bool) bool {
	r := ui.Row(c).Key("row").Height(36).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(radL).Cursor(ui.CursorPointer).Label(it.title)
	switch {
	case sel:
		r.Background(pal.selected)
	case r.Hovered():
		r.Background(pal.hover)
	}
	r.Children(func() {
		fileTypeIcon(c, pal, it.path, 14)
		ui.Text(c, it.title).FontSize(13.5).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		ui.Text(c, it.sub).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
		ui.Spacer(c)
		if it.note != "" {
			ui.Text(c, it.note).FontSize(11).TextColor(pal.subtle).Shrink(0)
		}
	})
	return r.Clicked()
}

// fileDialogs are the dialogs about files over the window, drawn last: it
// then knows whether the frame showed the tree.
func (s *Shell) fileDialogs(c *ui.Context, pal *palette) {
	s.quickDialog(c, pal)
	s.confirmDialog(c, pal)
	s.settleFiles(c)
}

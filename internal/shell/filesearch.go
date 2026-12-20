package shell

import (
	"context"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/fileops"
	"github.com/yiyiSmallti/precinct-alcove/internal/filepreview"
)

// Searching the text of a workspace's files, in the place of the tree, and
// replacing what is found after asking.

// searchDelay is how long typing must rest before the search runs.
const searchDelay = 250 * time.Millisecond

type searchState struct {
	on    bool
	focus bool
	list  ui.ListState

	query, with           string
	caseOn, wordOn, regex bool
	replacing, filtering  bool
	include, exclude      string
	within                string // the folder it is kept to, from dir
	dir                   string
	seq                   uint64 // the latest search asked for
	cancel                context.CancelFunc
	running, done         bool
	planning              bool
	res                   fileops.SearchResult
	err                   string
	note                  string // what the last replacement did
	folded                map[string]bool
	rows                  []searchRow
	stale                 bool // rows are to be worked out again
	top                   bool // the list is to start from its first row
}

// searchRow is a file of the results, or a match in it (match ≥ 0).
type searchRow struct {
	file, match int
}

// toggleSearch shows the search over the tree, kept to the folder within
// unless that is "", or puts the tree back.
func (s *Shell) toggleSearch(dir, within string) {
	q := &s.files.search
	if q.on {
		q.on = false
		s.stopSearch()
		s.files.tree.focus = true
		return
	}
	s.files.tree.edit = nil
	q.on, q.focus = true, true
	if q.within != within || q.dir != dir {
		q.dir, q.within, q.done = dir, within, false
	}
}

// searchDirChanged clears the results of another folder.
func (s *Shell) searchDirChanged(dir string) {
	s.stopSearch()
	q := &s.files.search
	q.dir, q.within, q.done, q.note = dir, "", false, ""
	q.res, q.rows, q.err = fileops.SearchResult{}, nil, ""
}

// stopSearch ends the search running; one drawn again starts anew.
func (s *Shell) stopSearch() {
	q := &s.files.search
	q.seq++
	if q.cancel != nil {
		q.cancel()
		q.cancel = nil
	}
	if q.running || q.planning {
		q.running, q.planning, q.done = false, false, false
	}
}

func (q *searchState) options() fileops.SearchOptions {
	o := fileops.SearchOptions{Root: q.dir, Within: q.within, Query: q.query, Regex: q.regex, CaseSensitive: q.caseOn, WholeWord: q.wordOn}
	if q.filtering {
		o.Include, o.Exclude = q.include, q.exclude
	}
	return o
}

// runSearch runs the search after delay, in place of the one running.
func (s *Shell) runSearch(delay time.Duration) {
	s.stopSearch()
	q := &s.files.search
	q.done, q.err, q.note = true, "", ""
	if q.query == "" {
		q.res, q.stale = fileops.SearchResult{}, true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel, q.running = cancel, true
	seq, opts := q.seq, q.options()
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		res, err := fileops.Search(ctx, opts)
		if ctx.Err() != nil {
			return
		}
		s.post(func() {
			if q.seq != seq {
				return
			}
			q.running, q.cancel = false, nil
			q.res, q.stale, q.folded = res, true, nil
			if err != nil {
				q.err = describe(err)
			}
			q.top = true
		})
	}()
}

func (q *searchState) layRows() []searchRow {
	if q.stale {
		q.stale = false
		q.rows = nil // the list may still hold the old ones
		for i, f := range q.res.Files {
			q.rows = append(q.rows, searchRow{i, -1})
			if q.folded[f.RelPath] {
				continue
			}
			for k := range f.Matches {
				q.rows = append(q.rows, searchRow{i, k})
			}
		}
	}
	return q.rows
}

// searchFlag is a small switch in the search's line.
func searchFlag(c *ui.Context, pal *palette, text, label string, on *bool) bool {
	b := ui.Row(c).Size(hitMin, hitMin).Margin(-1).AlignItems(ui.Center).Justify(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Focusable().Label(label).Tooltip(label).Shrink(0).Transition(fade)
	col := c.Theme().TextMuted
	switch {
	case *on:
		b.Background(pal.selected)
		col = pal.link
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() { ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(col) })
	if b.Clicked() {
		*on = !*on
		return true
	}
	return false
}

func (s *Shell) searchBody(c *ui.Context, pal *palette, v *wsView, dir, readOnly string) {
	t, q := c.Theme(), &s.files.search
	q.dir = dir
	changed, again := false, false
	ui.Column(c).Key("file-search").Shrink(0).Padding(8, 8).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		in := textField(c, pal, &q.query, btnM, true).Placeholder(tx("搜索文件内容")).Label(tx("搜索文件内容"))
		if q.focus {
			q.focus = false
			in.Focus().SetTextSelection(0, len([]rune(q.query)))
		}
		changed = in.Changed()
		again = in.Submitted()
		if in.Shortcut(0, ui.KeyEscape) {
			s.toggleSearch(dir, "")
		}
		ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
			again = searchFlag(c, pal, "Aa", tx("区分大小写"), &q.caseOn) || again
			again = searchFlag(c, pal, tx("词"), tx("全词匹配"), &q.wordOn) || again
			again = searchFlag(c, pal, ".*", tx("正则表达式"), &q.regex) || again
			ui.Spacer(c)
			if searchFlag(c, pal, tx("滤"), tx("包含与排除"), &q.filtering) {
				again = again || q.include != "" || q.exclude != ""
			}
			if readOnly == "" {
				searchFlag(c, pal, tx("换"), tx("替换"), &q.replacing)
			}
		})
		if q.filtering {
			changed = textField(c, pal, &q.include, btnS, true).Placeholder(tx("只搜，比如 *.go, src/")).Label(tx("包含的文件")).Changed() || changed
			changed = textField(c, pal, &q.exclude, btnS, true).Placeholder(tx("不搜，比如 *.min.js")).Label(tx("排除的文件")).Changed() || changed
		}
		if q.replacing && readOnly == "" {
			textField(c, pal, &q.with, btnS, true).Placeholder(tx("替换为")).Label(tx("替换为"))
			ready := q.res.Total > 0 && !q.running && !q.planning && !changed && !again && !s.files.busy
			last := s.lastReplace(dir)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if usableButton(c, btnSecondary, tx("全部替换…"), ready).Clicked() && ready {
					s.askReplace(v, "")
				}
				if last != nil && usableButton(c, btnGhost, tx("撤销上次替换"), !s.files.busy).Tooltip(last.text).Clicked() {
					s.takeBack(v, last)
				}
			})
		}
		if q.within != "" {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf(tx("只搜 %s"), q.within)).FontSize(12).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if smallIconButton(c, pal, icClose, tx("搜索整个文件夹")).Clicked() {
					q.within, again = "", true
				}
			})
		}
		s.searchStatus(c, pal)
	})
	switch {
	case again, !q.done && !q.planning:
		s.runSearch(0)
	case changed:
		s.runSearch(searchDelay)
	}
	rows, files := q.layRows(), q.res.Files
	if q.top {
		q.top = false
		q.list.ScrollTo(0, ui.Start)
	}
	q.list.Key = func(i int) any {
		return fmt.Sprintf("%s\x00%d", files[rows[i].file].RelPath, rows[i].match)
	}
	s.fileList(c.Key("search-results"), &q.list, len(rows), func(i int) { s.searchLine(c, pal, v, files, rows[i], readOnly) }).
		Grow(1).MinHeight(0).Padding(4, 4, paneInset)
}

// searchStatus is the line under the fields: how it goes, or went.
func (s *Shell) searchStatus(c *ui.Context, pal *palette) {
	q := &s.files.search
	text, col := "", c.Theme().TextMuted
	switch {
	case q.running, q.planning:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Height(20).Children(func() {
			ui.Spinner(c).Size(12, 12)
			ui.Text(c, tx("正在搜索")).FontSize(12).TextColor(col)
		})
		return
	case q.err != "":
		text, col = q.err, c.Theme().Danger
	case q.note != "":
		text = q.note
	case q.query == "":
		return
	case q.res.Total == 0:
		text = tx("没有找到")
	default:
		text = fmt.Sprintf(tx("%d 个文件里有 %d 处"), len(q.res.Files), q.res.Total)
		if q.res.Truncated {
			text = fmt.Sprintf(tx("结果太多，只列出 %d 处"), q.res.Total)
		}
	}
	ui.Text(c, text).FontSize(12).TextColor(col).Selectable()
}

func (s *Shell) searchLine(c *ui.Context, pal *palette, v *wsView, files []fileops.SearchFile, row searchRow, readOnly string) {
	t, q := c.Theme(), &s.files.search
	f := files[row.file]
	r := ui.Row(c).Key("row").Height(26).Gap(4).AlignItems(ui.Center).Radius(radM).Cursor(ui.CursorPointer).Transition(fade)
	if r.Hovered() {
		r.Background(pal.hover)
	}
	if row.match < 0 {
		r.Padding(0, 4).Label(f.RelPath).Tooltip(f.RelPath).Children(func() {
			fileTypeIcon(c, pal, f.Path, 14)
			ui.Text(c, path.Base(f.RelPath)).FontSize(12.5).FontWeight(600).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if d := path.Dir(f.RelPath); d != "." {
				ui.Text(c, d).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…").Shrink(3).MinWidth(0)
			}
			ui.Spacer(c)
			ui.Text(c, fmt.Sprint(len(f.Matches))).FontSize(11).TextColor(pal.subtle).FontFeatures("tnum").Shrink(0)
			if q.replacing && readOnly == "" && !q.running && !q.planning && !s.files.busy && smallIconButton(c, pal, icPencil, fmt.Sprintf(tx("只替换 %s"), f.RelPath)).Clicked() {
				s.askReplace(v, f.RelPath)
			}
		})
		r.ContextMenu(func(m *ui.Menu) { s.searchMenu(m, v, f, 0) })
		if r.Clicked() {
			if q.folded == nil {
				q.folded = map[string]bool{}
			}
			q.folded[f.RelPath] = !q.folded[f.RelPath]
			q.stale = true
		}
		return
	}
	m := f.Matches[row.match]
	r.Padding(0, 4, 0, 20).Label(fmt.Sprintf("%s:%d", f.RelPath, m.Line)).Children(func() {
		ui.Text(c, fmt.Sprint(m.Line)).FontSize(11).Font(pal.mono).TextColor(pal.subtle).MinWidth(24).Shrink(0)
		// What is before the match gives way first, so the match shows.
		before := m.Before
		if b := []rune(before); len(b) > 16 {
			before = "…" + string(b[len(b)-15:])
		}
		ui.Row(c).Gap(0).Grow(1).MinWidth(0).Clip().AlignItems(ui.Center).Children(func() {
			ui.Text(c, before).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).NoWrap().Shrink(0)
			ui.Text(c, m.Text).FontSize(12).Font(pal.mono).NoWrap().Background(pal.waitFill).Shrink(0)
			ui.Text(c, m.After).FontSize(12).Font(pal.mono).TextColor(t.TextMuted).NoWrap().Shrink(0)
		})
	})
	r.ContextMenu(func(menu *ui.Menu) { s.searchMenu(menu, v, f, m.Line) })
	if r.Clicked() {
		s.openPicked(v, f.Path, m.Line)
	}
}

func (s *Shell) searchMenu(m *ui.Menu, v *wsView, f fileops.SearchFile, line int) {
	if m.Item(tx("打开")).Chosen() {
		s.openPicked(v, f.Path, line)
	}
	s.openWithMenu(m, f.Path, line, false)
	m.Separator()
	if s.CopyText != nil && m.Item(tx("复制路径")).Chosen() {
		s.CopyText(f.Path)
	}
	if s.Reveal != nil && m.Item(tx("在文件夹中显示")).Chosen() {
		go s.Reveal(f.Path)
	}
}

// askReplace works out what replacing changes, in one file of the results or
// in all of them, and asks before anything is written.
func (s *Shell) askReplace(v *wsView, only string) {
	s.stopSearch()
	q := &s.files.search
	opts, with := q.options(), q.with
	if only != "" {
		opts.Within = only
	}
	ctx, cancel := context.WithCancel(context.Background())
	q.cancel, q.planning, q.err, q.note = cancel, true, "", ""
	seq := q.seq
	go func() {
		plan, err := fileops.PlanReplace(ctx, opts, with)
		s.post(func() {
			cancel()
			if q.seq != seq {
				return
			}
			q.planning, q.cancel = false, nil
			switch {
			case err != nil:
				q.err = describe(err)
			case plan.Matches == 0:
				q.note = tx("没有可以替换的内容")
			default:
				s.confirmReplace(v, plan, with)
			}
		})
	}()
}

func (s *Shell) confirmReplace(v *wsView, plan *fileops.ReplacePlan, with string) {
	confirm := &fileConfirm{
		title: fmt.Sprintf(tx("替换 %d 个文件里的 %d 处？"), len(plan.Files), plan.Matches),
		body:  tx("会直接改写下面的文件，之后可以一键撤销。有没保存的修改、或搜索之后又改过的文件会跳过。"),
		ok:    tx("替换"),
		run:   func() { s.replace(v, plan) },
	}
	if with == "" {
		confirm.title = fmt.Sprintf(tx("删掉 %d 个文件里的 %d 处？"), len(plan.Files), plan.Matches)
	}
	for i, f := range plan.Files {
		if i == 50 {
			confirm.lines = append(confirm.lines, fmt.Sprintf(tx("……还有 %d 个文件"), len(plan.Files)-i))
			break
		}
		confirm.lines = append(confirm.lines, fmt.Sprintf(tx("%s（%d 处）"), f.RelPath, f.Matches))
		if i < 5 {
			confirm.lines = append(confirm.lines, "  - "+f.Before, "  + "+f.After)
		}
	}
	s.files.confirm = confirm
}

func (s *Shell) replace(v *wsView, plan *fileops.ReplacePlan) {
	q := &s.files.search
	if s.files.busy {
		s.notice = tx("没有替换：上一步还没做完，稍等再试")
		return
	}
	s.files.busy = true
	dir := q.dir
	go func() {
		out := plan.Apply(context.Background(), func(path string) string {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.unsavedIn(path) {
				return tx("有没保存的修改")
			}
			return ""
		})
		texts := s.readEdited(out.Changed)
		s.post(func() {
			s.files.busy = false
			s.staleFiles(dir)
			s.filesRewritten(out.Changed, texts)
			note := fmt.Sprintf(tx("已替换 %d 个文件里的 %d 处。"), len(out.Changed), out.Matches)
			s.keepChange(v, &treeChange{text: note, replaced: out.Undo, dir: dir}, true)
			s.runSearch(0)
			q.note = note + skipNote(out.Skipped)
		})
	}()
}

// readEdited reads those of paths that are open in an editor. It is called
// off the UI thread.
func (s *Shell) readEdited(paths []string) map[*fileEdit]editLoad {
	type open struct {
		path string
		pin  *filePin
		kind filepreview.Kind
	}
	edits := map[*fileEdit]open{}
	s.mu.Lock()
	s.allEdits(func(_ *wsView, fp *filePreviewState) {
		if fp.edit.web == nil && slices.Contains(paths, fp.path) {
			edits[fp.edit] = open{fp.path, fp.edit.pin, fp.meta.Kind}
		}
	})
	s.mu.Unlock()
	texts := map[*fileEdit]editLoad{}
	for e, f := range edits {
		if l, err := loadEdit(f.path, f.pin, f.kind); err == nil {
			texts[e] = l
		}
	}
	return texts
}

// filesRewritten shows what was replaced in the tabs of the files: an editor
// without changes of its own takes the new text.
func (s *Shell) filesRewritten(paths []string, texts map[*fileEdit]editLoad) {
	s.eachSide(func(v *wsView, st *sideState) {
		for _, fp := range st.previews {
			if !slices.Contains(paths, fp.path) || fp.plugin || fp.starting {
				continue
			}
			if fp.edit == nil {
				s.refreshPreview(v, st, fp)
				continue
			}
			// One changed meanwhile keeps its text, and saving it asks.
			e := fp.edit
			l, ok := texts[e]
			switch {
			case e.dirty() || e.saving:
			case e.web != nil:
				s.reloadWebEdit(fp, e)
			case !ok:
			case e.nbEdit != nil:
				e.cleanup()
				fp.edit = s.newEdit(v, nil, fp, l)
				fp.edit.root, fp.edit.autofocus = e.root, false
			default:
				applyText(e.buf, editor.NewBuffer(l.text).String()) // with our line endings
				e.buf.MarkSaved()
				e.disk, e.conflict, e.gone = l.disk, false, false
			}
		}
	})
}

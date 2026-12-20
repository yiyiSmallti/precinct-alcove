package shell

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

// csvEditState is a CSV file as a table. The buffer holds the text: each
// change of the table is an edit of it, so undo, saving and the source view
// see the same file.
type csvEditState struct {
	path      string
	tableMode bool
	delim     rune // 0 asks the file

	table  *editorx.CSVTable
	err    string
	at     uint64 // the buffer's version table is of
	filter string
	sort   ui.SortOrder

	view    []int // the rows shown, as the file numbers them
	viewKey string

	list ui.ListState
	row  int // the place of the chosen row in view
	sel  ui.Selection[int]

	head     bool // the cell in the bar is the header's
	draft    string
	draftRow int
	draftCol int
	drafting bool // draft has something the buffer does not
	focusBar bool
}

func newCSVEdit(path string, buf *editor.Buffer) *csvEditState {
	cs := &csvEditState{path: path, tableMode: true}
	cs.list.Selected, cs.list.Selection, cs.list.Sort = &cs.row, &cs.sel, &cs.sort
	cs.list.CellSelect, cs.list.DragSelect = true, true
	cs.parse(buf)
	if cs.table == nil {
		cs.tableMode = false
	}
	return cs
}

func (cs *csvEditState) parse(buf *editor.Buffer) {
	text := buf.String()
	d := cs.delim
	if d == 0 {
		d = editorx.DetectCSVDelimiter(cs.path, text)
	}
	t, err := editorx.ParseCSV(text, d)
	if err == nil && t.Cols() > editorx.MaxCSVColumns {
		err = fmt.Errorf("超过 %d 列，请用源码编辑", editorx.MaxCSVColumns)
	}
	cs.at, cs.table, cs.err, cs.viewKey = buf.Version(), t, "", ""
	if err != nil {
		cs.table, cs.err = nil, tx(err.Error())
	}
}

func csvColID(col int) string { return "c" + strconv.Itoa(col) }

func csvColOf(id string) int {
	if len(id) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(id[1:])
	return n
}

// refresh reads the buffer again when it changed, and works out the rows
// shown.
func (cs *csvEditState) refresh(buf *editor.Buffer) {
	if cs.at != buf.Version() {
		cs.parse(buf)
	}
	if cs.table == nil {
		return
	}
	sortCol := -1
	if cs.sort.Column != "" {
		sortCol = csvColOf(cs.sort.Column)
	}
	key := fmt.Sprint(cs.at, cs.delim, sortCol, cs.sort.Descending, cs.filter)
	if cs.viewKey == key {
		return
	}
	// The chosen row stays chosen where it goes.
	was := cs.fileRow()
	cs.viewKey, cs.view = key, cs.table.View(cs.filter, sortCol, cs.sort.Descending)
	cs.row = max(0, min(cs.row, len(cs.view)-1))
	for i, r := range cs.view {
		if r == was {
			cs.row = i
		}
	}
	if cs.sel.Len() == 0 && len(cs.view) > 0 {
		cs.sel.Add(cs.view[cs.row])
	}
}

// fileRow is the chosen row as the file numbers it, 0 for none.
func (cs *csvEditState) fileRow() int {
	if cs.row < 0 || cs.row >= len(cs.view) {
		return 0
	}
	return cs.view[cs.row]
}

// choose makes one cell the chosen one.
func (cs *csvEditState) choose(buf *editor.Buffer, fileRow, col int) {
	cs.refresh(buf)
	cs.list.Cells = ui.ColumnRange{Cursor: csvColID(col), Anchor: csvColID(col)}
	for i, r := range cs.view {
		if r == fileRow {
			cs.row = i
			cs.sel.Clear()
			cs.sel.Add(r)
			cs.list.ScrollIntoView(i)
		}
	}
}

// target is the cell the bar edits.
func (cs *csvEditState) target() (row, col int) {
	col = max(0, min(csvColOf(cs.list.Cells.Cursor), cs.table.Cols()-1))
	if cs.head {
		return 0, col
	}
	return cs.fileRow(), col
}

// commit puts the bar's text in its cell.
func (cs *csvEditState) commit(buf *editor.Buffer) {
	if !cs.drafting {
		return
	}
	cs.drafting = false
	if cs.at != buf.Version() {
		cs.parse(buf)
	}
	if cs.table != nil {
		cs.apply(buf, cs.table.SetCells(editorx.CSVEdit{Row: cs.draftRow, Col: cs.draftCol, Value: cs.draft}))
	}
}

// apply makes the file text.
func (cs *csvEditState) apply(buf *editor.Buffer, text string) {
	applyText(buf, text)
	cs.refresh(buf)
}

// chosen is the block of cells chosen, as rows and columns of the file in
// the order shown.
func (cs *csvEditState) chosen() (rows, cols []int) {
	for _, r := range cs.view {
		if cs.sel.Has(r) {
			rows = append(rows, r)
		}
	}
	for _, id := range cs.list.SelectedColumns() {
		cols = append(cols, csvColOf(id))
	}
	if len(cols) == 0 && cs.table.Cols() > 0 {
		_, col := cs.target()
		cols = []int{col}
	}
	return rows, cols
}

func (cs *csvEditState) copy() string {
	rows, cols := cs.chosen()
	out := make([][]string, len(rows))
	for i, r := range rows {
		for _, col := range cols {
			out[i] = append(out[i], cs.table.Cell(r, col))
		}
	}
	return editorx.ClipboardText(out)
}

func (cs *csvEditState) clear(buf *editor.Buffer) {
	rows, cols := cs.chosen()
	var edits []editorx.CSVEdit
	for _, r := range rows {
		for _, col := range cols {
			edits = append(edits, editorx.CSVEdit{Row: r, Col: col})
		}
	}
	cs.apply(buf, cs.table.SetCells(edits...))
}

// paste puts cells from the top left of the chosen block on, or one cell in
// all of it, and returns how many had no place.
func (cs *csvEditState) paste(buf *editor.Buffer, text string) (lost int) {
	rows, cols := cs.chosen()
	cells := editorx.ParseClipboard(text)
	if text == "" || len(rows) == 0 || len(cols) == 0 || len(cells) == 0 {
		return 0
	}
	var edits []editorx.CSVEdit
	if len(cells) == 1 && len(cells[0]) == 1 {
		for _, r := range rows {
			for _, col := range cols {
				edits = append(edits, editorx.CSVEdit{Row: r, Col: col, Value: cells[0][0]})
			}
		}
		cs.apply(buf, cs.table.SetCells(edits...))
		return 0
	}
	at := 0
	for i, r := range cs.view {
		if r == rows[0] {
			at = i
		}
	}
	for i, line := range cells {
		for j, v := range line {
			if at+i >= len(cs.view) || cols[0]+j >= cs.table.Cols() {
				lost++
				continue
			}
			edits = append(edits, editorx.CSVEdit{Row: cs.view[at+i], Col: cols[0] + j, Value: v})
		}
	}
	cs.apply(buf, cs.table.SetCells(edits...))
	return lost
}

func (cs *csvEditState) insertRow(buf *editor.Buffer, at int) {
	cs.commit(buf)
	_, col := cs.target()
	cs.apply(buf, cs.table.InsertRow(at))
	cs.choose(buf, min(at, cs.table.Rows()-1), col)
}

func (cs *csvEditState) deleteRows(buf *editor.Buffer) {
	cs.commit(buf)
	rows, _ := cs.chosen()
	cs.sel.Clear()
	cs.apply(buf, cs.table.DeleteRows(rows...))
}

func (cs *csvEditState) insertCol(buf *editor.Buffer, at int) {
	cs.commit(buf)
	cs.sort = ui.SortOrder{}
	cs.apply(buf, cs.table.InsertCol(at, fmt.Sprintf("列 %d", at+1)))
	cs.choose(buf, cs.fileRow(), at)
}

func (cs *csvEditState) deleteCols(buf *editor.Buffer, cols ...int) {
	cs.commit(buf)
	cs.sort = ui.SortOrder{}
	cs.apply(buf, cs.table.DeleteCols(cols...))
	if cs.table != nil {
		cs.choose(buf, cs.fileRow(), min(cols[0], cs.table.Cols()-1))
	}
}

func (cs *csvEditState) moveCol(buf *editor.Buffer, from, by int) {
	cs.commit(buf)
	cs.sort = ui.SortOrder{}
	cs.apply(buf, cs.table.MoveCol(from, from+by))
	cs.choose(buf, cs.fileRow(), from+by)
}

func (cs *csvEditState) undo(buf *editor.Buffer, redo bool) {
	cs.drafting = false
	if redo {
		buf.Redo()
	} else {
		buf.Undo()
	}
	cs.refresh(buf)
}

func csvColTitle(t *editorx.CSVTable, col int) string {
	if name := t.Cell(0, col); name != "" {
		return editorx.Clip(name, 60)
	}
	return fmt.Sprintf(tx("列 %d"), col+1)
}

// csvToolbar switches between the table and its source, and holds what the
// table can do.
func (s *Shell) csvToolbar(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	cs, buf := e.csvEdit, e.buf
	ui.Row(c).Key("csv-toolbar").Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		mode := 1
		if cs.tableMode {
			mode = 0
		}
		if segmentPick(c, pal, "csv-mode", tx("CSV 编辑模式"), &mode, tx("表格"), tx("源码")) {
			cs.commit(buf)
			cs.tableMode = mode == 0
			e.autofocus = true
		}
		if !cs.tableMode {
			return
		}
		cs.refresh(buf)
		if cs.table == nil {
			return
		}
		if e.tight {
			textField(c.Key("csv-filter"), pal, &cs.filter, btnS, true).Width(72).Grow(1).MinWidth(0).Placeholder(tx("筛选…"))
			smallButton(c, btnGhost, tx("工具")).PopoverMenuButton(func(m *ui.Menu) { cs.moreMenu(m, buf) })
			return
		}
		textField(c.Key("csv-filter"), pal, &cs.filter, btnS, true).Width(140).Placeholder(tx("筛选行…"))
		cur, labels := 0, make([]string, len(csvDelims))
		for i, d := range csvDelims {
			if labels[i] = tx(d.label); d.r == cs.delim {
				cur = i
			}
		}
		if segmentPick(c, pal, "csv-delim", tx("分隔符"), &cur, labels...) {
			cs.setDelimiter(buf, csvDelims[cur].r)
			if cs.table == nil {
				return
			}
		}
		row, col := cs.target()
		if smallButton(c, btnGhost, tx("+ 行")).Tooltip(tx("在选中行下方插入一行")).Clicked() {
			cs.addRow(buf)
		}
		if smallUsableButton(c, btnGhost, tx("删行"), cs.sel.Len() > 0 && row > 0).Tooltip(tx("删除选中的行，可以撤销")).Clicked() {
			cs.deleteRows(buf)
		}
		if smallButton(c, btnGhost, tx("+ 列")).Tooltip(tx("在选中列右侧插入一列")).Clicked() {
			cs.insertCol(buf, min(col+1, cs.table.Cols()))
		}
		if smallUsableButton(c, btnGhost, tx("删列"), cs.table != nil && cs.table.Cols() > 1).Tooltip(tx("删除选中的列，可以撤销")).Clicked() {
			_, cols := cs.chosen()
			cs.deleteCols(buf, cols...)
		}
		if smallUsableButton(c, btnGhost, tx("撤销"), buf.CanUndo()).Tooltip(withKey(tx("撤销"), "Z")).Clicked() {
			cs.undo(buf, false)
		}
		if smallUsableButton(c, btnGhost, tx("重做"), buf.CanRedo()).Clicked() {
			cs.undo(buf, true)
		}
		if cs.sort.Column != "" && smallButton(c, btnGhost, tx("清除排序")).Clicked() {
			cs.sort = ui.SortOrder{}
		}
	})
}

var csvDelims = []struct {
	label string
	r     rune
}{{"自动", 0}, {"逗号", ','}, {"Tab", '\t'}, {"分号", ';'}}

func (cs *csvEditState) setDelimiter(buf *editor.Buffer, r rune) {
	cs.commit(buf)
	cs.delim, cs.sort = r, ui.SortOrder{}
	cs.parse(buf)
	cs.refresh(buf)
}

// addRow adds a row under the chosen one, or at the end.
func (cs *csvEditState) addRow(buf *editor.Buffer) {
	at := cs.table.Rows()
	if row, _ := cs.target(); row > 0 {
		at = row + 1
	}
	cs.insertRow(buf, at)
}

// moreMenu is the toolbar of a narrow panel.
func (cs *csvEditState) moreMenu(m *ui.Menu, buf *editor.Buffer) {
	if cs.table == nil {
		return
	}
	row, col := cs.target()
	switch {
	case m.Item(tx("在下方插入行")).Chosen():
		cs.addRow(buf)
	case m.Item(tx("在右侧插入列")).Chosen():
		cs.insertCol(buf, min(col+1, cs.table.Cols()))
	case m.Item(tx("删除选中的行")).Disabled(cs.sel.Len() == 0 || row == 0).Chosen():
		cs.deleteRows(buf)
	case m.Item(tx("删除选中的列")).Disabled(cs.table.Cols() < 2).Chosen():
		_, cols := cs.chosen()
		cs.deleteCols(buf, cols...)
	}
	m.Separator()
	if m.Item(tx("撤销")).Disabled(!buf.CanUndo()).Chosen() {
		cs.undo(buf, false)
	}
	if m.Item(tx("重做")).Disabled(!buf.CanRedo()).Chosen() {
		cs.undo(buf, true)
	}
	if m.Item(tx("清除排序")).Disabled(cs.sort.Column == "").Chosen() {
		cs.sort = ui.SortOrder{}
	}
	m.Submenu(tx("分隔符"), func(m *ui.Menu) {
		for _, d := range csvDelims {
			if m.Item(tx(d.label)).Radio(d.r == cs.delim).Chosen() {
				cs.setDelimiter(buf, d.r)
			}
		}
	})
}

// csvTableBody is the table: the cell chosen in a bar over it, the rows, and
// what the file is under them.
func (s *Shell) csvTableBody(c *ui.Context, pal *palette, e *fileEdit) {
	cs, buf := e.csvEdit, e.buf
	t := c.Theme()
	cs.refresh(buf)
	if cs.table == nil {
		ui.Column(c).Grow(1).Padding(24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(tx("没法按表格打开：%s"), cs.err)).FontSize(13).TextColor(t.TextMuted)
			if smallButton(c, btnSecondary, tx("用源码编辑")).Clicked() {
				cs.tableMode = false
			}
		})
		return
	}
	s.csvCellBar(c, pal, e)
	if cs.table == nil {
		return
	}
	tb := cs.table
	cols := make([]ui.TableColumn, 0, tb.Cols()+1)
	cols = append(cols, ui.TableColumn{Title: "#", ID: "row", Width: 48, Fixed: true, RowHeader: true, Align: ui.End})
	for i := range tb.Cols() {
		cols = append(cols, ui.TableColumn{Title: csvColTitle(tb, i), ID: csvColID(i), Width: 148, MinWidth: 48, Sortable: true})
	}
	cs.list.HeaderMenu = func(m *ui.Menu, col int) {
		if col > 0 {
			cs.columnMenu(m, buf, col-1)
		}
	}
	cs.list.CellMenu = func(m *ui.Menu, row, col int) {
		if row >= len(cs.view) {
			return
		}
		r := cs.view[row]
		if m.Item(tx("在上方插入行")).Chosen() {
			cs.insertRow(buf, r)
		}
		if m.Item(tx("在下方插入行")).Chosen() {
			cs.insertRow(buf, r+1)
		}
		if m.Item(tx("删除选中的行")).Chosen() {
			cs.deleteRows(buf)
		}
		if col > 0 {
			m.Separator()
			cs.columnMenu(m, buf, col-1)
		}
	}
	table := ui.Table(c, &cs.list, cols, len(cs.view), func(row, col int) {
		if row >= len(cs.view) {
			return
		}
		if col == 0 {
			ui.Text(c, strconv.Itoa(cs.view[row])).FontSize(11).TextColor(pal.subtle)
			return
		}
		ui.Text(c, editorx.Clip(editorx.FirstLine(tb.Cell(cs.view[row], col-1)), 200)).FontSize(12.5).SingleLine().Ellipsis("…")
	}).ItemKey(func(i int) any { return cs.view[i] }).Grow(1).MinHeight(0)
	if e.autofocus {
		table.Focus()
		e.autofocus = false
	}
	if table.Changed() {
		cs.head = false
	}
	if table.Submitted() {
		cs.focusBar = true
	}
	switch {
	case table.Shortcut(ui.Cmd, ui.KeyC):
		c.Services().WriteClipboard(cs.copy())
	case table.Shortcut(ui.Cmd, ui.KeyX):
		c.Services().WriteClipboard(cs.copy())
		cs.clear(buf)
	case table.Shortcut(ui.Cmd, ui.KeyV):
		if n := cs.paste(buf, c.Services().ReadClipboard()); n > 0 {
			e.setStatus(fmt.Sprintf(tx("有 %d 个单元格超出表格，没有粘贴"), n))
		}
	case table.Shortcut(0, ui.KeyDelete), table.Shortcut(0, ui.KeyBackspace):
		cs.clear(buf)
	case table.Shortcut(ui.Cmd, ui.KeyZ):
		cs.undo(buf, false)
	case table.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ), table.Shortcut(ui.Cmd, ui.KeyY):
		cs.undo(buf, true)
	}
	if cs.table == nil {
		return
	}

	ui.Row(c).Height(28).Shrink(0).Padding(0, 12).Gap(12).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		delim := map[rune]string{',': tx("逗号"), '\t': tx("制表符"), ';': tx("分号")}[cs.table.Delimiter]
		ui.Text(c, fmt.Sprintf(tx("共 %d 行 · %d 列 · 分隔符：%s"), max(0, cs.table.Rows()-1), cs.table.Cols(), delim)).
			FontSize(11.5).TextColor(t.TextMuted)
		if cs.filter != "" {
			ui.Text(c, fmt.Sprintf(tx("匹配 %d 行"), len(cs.view))).FontSize(11.5).TextColor(pal.link)
		}
		if cs.filter != "" || cs.sort.Column != "" {
			ui.Text(c, tx("筛选和排序只影响显示，文件里的行序不变")).FontSize(11.5).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		}
		ui.Spacer(c)
		s.editNote(c, pal, e)
	})
}

func (cs *csvEditState) columnMenu(m *ui.Menu, buf *editor.Buffer, col int) {
	if m.Item(tx("修改列名")).Chosen() {
		cs.commit(buf)
		cs.list.Cells = ui.ColumnRange{Cursor: csvColID(col), Anchor: csvColID(col)}
		cs.head, cs.focusBar = true, true
	}
	if m.Item(tx("在左侧插入列")).Chosen() {
		cs.insertCol(buf, col)
	}
	if m.Item(tx("在右侧插入列")).Chosen() {
		cs.insertCol(buf, col+1)
	}
	if m.Item(tx("左移一列")).Disabled(col == 0).Chosen() {
		cs.moveCol(buf, col, -1)
	}
	if m.Item(tx("右移一列")).Disabled(col >= cs.table.Cols()-1).Chosen() {
		cs.moveCol(buf, col, 1)
	}
	if m.Item(tx("删除这一列")).Disabled(cs.table.Cols() < 2).Chosen() {
		cs.deleteCols(buf, col)
	}
}

// csvCellBar edits the chosen cell, as a spreadsheet's formula bar does.
func (s *Shell) csvCellBar(c *ui.Context, pal *palette, e *fileEdit) {
	cs, buf := e.csvEdit, e.buf
	if cs.table.Rows() == 0 {
		return
	}
	row, col := cs.target()
	if cs.drafting && (row != cs.draftRow || col != cs.draftCol) {
		cs.commit(buf) // another cell was chosen
		if cs.table == nil {
			return
		}
		row, col = cs.target()
	}
	if !cs.drafting {
		cs.draft, cs.draftRow, cs.draftCol = cs.table.Cell(row, col), row, col
	}
	ui.Row(c).Key("csv-cell-bar").Shrink(0).Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(pal.content).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		label := tx("列名")
		if row > 0 {
			label = fmt.Sprintf(tx("第 %d 行"), row)
		}
		ui.Text(c, label+" · "+csvColTitle(cs.table, col)).FontSize(12).FontWeight(600).TextColor(c.Theme().TextMuted).Shrink(0).MaxWidth(220).SingleLine().Ellipsis("…")
		in := textField(c.Key(fmt.Sprintf("csv-cell:%d:%d", row, col)), pal, &cs.draft, btnS, true).
			Grow(1).MinWidth(0).Placeholder(tx("输入内容，按 Enter 写入"))
		if cs.focusBar {
			in.Focus()
			cs.focusBar = false
		}
		if in.Changed() {
			cs.drafting = cs.draft != cs.table.Cell(row, col)
		}
		if in.Submitted() {
			cs.commit(buf)
			if cs.row+1 < len(cs.view) && !cs.head {
				cs.choose(buf, cs.view[cs.row+1], col)
			}
			e.autofocus = true
		}
	})
}

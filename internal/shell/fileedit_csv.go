package shell

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/editorx"
)

const maxCSVDisplayRows = 200

type csvEditState struct {
	tableMode  bool
	delimPref  string // "auto", "comma", "tab", "semi"
	table      *editorx.CSVTable
	parseErr   string
	bufVersion uint64

	filter  string
	sortCol int // -1 = unsorted
	sortAsc bool

	selRow   int
	selCol   int
	editing  bool
	draftVal string
}

func newCSVEditState(path, raw string) *csvEditState {
	st := &csvEditState{
		tableMode: true,
		delimPref: "auto",
		sortCol:   -1,
		sortAsc:   true,
	}
	st.reparse(path, raw, 0)
	return st
}

func (cs *csvEditState) chosenDelimiter(path, raw string) rune {
	switch cs.delimPref {
	case "comma":
		return ','
	case "tab":
		return '\t'
	case "semi":
		return ';'
	default:
		return editorx.DetectCSVDelimiter(path, raw)
	}
}

func (cs *csvEditState) reparse(path, raw string, ver uint64) {
	delim := cs.chosenDelimiter(path, raw)
	tbl, err := editorx.ParseCSV(raw, delim)
	if err != nil {
		cs.parseErr = err.Error()
		cs.table = nil
	} else {
		cs.parseErr = ""
		cs.table = tbl
	}
	cs.bufVersion = ver
	cs.editing = false
}

func (cs *csvEditState) syncToBuffer(buf *editor.Buffer) {
	if cs.table == nil || buf == nil {
		return
	}
	next := cs.table.Serialize()
	if next != buf.String() {
		buf.Edit(editor.Edit{Start: 0, End: buf.Len(), Text: next})
	}
	cs.bufVersion = buf.Version()
}

func (cs *csvEditState) commitActiveCell(buf *editor.Buffer) {
	if !cs.editing || cs.table == nil {
		return
	}
	cs.table.SetCell(cs.selRow, cs.selCol, cs.draftVal)
	cs.editing = false
	cs.syncToBuffer(buf)
}

func (cs *csvEditState) startEditCell(row, col int) {
	if cs.table == nil || row < 0 || row >= len(cs.table.Rows) || col < 0 || col >= cs.table.ColCount() {
		return
	}
	cs.selRow = row
	cs.selCol = col
	cs.draftVal = cs.table.Rows[row][col]
	cs.editing = true
}

// csvEditBody renders the interactive CSV/TSV table editor with toolbar,
// filtering, column sorting, inline cell editing, and row/column mutations.
func (s *Shell) csvEditBody(c *ui.Context, pal *palette, fp *filePreviewState, e *fileEdit) {
	cs := e.csvEdit
	if cs == nil {
		return
	}
	if cs.bufVersion != e.buf.Version() {
		cs.reparse(fp.path, e.buf.String(), e.buf.Version())
	}
	t := c.Theme()

	// Mode + CSV toolbar
	ui.Row(c).Key("csv-toolbar").Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().
		Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		modeCur := 0
		if !cs.tableMode {
			modeCur = 1
		}
		if segmentPick(c, pal, "csv-mode", "CSV 编辑模式", &modeCur, "表格", "源码") {
			if modeCur == 0 {
				cs.tableMode = true
				cs.reparse(fp.path, e.buf.String(), e.buf.Version())
			} else {
				cs.commitActiveCell(e.buf)
				cs.tableMode = false
				e.autofocus = true
			}
		}
		if !cs.tableMode {
			return
		}

		// Filter input
		textField(c, pal, &cs.filter, btnS, true).Key("csv-filter").Width(140).Placeholder("筛选行…")

		// Delimiter selector
		delimCur := 0
		switch cs.delimPref {
		case "comma":
			delimCur = 1
		case "tab":
			delimCur = 2
		case "semi":
			delimCur = 3
		}
		if segmentPick(c, pal, "csv-delim", "分隔符", &delimCur, "自动", "逗号", "Tab", "分号") {
			cs.commitActiveCell(e.buf)
			switch delimCur {
			case 1:
				cs.delimPref = "comma"
			case 2:
				cs.delimPref = "tab"
			case 3:
				cs.delimPref = "semi"
			default:
				cs.delimPref = "auto"
			}
			cs.reparse(fp.path, e.buf.String(), e.buf.Version())
		}

		if cs.table != nil {
			if smallButton(c, btnGhost, "+ 行").Tooltip("在选中行下方插入一行").Clicked() {
				cs.commitActiveCell(e.buf)
				at := max(1, cs.selRow+1)
				if at > len(cs.table.Rows) {
					at = len(cs.table.Rows)
				}
				cs.table.InsertRow(at)
				cs.selRow = at
				cs.syncToBuffer(e.buf)
			}
			if smallUsableButton(c, btnGhost, "删行", len(cs.table.Rows) > 1 && cs.selRow > 0).Tooltip("删除当前选中数据行").Clicked() {
				cs.commitActiveCell(e.buf)
				cs.table.DeleteRow(cs.selRow)
				if cs.selRow >= len(cs.table.Rows) {
					cs.selRow = len(cs.table.Rows) - 1
				}
				cs.syncToBuffer(e.buf)
			}
			if smallButton(c, btnGhost, "+ 列").Tooltip("在右侧插入新列").Clicked() {
				cs.commitActiveCell(e.buf)
				at := cs.selCol + 1
				if at > cs.table.ColCount() {
					at = cs.table.ColCount()
				}
				cs.table.InsertCol(at, "")
				cs.selCol = at
				cs.sortCol = -1
				cs.syncToBuffer(e.buf)
			}
			if smallUsableButton(c, btnGhost, "删列", cs.table.ColCount() > 1).Tooltip("删除当前选中列").Clicked() {
				cs.commitActiveCell(e.buf)
				cs.table.DeleteCol(cs.selCol)
				if cs.selCol >= cs.table.ColCount() {
					cs.selCol = cs.table.ColCount() - 1
				}
				cs.sortCol = -1
				cs.syncToBuffer(e.buf)
			}
			if cs.sortCol >= 0 {
				if smallButton(c, btnGhost, "清除排序").Clicked() {
					cs.sortCol = -1
				}
			}
		}
	})

	if !cs.tableMode {
		return
	}

	if cs.parseErr != "" || cs.table == nil {
		ui.Column(c).Grow(1).Padding(24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, "无法按表格解析 CSV："+cs.parseErr).FontSize(13).TextColor(t.Danger)
			if smallButton(c, btnSecondary, "切换到源码编辑").Clicked() {
				cs.tableMode = false
			}
		})
		return
	}

	tbl := cs.table
	cols := tbl.ColCount()
	if cs.selRow >= len(tbl.Rows) {
		cs.selRow = max(0, len(tbl.Rows)-1)
	}
	if cs.selCol >= cols {
		cs.selCol = max(0, cols-1)
	}

	// Active cell editor bar (formula-bar style) so editing works reliably with
	// both keyboard and clicks, even for long values.
	ui.Row(c).Key("csv-cell-bar").Shrink(0).Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(pal.content).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
		colName := fmt.Sprintf("列 %d", cs.selCol+1)
		if len(tbl.Rows) > 0 && cs.selCol < len(tbl.Rows[0]) && tbl.Rows[0][cs.selCol] != "" {
			colName = tbl.Rows[0][cs.selCol]
		}
		rowLabel := "表头"
		if cs.selRow > 0 {
			rowLabel = fmt.Sprintf("第 %d 行", cs.selRow)
		}
		ui.Text(c, fmt.Sprintf("%s · %s", rowLabel, colName)).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
		if !cs.editing {
			cs.draftVal = tbl.Rows[cs.selRow][cs.selCol]
		}
		in := textField(c, pal, &cs.draftVal, btnS, true).Key(fmt.Sprintf("csv-cell-input:%d:%d", cs.selRow, cs.selCol)).
			Grow(1).MinWidth(0).Placeholder("编辑单元格内容…")
		if in.Changed() {
			cs.editing = true
			tbl.SetCell(cs.selRow, cs.selCol, cs.draftVal)
			cs.syncToBuffer(e.buf)
		}
		if in.Submitted() {
			cs.commitActiveCell(e.buf)
		}
	})

	// Table grid
	visibleRows := tbl.FilterDataRows(cs.filter, cs.sortCol, cs.sortAsc)
	truncated := false
	if len(visibleRows) > maxCSVDisplayRows {
		visibleRows = visibleRows[:maxCSVDisplayRows]
		truncated = true
	}

	const cellW float32 = 148
	const rowNumW float32 = 44

	ui.Scroll(c).Key("csv-grid-scroll").Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).MinWidth(rowNumW + float32(cols)*cellW).Children(func() {
			// Header row (row 0)
			ui.Row(c).Key("csv-header").Height(32).AlignItems(ui.Center).
				Background(pal.card).BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
				ui.Row(c).Width(rowNumW).Shrink(0).Padding(0, 8).Justify(ui.End).Children(func() {
					ui.Text(c, "#").FontSize(11.5).TextColor(pal.subtle)
				})
				for ci := 0; ci < cols; ci++ {
					selected := cs.selRow == 0 && cs.selCol == ci
					hCell := ui.Row(c).Key(fmt.Sprintf("csv-h:%d", ci)).Width(cellW).Height(32).Shrink(0).
						Padding(0, 8).Gap(4).AlignItems(ui.Center).
						BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable()
					if selected {
						hCell.Background(pal.selected)
					} else if hCell.Hovered() {
						hCell.Background(pal.hover)
					}
					hCell.Children(func() {
						title := tbl.Rows[0][ci]
						if title == "" {
							title = fmt.Sprintf("列 %d", ci+1)
						}
						ui.Text(c, title).FontSize(12).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if cs.sortCol == ci {
							lbl := "升"
							if !cs.sortAsc {
								lbl = "降"
							}
							ui.Text(c, lbl).FontSize(10.5).TextColor(pal.link).Shrink(0)
						}
					})
					if hCell.Clicked() {
						if cs.selRow == 0 && cs.selCol == ci {
							// Second click toggles sort on this column.
							if cs.sortCol != ci {
								cs.sortCol = ci
								cs.sortAsc = true
							} else if cs.sortAsc {
								cs.sortAsc = false
							} else {
								cs.sortCol = -1
							}
						} else {
							cs.commitActiveCell(e.buf)
							cs.startEditCell(0, ci)
						}
					}
				}
			})

			// Data rows
			for di, srcRow := range visibleRows {
				ui.Row(c).Key(fmt.Sprintf("csv-r:%d:%d", di, srcRow)).Height(30).AlignItems(ui.Center).
					BorderWidth(0, 0, 1, 0).BorderColor(pal.hairline).Children(func() {
					ui.Row(c).Width(rowNumW).Shrink(0).Padding(0, 8).Justify(ui.End).Children(func() {
						ui.Text(c, fmt.Sprintf("%d", srcRow)).FontSize(11).TextColor(pal.subtle)
					})
					for ci := 0; ci < cols; ci++ {
						selected := cs.selRow == srcRow && cs.selCol == ci
						cell := ui.Row(c).Key(fmt.Sprintf("csv-c:%d:%d", srcRow, ci)).Width(cellW).Height(30).Shrink(0).
							Padding(0, 8).AlignItems(ui.Center).
							BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Cursor(ui.CursorPointer).Focusable()
						if selected {
							cell.Background(pal.selected)
						} else if cell.Hovered() {
							cell.Background(pal.hover)
						}
						cell.Children(func() {
							ui.Text(c, tbl.Rows[srcRow][ci]).FontSize(12.5).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if cell.Clicked() {
							cs.commitActiveCell(e.buf)
							cs.startEditCell(srcRow, ci)
						}
					}
				})
			}

			if truncated {
				ui.Row(c).Padding(8, 12).Children(func() {
					ui.Text(c, fmt.Sprintf("仅显示前 %d 行，可输入筛选词定位或切到源码编辑全部内容", maxCSVDisplayRows)).
						FontSize(12).TextColor(t.TextMuted)
				})
			}
		})
	})

	// CSV footer status bar
	delimName := "逗号"
	switch tbl.Delimiter {
	case '\t':
		delimName = "制表符"
	case ';':
		delimName = "分号"
	}
	ui.Row(c).Height(28).Shrink(0).Padding(0, 12).Gap(12).AlignItems(ui.Center).
		Background(pal.card).BorderWidth(1, 0, 0, 0).BorderColor(pal.hairline).Children(func() {
		ui.Text(c, fmt.Sprintf("共 %d 行 · %d 列 · 分隔符：%s", max(0, len(tbl.Rows)-1), cols, delimName)).
			FontSize(11.5).TextColor(t.TextMuted)
		if cs.filter != "" {
			ui.Text(c, fmt.Sprintf("匹配 %d 行", len(visibleRows))).FontSize(11.5).TextColor(pal.link)
		}
		ui.Spacer(c)
		if e.statusNote != "" {
			ui.Text(c, e.statusNote).FontSize(11.5).TextColor(t.TextMuted)
		}
	})
}

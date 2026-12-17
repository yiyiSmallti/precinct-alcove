package editorx

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxCSVTableBytes is the largest text edited as a table; larger ones
	// edit as source.
	MaxCSVTableBytes = 1 << 20
	maxCSVCells      = 1 << 20
	// MaxCSVColumns is how many columns a table shows.
	MaxCSVColumns = 200
)

// CSVTable is a CSV text read as rows, remembering where each record and
// field was: an edit rewrites the records it touches and leaves every other
// byte, with its quotes, spaces and short rows, as it was.
type CSVTable struct {
	Source    string
	Delimiter rune

	rows []csvRow
	cols int
}

type csvRow struct {
	start, end, next int // the record, and where the one after it starts
	cells            []csvCell
}

type csvCell struct {
	value string
	token string // the field as written, quotes and all
}

// CSVEdit sets one cell.
type CSVEdit struct {
	Row, Col int
	Value    string
}

// DetectCSVDelimiter guesses the delimiter: a .tsv's is the tab, else the one
// of comma, semicolon and tab that cuts the first records most evenly.
func DetectCSVDelimiter(file, text string) rune {
	if strings.EqualFold(filepath.Ext(file), ".tsv") {
		return '\t'
	}
	sample := text
	if len(sample) > 64<<10 {
		sample = sample[:64<<10]
		if i := strings.LastIndexByte(sample, '\n'); i > 0 {
			sample = sample[:i]
		}
	}
	best, score := ',', 0
	for _, d := range []rune{',', ';', '\t'} {
		t, _ := parseCSV(sample, d, 20)
		if len(t.rows) == 0 || len(t.rows[0].cells) < 2 {
			continue
		}
		n := 0
		for _, r := range t.rows {
			if len(r.cells) == len(t.rows[0].cells) {
				n++
			}
		}
		if s := n*1000/len(t.rows)*100 + min(99, len(t.rows[0].cells)); s > score {
			best, score = d, s
		}
	}
	return best
}

// ParseCSV reads text as a table.
func ParseCSV(text string, delim rune) (*CSVTable, error) {
	if len(text) > MaxCSVTableBytes {
		return nil, errors.New("文件超过 1 MiB，请用源码编辑")
	}
	return parseCSV(text, delim, 0)
}

// parseCSV reads up to maxRows records, all of them for 0.
func parseCSV(text string, delim rune, maxRows int) (*CSVTable, error) {
	t := &CSVTable{Source: text, Delimiter: delim}
	d := byte(delim)
	i := 0
	if strings.HasPrefix(text, "\uFEFF") {
		i = len("\uFEFF")
	}
	cells := 0
	for i < len(text) && (maxRows == 0 || len(t.rows) < maxRows) {
		row := csvRow{start: i}
		for {
			from := i
			var value string
			if i < len(text) && text[i] == '"' {
				var b strings.Builder
				i++
				closed := false
				for i < len(text) {
					j := strings.IndexByte(text[i:], '"')
					if j < 0 {
						break
					}
					b.WriteString(text[i : i+j])
					i += j + 1
					if i < len(text) && text[i] == '"' {
						b.WriteByte('"')
						i++
						continue
					}
					closed = true
					break
				}
				if !closed {
					return t, fmt.Errorf("第 %d 行的引号没有闭合", len(t.rows)+1)
				}
				// What follows the closing quote belongs to the field.
				rest := i
				for i < len(text) && text[i] != d && text[i] != '\n' {
					i++
				}
				b.WriteString(strings.TrimSuffix(text[rest:i], "\r"))
				value = b.String()
			} else {
				for i < len(text) && text[i] != d && text[i] != '\n' {
					i++
				}
				value = text[from:i]
				if i == len(text) || text[i] == '\n' {
					value = strings.TrimSuffix(value, "\r")
				}
			}
			end := i
			if (i == len(text) || text[i] == '\n') && end > from && text[end-1] == '\r' {
				end--
			}
			row.cells = append(row.cells, csvCell{value, text[from:end]})
			if cells++; cells > maxCSVCells {
				return t, errors.New("单元格太多，请用源码编辑")
			}
			row.end = end
			if i < len(text) && text[i] == d {
				i++
				continue
			}
			if i < len(text) {
				i++ // the newline
			}
			break
		}
		row.next = i
		t.cols = max(t.cols, len(row.cells))
		t.rows = append(t.rows, row)
	}
	return t, nil
}

// Rows and Cols are the table's size, the header among the rows.
func (t *CSVTable) Rows() int { return len(t.rows) }
func (t *CSVTable) Cols() int { return t.cols }

// Cell is a cell's value, "" past the end of a short row.
func (t *CSVTable) Cell(row, col int) string {
	if row < 0 || row >= len(t.rows) || col < 0 || col >= len(t.rows[row].cells) {
		return ""
	}
	return t.rows[row].cells[col].value
}

// SetCells is the text with some cells set.
func (t *CSVTable) SetCells(edits ...CSVEdit) string {
	changed := map[int][]csvCell{}
	for _, e := range edits {
		if e.Row < 0 || e.Row >= len(t.rows) || e.Col < 0 || e.Col >= t.cols || t.Cell(e.Row, e.Col) == e.Value {
			continue
		}
		cells, ok := changed[e.Row]
		if !ok {
			cells = slices.Clone(t.rows[e.Row].cells)
		}
		for len(cells) <= e.Col {
			cells = append(cells, csvCell{})
		}
		quoted := strings.HasPrefix(cells[e.Col].token, `"`)
		cells[e.Col] = csvCell{e.Value, t.token(e.Value, quoted)}
		changed[e.Row] = cells
	}
	return t.rewrite(func(i int, r csvRow) []csvCell { return changed[i] })
}

// rewrite is the text with the records change returns cells for replaced.
func (t *CSVTable) rewrite(change func(int, csvRow) []csvCell) string {
	var b strings.Builder
	at := 0
	for i, r := range t.rows {
		cells := change(i, r)
		if cells == nil {
			continue
		}
		b.WriteString(t.Source[at:r.start])
		b.WriteString(t.record(cells))
		at = r.end
	}
	b.WriteString(t.Source[at:])
	return b.String()
}

func (t *CSVTable) record(cells []csvCell) string {
	if len(cells) == 1 && cells[0].token == "" {
		return `""` // a bare empty line would read as no record in other tools
	}
	tokens := make([]string, len(cells))
	for i, c := range cells {
		tokens[i] = c.token
	}
	return strings.Join(tokens, string(t.Delimiter))
}

func (t *CSVTable) token(v string, quoted bool) string {
	if quoted || strings.ContainsAny(v, "\"\r\n") || strings.ContainsRune(v, t.Delimiter) || strings.HasPrefix(v, "\uFEFF") {
		return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
	}
	return v
}

// InsertRow is the text with a blank row before row at; at Rows, after the
// last.
func (t *CSVTable) InsertRow(at int) string {
	at = max(0, min(at, len(t.rows)))
	blank := t.record(make([]csvCell, max(1, t.cols)))
	if at < len(t.rows) {
		p := t.rows[at].start
		return t.Source[:p] + blank + "\n" + t.Source[p:]
	}
	if t.Source == "" || strings.HasSuffix(t.Source, "\n") {
		return t.Source + blank + "\n"
	}
	return t.Source + "\n" + blank
}

// DeleteRows is the text without some rows.
func (t *CSVTable) DeleteRows(rows ...int) string {
	var b strings.Builder
	at := 0
	for i, r := range t.rows {
		if slices.Contains(rows, i) {
			b.WriteString(t.Source[at:r.start])
			at = r.next
		}
	}
	b.WriteString(t.Source[at:])
	return b.String()
}

// InsertCol is the text with a column before column at, named label in the
// header.
func (t *CSVTable) InsertCol(at int, label string) string {
	at = max(0, min(at, t.cols))
	return t.rewrite(func(i int, r csvRow) []csvCell {
		cells := t.full(r)
		var c csvCell
		if i == 0 {
			c = csvCell{label, t.token(label, false)}
		}
		return slices.Insert(cells, at, c)
	})
}

// DeleteCols is the text without some columns; the last one stays.
func (t *CSVTable) DeleteCols(cols ...int) string {
	keep := 0
	for c := range t.cols {
		if !slices.Contains(cols, c) {
			keep++
		}
	}
	if keep == 0 {
		return t.Source
	}
	return t.rewrite(func(_ int, r csvRow) []csvCell {
		out := []csvCell{}
		for i, c := range t.full(r) {
			if !slices.Contains(cols, i) {
				out = append(out, c)
			}
		}
		return out
	})
}

// MoveCol is the text with column from moved to where column to is.
func (t *CSVTable) MoveCol(from, to int) string {
	if from == to || from < 0 || to < 0 || from >= t.cols || to >= t.cols {
		return t.Source
	}
	return t.rewrite(func(_ int, r csvRow) []csvCell {
		cells := t.full(r)
		c := cells[from]
		return slices.Insert(slices.Delete(cells, from, from+1), to, c)
	})
}

// full is a row's cells with the ones a short row lacks.
func (t *CSVTable) full(r csvRow) []csvCell {
	cells := make([]csvCell, max(t.cols, len(r.cells)))
	copy(cells, r.cells)
	return cells
}

// View is the data rows (from 1) with query in a cell, in the file's order or
// sorted by column sortCol (-1 for none). The file's own order never changes.
func (t *CSVTable) View(query string, sortCol int, desc bool) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	rows := []int{}
	for i := 1; i < len(t.rows); i++ {
		if q == "" || slices.ContainsFunc(t.rows[i].cells, func(c csvCell) bool { return strings.Contains(strings.ToLower(c.value), q) }) {
			rows = append(rows, i)
		}
	}
	if sortCol < 0 || sortCol >= t.cols {
		return rows
	}
	type key struct {
		text  string
		num   float64
		isNum bool
	}
	keys := make(map[int]key, len(rows))
	for _, r := range rows {
		v := strings.TrimSpace(t.Cell(r, sortCol))
		n, err := strconv.ParseFloat(v, 64)
		keys[r] = key{strings.ToLower(v), n, err == nil && n == n}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := keys[rows[i]], keys[rows[j]]
		// Blank cells stay last either way.
		if (a.text == "") != (b.text == "") {
			return b.text == ""
		}
		var c int
		switch {
		case a.isNum && b.isNum:
			c = cmp.Compare(a.num, b.num)
		case a.isNum != b.isNum:
			c = 1
			if a.isNum {
				c = -1
			}
		default:
			c = strings.Compare(a.text, b.text)
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
	return rows
}

// ParseClipboard is text copied from a spreadsheet as rows of cells.
func ParseClipboard(text string) [][]string {
	t, err := parseCSV(strings.ReplaceAll(text, "\r\n", "\n"), '\t', 0)
	if err != nil {
		return [][]string{{text}}
	}
	out := make([][]string, len(t.rows))
	for i, r := range t.rows {
		for _, c := range r.cells {
			out[i] = append(out[i], c.value)
		}
	}
	return out
}

// ClipboardText is rows of cells as a spreadsheet pastes them.
func ClipboardText(rows [][]string) string {
	t := &CSVTable{Delimiter: '\t'}
	lines := make([]string, len(rows))
	for i, r := range rows {
		cells := make([]string, len(r))
		for j, v := range r {
			cells[j] = t.token(v, false)
		}
		lines[i] = strings.Join(cells, "\t")
	}
	return strings.Join(lines, "\n")
}

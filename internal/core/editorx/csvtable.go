package editorx

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// CSVTable holds an editable CSV/TSV document with uniform column widths.
type CSVTable struct {
	Delimiter  rune
	LineEnding string
	Rows       [][]string
}

// DetectCSVDelimiter guesses the delimiter from path extension and content.
func DetectCSVDelimiter(filePath, text string) rune {
	if strings.ToLower(filepath.Ext(filePath)) == ".tsv" {
		return '\t'
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var sample []string
	for _, ln := range lines {
		if strings.TrimSpace(ln) != "" {
			sample = append(sample, ln)
			if len(sample) >= 5 {
				break
			}
		}
	}
	if len(sample) == 0 {
		return ','
	}
	best := ','
	bestScore := -1
	for _, cand := range []rune{',', '\t', ';'} {
		s := string(cand)
		first := strings.Count(sample[0], s)
		if first == 0 {
			continue
		}
		consistent := 0
		for _, ln := range sample {
			if strings.Count(ln, s) == first {
				consistent++
			}
		}
		score := consistent*100 + first
		if score > bestScore {
			bestScore = score
			best = cand
		}
	}
	return best
}

// ParseCSV parses text into a uniform-width CSVTable.
func ParseCSV(text string, delim rune) (*CSVTable, error) {
	if delim == 0 {
		delim = ','
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	clean := strings.TrimPrefix(text, "\uFEFF")
	r := csv.NewReader(strings.NewReader(clean))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var rows [][]string
	maxCols := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(rec) > maxCols {
			maxCols = len(rec)
		}
		rows = append(rows, rec)
	}
	if len(rows) == 0 {
		rows = [][]string{{""}}
		maxCols = 1
	}
	for i := range rows {
		if len(rows[i]) < maxCols {
			padded := make([]string, maxCols)
			copy(padded, rows[i])
			rows[i] = padded
		}
	}
	return &CSVTable{
		Delimiter:  delim,
		LineEnding: eol,
		Rows:       rows,
	}, nil
}

// ColCount returns the number of columns in the table.
func (t *CSVTable) ColCount() int {
	if len(t.Rows) == 0 {
		return 0
	}
	return len(t.Rows[0])
}

// SetCell updates the value at (row, col), expanding if needed.
func (t *CSVTable) SetCell(row, col int, value string) {
	if row < 0 || col < 0 || row >= len(t.Rows) || col >= t.ColCount() {
		return
	}
	t.Rows[row][col] = value
}

// InsertRow inserts a blank row at index at (clamped to [0, len(Rows)]).
func (t *CSVTable) InsertRow(at int) {
	if at < 0 {
		at = 0
	}
	if at > len(t.Rows) {
		at = len(t.Rows)
	}
	cols := max(1, t.ColCount())
	blank := make([]string, cols)
	t.Rows = append(t.Rows, nil)
	copy(t.Rows[at+1:], t.Rows[at:])
	t.Rows[at] = blank
}

// DeleteRow deletes the row at index idx (keeps at least 1 row).
func (t *CSVTable) DeleteRow(idx int) {
	if idx < 0 || idx >= len(t.Rows) || len(t.Rows) <= 1 {
		return
	}
	t.Rows = append(t.Rows[:idx], t.Rows[idx+1:]...)
}

// InsertCol inserts a new column at index at with header label.
func (t *CSVTable) InsertCol(at int, header string) {
	cols := t.ColCount()
	if at < 0 {
		at = 0
	}
	if at > cols {
		at = cols
	}
	if header == "" {
		header = fmt.Sprintf("列 %d", cols+1)
	}
	for r := range t.Rows {
		row := make([]string, cols+1)
		copy(row[:at], t.Rows[r][:at])
		if r == 0 {
			row[at] = header
		}
		copy(row[at+1:], t.Rows[r][at:])
		t.Rows[r] = row
	}
}

// DeleteCol deletes column idx (keeps at least 1 column).
func (t *CSVTable) DeleteCol(idx int) {
	cols := t.ColCount()
	if idx < 0 || idx >= cols || cols <= 1 {
		return
	}
	for r := range t.Rows {
		t.Rows[r] = append(t.Rows[r][:idx], t.Rows[r][idx+1:]...)
	}
}

// FilterDataRows returns 1-based data row indices (skipping header row 0)
// matching query (case-insensitive substring in any column), optionally sorted
// by sortCol (when sortCol >= 0).
func (t *CSVTable) FilterDataRows(query string, sortCol int, asc bool) []int {
	if len(t.Rows) <= 1 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var idxs []int
	for r := 1; r < len(t.Rows); r++ {
		if q == "" {
			idxs = append(idxs, r)
			continue
		}
		for _, cell := range t.Rows[r] {
			if strings.Contains(strings.ToLower(cell), q) {
				idxs = append(idxs, r)
				break
			}
		}
	}
	if sortCol >= 0 && sortCol < t.ColCount() {
		sort.SliceStable(idxs, func(i, j int) bool {
			a := strings.TrimSpace(t.Rows[idxs[i]][sortCol])
			b := strings.TrimSpace(t.Rows[idxs[j]][sortCol])
			cmp := compareCSVCell(a, b)
			if asc {
				return cmp < 0
			}
			return cmp > 0
		})
	}
	return idxs
}

func compareCSVCell(a, b string) int {
	fa, ea := strconv.ParseFloat(a, 64)
	fb, eb := strconv.ParseFloat(b, 64)
	if ea == nil && eb == nil {
		if fa < fb {
			return -1
		}
		if fa > fb {
			return 1
		}
		return 0
	}
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}

// Serialize encodes the CSVTable back to CSV/TSV text with its delimiter and
// line ending.
func (t *CSVTable) Serialize() string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if t.Delimiter != 0 {
		w.Comma = t.Delimiter
	}
	w.UseCRLF = t.LineEnding == "\r\n"
	for _, row := range t.Rows {
		_ = w.Write(row)
	}
	w.Flush()
	return buf.String()
}

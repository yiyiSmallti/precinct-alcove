package editorx

import (
	"slices"
	"testing"
)

func TestCSVTable(t *testing.T) {
	parse := func(text string) *CSVTable {
		t.Helper()
		tb, err := ParseCSV(text, DetectCSVDelimiter("a.csv", text))
		if err != nil {
			t.Fatal(err)
		}
		return tb
	}
	src := "name,\"note\",n\n\"a\",\"x, \"\"y\"\"\",10\n  b ,two\n\nc,\"l1\nl2\",9"
	tb := parse(src)
	if tb.Cols() != 3 || tb.Cell(1, 1) != `x, "y"` || tb.Cell(2, 0) != "  b " || tb.Cell(2, 2) != "" {
		t.Fatalf("cells: %d cols, %q %q", tb.Cols(), tb.Cell(1, 1), tb.Cell(2, 0))
	}
	// One cell changes; every other byte stays as it was written.
	if got, want := tb.SetCells(CSVEdit{Row: 1, Col: 2, Value: "1,1"}), "name,\"note\",n\n\"a\",\"x, \"\"y\"\"\",\"1,1\"\n  b ,two\n\nc,\"l1\nl2\",9"; got != want {
		t.Errorf("SetCells: %q", got)
	}
	if got := tb.SetCells(CSVEdit{Row: 0, Col: 0, Value: "name"}); got != src {
		t.Errorf("setting a cell to itself changed the file: %q", got)
	}
	small := parse("a,b\n1,2\n3,4\n")
	for name, c := range map[string][2]string{
		"insert row":  {small.InsertRow(1), "a,b\n,\n1,2\n3,4\n"},
		"append row":  {small.InsertRow(3), "a,b\n1,2\n3,4\n,\n"},
		"delete rows": {small.DeleteRows(1, 2), "a,b\n"},
		"insert col":  {small.InsertCol(1, "x"), "a,x,b\n1,,2\n3,,4\n"},
		"delete col":  {small.DeleteCols(0), "b\n2\n4\n"},
		"last col":    {small.DeleteCols(0, 1), "a,b\n1,2\n3,4\n"},
		"move col":    {small.MoveCol(0, 1), "b,a\n2,1\n4,3\n"},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: %q, want %q", name, c[0], c[1])
		}
	}
	nums := parse("n,k\n10,b\n9,a\n,c\n")
	if got := nums.View("", 0, false); !slices.Equal(got, []int{2, 1, 3}) {
		t.Errorf("sorted by number: %v", got)
	}
	if got := nums.View("B", -1, false); !slices.Equal(got, []int{1}) {
		t.Errorf("filtered: %v", got)
	}
	if d := DetectCSVDelimiter("a.csv", "a;b\n1;2,5\n"); d != ';' {
		t.Errorf("delimiter %q", d)
	}
	rows := [][]string{{"a\tb", `q"`}, {"", "x\ny"}}
	if got := ParseClipboard(ClipboardText(rows)); !slices.EqualFunc(got, rows, slices.Equal) {
		t.Errorf("clipboard: %q", got)
	}
}

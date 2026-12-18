package shell

import (
	"fmt"
	"testing"
)

// TestTreeWindowResized: the file tree goes between the column and over the
// page as the window's width changes, with its rows.
func TestTreeWindowResized(t *testing.T) {
	files := map[string]string{}
	for i := range 100 {
		files[fmt.Sprintf("f%03d.txt", i)] = ""
	}
	s, tt, v, _ := treeWS(t, files)
	for _, w := range []int{1280, 1000, 1280, 760, 1280} {
		tt.SetSize(w, 860)
		tt.Frame()
		s.locked(func() { s.sideOf(v).float = true })
		tt.Frame()
		if !tt.HasText("f000.txt") || tt.HasText("f090.txt") {
			t.Fatalf("at %d wide: %v", w, tt.Texts())
		}
	}
}

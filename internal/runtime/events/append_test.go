package events

import (
	"strings"
	"testing"
)

// appendText must give exactly what concatenating (and cutting to the
// tail) did, whatever the deltas and whoever else sets the field.
func TestAppendTextMatchesConcat(t *testing.T) {
	s := NewSession("s1")
	pieces := []string{"a", "é", "漢字", "", "xyz\n", "🙂", strings.Repeat("b", 3000), "ß"}
	for _, max := range []int{0, 7, 64, 5000} {
		var field, want string
		for i := 0; i < 4000; i++ {
			p := pieces[(i*7+max)%len(pieces)]
			if i%997 == 0 {
				field, want = "reset by a final message", "reset by a final message"
			}
			want += p
			if max > 0 {
				want = Tail(want, max)
			}
			s.appendText(&field, p, max)
			if field != want {
				t.Fatalf("max %d step %d: got %d bytes, want %d", max, i, len(field), len(want))
			}
		}
	}
}

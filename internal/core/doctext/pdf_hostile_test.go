package doctext

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Files made to crash the reader, or to keep it busy or fill the memory.
func TestHostilePDFs(t *testing.T) {
	ranges := strings.Repeat("1 beginbfrange <00000000> <0000ffff> <0041> endbfrange\n", 4000)
	many := "BT /F 1 Tf " + strings.Repeat("(aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa) Tj ", 60000) + "ET"
	for name, file := range map[string]string{
		"length beyond int":  "1 0 obj << /Length 1e300 >> stream\nabc\nendstream endobj",
		"length infinite":    "1 0 obj << /Length inf >> stream\nabc\nendstream endobj",
		"offset beyond int":  "1 0 obj " + streamObj("/Type /ObjStm /N 1 /First 8", "5 1e300 (x)") + " endobj",
		"tree in itself":     "1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj 2 0 obj << /Type /Pages /Kids [2 0 R 2 0 R 2 0 R] >> endobj",
		"strings never end":  strings.Repeat("1 0 obj (", 400000),
		"streams never end":  strings.Repeat("1 0 obj <<>> stream ", 400000),
		"trailers never end": strings.Repeat("trailer << /A (", 400000),
		"deep arrays":        strings.Repeat("1 0 obj "+strings.Repeat("[", 100), 5000),
		"letters":            "1 0 obj << /Type /Page /Contents 3 0 R /Resources << /Font << /F << /ToUnicode 2 0 R >> >> >> >> endobj 2 0 obj " + streamObj("", ranges) + " endobj 3 0 obj " + streamObj("", many) + " endobj",
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			text, err := PDF([]byte("%PDF-1.7\n"+file), 1000)
			if took := time.Since(start); took > readingTime+5*time.Second {
				t.Fatalf("took %v", took)
			}
			if err == ErrBroken {
				t.Fatal("gave up or panicked")
			}
			if n := len([]rune(text)); n > 1000 {
				t.Fatal(fmt.Sprint(n, " runes"))
			}
		})
	}
}

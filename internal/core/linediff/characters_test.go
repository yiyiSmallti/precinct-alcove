package linediff

import (
	"strings"
	"testing"
)

func TestCharactersPreserveUnicodeAndLongPrefix(t *testing.T) {
	prefix := strings.Repeat("前", 900)
	a, b := Characters(prefix+"用户甲好呀", prefix+"用户乙好啊")
	for i, spans := range [][]Span{a, b} {
		var all, diff strings.Builder
		for _, s := range spans {
			all.WriteString(s.Text)
			if s.Changed {
				diff.WriteString(s.Text)
			}
		}
		if all.String() != prefix+[]string{"用户甲好呀", "用户乙好啊"}[i] || diff.String() != []string{"甲呀", "乙啊"}[i] {
			t.Fatal(spans)
		}
	}
}

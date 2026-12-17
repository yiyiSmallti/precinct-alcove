package speech

import "testing"

func TestRemoveFillerWords(t *testing.T) {
	for _, c := range []struct{ in, lang, want string }{
		{"嗯，我们明天见", "zh", "我们明天见"},
		{"呃，我想改一下这个函数", "auto", "我想改一下这个函数"},
		{"嗯哼这个词留着", "zh", "嗯哼这个词留着"},
		{"Um, open the file", "en", "Open the file"},
		{"the umbrella is here", "en", "the umbrella is here"},
		{"没有语气词", "auto", "没有语气词"},
	} {
		if got := RemoveFillerWords(c.in, c.lang, ""); got != c.want {
			t.Errorf("RemoveFillerWords(%q, %s) = %q, want %q", c.in, c.lang, got, c.want)
		}
	}
}

func TestApplyVocabulary(t *testing.T) {
	terms := []Term{{Term: "Alcove", HeardAs: "阿尔科夫"}, {Term: "US$1", HeardAs: "一美元"}, {Term: "GitHub"}}
	for in, want := range map[string]string{
		"打开阿尔科夫的设置":       "打开Alcove的设置",
		"一共一美元":           "一共US$1",
		"推到github上":       "推到GitHub上",
		"mygithubaccount": "mygithubaccount",
	} {
		if got := ApplyVocabulary(in, terms); got != want {
			t.Errorf("ApplyVocabulary(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInsertTranscript(t *testing.T) {
	for _, c := range []struct {
		draft, text string
		at          int
		want        string
		caret       int
	}{
		{"", "你好", 0, "你好", 2},
		{"fix", "the test", 3, "fix the test", 12},
		{"改一下", "这个函数", 3, "改一下这个函数", 7},
		{"ab cd", "xx", 2, "ab xx cd", 5},
		{"前后", "中", 1, "前中后", 2},
		{"end.", "Next", 4, "end. Next", 9},
		{"x", "y", 99, "x y", 3},
	} {
		got, caret := InsertTranscript(c.draft, c.text, c.at)
		if got != c.want || caret != c.caret {
			t.Errorf("InsertTranscript(%q, %q, %d) = %q, %d; want %q, %d", c.draft, c.text, c.at, got, caret, c.want, c.caret)
		}
	}
}

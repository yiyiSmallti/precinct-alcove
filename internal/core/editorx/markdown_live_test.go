package editorx

import (
	"strings"
	"testing"
)

const liveSample = "---\ntitle: x\n---\n\n# Title\n\nPara one\nline two\n\n- a\n- [ ] b\n  - nested\n\n  cont\n- [x] c\n\n1. x\n2. y\n\n> quote\n> more\n\n```go\ncode\n\nmore\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n[ref]: http://x\n\nSetext\n======\n\n[^1]: foot\n\nlast"

func blockTexts(src string, bs []LiveBlock) []string {
	var out []string
	for _, b := range bs {
		out = append(out, src[b.Start:b.End])
	}
	return out
}

func TestLiveBlocks(t *testing.T) {
	bs := LiveBlocks(liveSample)
	got := blockTexts(liveSample, bs)
	want := []string{
		"---\ntitle: x\n---",
		"# Title",
		"Para one\nline two",
		"- a",
		"- [ ] b\n  - nested\n\n  cont",
		"- [x] c",
		"1. x",
		"2. y",
		"> quote\n> more",
		"```go\ncode\n\nmore\n```",
		"| a | b |\n|---|---|\n| 1 | 2 |",
		"[ref]: http://x",
		"Setext\n======",
		"[^1]: foot",
		"last",
	}
	if strings.Join(got, "\n§\n") != strings.Join(want, "\n§\n") {
		t.Fatalf("blocks:\n%q\nwant\n%q", got, want)
	}
	if bs[0].Kind != LiveRaw || bs[11].Kind != LiveRaw {
		t.Fatalf("front matter and definitions should show as source: %+v", bs)
	}
	if bs[4].Kind != LiveTask || bs[4].Checked || bs[5].Kind != LiveTask || !bs[5].Checked {
		t.Fatalf("tasks: %+v %+v", bs[4], bs[5])
	}
	if got := LiveTaskText(liveSample, bs[4]); got != "b\n- nested\n\ncont" {
		t.Fatalf("task text %q", got)
	}
	if got := LiveTaskText(liveSample, bs[5]); got != "c" {
		t.Fatalf("task text %q", got)
	}
}

// Every line that is not blank is in exactly one block, the blocks in order.
func TestLiveBlocksCoverEveryLine(t *testing.T) {
	docs := []string{
		liveSample,
		"",
		"\n\n",
		"plain",
		"# a\npara right under\n- list right under\n",
		"   indented code?\n\n    real code\n    more\n",
		"- a\n\n  b\n\n- c\n",
		"<div>\nhtml\n</div>\n\nafter",
		"$$\nx\n$$\n",
		"---\nno close\n",
		"a\r\nb\r\n\r\n- [ ] t\r\n",
		"* [ ]\n* [x] done\n",
		"> - [ ] quoted task\n",
		"text\n***\nmore",
	}
	for _, src := range docs {
		bs := LiveBlocks(src)
		covered := make([]bool, len(src))
		prev := -1
		for _, b := range bs {
			if b.Start <= prev || b.End < b.Start || b.End > len(src) {
				t.Fatalf("%q: bad block %+v after %d", src, b, prev)
			}
			if b.Start > 0 && src[b.Start-1] != '\n' {
				t.Fatalf("%q: block %+v starts mid line", src, b)
			}
			if b.End < len(src) && src[b.End] != '\n' && src[b.End] != '\r' {
				t.Fatalf("%q: block %+v ends mid line", src, b)
			}
			for i := b.Start; i < b.End; i++ {
				covered[i] = true
			}
			prev = b.End
		}
		for p := 0; p < len(src); {
			e := lineEnd(src, p)
			if strings.TrimSpace(src[p:e]) != "" && !covered[p] {
				t.Fatalf("%q: line %q is in no block: %q", src, src[p:e], blockTexts(src, bs))
			}
			p = lineAfter(src, e)
		}
	}
}

func TestToggleTask(t *testing.T) {
	src := "- [ ] one\n* [X] two\n"
	bs := LiveBlocks(src)
	if len(bs) != 2 || bs[0].Kind != LiveTask || bs[1].Kind != LiveTask {
		t.Fatalf("blocks %+v", bs)
	}
	s, e, put := ToggleTask(src, bs[0])
	out := src[:s] + put + src[e:]
	if out != "- [x] one\n* [X] two\n" {
		t.Fatalf("toggle: %q", out)
	}
	s, e, put = ToggleTask(out, bs[1])
	out = out[:s] + put + out[e:]
	if out != "- [x] one\n* [ ] two\n" {
		t.Fatalf("toggle back: %q", out)
	}
}

func TestLiveReferences(t *testing.T) {
	src := "see [a][r]\n\n[r]: http://x \"t\"\n   [s]: /y\n[^1]: note\n    [code]: no\n"
	if got := LiveReferences(src); got != "[r]: http://x \"t\"\n[s]: /y\n" {
		t.Fatalf("references %q", got)
	}
}

func TestHeadingActions(t *testing.T) {
	out, s, e := ApplyMarkdownFormat("## old\nnext", 3, 3, HeadingAction(4))
	if out != "#### old\nnext" {
		t.Fatalf("h4: %q %d %d", out, s, e)
	}
	out, s, e = ApplyMarkdownFormat(out, 7, 7, HeadingAction(0))
	if out != "old\nnext" || s != 2 || e != 2 {
		t.Fatalf("paragraph: %q %d %d", out, s, e)
	}
	if out, _, _ = ApplyMarkdownFormat("plain", 0, 0, MDParagraph); out != "plain" {
		t.Fatalf("paragraph of a paragraph: %q", out)
	}
}

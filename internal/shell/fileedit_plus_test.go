package shell

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/publicweb"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/spell"
)

// wrongWords is a spell checker that knows a few wrong words.
type wrongWords struct {
	words   map[string]string
	learned []string
}

func (w *wrongWords) Check(text string, done func([]spell.Unit, error)) {
	var out []spell.Unit
	for word := range w.words {
		for from := 0; ; {
			i := strings.Index(text[from:], word)
			if i < 0 {
				break
			}
			out = append(out, spell.Unit{Start: len(utf16.Encode([]rune(text[:from+i]))), Len: len(word)})
			from += i + len(word)
		}
	}
	slices.SortFunc(out, func(a, b spell.Unit) int { return a.Start - b.Start })
	done(out, nil)
}
func (w *wrongWords) Suggest(word string) []string { return []string{w.words[word], word + "s"} }
func (w *wrongWords) Learn(word string) error {
	w.learned = append(w.learned, word)
	delete(w.words, word)
	return nil
}
func (w *wrongWords) Ignore(word string) error { delete(w.words, word); return nil }

func spellWith(s *Shell) *wrongWords {
	w := &wrongWords{words: map[string]string{"teh": "the", "wrld": "world"}}
	s.mu.Lock()
	s.writing.openSpell = func() (spell.System, error) { return w, nil }
	s.mu.Unlock()
	return w
}

// rested waits as the window's clock goes on, for what follows a pause in
// typing.
func rested(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	waitFor(t, tt, what, func() bool { tt.Advance(100 * time.Millisecond); return ok() })
}

func marks(s *Shell, fp *filePreviewState, source string) []editor.Diagnostic {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []editor.Diagnostic
	for _, d := range fp.edit.st.Diagnostics() {
		if d.Source == source {
			out = append(out, d)
		}
	}
	return out
}

func TestEditorSpelling(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{SpellCheck: true})
	w := spellWith(s)
	v, dir := editWS(t, s, tt, map[string]string{"a.md": "# 说明\n\nteh cat `teh code`\n", "b.txt": "teh\n"})
	fp := editFile(t, s, tt, v, dir, "a.md")
	rested(t, tt, "the mark of the wrong word", func() bool { return len(marks(s, fp, spellSource())) == 1 })
	d := marks(s, fp, spellSource())[0]
	s.mu.Lock()
	if got := fp.edit.buf.Snapshot().Slice(d.Start, d.End); got != "teh" || d.End > strings.Index(fp.edit.buf.String(), "`") {
		t.Fatalf("marked %q at %d", got, d.Start)
	}
	// Others' marks stay beside it.
	fp.edit.st.SetDiagnostics(fp.edit.buf.Version(), append(slices.Clone(fp.edit.st.Diagnostics()), editor.Diagnostic{Start: 0, End: 1, Source: "别人"}))
	fp.edit.st.Select(d.Start+1, d.Start+1)
	s.mu.Unlock()
	tt.Frame()

	caret, ok := tt.TextCaret()
	if !ok {
		t.Fatal("the editor has no caret")
	}
	tt.RightClickAt(caret.X+1, caret.Y+caret.H/2)
	if m := tt.Menu(); !slices.Contains(m, "the") || !slices.Contains(m, "加入词典") || !slices.Contains(m, "跳到定义") {
		t.Fatalf("menu on the word: %v", m)
	}
	if err := tt.ChooseMenuItem("the"); err != nil {
		t.Fatal(err)
	}
	rested(t, tt, "the word put right", func() bool {
		return strings.Contains(fp.edit.buf.String(), "\nthe cat") && len(marks(s, fp, spellSource())) == 0
	})
	if len(marks(s, fp, "别人")) != 1 {
		t.Fatal("the marks of others went with the word's")
	}

	// A word added to the dictionary is right from then on.
	put(s, fp, "a wrld apart\n")
	rested(t, tt, "the mark of the second word", func() bool { return len(marks(s, fp, spellSource())) == 1 })
	s.mu.Lock()
	fp.edit.st.Select(3, 3)
	s.mu.Unlock()
	tt.Frame()
	caret, _ = tt.TextCaret()
	tt.RightClickAt(caret.X+1, caret.Y+caret.H/2)
	if err := tt.ChooseMenuItem("加入词典"); err != nil {
		t.Fatalf("%v; %v", err, tt.Menu())
	}
	rested(t, tt, "no mark on a learned word", func() bool { return len(marks(s, fp, spellSource())) == 0 })
	if !slices.Equal(w.learned, []string{"wrld"}) {
		t.Fatalf("learned %v", w.learned)
	}

	// Turning it off takes the marks away.
	put(s, fp, "teh\n")
	rested(t, tt, "a mark again", func() bool { return len(marks(s, fp, spellSource())) == 1 })
	s.mu.Lock()
	s.saveEditorSettings(app.EditorSettings{})
	s.mu.Unlock()
	tt.Frame()
	if n := len(marks(s, fp, spellSource())); n != 0 {
		t.Fatalf("%d marks with the setting off", n)
	}
}

func TestSpellingOffByDefault(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	s.writing.openSpell = func() (spell.System, error) { t.Error("the checker was opened"); return nil, errors.New("no") }
	s.writing.links.read = func(context.Context, string) (publicweb.Preview, error) {
		t.Error("a page was read")
		return publicweb.Preview{}, nil
	}
	v, dir := editWS(t, s, tt, map[string]string{"a.md": "teh [x](https://example.com)\n"})
	fp := editFile(t, s, tt, v, dir, "a.md")
	tt.Frame()
	if fp.edit.mini.pic != nil || len(fp.edit.st.Diagnostics()) != 0 {
		t.Fatal("something showed without its setting")
	}
}

func TestComposerSpelling(t *testing.T) {
	for _, markdown := range []bool{false, true} {
		w := &wrongWords{words: map[string]string{"teh": "the"}}
		s := &Shell{}
		s.settings.Editor.SpellCheck = true
		s.writing.openSpell = func() (spell.System, error) { return w, nil }
		var ed chatEditor
		// Wrapped before the word, and a bold word before it on its row.
		text := "第一行\n" + strings.Repeat("some words ", 12) + "**bold** teh end"
		var drawn []ui.Rect
		var origin ui.Rect
		tt := ui.NewTester(func(c *ui.Context) {
			pal := s.palFor(c)
			pal.chat.markdown = markdown
			ui.Column(c).Padding(40, 20).Children(func() {
				area := bareArea(c, &text, composerFont, 2).Width(300).Label("消息")
				if markdown {
					area.TextRanges(markdownRanges(pal, c.Theme().Accent, text)...)
				}
				if focusInput == nil && !area.Focused() {
					area.Focus()
				}
				s.spellArea(c, pal, area, &text, &ed)
				if ed.setCaret {
					area.SetTextSelection(ed.caret, ed.caret)
					ed.setCaret = false
				}
				origin = area.LayoutBounds()
				ui.Box(c).Draw(func(p *ui.Painter, _ ui.Rect) {
					if len(ed.spell.run.words) == 1 {
						var ranges []ui.TextRange
						if markdown {
							ranges = markdownRanges(pal, c.Theme().Accent, text)
						}
						drawn = areaWordRects(p, &ed.spell.lines, text, ed.spell.run.words[0], ranges)
					}
				})
			})
		}, 500, 400)
		tt.Frame()
		tt.Frame()
		at := strings.Index(text, "teh")
		ed.caret, ed.setCaret = len([]rune(text[:at+3])), true
		tt.Frame()
		tt.Frame()
		caret, ok := tt.TextCaret()
		if !ok || len(drawn) != 1 {
			t.Fatalf("markdown %v: caret %v, %d places", markdown, ok, len(drawn))
		}
		r := drawn[0]
		ed.caret, ed.setCaret = len([]rune(text[:at])), true
		tt.Frame()
		tt.Frame()
		if from, _ := tt.TextCaret(); abs32(origin.X+r.X-from.X) > 2 {
			t.Fatalf("markdown %v: the word starts at %v, its caret is %+v", markdown, origin.X+r.X, from)
		}
		right, bottom := origin.X+r.X+r.W, origin.Y+r.Y+r.H-ed.spell.scroll.Y
		if abs32(right-caret.X) > 2 || bottom < caret.Y || bottom > caret.Y+caret.H+8 {
			t.Fatalf("markdown %v: the word ends at %v,%v, its caret is %+v", markdown, right, bottom, caret)
		}
		tt.RightClickAt(caret.X-4, caret.Y+caret.H/2)
		if m := tt.Menu(); !slices.Contains(m, "the") {
			t.Fatalf("menu: %v", m)
		}
		if err := tt.ChooseMenuItem("the"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !strings.HasSuffix(text, "**bold** the end") {
			t.Fatalf("text = %q", text)
		}
	}
}

func TestMiniMap(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{Minimap: true})
	var b strings.Builder
	for i := range 6000 {
		fmt.Fprintf(&b, "func f%d() { return } // 注释\n", i)
	}
	v, dir := editWS(t, s, tt, map[string]string{"a.go": b.String()})
	fp := editFile(t, s, tt, v, dir, "a.go")
	m := &fp.edit.mini
	waitFor(t, tt, "the picture", func() bool { return m.pic != nil })
	if m.of.rows > 4*max(int(m.height)/miniLineH, 100) {
		t.Fatalf("drew %d lines for a pane %v high", m.of.rows, m.height)
	}
	of := m.of
	for range 5 {
		tt.Frame()
	}
	if m.of != of || m.busy {
		t.Fatal("it is drawn again with nothing changed")
	}
	box, ok := tt.Find("代码缩略图")
	if !ok {
		t.Fatal("no small view on screen")
	}
	// A click goes to the line under it; a drag of the box to its end shows
	// the end of the file.
	tt.ClickAt(box.X+20, box.Y+box.H-20)
	tt.Frame()
	first, _ := fp.edit.st.VisibleLines()
	if first < 50 || first > 1000 {
		t.Fatalf("a click near the foot went to line %d", first)
	}
	at := func() miniLayout {
		first, last := fp.edit.st.VisibleLines()
		return miniLayoutOf(fp.edit.buf.LineCount(), first, last, m.height)
	}
	y := box.Y + at().boxY + 4
	tt.Press(box.X+20, y)
	tt.Move(box.X+20, y+20)
	tt.Move(box.X+20, box.Y+box.H+400)
	tt.Release(box.X+20, box.Y+box.H+400)
	waitFor(t, tt, "the end of the file", func() bool { _, last := fp.edit.st.VisibleLines(); return last >= 5990 })
	waitFor(t, tt, "the picture of the end", func() bool { return m.of.first+m.of.rows >= 6000 && !m.busy })
}

func TestMiniMapPicture(t *testing.T) {
	buf := editor.NewBuffer("if x\n\t中 y\n")
	buf.SetLanguage(editor.LanguageFor("a.go"))
	th := &editor.Theme{Text: ui.RGB(1, 2, 3)}
	th.Tokens[editor.TokenKeyword].Color = ui.RGB(200, 0, 0)
	img := drawMiniMap(buf.Snapshot(), miniKey{first: 0, rows: 3, theme: th, lang: buf.Language()}, ui.Color{})
	ink := func(x, line int) color.NRGBA { return img.NRGBAAt(x, line*miniLineH) }
	if ink(0, 0).R != 200 || ink(1, 0).R != 200 || ink(2, 0).A != 0 || ink(3, 0).R != 1 {
		t.Fatalf("first line: %v %v %v %v", ink(0, 0), ink(1, 0), ink(2, 0), ink(3, 0))
	}
	tab := buf.Language().TabSize
	if tab == 0 {
		tab = 4
	}
	if ink(0, 1).A != 0 || ink(tab, 1).A == 0 || ink(tab+1, 1).A == 0 || ink(tab+2, 1).A != 0 || ink(tab+3, 1).A == 0 {
		t.Fatal("a tab and a wide letter are out of place")
	}
}

const tinySchema = `{"type":"object","properties":{"name":{"type":"string","description":"它的名字"},"size":{"enum":["big","small"]}},"required":["name"]}`

func TestEditorJSONSchema(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	asked := 0
	s.writing.fetch = func(_ context.Context, url string) ([]byte, error) {
		asked++
		if url != "https://schemas.example.com/a.json" {
			t.Errorf("asked for %q", url)
		}
		if asked == 1 {
			return nil, errors.New("网络不通")
		}
		return []byte(tinySchema), nil
	}
	v, dir := editWS(t, s, tt, map[string]string{
		"s.schema.json": tinySchema,
		"local.json":    "{\"$schema\": \"./s.schema.json\", \"size\": \"huge\"}\n",
		"web.json":      "{\"$schema\": \"https://schemas.example.com/a.json\", \"name\": 3}\n",
	})
	fp := editFile(t, s, tt, v, dir, "local.json")
	rested(t, tt, "two mistakes", func() bool { return len(marks(s, fp, schemaSource)) == 2 })
	for _, want := range []string{"缺少必填的字段：name", "只能是这些值之一："} {
		if !slices.ContainsFunc(marks(s, fp, schemaSource), func(d editor.Diagnostic) bool { return strings.HasPrefix(d.Message, want) }) {
			t.Errorf("no %q in %+v", want, marks(s, fp, schemaSource))
		}
	}

	// Typing a name offers those of the schema, and choosing one writes it.
	put(s, fp, "{\"$schema\": \"./s.schema.json\", \"\"}\n")
	s.mu.Lock()
	at := strings.Index(fp.edit.buf.String(), `""}`) + 1
	fp.edit.st.Select(at, at)
	fp.edit.autofocus = true
	s.mu.Unlock()
	tt.Frame()
	tt.Frame()
	rested(t, tt, "a look at the text", func() bool { return fp.edit.schema.rootAt == fp.edit.buf.Version() })
	tt.Type("na")
	see(t, tt, "它的名字")
	tt.Key(0, ui.KeyEnter)
	rested(t, tt, "the name", func() bool { return strings.Contains(fp.edit.buf.String(), `"name"`) })
	if got := fp.edit.buf.String(); strings.Contains(got, `"name""`) {
		t.Fatalf("text = %q", got)
	}
	put(s, fp, "{\"$schema\": \"./s.schema.json\", \"name\": \"x\"}\n")
	rested(t, tt, "no mistake", func() bool { return len(marks(s, fp, schemaSource)) == 0 })
	if asked != 0 {
		t.Fatal("a local schema asked the web")
	}
	s.mu.Lock()
	fp.edit.buf.MarkSaved()
	s.mu.Unlock()

	// One on the web waits for the user.
	s.mu.Lock()
	s.openEditAt(v, filepath.Join(dir, "web.json"), 1, 1)
	s.mu.Unlock()
	var web *filePreviewState
	until(t, tt, s, func() bool { web = s.previewOf(v); return web.edit != nil && strings.HasSuffix(web.path, "web.json") })
	see(t, tt, "要下载检查规则吗")
	if asked != 0 || len(marks(s, web, schemaSource)) != 0 {
		t.Fatal("it was downloaded unasked")
	}
	click(t, tt, "下载规则")
	see(t, tt, "检查规则没有下载成功")
	click(t, tt, "重试")
	rested(t, tt, "the mistake", func() bool { return len(marks(s, web, schemaSource)) == 1 })
	if _, ok := tt.Find("下载规则"); ok {
		t.Fatal("it still asks")
	}
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
}

func TestEditorNotes(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"doc/a.md": "x", "a.md": "# 标题\n\n先写苹果。\n\n再写梨。\n"})
	fp := editFile(t, s, tt, v, dir, "a.md")
	sel := func(what string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		at := strings.Index(fp.edit.buf.String(), what)
		fp.edit.st.Select(at, at+len(what))
	}
	sel("苹果")
	tt.Frame()
	click(t, tt, "批注")
	see(t, tt, "添加批注")
	tt.Type("换成橘子")
	tt.Frame()
	click(t, tt, "添加批注")
	see(t, tt, "第 3 行 · 苹果")
	// It moves with the text, and is marked there.
	s.mu.Lock()
	fp.edit.buf.Edit(editor.Edit{Start: 0, End: 0, Text: "前言\n\n"})
	s.mu.Unlock()
	see(t, tt, "第 5 行 · 苹果")
	s.mu.Lock()
	bg := fp.edit.st.TextBackgrounds
	if len(bg) != 1 || fp.edit.buf.Snapshot().Slice(bg[0].Start, bg[0].End) != "苹果" {
		t.Fatalf("marked %+v", bg)
	}
	s.mu.Unlock()
	if ns, err := s.noteStore().Notes("file:" + fp.path); err != nil || len(ns) != 1 || ns[0].Text != "换成橘子" {
		t.Fatalf("kept %+v, %v", ns, err)
	}

	// Sent with no task open, it goes into the new task's box, the file
	// saved first.
	click(t, tt, "放进新任务（1）")
	waitFor(t, tt, "the message", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.Contains(v.draft, "a.md:5\n> 苹果\n\n换成橘子")
	})
	if b, _ := os.ReadFile(filepath.Join(dir, "a.md")); !strings.HasPrefix(string(b), "前言") {
		t.Fatalf("the file was not saved: %q", b)
	}
	see(t, tt, "已发出")
	see(t, tt, "放进新任务（0）")

	// Deleting asks first.
	click(t, tt, "删除")
	if len(fp.edit.notes.list) != 1 {
		t.Fatal("deleted at one click")
	}
	click(t, tt, "确认删除")
	waitFor(t, tt, "no note", func() bool { return len(fp.edit.notes.list) == 0 })
	if ns, _ := s.noteStore().Notes("file:" + fp.path); len(ns) != 0 {
		t.Fatalf("still kept: %+v", ns)
	}
	tt.Frame()
	if len(fp.edit.st.TextBackgrounds) != 0 {
		t.Fatal("still marked")
	}
}

func TestLinkPreviewCard(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{LinkPreviews: true, MarkdownSplit: true})
	var asked []string
	s.writing.links.read = func(_ context.Context, raw string) (publicweb.Preview, error) {
		asked = append(asked, raw)
		if strings.Contains(raw, "bad") {
			return publicweb.Preview{}, errors.New("no")
		}
		return publicweb.Preview{Title: "一个网页", Description: "说它是什么", Host: "example.com"}, nil
	}
	v, dir := editWS(t, s, tt, map[string]string{"a.md": "## 看 `code` 和 [标题链接](https://example.com/h)\n\n" + strings.Repeat("很长的一段话，", 20) +
		"再看 **[好链接](https://example.com/a#part)** 和 [本机](http://127.0.0.1/x) 以及 [内网](https://192.168.1.1/)。\n\n- 一项 [坏链接](https://example.com/bad)\n"})
	editFile(t, s, tt, v, dir, "a.md")
	tt.Frame()
	over := func(text string) {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("no %q; texts %v", text, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}
	over("好链接")
	if len(asked) != 0 {
		t.Fatal("passing over a link read its page")
	}
	tt.Advance(linkRest + 50*time.Millisecond)
	see(t, tt, "一个网页")
	see(t, tt, "说它是什么")
	if !slices.Equal(asked, []string{"https://example.com/a"}) {
		t.Fatalf("asked %v", asked)
	}
	tt.Move(5, 5)
	tt.Frame()
	tt.Frame()
	if tt.HasText("说它是什么") {
		t.Fatal("the card stays after the pointer left")
	}
	over("标题链接")
	tt.Advance(linkRest + 50*time.Millisecond)
	see(t, tt, "一个网页")
	over("坏链接")
	tt.Advance(linkRest + 50*time.Millisecond)
	see(t, tt, "没有读到这个网页的介绍")
	n := len(asked)
	for _, x := range []string{"本机", "内网"} {
		over(x)
		tt.Advance(linkRest + 50*time.Millisecond)
		tt.Frame()
	}
	if len(asked) != n {
		t.Fatalf("asked %v", asked[n:])
	}
	// Nor is a link read that a window over the page covers.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Frame()
	over("好链接")
	tt.Advance(linkRest + 50*time.Millisecond)
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writing.links.found || len(asked) != n {
		t.Fatal("a covered link is under the pointer")
	}
}

func TestEditorPlusSettings(t *testing.T) {
	s, tt := editorShell(t, app.EditorSettings{})
	s.mu.Lock()
	s.openEditorSettings()
	s.mu.Unlock()
	tt.SetSize(1280, 4000)
	tt.Frame()
	on := []func() bool{
		func() bool { return s.settings.Editor.Minimap },
		func() bool { return s.settings.Editor.SpellCheck },
		func() bool { return s.settings.Editor.LinkPreviews },
	}
	for i, x := range editorPlusRows() {
		tt.Advance(time.Second)
		r, ok := tt.Find(x.label)
		if !ok {
			t.Fatalf("no row %q", x.label)
		}
		// The switch stands right of its label.
		for at := r.X + r.W; at < r.X+r.W+80 && !on[i](); at += 12 {
			tt.ClickAt(at, r.Y+r.H/2)
			tt.Frame()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ed := s.settings.Editor; !ed.Minimap || !ed.SpellCheck || !ed.LinkPreviews {
		t.Fatalf("settings = %+v", ed)
	}
}

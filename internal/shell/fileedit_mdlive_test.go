package shell

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
)

// liveDoc is Markdown written as people write it, which a tool that renders
// it again would tidy: * bullets, __bold__, a trailing double space, a loose
// table, padding in a heading, an HTML comment.
const liveDoc = "Title\n=====\n\n#   Spaced   heading  \n\nSome __bold__ and *it*  \nnext line\n\n* one\n* [ ] two\n+ three\n\n|a|b|\n|-|:-:|\n|1|2|\n\n<!-- keep -->\n\n```\ncode   here\n```\n\n[r]: http://example.com\nend [x][r]\n"

// liveEdit opens doc.md in the editor's 所见即所得 view.
func liveEdit(t *testing.T, doc string) (*Shell, *ui.Tester, *filePreviewState) {
	t.Helper()
	s, tt := editorShell(t, app.EditorSettings{})
	v, dir := editWS(t, s, tt, map[string]string{"doc.md": doc})
	fp := editFile(t, s, tt, v, dir, "doc.md")
	click(t, tt, "所见即所得")
	s.mu.Lock()
	on := fp.edit.liveOn()
	s.mu.Unlock()
	if !on {
		t.Fatalf("not in the live view; texts: %v", tt.Texts())
	}
	tt.Frame()
	return s, tt, fp
}

// clickText clicks the middle of a text the view shows.
func clickText(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("no %q; texts: %v", text, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
}

func editing(s *Shell, fp *filePreviewState) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := fp.edit.mdLive.act; a != nil {
		return a.buf.String()
	}
	return ""
}

func save(t *testing.T, s *Shell, tt *ui.Tester, fp *filePreviewState) {
	t.Helper()
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	until(t, tt, s, func() bool { return fp.edit == nil || !fp.edit.dirty() && !fp.edit.saving })
}

// TestMarkdownLiveRenders: the blocks show as they read, not their marks.
func TestMarkdownLiveRenders(t *testing.T) {
	_, tt, _ := liveEdit(t, liveDoc)
	for _, want := range []string{"Title", "Spaced   heading", "bold", "one", "two", "three", "code   here", "[r]: http://example.com"} {
		if !tt.HasText(want) {
			t.Fatalf("live view misses %q; texts: %v", want, tt.Texts())
		}
	}
	for _, src := range []string{"=====", "#   Spaced", "__bold__", "* one", "```"} {
		for _, got := range tt.Texts() {
			if strings.Contains(got, src) {
				t.Fatalf("live view shows the source %q in %q", src, got)
			}
		}
	}
}

// TestMarkdownLiveRoundTrip: clicking blocks to edit them and leaving
// changes nothing; what is typed in one block is the only change saved.
func TestMarkdownLiveRoundTrip(t *testing.T) {
	s, tt, fp := liveEdit(t, liveDoc)

	tt.SetSize(1800, 1600)
	for _, text := range []string{"Title", "Spaced   heading", "one", "three", "code   here", "[r]: http://example.com"} {
		clickText(t, tt, text)
		if got := editing(s, fp); got == "" {
			t.Fatalf("a click on %q edits no block", text)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	s.mu.Lock()
	dirty, text := fp.edit.dirty(), fp.edit.buf.String()
	s.mu.Unlock()
	if dirty || text != liveDoc {
		t.Fatalf("opening blocks changed the text:\n%q", text)
	}

	clickText(t, tt, "Spaced   heading")
	if got := editing(s, fp); got != "#   Spaced   heading  " {
		t.Fatalf("editing %q, want the heading's source", got)
	}
	tt.Key(ui.Cmd, ui.KeyRight)
	tt.Type("!")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	save(t, s, tt, fp)
	want := strings.Replace(liveDoc, "#   Spaced   heading  \n", "#   Spaced   heading  !\n", 1)
	if got := onDisk(t, fp); got != want {
		t.Fatalf("saved:\n%q\nwant\n%q", got, want)
	}
	s.mu.Lock()
	still := fp.edit != nil && fp.edit.liveOn()
	s.mu.Unlock()
	if !still {
		t.Fatal("saving left the live view")
	}
}

// TestMarkdownLiveCRLF: a file of \r\n lines keeps them.
func TestMarkdownLiveCRLF(t *testing.T) {
	doc := "# A\r\n\r\npara\r\n\r\n- [ ] task\r\n"
	s, tt, fp := liveEdit(t, doc)
	clickText(t, tt, "para")
	tt.Type("!")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	save(t, s, tt, fp)
	if got := onDisk(t, fp); got != "# A\r\n\r\npara!\r\n\r\n- [ ] task\r\n" {
		t.Fatalf("saved %q", got)
	}
}

// TestMarkdownLiveTask: the check box of a task toggles its [ ] alone.
func TestMarkdownLiveTask(t *testing.T) {
	s, tt, fp := liveEdit(t, liveDoc)
	click(t, tt, "勾选任务")
	s.mu.Lock()
	done := strings.Contains(fp.edit.buf.String(), "* [x] two")
	s.mu.Unlock()
	if !done {
		t.Fatal("the check box did not check its task")
	}
	if got := editing(s, fp); got != "" {
		t.Fatalf("the check box opened its block: %q", got)
	}
	save(t, s, tt, fp)
	if got, want := onDisk(t, fp), strings.Replace(liveDoc, "* [ ] two", "* [x] two", 1); got != want {
		t.Fatalf("saved:\n%q\nwant\n%q", got, want)
	}
}

// TestMarkdownLiveKeys: ⌘B, ⌘I, ⌥⌘K and ⌥⌘0–⌥⌘6 format the block being
// edited; Down at its end goes to the next, and past the last starts a new
// one, which writes nothing until something is typed in it.
func TestMarkdownLiveKeys(t *testing.T) {
	doc := "word here\n\n# Head\n"
	s, tt, fp := liveEdit(t, doc)
	clickText(t, tt, "word here")
	s.mu.Lock()
	a := fp.edit.mdLive.act
	if a != nil {
		a.st.Select(0, 4)
	}
	s.mu.Unlock()
	if a == nil {
		t.Fatal("a click edits no block")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if got := editing(s, fp); got != "**word** here" {
		t.Fatalf("⌘B: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyI)
	tt.Frame()
	if got := editing(s, fp); got != "***word*** here" {
		t.Fatalf("⌘I: %q", got)
	}
	tt.Key(ui.Cmd|ui.Alt, ui.Key2)
	tt.Frame()
	if got := editing(s, fp); got != "## ***word*** here" {
		t.Fatalf("⌥⌘2: %q", got)
	}
	tt.Key(ui.Cmd|ui.Alt, ui.Key0)
	tt.Frame()
	if got := editing(s, fp); got != "***word*** here" {
		t.Fatalf("⌥⌘0: %q", got)
	}
	tt.Key(0, ui.KeyRight) // the line was chosen: the caret at its end
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := editing(s, fp); got != "# Head" {
		t.Fatalf("Down went to %q", got)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := editing(s, fp); got != "" {
		t.Fatalf("Down past the last block edits %q", got)
	}
	s.mu.Lock()
	text := fp.edit.buf.String()
	s.mu.Unlock()
	if text != "***word*** here\n\n# Head\n" {
		t.Fatalf("an empty new block wrote: %q", text)
	}
	tt.Type("more")
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	save(t, s, tt, fp)
	if got := onDisk(t, fp); got != "***word*** here\n\n# Head\n\nmore[链接文字](https://)" {
		t.Fatalf("saved %q", got)
	}
}

// TestMarkdownLiveEmptyAndSource: an empty file starts with a block to
// write in; the source view shows what was written there.
func TestMarkdownLiveEmptyAndSource(t *testing.T) {
	s, tt, fp := liveEdit(t, "")
	click(t, tt, "空白文档，点这里开始写")
	tt.Type("hello")
	tt.Frame()
	click(t, tt, "源码")
	s.mu.Lock()
	text, live := fp.edit.buf.String(), fp.edit.liveOn()
	s.mu.Unlock()
	if live || text != "hello" {
		t.Fatalf("source view: live %v, text %q", live, text)
	}
	// ⌘B works in the source too.
	s.mu.Lock()
	fp.edit.st.Select(0, 5)
	s.mu.Unlock()
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	save(t, s, tt, fp)
	if got := onDisk(t, fp); got != "**hello**" {
		t.Fatalf("saved %q", got)
	}
	_ = os.Remove(fp.path)
}

// TestMarkdownLiveToolbar: the format buttons act on the block being edited.
func TestMarkdownLiveToolbar(t *testing.T) {
	s, tt, fp := liveEdit(t, "first\n\nsecond\n")
	clickText(t, tt, "second")
	s.mu.Lock()
	a := fp.edit.mdLive.act
	if a != nil {
		a.st.Select(0, 6)
	}
	s.mu.Unlock()
	if a == nil {
		t.Fatal("a click edits no block")
	}
	click(t, tt, "粗体")
	click(t, tt, "H2")
	if got := editing(s, fp); got != "## **second**" {
		t.Fatalf("toolbar: %q", got)
	}
	save(t, s, tt, fp)
	if got := onDisk(t, fp); got != "first\n\n## **second**\n" {
		t.Fatalf("saved %q", got)
	}
}

package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestDiffScreens draws a task's edit step opened, its diff as the
// conversation shows it: a head naming the file with what it gained and
// lost, two columns of numbers, the words that changed within a line, the
// lines between two hunks left out, and the rest of a long change folded,
// into $ALCOVE_SCREENS (PNG, light and dark), for reviewing the look.
func TestDiffScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)

	// A file of a few dozen lines, edited at its top and near its end: two
	// hunks with a gap between them, and a line whose words changed.
	old := "package greet\n\nimport \"fmt\"\n\n// hello greets a reader by name.\nfunc hello(name string) string {\n\treturn fmt.Sprintf(\"hello %s\", name)\n}\n\n"
	for i := 0; i < 24; i++ {
		old += fmt.Sprintf("// note %d: the words of this line stay as they are\n", i)
	}
	old += "\nfunc bye() string {\n\treturn \"bye\"\n}\n"
	next := old
	next = replace(next, "func hello(name string) string {\n\treturn fmt.Sprintf(\"hello %s\", name)\n}",
		"func hello(name string) string {\n\treturn fmt.Sprintf(\"hello %s, welcome\", name)\n}\n\nfunc welcome() string {\n\treturn \"welcome\"\n}")
	next = replace(next, "func bye() string {\n\treturn \"bye\"\n}", "func farewell() string {\n\treturn \"farewell\"\n}")

	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 900)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := map[bool]string{false: "light", true: "dark"}[dark]
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+"-"+suffix+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}

		r := &ev{sid: "chat-diff"}
		r.status(s, "running")
		r.user(s, "给问候加上名字，再补上寒暄")
		r.say(s, 1, 1, "我先看看这个文件。")
		r.tool(s, "r1", "read", `{"file_path":"greet.go"}`, old, true)
		args := fmt.Sprintf(`{"file_path":"greet.go","old_string":%q,"new_string":%q}`, old, next)
		r.tool(s, "e1", "edit", args, "edited greet.go", true)

		s.mu.Lock()
		s.page, v.current = pageWS+v.ws.ID, "chat-diff"
		tk := v.tasks["chat-diff"]
		for _, e := range tk.session.Entries {
			tk.open[e.Key] = true
		}
		s.mu.Unlock()
		if tk == nil {
			t.Fatal("no chat-diff task")
		}
		shot("diff-edit")
		// The same with the gap between the hunks opened.
		s.mu.Lock()
		for _, e := range tk.session.Entries {
			for i := 0; i < 4; i++ {
				tk.open[fmt.Sprintf("diff:%s:gap:%d", e.Key, i)] = true
			}
		}
		s.mu.Unlock()
		shot("diff-edit-open")
	}
}

// replace is a text with its first old swapped for next.
func replace(text, old, next string) string {
	for i := 0; i+len(old) <= len(text); i++ {
		if text[i:i+len(old)] == old {
			return text[:i] + next + text[i+len(old):]
		}
	}
	return text
}

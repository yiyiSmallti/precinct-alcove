package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestKeyboardAndUndo walks the window by keyboard as a user would: the
// command palette, the page shortcuts, stepping through tasks, answering
// the waiting slip with ⌘↵, and removing a task and a workspace with 撤销
// in place of asking first. With $ALCOVE_SCREENS set it saves what it saw
// there (keyboard-*.png), light and dark.
func TestKeyboardAndUndo(t *testing.T) {
	dir := os.Getenv("ALCOVE_SCREENS")
	for _, dark := range []bool{false, true} {
		s, tt := newShell(t)
		tt.SetDark(dark)
		tt.SetScale(2)
		tt.SetSize(1280, 800)
		tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
		v := demo(t, s)
		suffix := "-light.png"
		if dark {
			suffix = "-dark.png"
		}
		shot := func(name string) {
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			if dir == "" {
				return
			}
			f, err := os.Create(filepath.Join(dir, "keyboard-"+name+suffix))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
		state := func(fn func()) { s.mu.Lock(); fn(); s.mu.Unlock() }
		tt.Frame()

		// ⌘K, a few words, ↵: the task they name opens.
		tt.Key(ui.Cmd, ui.KeyK)
		tt.Frame()
		state(func() {
			if !s.palette.open {
				t.Fatal("⌘K did not open the palette")
			}
		})
		shot("palette")
		tt.Type("会议 纪要")
		tt.Frame()
		shot("palette-query")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		state(func() {
			if s.palette.open || s.page != pageWS+"w1" || v.current != "chat-today" {
				t.Fatalf("palette ↵: open %v, page %q, task %q", s.palette.open, s.page, v.current)
			}
		})
		// The palette's arrows choose: ↓ from the first line, ↵, Esc closes.
		tt.Key(ui.Cmd, ui.KeyK)
		tt.Frame()
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		state(func() {
			if s.palette.sel != 1 {
				t.Fatalf("↓ chose %d", s.palette.sel)
			}
		})
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		state(func() {
			if s.palette.open {
				t.Fatal("Esc left the palette open")
			}
		})

		// The pages.
		for _, k := range []struct {
			key  ui.Key
			page string
		}{{ui.Key1, PageWaiting}, {ui.Key2, PageTasks}, {ui.KeyComma, PageSettings}} {
			tt.Key(ui.Cmd, k.key)
			tt.Frame()
			state(func() {
				if s.page != k.page {
					t.Fatalf("shortcut to %s shows %q", k.page, s.page)
				}
			})
		}
		tt.Key(ui.Cmd, ui.Key2)
		shot("tasks")
		tt.Key(ui.Cmd, ui.KeyN)
		tt.Frame()
		state(func() {
			if s.page != pageWS+s.curWS || s.view(s.curWS).current != "" {
				t.Fatalf("⌘N: page %q", s.page)
			}
		})
		// From the new-task page, ⇧⌘] opens the first task and steps on.
		tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
		tt.Frame()
		first := ""
		state(func() { first = v.current })
		tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
		tt.Frame()
		state(func() {
			if first == "" || v.current == "" || v.current == first {
				t.Fatalf("⇧⌘]: %q then %q", first, v.current)
			}
		})
		tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
		tt.Frame()
		state(func() {
			if v.current != first {
				t.Fatalf("⇧⌘[ went to %q, not back to %q", v.current, first)
			}
		})

		// The home tells of the task waiting here, and opens it; the line
		// names the task by its short title now.
		state(func() { v.current = "" })
		shot("home-waiting")
		wait := ""
		state(func() {
			tk := v.tasks["chat-report"]
			wait = "「" + clipRunes(taskTitle(tk), 24) + "」等你" + v.waitWord(tk)
		})
		if err := tt.Click(wait); err != nil {
			t.Fatalf("no waiting line on the home: %v; texts %v", err, tt.Texts())
		}
		tt.Frame()
		state(func() {
			if v.current != "chat-report" {
				t.Fatalf("waiting line opened %q", v.current)
			}
		})

		// ⌘↵ on 等你处理 allows the slip there: it leaves at once.
		tt.Key(ui.Cmd, ui.Key1)
		tt.Frame()
		if !tt.HasText("允许") || !tt.HasText(keyHint("↵", false)+" 允许") {
			t.Fatalf("no slip with its key: %v", tt.Texts())
		}
		tt.Key(ui.Cmd, ui.KeyEnter)
		tt.Frame()
		state(func() {
			if len(v.approvals) == 1 && !v.approvals[0].answered {
				t.Fatal("⌘↵ did not answer the slip")
			}
		})
		if tt.HasText("允许") {
			t.Fatal("the answered slip still shows")
		}
		until(t, tt, s, func() bool { return len(v.approvals) == 0 })

		// 从列表移除 goes at once, with 撤销; 撤销 brings it back.
		state(func() { s.openTask(v, "chat-today") })
		tt.Frame()
		if err := tt.Click("更多操作"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click("从列表移除"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		state(func() {
			if v.tasks["chat-today"] != nil || s.pendingUndo == nil {
				t.Fatal("the task did not leave the list at once")
			}
		})
		shot("undo-task")
		if err := tt.Click("撤销"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		state(func() {
			if v.tasks["chat-today"] == nil || !s.indexed("w1", "chat-today") {
				t.Fatal("撤销 did not bring the task back")
			}
		})
		// Removed again and the notice closed: deleted for good.
		state(func() { s.removeTask(v, v.tasks["chat-today"]) })
		tt.Frame()
		if err := tt.Click("关闭"); err != nil {
			t.Fatal(err)
		}
		until(t, tt, s, func() bool {
			list, _ := s.App.Tasks.List("w1")
			for _, m := range list {
				if m.ID == "chat-today" {
					return false
				}
			}
			return len(s.hiddenTasks) == 0
		})

		// 移除工作区 goes at once from the sidebar, and ⌘Z brings it back.
		state(func() { s.newTask("w2") })
		tt.Frame()
		state(func() { s.removeWorkspaceUndoable(s.view("w2")) })
		tt.Frame()
		state(func() {
			for _, w := range s.projects() {
				if w.ID == "w2" {
					t.Fatal("the removed workspace still shows")
				}
			}
		})
		shot("undo-workspace")
		tt.Key(ui.Cmd, ui.KeyZ)
		until(t, tt, s, func() bool { return s.find("w2") != nil })
		state(func() {
			// The sidebar no longer lists workspaces (IA v2): the undo is
			// spent and the workspace is back where 任务 reads it.
			if s.find("w2") == nil || s.pendingUndo != nil {
				t.Fatal("⌘Z did not bring the workspace back")
			}
		})
	}
}

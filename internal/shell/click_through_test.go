package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// A file opened from 待处理 shows: its tab is in the task's column, so the
// window goes to the task the preview is of.
func TestWaitingOpensFileInItsTask(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 1000)
	v := demo(t, s)
	s.mu.Lock()
	s.OpenPath = func(string) error { return nil }
	v.current = ""
	s.showWaiting()
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("data/2026-07.csv"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	page, task := s.page, v.current
	s.mu.Unlock()
	if page != pageWS+v.ws.ID || task != "chat-report" {
		t.Fatalf("the file opened out of sight: page %q, task %q", page, task)
	}
}

// With no plugin installed the page is one empty state: why an install
// failed shows on it too.
func TestEmptyPluginsPageShowsInstallError(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 832)
	s.mu.Lock()
	s.page, s.planErr = PagePlugins, "插件包已损坏"
	s.mu.Unlock()
	tt.Frame()
	if !tt.HasText("先装插件市场") {
		t.Fatal("not the empty page")
	}
	if !tt.HasText("插件包已损坏") {
		t.Fatal("the failure does not show")
	}
}

// Every switch has a name for screen readers, also those of 设置 › 设备.
func TestDeviceSwitchesAreNamed(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 2400)
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabDevices
	s.mu.Unlock()
	tt.Frame()
	for _, label := range []string{"允许远程控制本机", "在本机和局域网提供网页", "通过 Alcove 服务从外网连接"} {
		n := 0
		for _, text := range tt.Texts() {
			if text == label {
				n++
			}
		}
		if n < 2 { // the row's text, and the switch
			t.Errorf("the switch of %q has no name", label)
		}
	}
}

// 读取单价 needs a model, and says when it knows no price for it.
func TestReadPriceWithoutOne(t *testing.T) {
	s, _ := newShell(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fillPrice("no-such-model")
	if s.notice == "" {
		t.Error("nothing says there is no price")
	}
}

// A reply's link to a file of the task opens it beside the task, from the
// task's page and from its preview in 看板.
func TestReplyLinkOpensFile(t *testing.T) {
	for _, from := range []string{"task", "board"} {
		t.Run(from, func(t *testing.T) {
			s, tt := newShell(t)
			tt.SetSize(1280, 1000)
			v := demo(t, s)
			file := filepath.Join(v.ws.Dir, "notes", "todo.md")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("- [ ] 周五"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			tk := v.tasks["chat-today"]
			tk.session.Entries = append(tk.session.Entries, &events.Entry{Kind: events.Assistant, Text: "[待办清单在这里](notes/todo.md)"})
			if from == "task" {
				s.openTask(v, tk.meta.ID)
			} else {
				v.current = ""
				s.page, s.taskSel = PageTasks, "t:"+v.ws.ID+"/"+tk.meta.ID
			}
			s.mu.Unlock()
			until(t, tt, s, func() bool { return tt.HasText("待办清单在这里") })
			// The words start the reply's line.
			at, _ := tt.Find("待办清单在这里")
			tt.ClickAt(at.X+20, at.Y+at.H/2)
			until(t, tt, s, func() bool {
				fp := s.previewOf(v)
				return s.page == pageWS+v.ws.ID && v.current == tk.meta.ID && fp != nil && fp.path == file
			})
		})
	}
}

func TestLinkedFile(t *testing.T) {
	for raw, want := range map[string]struct {
		path string
		line int
	}{
		"notes/todo.md":         {"notes/todo.md", 0},
		"notes/to%20do.md":      {"notes/to do.md", 0},
		"/tmp/a.go:12":          {"/tmp/a.go", 12},
		"a.go#L7":               {"a.go", 7},
		"a.go#L7-L9":            {"a.go", 7},
		"file:///tmp/a.go":      {"/tmp/a.go", 0},
		"https://example.com/a": {},
		"mailto:a@example.com":  {},
		"javascript:alert(1)":   {},
		"//host/share":          {},
		"file://host/share":     {},
		"#标题":                   {},
	} {
		path, line, ok := linkedFile(raw)
		if path != want.path || line != want.line || ok != (want.path != "") {
			t.Errorf("%s: %q %d %v", raw, path, line, ok)
		}
	}
}

// Before Alcove knows what to open first, it shows no page, rather than 设置.
func TestStartShowsNoSettings(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.page = ""
	s.mu.Unlock()
	tt.Frame()
	if tt.HasText(tx("外观")) {
		t.Errorf("settings at the start: %q", tt.Texts())
	}
}

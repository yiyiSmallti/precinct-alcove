package shell

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
)

func TestFilePreviewRightSidebarE2E(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()

	var mu sync.Mutex
	var openedDefault []string
	s.OpenPath = func(p string) error {
		mu.Lock()
		openedDefault = append(openedDefault, p)
		mu.Unlock()
		return nil
	}

	v := openWorkspace(s, "rt-preview")
	wsDir := t.TempDir()
	mdFile := filepath.Join(wsDir, "notes.md")
	if err := os.WriteFile(mdFile, []byte("# Alcove 预览测试\n\n你好世界\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	v.ws.Dir = wsDir
	s.panels.dirs = nil
	s.mu.Unlock()

	// The new-task page's column is a menu: 文件 opens the tree.
	tt.Frame()
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("the column's menu has no 文件: %v; texts: %v", err, tt.Texts())
	}
	// Wait for background dir listing to populate and click the file in the right file tree.
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if err := tt.Click("notes.md"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notes.md did not appear in file tree; texts: %v", tt.Texts())
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Wait for openFilePreview goroutine to populate the preview.
	var previewURL string
	deadline = time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		fp := s.previewOf(v)
		if fp != nil {
			previewURL = fp.url
		}
		s.mu.Unlock()
		if previewURL != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("right-hand file preview did not open")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Verify the loopback preview server renders the Markdown file cleanly.
	resp, err := http.Get(previewURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Alcove 预览测试") {
		t.Fatalf("preview HTTP response unexpected: status=%d", resp.StatusCode)
	}

	// Verify the preview renders in the column's 文件 panel, in place of the
	// tree, with its header controls.
	tt.Frame()
	s.mu.Lock()
	st := s.sideOf(v)
	inFiles := st != nil && !st.folded && s.previewOf(v) != nil && st.front() != nil && st.front().kind == tabFile
	s.mu.Unlock()
	if !inFiles {
		t.Fatal("expected the file preview to show in the column's 文件 panel")
	}

	// Clicking "用默认程序打开" invokes s.OpenPath with the previewed path.
	if err := tt.Click("用默认程序打开"); err != nil {
		t.Fatalf("click 用默认程序打开: %v; texts: %v", err, tt.Texts())
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(openedDefault)
		var got string
		if n > 0 {
			got = openedDefault[0]
		}
		mu.Unlock()
		if n > 0 {
			if got != mdFile {
				t.Fatalf("OpenPath got %q, want %q", got, mdFile)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("OpenPath was not called after clicking 用默认程序打开")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Closing the preview pane restores the home file panel.
	if err := tt.Click("关闭预览"); err != nil {
		t.Fatalf("click 关闭预览: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	closed := s.previewOf(v) == nil && s.sideShown(v)
	s.mu.Unlock()
	if !closed {
		t.Fatal("expected file preview to close and home panel to restore")
	}

	// Entering a task conversation also keeps the right-hand file panel toggle
	// and file tree available, so files can be previewed from inside any task.
	s.mu.Lock()
	s.addTask(v, tasks.Task{ID: "task-preview-1", Title: "写文档"})
	s.openTask(v, "task-preview-1")
	s.mu.Unlock()
	tt.Frame()
	// The task's tree lives behind 文件 in its own column's menu.
	if err := tt.Click("文件"); err != nil {
		t.Fatalf("no way into the task's files: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("notes.md"); err != nil {
		t.Fatalf("expected file tree in task view; click notes.md: %v; texts: %v", err, tt.Texts())
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		opened := s.previewOf(v) != nil && s.previewOf(v).path == mdFile
		s.mu.Unlock()
		if opened {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("file preview did not open from task view file tree")
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	if err := tt.Click("关闭预览"); err != nil {
		t.Fatalf("click 关闭预览: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	backToFiles := s.previewOf(v) == nil && s.sideShown(v)
	s.mu.Unlock()
	if !backToFiles {
		t.Fatal("expected 关闭预览 to restore file tree in task view")
	}
}

func TestTaskRowContextMenuE2E(t *testing.T) {
	s, tt := newShell(t)
	var mu sync.Mutex
	var revealed []string
	var copied []string
	s.Reveal = func(p string) {
		mu.Lock()
		revealed = append(revealed, p)
		mu.Unlock()
	}
	s.CopyText = func(text string) {
		mu.Lock()
		copied = append(copied, text)
		mu.Unlock()
	}

	v := openWorkspace(s, "rt-ctx")
	wsDir := t.TempDir()
	now := time.Now()
	s.mu.Lock()
	v.ws.Dir = wsDir
	s.addTask(v, tasks.Task{ID: "ctx-task-older", Title: "旧会话", UpdatedAt: now.Add(-time.Hour)})
	s.addTask(v, tasks.Task{ID: "ctx-task-newer", Title: "新会话", UpdatedAt: now})
	// The sessions are listed on 任务 now, and their menu with them.
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	// Opening a task leaves the list: go back to it before the next menu.
	toTasks := func() {
		s.mu.Lock()
		s.page = PageTasks
		s.mu.Unlock()
		tt.Frame()
	}

	// Pin the older session via right-click menu and verify it sorts first.
	toTasks()
	if err := tt.RightClick("旧会话"); err != nil {
		t.Fatalf("right-click session: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("置顶"); err != nil {
		t.Fatalf("click 置顶: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	s.mu.Lock()
	list := ordered(v)
	pinnedFirst := len(list) == 2 && list[0].meta.ID == "ctx-task-older" && list[0].meta.Pinned
	s.mu.Unlock()
	if !pinnedFirst {
		t.Fatal("expected pinned session to sort first")
	}

	// Mark unread via right-click menu, then open it to verify unread clears.
	toTasks()
	if err := tt.RightClick("旧会话"); err != nil {
		t.Fatalf("right-click for unread: %v", err)
	}
	tt.Frame()
	if err := tt.Click("标记为未读"); err != nil {
		t.Fatalf("click 标记为未读: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	isUnread := v.tasks["ctx-task-older"].meta.Unread
	s.mu.Unlock()
	if !isUnread {
		t.Fatal("expected session to be marked unread")
	}

	toTasks()
	if err := tt.RightClick("旧会话"); err != nil {
		t.Fatalf("right-click for open: %v", err)
	}
	tt.Frame()
	if err := tt.Click("打开任务"); err != nil {
		t.Fatalf("click 打开会话: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	cur := v.current
	stillUnread := v.tasks["ctx-task-older"].meta.Unread
	s.mu.Unlock()
	if cur != "ctx-task-older" || stillUnread {
		t.Fatalf("after open: cur=%q unread=%v, want ctx-task-older and false", cur, stillUnread)
	}

	// Copy submenu: copy session ID.
	toTasks()
	if err := tt.RightClick("旧会话"); err != nil {
		t.Fatalf("right-click for copy: %v", err)
	}
	tt.Frame()
	if err := tt.Click("复制"); err != nil {
		t.Fatalf("click 复制: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("复制会话 ID"); err != nil {
		t.Fatalf("click 复制会话 ID: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	mu.Lock()
	gotCopy := append([]string(nil), copied...)
	mu.Unlock()
	if len(gotCopy) == 0 || gotCopy[0] != "ctx-task-older" {
		t.Fatalf("copied = %v, want [ctx-task-older]", gotCopy)
	}

	// Inline rename via right-click menu.
	toTasks()
	if err := tt.RightClick("旧会话"); err != nil {
		t.Fatalf("right-click for rename: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重命名"); err != nil {
		t.Fatalf("click 重命名: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	s.renameDraft = "季度复盘"
	s.mu.Unlock()
	s.renameTask(v, v.tasks["ctx-task-older"], "季度复盘")
	s.mu.Lock()
	s.renamingWS, s.renamingID = "", ""
	renamed := v.tasks["ctx-task-older"].meta.Title
	s.mu.Unlock()
	if renamed != "季度复盘" {
		t.Fatalf("renamed title = %q, want 季度复盘", renamed)
	}
	tt.Frame()

	// Reveal folder via right-click menu.
	toTasks()
	if err := tt.RightClick("季度复盘"); err != nil {
		t.Fatalf("right-click for reveal: %v", err)
	}
	tt.Frame()
	if err := tt.Click("在文件夹中显示"); err != nil {
		t.Fatalf("click 在文件夹中显示: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(revealed)
		var got string
		if n > 0 {
			got = revealed[0]
		}
		mu.Unlock()
		if n > 0 {
			if got != wsDir {
				t.Fatalf("Reveal got %q, want %q", got, wsDir)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Reveal was not called from context menu")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Remove from list via right-click menu.
	toTasks()
	if err := tt.RightClick("季度复盘"); err != nil {
		t.Fatalf("right-click for remove: %v", err)
	}
	tt.Frame()
	if err := tt.Click("从列表移除"); err != nil {
		t.Fatalf("click 从列表移除: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	hidden := s.hiddenTasks[v.ws.ID+"\x00ctx-task-older"] || v.tasks["ctx-task-older"] == nil
	s.mu.Unlock()
	if !hidden {
		t.Fatal("expected session to be removed or queued for undoable removal")
	}
}

//go:build e2e && !windows

package shell

// Deleting a task deletes what Index kept of its conversation
// (2026-12-19：「改吧 改完把那28个文件夹清掉」). 50 tasks deleted in the
// window had left 28 session folders, about 210 MB, under the Index home.
// End to end with a real Index and a scripted model: two Index tasks each
// answer one turn; the first is removed from the sidebar's menu, taken
// back with 撤销, then removed for good.
//
// Ways this could pass while deleting still leaves the conversation, or
// takes too much, each checked:
//  1. The folder is "gone" because Index never wrote it there (both
//     folders are read, with their events.jsonl, before anything is
//     removed).
//  2. Every session goes, not just the deleted task's (the other task's
//     folder and row are read after the delete).
//  3. The folder goes as the row leaves, so 撤销 brings back a task with
//     no conversation (after 撤销 and past the undo window the folder is
//     read again).
//  4. Only the window forgot the task (the saved task list is read).
//
// Needs ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES
// (absolute paths). Writes e2e/report/delete-session.md; with
// ALCOVE_SCREENS set, screenshots there too.

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

type deleteSessionReport struct {
	t     *testing.T
	lines []string
}

func (r *deleteSessionReport) step(name string, err error, detail string) {
	r.t.Helper()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = strings.TrimSpace(detail + " " + err.Error())
		r.t.Errorf("%s: %v", name, err)
	}
	r.lines = append(r.lines, fmt.Sprintf("| %s | %s | %s |", name, status, strings.ReplaceAll(strings.ReplaceAll(detail, "|", "/"), "\n", " ")))
}

func (r *deleteSessionReport) write() {
	dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "e2e", "report")
	}
	env := fmt.Sprintf("%s/%s · %s\n\n复现：`ALCOVE_E2E_NODE=… ALCOVE_E2E_INDEX_BIN=… ALCOVE_RUNTIME_MODULES=… go test -tags e2e ./internal/shell -run '^TestDeleteTaskSessionEndToEnd$' -count=1 -v`（三个路径写绝对路径）。真实 Index 运行时；模型是按步骤作答的假模型；任务在窗口里新建、发消息，从侧栏菜单移除。", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
	body := "# 删除任务时删掉 Index 留下的对话\n\n" + env + "\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n" + strings.Join(r.lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "delete-session.md"), []byte(body), 0o644); err != nil {
		r.t.Log(err)
	}
}

func TestDeleteTaskSessionEndToEnd(t *testing.T) {
	cfg := app.Config{AlcoveVersion: "0.1.0", MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}}
	for _, setting := range []struct {
		env  string
		path *string
	}{{"ALCOVE_E2E_NODE", &cfg.Node}, {"ALCOVE_E2E_INDEX_BIN", &cfg.IndexBin}, {"ALCOVE_RUNTIME_MODULES", &cfg.RuntimeModules}} {
		*setting.path = os.Getenv(setting.env)
		if *setting.path == "" {
			t.Skipf("set %s to run Index e2e", setting.env)
		}
		if !filepath.IsAbs(*setting.path) {
			t.Fatalf("%s must be an absolute path", setting.env)
		}
	}
	work := t.TempDir()
	cfg.DataDir = filepath.Join(work, "data")
	cfg.ScratchDir = filepath.Join(work, "scratch")
	rep := &deleteSessionReport{t: t}
	defer rep.write()

	const (
		askA, replyA = "【甲】说一句甲", "甲收到"
		askB, replyB = "【乙】说一句乙", "乙收到"
	)
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		if strings.Contains(string(body), askB) {
			return nil, replyB
		}
		return nil, replyA
	}

	s := New(nil)
	s.Post = func(fn func()) { go fn() }
	cfg.Answerer = s
	cfg.TaskChanged = s.TaskChanged
	a, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.App = a
	a.OnEvent, a.OnRuntimeExit = s.OnEvent, s.OnExit
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential = cred.ID
	st.Interface.TasksOpen = true // its steps read and click the sidebar's tasks
	if err := a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "proj")
	os.MkdirAll(dir, 0o755)
	ws, err := a.Workspaces.Create("清理", dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Load()
	tt := ui.NewTester(s.View, 1280, 900)

	shot := func(name string) string {
		tt.Advance(time.Second)
		tt.Frame()
		d := os.Getenv("ALCOVE_SCREENS")
		if d == "" {
			return ""
		}
		os.MkdirAll(d, 0o755)
		path := filepath.Join(d, name+".png")
		if f, err := os.Create(path); err == nil {
			png.Encode(f, tt.Image())
			f.Close()
		}
		return path
	}
	wait := func(what string, limit time.Duration, cond func() bool) error {
		deadline := time.Now().Add(limit)
		for {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("等「%s」超时；界面：%v", what, tt.Texts())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	fatal := func(name string, err error, detail string) {
		t.Helper()
		rep.step(name, err, detail)
		if err != nil {
			t.FailNow()
		}
	}
	sessionDir := func(id string) string { return filepath.Join(a.Layout.IndexHome(), "sessions", id) }
	hasLog := func(id string) bool {
		info, err := os.Stat(filepath.Join(sessionDir(id), "events.jsonl"))
		return err == nil && info.Size() > 0
	}
	saved := func(id string) bool {
		_, ok := a.Tasks.Get(ws.ID, id)
		return ok
	}
	// start opens a new task, sends ask from its composer and waits for
	// reply; it returns the task's id.
	start := func(ask, reply string) (string, error) {
		s.mu.Lock()
		s.newTask(ws.ID)
		v := s.view(ws.ID)
		s.mu.Unlock()
		tt.Frame()
		if err := tt.Click("消息"); err != nil {
			return "", fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Type(ask)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		var id string
		err := wait(reply, 90*time.Second, func() bool {
			tk := v.tasks[v.current]
			if tk == nil {
				return false
			}
			es := tk.session.Entries
			if tk.session.Running() || len(es) == 0 || es[len(es)-1].Kind != events.Assistant || !strings.Contains(es[len(es)-1].Text, reply) {
				return false
			}
			id = tk.meta.ID
			return true
		})
		return id, err
	}

	// 1. Two Index tasks, each one turn.
	idA, err := start(askA, replyA)
	fatal("任务甲在窗口里发出并答完", err, "任务 "+idA)
	idB, err := start(askB, replyB)
	fatal("任务乙在窗口里发出并答完", err, "任务 "+idB)
	fatal("两个任务的 Index 对话都写在了 index/sessions 下", func() error {
		for _, id := range []string{idA, idB} {
			if !hasLog(id) {
				return fmt.Errorf("%s 没有 events.jsonl", sessionDir(id))
			}
		}
		return nil
	}(), "")
	shot("01-two-tasks")

	// remove takes task A off the list from its sidebar menu.
	remove := func() error {
		if err := tt.RightClick(askA); err != nil {
			return fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Frame()
		// The row's menu is drawn in the window (PopoverMenu).
		if err := tt.Click("从列表移除"); err != nil {
			return fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Frame()
		if tt.HasText("移除这个任务？") {
			if err := tt.Click("移除"); err != nil {
				return fmt.Errorf("%v；界面：%v", err, tt.Texts())
			}
			tt.Frame()
		}
		return wait("甲离开侧栏", 10*time.Second, func() bool { return s.views[ws.ID].tasks[idA] == nil })
	}

	// 2. Removed, then taken back: the conversation stays.
	fatal("侧栏菜单「从列表移除」甲", remove(), "")
	fatal("点「撤销」甲回到列表", func() error {
		if err := tt.Click("撤销"); err != nil {
			return fmt.Errorf("%v；界面：%v", err, tt.Texts())
		}
		tt.Frame()
		return wait("甲回到侧栏", 10*time.Second, func() bool { return s.views[ws.ID].tasks[idA] != nil })
	}(), "")
	// Past the undo window: nothing is to be removed any more.
	time.Sleep(undoWindow + time.Second)
	tt.Advance(time.Second)
	tt.Frame()
	rep.step("撤销后过了撤销时限：甲的任务和对话文件夹都还在", func() error {
		switch {
		case !saved(idA):
			return fmt.Errorf("任务记录没了")
		case !hasLog(idA):
			return fmt.Errorf("%s 被删了", sessionDir(idA))
		}
		return nil
	}(), "")

	// 3. Removed for good.
	fatal("再从侧栏菜单移除甲", remove(), "")
	err = wait("甲的任务记录和对话文件夹删掉", undoWindow+30*time.Second, func() bool {
		_, statErr := os.Stat(sessionDir(idA))
		return !saved(idA) && os.IsNotExist(statErr)
	})
	gone := shot("02-after-delete")
	rep.step("撤销时限过后：甲的任务记录和 index/sessions/"+idA+" 都没了", err, "截图 "+gone)
	rep.step("乙不受影响：还在侧栏、任务记录和对话文件夹都在", func() error {
		switch {
		case !tt.HasText(askB):
			return fmt.Errorf("乙不在侧栏：%v", tt.Texts())
		case !saved(idB):
			return fmt.Errorf("乙的任务记录没了")
		case !hasLog(idB):
			return fmt.Errorf("%s 被删了", sessionDir(idB))
		}
		return nil
	}(), "")
}

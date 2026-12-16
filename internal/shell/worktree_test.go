package shell

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// A new task with its own worktree keeps the worktree in the sidebar's
// index, which the panel and a rebuilt view read.
func TestNewWorktreeTaskIndexed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	dir := t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	w := workspace.Workspace{ID: "w1", Name: "仓库", Dir: dir, Profile: "ws-w1"}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, w)
	v := s.view(w.ID)
	s.send(v, nil, "改一下")
	sid := v.current
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		for _, meta := range s.index[w.ID] {
			if meta.ID == sid && meta.Worktree != nil {
				return true
			}
		}
		return false
	})
	s.mu.Lock()
	rows := s.panelBuiltin()
	s.mu.Unlock()
	for _, row := range rows {
		if row.id == sid && row.branch != "alcove/"+sid {
			t.Errorf("panel row branch %q", row.branch)
		}
	}
}

// Every new task gets its own worktree without asking, and a follow-up
// message on the task (a new requirement) runs in that same worktree, not
// a second one.
func TestEveryTaskOwnWorktreeFollowUpReuses(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	dir := t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	w := workspace.Workspace{ID: "w1", Name: "仓库", Dir: dir, Profile: "ws-w1"}
	s.mu.Lock()
	s.workspaces = append(s.workspaces, w)
	v := s.view(w.ID)
	s.send(v, nil, "第一个任务")
	first := v.current
	s.mu.Unlock()
	idle := func(id string) func() bool {
		return func() bool {
			tk := v.tasks[id]
			return tk != nil && tk.meta.Worktree != nil && !tk.starting
		}
	}
	until(t, tt, s, idle(first))
	s.mu.Lock()
	tk := v.tasks[first]
	path := tk.meta.Worktree.Path
	s.send(v, tk, "再补充一个需求")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !v.tasks[first].starting })
	s.mu.Lock()
	if got := v.tasks[first].meta.Worktree; got == nil || got.Path != path {
		t.Errorf("follow-up worktree %+v, want %s", got, path)
	}
	s.send(v, nil, "第二个任务")
	second := v.current
	s.mu.Unlock()
	until(t, tt, s, idle(second))
	s.mu.Lock()
	if second == first || v.tasks[second].meta.Worktree.Path == path {
		t.Errorf("second task shares the first's worktree %s", path)
	}
	s.mu.Unlock()
	out, err := exec.Command("git", "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), "worktree "); n != 3 {
		t.Errorf("%d worktrees, want the folder and one per task:\n%s", n, out)
	}
}

// A folder that is not a git repository cannot grow worktrees: the task
// runs in the folder as before, and the composer says why.
func TestNewTaskNoRepoNoWorktree(t *testing.T) {
	s, _ := newShell(t)
	defer s.ClosePreviewServer()
	w := workspace.Workspace{ID: "w1", Name: "文件夹", Dir: t.TempDir(), Profile: "ws-w1"}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspaces = append(s.workspaces, w)
	v := s.view(w.ID)
	if s.newTaskWorktree(v) {
		t.Fatal("a plain folder offers a worktree")
	}
	if v.wtReason == "" {
		t.Error("no reason recorded for the missing worktree")
	}
}

// Tool paths of a worktree task are relative to its checkout, not to the
// workspace folder.
func TestWorktreeTaskToolPaths(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()
	var mu sync.Mutex
	var opened []string
	s.OpenPath = func(p string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, p)
		return nil
	}
	v := openWorkspace(s, "rt1")
	const sid = "chat-0002"
	wt := &worktree.Info{Name: sid, Path: filepath.Join(t.TempDir(), sid), Branch: "alcove/" + sid, Rel: "sub"}
	s.mu.Lock()
	tk := s.addTask(v, tasks.Task{ID: sid, Title: "改文件"})
	tk.meta.Worktree = wt
	s.mu.Unlock()
	f, err := os.Open("../runtime/events/testdata/turn.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		method, params, _ := strings.Cut(sc.Text(), " ")
		params = strings.ReplaceAll(params, `"sessionId":"s1"`, `"sessionId":"`+sid+`"`)
		s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(params)})
	}
	s.mu.Lock()
	s.openTask(v, sid)
	s.mu.Unlock()
	tt.Frame()
	clickLine(t, tt, "共 2 步")
	tt.Frame()
	clickLine(t, tt, "写了 hello.txt")
	tt.Frame()
	if err := tt.Click("hello.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	want := filepath.Join(wt.Dir(), "hello.txt") // the tool names it relative
	for i := 0; ; i++ {
		s.mu.Lock()
		fp := s.previewOf(v)
		s.mu.Unlock()
		if fp != nil {
			if fp.path != want {
				t.Fatalf("previewed %q, want %q", fp.path, want)
			}
			break
		}
		if i > 200 {
			t.Fatal("nothing previewed")
		}
		tt.Frame()
	}
	tt.Frame()
	if err := tt.Click("用默认程序打开"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	for i := 0; ; i++ {
		mu.Lock()
		got := append([]string(nil), opened...)
		mu.Unlock()
		if len(got) > 0 {
			if got[0] != want {
				t.Fatalf("opened %q, want %q", got[0], want)
			}
			return
		}
		if i > 200 {
			t.Fatal("nothing opened")
		}
		tt.Frame()
	}
}

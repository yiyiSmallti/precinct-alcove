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
	v.draftWorktree = true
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
	if err := tt.Click("做完的 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("写入文件"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatalf("%v; texts: %v", err, tt.Texts())
	}
	want := filepath.Join(wt.Dir(), "hello.txt") // the tool names it relative
	for i := 0; ; i++ {
		s.mu.Lock()
		fp := v.filePreview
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

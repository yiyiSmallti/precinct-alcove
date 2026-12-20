package shell

import (
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/computeruse"
)

func TestComputerMCPDialog(t *testing.T) {
	if !computeruse.Supported {
		t.Skip("platform")
	}
	s, tt := newShell(t)
	w, err := s.App.Workspaces.Create("测试工作区", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reload()
	s.mu.Lock()
	s.focus(w.ID)
	s.page = pageMCP
	s.mu.Unlock()
	tt.Frame()
	if err = tt.Click("更多操作"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if err = tt.Click("电脑操作"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("开启电脑操作") || s.App.ComputerSession(w.ID) != nil {
		t.Fatalf("unexpected enable state: %v", tt.Texts())
	}
	// This harness deliberately has no Node or IPC endpoint. It must fail closed.
	if err = tt.Click("开启电脑操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("本机运行时尚未就绪，无法开启电脑操作") || s.App.ComputerSession(w.ID) != nil {
		t.Fatalf("missing failure notice: %v", tt.Texts())
	}
	if err = tt.Click("完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("开启电脑操作") {
		t.Fatal("panel still open")
	}
}

package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// mergeConflict opens the source panel on a repository stopped in a merge.
func mergeConflict(t *testing.T, s *Shell, tt *ui.Tester) (*wsView, string) {
	t.Helper()
	dir, run := gitTestRepo(t)
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("switch", "-c", "theirs")
	write("theirs\n")
	run("commit", "-am", "theirs")
	run("switch", "main")
	write("ours\n")
	run("commit", "-am", "ours")
	if err := exec.Command("git", "-C", dir, "merge", "theirs").Run(); err == nil {
		t.Fatal("the merge did not conflict")
	}
	v := openWorkspace(s, "rt-source")
	s.mu.Lock()
	v.ws.Dir = dir
	s.openKind(v, nil, tabSource)
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		st := s.sideOf(v)
		return st != nil && st.source != nil && st.source.repo != nil && st.source.busy == ""
	})
	tt.Frame()
	return v, dir
}

// Aborting a merge throws away what was resolved: the panel says so first,
// and 取消 leaves the merge where it was.
func TestSourceAbortAsks(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	v, dir := mergeConflict(t, s, tt)
	merging := func() bool {
		_, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD"))
		return err == nil
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; texts: %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("中止")
	if !tt.HasText("已解决的冲突和合并期间的修改都会丢失") {
		t.Fatalf("did not say what is lost; texts: %v", tt.Texts())
	}
	click("取消")
	if !merging() {
		t.Fatal("cancelling aborted the merge")
	}
	click("中止")
	click("确认中止")
	until(t, tt, s, func() bool {
		p := s.sideOf(v).source
		return p.busy == "" && p.repo != nil && p.repo.Operation == ""
	})
	if merging() {
		t.Fatal("still merging")
	}
}

package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

func TestGitHistoryShortcutSearchAndScope(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt-history-search")
	dir, first, second := initShellGitRepo(t)
	s.mu.Lock()
	v.ws.Dir = dir
	s.mu.Unlock()
	tt.SetSize(740, 820)
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyG)
	wait := func(id string, n int) {
		t.Helper()
		waitForCondition(t, 10*time.Second, "history "+id, func() bool {
			tt.Frame()
			s.mu.Lock()
			defer s.mu.Unlock()
			gh := s.gitHistory
			return gh != nil && !gh.loading && len(gh.rows) == n && gh.selectedID == id && gh.diffRes != nil && gh.diffRes.CommitOID == id
		})
	}
	wait(second, 2)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
	}
	click("搜索提交")
	tt.Type("initial setup")
	click("搜索")
	wait(first, 1)
	click("清除")
	wait(first, 2)
	click("检出")
	tt.Frame()
	if !tt.HasText("确认检出提交") {
		t.Fatalf("missing confirmation: %v", tt.Texts())
	}
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gitHistory != nil {
		t.Fatal("pending checkout survived navigation")
	}
}

func TestGitHistoryAbortNeedsConfirmation(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt-history-conflict")
	dir, first, _ := initShellGitRepo(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("checkout", "-b", "topic", first)
	if err := os.WriteFile(filepath.Join(dir, "helper.go"), []byte("package other\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "helper.go")
	git("commit", "-m", "overlapping change")
	other := git("rev-parse", "HEAD")
	git("checkout", "main")
	ctx := context.Background()
	if result, err := githistory.CherryPick(ctx, dir, other); err != nil || result.Outcome != githistory.OutcomeConflicted {
		t.Fatalf("conflict: %+v %v", result, err)
	}
	s.mu.Lock()
	v.ws.Dir = dir
	s.mu.Unlock()
	s.OpenGitHistory(v.ws.ID)
	until(t, tt, s, func() bool { return s.gitHistory != nil && !s.gitHistory.loading && s.gitHistory.operationID == other })
	if err := tt.Click("中止"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认中止") || githistory.InProgressOperation(ctx, dir) != "cherry-pick" {
		t.Fatal("first click must not discard conflict resolutions")
	}
	if err := tt.Click("确认中止"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool {
		return !s.gitHistory.actionBusy && !s.gitHistory.loading && s.gitHistory.inProgressOp == ""
	})
	if got := git("status", "--porcelain"); got != "" {
		t.Fatalf("abort left changes: %s", got)
	}
}

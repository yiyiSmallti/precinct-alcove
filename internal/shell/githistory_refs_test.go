package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
)

func shellGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestMatchRefHomes(t *testing.T) {
	own, task, stray := t.TempDir(), t.TempDir(), t.TempDir()
	refs := []githistory.Ref{
		{ID: "refs/heads/main", WorktreePath: own},
		{ID: "refs/heads/task", WorktreePath: task},
		{ID: "refs/heads/stray", WorktreePath: stray},
		{ID: "refs/heads/free"},
	}
	places := []taskPlace{{refHome{wsID: "w"}, own}, {refHome{"w", "t"}, task}}
	away, homes := matchRefHomes(own, refs, places)
	if len(away) != 2 || !away["refs/heads/task"] || !away["refs/heads/stray"] {
		t.Fatalf("elsewhere: %v", away)
	}
	if len(homes) != 1 || homes["refs/heads/task"] != (refHome{"w", "t"}) {
		t.Fatalf("homes: %v", homes)
	}
}

func TestGitHistoryRefMenus(t *testing.T) {
	s, tt := newShell(t)
	var copied string
	s.CopyText = func(text string) { copied = text }
	v := openWorkspace(s, "rt-history-refs")
	dir, first, _ := initShellGitRepo(t)
	shellGit(t, dir, "branch", "topic", first)
	shellGit(t, dir, "tag", "v1", first)
	shellGit(t, dir, "tag", "v2", first)
	held := filepath.Join(t.TempDir(), "held")
	shellGit(t, dir, "worktree", "add", "-b", "held", held, first)
	s.mu.Lock()
	v.ws.Dir = dir
	// Never opened, so it has no view of its own yet.
	s.workspaces = append(s.workspaces, workspace.Workspace{ID: "w2", Name: "项目 B", Dir: held, Profile: "ws-w2"})
	s.mu.Unlock()
	tt.SetSize(1400, 820)
	s.OpenGitHistory(v.ws.ID)
	ready := func() bool {
		gh := s.gitHistory
		return gh != nil && !gh.blocked() && len(gh.rows) == 2 && gh.refsLoaded && !gh.refsLoading
	}
	until(t, tt, s, ready)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, tt.Texts())
		}
		tt.Frame()
	}

	// Two labels show; the tags wait behind +2.
	if !tt.HasText("+2") {
		t.Fatalf("no count of hidden labels: %v", tt.Texts())
	}
	click("其他分支和标签")
	if !tt.HasText("v1") || !tt.HasText("v2") {
		t.Fatalf("hidden labels not listed: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click("分支 topic")
	click("复制分支名")
	if copied != "topic" {
		t.Fatalf("copied %q", copied)
	}

	// A branch switch waits for the confirmation, and Escape drops it.
	click("分支 topic")
	click("切换到此分支")
	if !tt.HasText("确认切换分支") {
		t.Fatalf("no confirmation: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("确认切换分支") || shellGit(t, dir, "branch", "--show-current") != "main" {
		t.Fatal("Escape must cancel the switch")
	}

	// A branch another workspace holds leads there instead.
	click("分支 held")
	if tt.HasText("切换到此分支") {
		t.Fatal("offers to check out a branch another worktree holds")
	}
	click("转到使用此分支的位置")
	until(t, tt, s, func() bool { return s.gitHistory == nil && s.page == pageWS+"w2" })
}

func TestGitHistoryFilterKeepsUpWithRepo(t *testing.T) {
	s, tt := newShell(t)
	v := openWorkspace(s, "rt-history-filter")
	dir, first, second := initShellGitRepo(t)
	shellGit(t, dir, "branch", "old", first)
	shellGit(t, dir, "branch", "gone", first)
	s.mu.Lock()
	v.ws.Dir = dir
	s.mu.Unlock()
	tt.SetSize(1400, 820)
	s.OpenGitHistory(v.ws.ID)
	settled := func() bool {
		gh := s.gitHistory
		return gh != nil && !gh.blocked() && !gh.loadingMore && gh.loadedKey == gh.listKey()
	}
	until(t, tt, s, settled)
	reload := func(refs ...string) {
		t.Helper()
		s.mu.Lock()
		gh := s.gitHistory
		if refs != nil {
			gh.filter, gh.selectedRefs = githistory.FilterRefs, refs
		}
		s.reloadGitHistory(gh, false)
		s.mu.Unlock()
		until(t, tt, s, settled)
	}

	// Deleted branches leave the filter; with none left it is the current one.
	reload("refs/heads/old", "refs/heads/gone")
	shellGit(t, dir, "branch", "-D", "gone")
	reload()
	s.mu.Lock()
	refs := slices.Clone(s.gitHistory.selectedRefs)
	s.mu.Unlock()
	if !slices.Equal(refs, []string{"refs/heads/old"}) {
		t.Fatalf("filter after delete: %v", refs)
	}

	// A commit outside the filter is offered, not silently missing.
	s.mu.Lock()
	s.gitHistory.statusMsg = "done"
	s.gitHistory.revealID = second
	s.mu.Unlock()
	reload()
	if err := tt.Click("在全部分支中查看"); err != nil {
		t.Fatalf("%v %v", err, tt.Texts())
	}
	until(t, tt, s, func() bool {
		return settled() && s.gitHistory.filter == githistory.FilterAll && s.gitHistory.selectedID == second
	})

	reload("refs/heads/old")
	shellGit(t, dir, "branch", "-D", "old")
	reload()
	until(t, tt, s, func() bool {
		return settled() && s.gitHistory.filter == githistory.FilterHead && len(s.gitHistory.rows) == 2
	})
}

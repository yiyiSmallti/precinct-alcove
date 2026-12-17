package githistory

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDepthReadsPastOnePage(t *testing.T) {
	dir := initTestRepo(t)
	var stream strings.Builder
	for i := range 450 {
		msg := fmt.Sprintf("change %d", i)
		fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter Tester <test@example.com> %d +0000\ndata %d\n%s\n\n", 1700000000+i, len(msg), msg)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stream.String())
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	for _, tc := range []struct {
		depth, atLeast int
		more           bool
	}{{0, 50, true}, {120, 120, true}, {410, 410, false}} {
		r, err := LoadDepth(t.Context(), dir, HistoryOptions{Limit: DefaultLimit}, tc.depth)
		if err != nil || len(r.Items) < tc.atLeast || r.HasMore != tc.more {
			t.Fatalf("depth %d: %d items, more %v, %v", tc.depth, len(r.Items), r.HasMore, err)
		}
		// The caller asks for the next page at len(Items).
		for i, c := range r.Items {
			if want := fmt.Sprintf("change %d", 449-i); c.Subject != want {
				t.Fatalf("depth %d: item %d is %q, want %q", tc.depth, i, c.Subject, want)
			}
		}
	}
}

func TestCheckoutBranchHeldByAnotherWorktree(t *testing.T) {
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", "a\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "first")
	head := mustGit(t, dir, "rev-parse", "HEAD")
	other := filepath.Join(t.TempDir(), "other")
	mustGit(t, dir, "worktree", "add", "-b", "held", other)
	r, err := CheckoutBranch(t.Context(), dir, Ref{ID: "refs/heads/held", Revision: head})
	if err != nil || r.Outcome != OutcomeRefused || !strings.Contains(r.Message, "另一个文件夹") {
		t.Fatalf("held branch: %+v %v", r, err)
	}
	if b := mustGit(t, dir, "branch", "--show-current"); b != "main" {
		t.Fatalf("now on %s", b)
	}
}

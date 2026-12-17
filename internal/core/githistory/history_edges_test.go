package githistory

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistorySearchAllPagesWithinSelectedRefs(t *testing.T) {
	dir := initTestRepo(t)
	// A single local fast-import keeps the test fast while covering matches
	// older than a typical search window.
	var stream strings.Builder
	for i := 0; i < 8010; i++ {
		msg := fmt.Sprintf("change %d", i)
		if i == 0 || i == 8009 {
			msg = "needle " + msg
		}
		fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter Tester <test@example.com> %d +0000\ndata %d\n%s\n\n", 1700000000+i, len(msg), msg)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stream.String())
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	ctx := t.Context()
	opts := HistoryOptions{Filter: FilterRefs, Refs: []string{"refs/heads/main"}, Query: "NEEDLE", Limit: 1}
	r, err := LoadHistory(ctx, dir, opts)
	if err != nil || len(r.Items) != 1 || !r.HasMore || r.Items[0].Subject != "needle change 8009" {
		t.Fatalf("first: %+v %v", r, err)
	}
	opts.HistoryToken = r.HistoryToken
	opts.Skip = 1
	mustGit(t, dir, "checkout", "-b", "other")
	mustGit(t, dir, "commit", "--allow-empty", "-m", "needle unrelated")
	r, err = LoadHistory(ctx, dir, opts)
	if err != nil || len(r.Items) != 1 || r.HasMore || r.Items[0].Subject != "needle change 0" {
		t.Fatalf("second: %+v %v", r, err)
	}
	opts.Skip = 0
	opts.Query = mustGit(t, dir, "rev-parse", "HEAD")
	if page, err := LoadHistory(ctx, dir, opts); err != nil || len(page.Items) != 0 {
		t.Fatalf("search escaped filter: %+v %v", page, err)
	}
}

func TestCommitDiffPathsAndMerge(t *testing.T) {
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "old name.txt", "original\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "root")
	mustGit(t, dir, "checkout", "-b", "topic")
	mustGit(t, dir, "mv", "old name.txt", "新 名称.txt")
	writeRepoFile(t, dir, "an image.bin", "a\x00b")
	writeRepoFile(t, dir, "long.txt", strings.Repeat("text\n", MaxDiffFileLines+1))
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "topic changes")
	mustGit(t, dir, "checkout", "main")
	writeRepoFile(t, dir, "unrelated.txt", "keep\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "main")
	first := mustGit(t, dir, "rev-parse", "HEAD")
	mustGit(t, dir, "merge", "--no-ff", "topic", "-m", "merge topic")
	result, err := LoadCommitDiff(t.Context(), dir, mustGit(t, dir, "rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != 3 || result.ParentOID != first {
		t.Fatalf("merge: %+v", result)
	}
	byPath := map[string]CommitFileDiff{}
	for _, f := range result.Files {
		byPath[f.Path] = f
	}
	if !byPath["an image.bin"].Binary || !byPath["long.txt"].TooBig || byPath["新 名称.txt"].OldPath != "old name.txt" {
		t.Fatalf("paths: %+v", byPath)
	}
}

func TestCheckoutProtectsWorktreeAndFollowsTracker(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	path := writeRepoFile(t, dir, "file.txt", "base\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "first")
	head := mustGit(t, dir, "rev-parse", "HEAD")
	mustGit(t, dir, "remote", "add", "origin", dir)
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", head)
	ref := Ref{ID: "refs/remotes/origin/main", Revision: head}
	if r, err := CheckoutBranch(ctx, dir, ref); err != nil || r.Outcome != OutcomeRefused {
		t.Fatalf("name collision: %+v %v", r, err)
	}
	mustGit(t, dir, "branch", "--track", "local-topic", "origin/main")
	if r, err := CheckoutBranch(ctx, dir, ref); err != nil || r.Branch != "local-topic" {
		t.Fatalf("tracker: %+v %v", r, err)
	}
	mustGit(t, dir, "update-ref", "refs/remotes/origin/new", head)
	if r, err := CheckoutBranch(ctx, dir, Ref{ID: "refs/remotes/origin/new", Revision: head}); err != nil || r.Branch != "new" {
		t.Fatalf("new tracker: %+v %v", r, err)
	}
	writeRepoFile(t, dir, "file.txt", "edited")
	if r, err := CheckoutCommit(ctx, dir, head); err != nil || r.Outcome != OutcomeRefused {
		t.Fatalf("dirty: %+v %v", r, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "edited" {
		t.Fatal("working changes lost")
	}
	// Even a parent process pointing at another repository cannot redirect
	// the user's history or checkout.
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), ".git"))
	if got := readHeadOID(ctx, dir); got != head {
		t.Fatalf("unexpected HEAD %s", got)
	}
}

func TestHistorySearchGraphExcludesHiddenEdges(t *testing.T) {
	items := []Commit{{ID: "3", ParentIDs: []string{"2"}}, {ID: "1", ParentIDs: []string{"0"}}}
	rows := BuildVisibleGraph(items, nil, nil, true)
	if MaxLanes(rows) != 1 || len(rows[0].OutputLanes) != 0 || items[0].ParentIDs[0] != "2" {
		t.Fatalf("search graph %+v", rows)
	}
}

func TestBlameTrailingBlankLine(t *testing.T) {
	got := MapBufferLinesToHead([]string{"a", ""}, []string{"insert", "a", ""})
	if len(got) != 3 || got[0] != -1 || got[1] != 0 || got[2] != 1 {
		t.Fatalf("trailing blank line: %v", got)
	}
}

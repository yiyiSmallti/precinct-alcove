package githistory

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "config", "user.name", "Alice Tester")
	mustGit(t, dir, "config", "user.email", "alice@example.com")
	mustGit(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Alice Tester",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice Tester",
		"GIT_COMMITTER_EMAIL=alice@example.com",
		"LC_ALL=C",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeRepoFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHistoryGraphPagingAndSearch(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	// Commit 1 on main (root).
	writeRepoFile(t, dir, "a.txt", "line1\nline2\n")
	mustGit(t, dir, "add", "a.txt")
	mustGit(t, dir, "commit", "-m", "initial commit\n\nbody details here")
	c1 := mustGit(t, dir, "rev-parse", "HEAD")
	mustGit(t, dir, "tag", "-a", "v0.1.0", "-m", "release v0.1.0")

	// Branch feature with commit 2.
	mustGit(t, dir, "checkout", "-b", "feature/login")
	writeRepoFile(t, dir, "login.go", "package login\n")
	mustGit(t, dir, "add", "login.go")
	mustGit(t, dir, "commit", "--author", "Bob Dev <bob@example.com>", "-m", "feat: add login module")
	c2 := mustGit(t, dir, "rev-parse", "HEAD")

	// Back to main, commit 3, then merge feature/login -> commit 4.
	mustGit(t, dir, "checkout", "main")
	writeRepoFile(t, dir, "main.go", "package main\n")
	mustGit(t, dir, "add", "main.go")
	mustGit(t, dir, "commit", "-m", "chore: add main entry")
	c3 := mustGit(t, dir, "rev-parse", "HEAD")

	mustGit(t, dir, "merge", "--no-ff", "feature/login", "-m", "Merge branch 'feature/login'")
	c4 := mustGit(t, dir, "rev-parse", "HEAD")

	// ListRefs should include both branches and the annotated tag peeled to c1.
	refs, err := ListRefs(ctx, dir, "")
	if err != nil {
		t.Fatalf("ListRefs: %v", err)
	}
	foundTag := false
	for _, r := range refs {
		if r.ID == "refs/tags/v0.1.0" {
			foundTag = true
			if r.Revision != c1 {
				t.Fatalf("tag revision = %s, want %s", r.Revision, c1)
			}
		}
	}
	if !foundTag {
		t.Fatalf("expected v0.1.0 tag in %+v", refs)
	}

	// Paginated LoadHistory (page size 2).
	p1, err := LoadHistory(ctx, dir, HistoryOptions{Filter: FilterAll, Limit: 2})
	if err != nil {
		t.Fatalf("LoadHistory p1: %v", err)
	}
	if len(p1.Items) != 2 || !p1.HasMore || p1.HistoryToken == "" {
		t.Fatalf("unexpected p1: len=%d hasMore=%v token=%q", len(p1.Items), p1.HasMore, p1.HistoryToken)
	}
	if p1.CurrentRef == nil || p1.CurrentRef.ID != "refs/heads/main" || p1.CurrentRef.Revision != c4 {
		t.Fatalf("unexpected CurrentRef: %+v", p1.CurrentRef)
	}

	p2, err := LoadHistory(ctx, dir, HistoryOptions{
		Filter:       FilterAll,
		Limit:        2,
		Skip:         2,
		HistoryToken: p1.HistoryToken,
	})
	if err != nil {
		t.Fatalf("LoadHistory p2: %v", err)
	}
	if len(p2.Items) != 2 || p2.HasMore {
		t.Fatalf("unexpected p2: len=%d hasMore=%v", len(p2.Items), p2.HasMore)
	}
	all := append(append([]Commit(nil), p1.Items...), p2.Items...)
	if len(all) != 4 {
		t.Fatalf("expected 4 commits, got %d", len(all))
	}

	// BuildGraph should identify merge commit and allocate >= 2 swimlanes.
	rows := BuildGraph(all, p1.CurrentRef, p1.RemoteRef)
	if len(rows) != 4 {
		t.Fatalf("expected 4 graph rows, got %d", len(rows))
	}
	if rows[0].Kind != RowHead || !rows[0].IsMerge || rows[0].Commit.ID != c4 {
		t.Fatalf("expected row 0 to be HEAD merge %s, got %+v", c4, rows[0])
	}
	if MaxLanes(rows) < 2 {
		t.Fatalf("expected >= 2 lanes for branched merge history, got %d", MaxLanes(rows))
	}
	// Verify incremental AppendGraph matches BuildGraph.
	st := NewGraphState()
	colors := DefaultColorMap(p1.CurrentRef, p1.RemoteRef)
	inc1 := AppendGraph(p1.Items, st, nil, colors, p1.CurrentRef, p1.RemoteRef)
	inc2 := AppendGraph(p2.Items, st, nil, colors, p1.CurrentRef, p1.RemoteRef)
	incAll := append(inc1, inc2...)
	for i := range rows {
		if rows[i].LaneIndex != incAll[i].LaneIndex || len(rows[i].OutputLanes) != len(incAll[i].OutputLanes) {
			t.Fatalf("row %d mismatch between BuildGraph and AppendGraph", i)
		}
	}

	// FilterRefs for only feature/login should exclude c3 and c4.
	featRes, err := LoadHistory(ctx, dir, HistoryOptions{
		Filter: FilterRefs,
		Refs:   []string{"refs/heads/feature/login"},
	})
	if err != nil {
		t.Fatalf("FilterRefs: %v", err)
	}
	if len(featRes.Items) != 2 || featRes.Items[0].ID != c2 || featRes.Items[1].ID != c1 {
		t.Fatalf("expected [c2, c1], got %+v", featRes.Items)
	}

	// Search by author ("bob"), by message ("main entry"), and by short hash (c3[:7]).
	byAuthor, err := LoadHistory(ctx, dir, HistoryOptions{Filter: FilterAll, Query: "bob"})
	if err != nil || len(byAuthor.Items) != 1 || byAuthor.Items[0].ID != c2 {
		t.Fatalf("search by author failed: err=%v items=%+v", err, byAuthor)
	}
	byHash, err := LoadHistory(ctx, dir, HistoryOptions{Filter: FilterAll, Query: c3[:7]})
	if err != nil || len(byHash.Items) != 1 || byHash.Items[0].ID != c3 {
		t.Fatalf("search by hash failed: err=%v items=%+v", err, byHash)
	}

	// Invalid ref filter rejected.
	if _, err := LoadHistory(ctx, dir, HistoryOptions{Filter: FilterRefs, Refs: []string{"--all"}}); err == nil {
		t.Fatal("expected invalid ref filter to fail")
	}
}

func TestLoadCommitDiff(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	writeRepoFile(t, dir, "hello.txt", "hello\nworld\n")
	mustGit(t, dir, "add", "hello.txt")
	mustGit(t, dir, "commit", "-m", "root commit")
	rootOID := mustGit(t, dir, "rev-parse", "HEAD")

	// Root commit diff should show hello.txt as added with 2 added lines.
	rootDiff, err := LoadCommitDiff(ctx, dir, rootOID)
	if err != nil {
		t.Fatalf("LoadCommitDiff root: %v", err)
	}
	if rootDiff.ParentOID != "" || len(rootDiff.Files) != 1 {
		t.Fatalf("unexpected root diff: %+v", rootDiff)
	}
	if rootDiff.Files[0].Status != "added" || rootDiff.Files[0].Added != 2 || rootDiff.Files[0].Path != "hello.txt" {
		t.Fatalf("unexpected root file diff: %+v", rootDiff.Files[0])
	}

	// Modify hello.txt and add binary file.
	writeRepoFile(t, dir, "hello.txt", "hello\nalcove\nnew line\n")
	if err := os.WriteFile(filepath.Join(dir, "img.bin"), []byte{0, 1, 2, 3, 0, 255}, 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "modify text and add binary")
	c2 := mustGit(t, dir, "rev-parse", "HEAD")

	d2, err := LoadCommitDiff(ctx, dir, c2)
	if err != nil {
		t.Fatalf("LoadCommitDiff c2: %v", err)
	}
	if d2.ParentOID != rootOID || len(d2.Files) != 2 {
		t.Fatalf("unexpected c2 diff: parent=%s files=%d", d2.ParentOID, len(d2.Files))
	}
	byPath := map[string]CommitFileDiff{}
	for _, f := range d2.Files {
		byPath[f.Path] = f
	}
	if f := byPath["hello.txt"]; f.Status != "modified" || f.Added != 2 || f.Removed != 1 {
		t.Fatalf("unexpected hello.txt diff: %+v", f)
	}
	if f := byPath["img.bin"]; !f.Binary || f.Text != "" {
		t.Fatalf("expected binary file without text, got %+v", f)
	}

	// Option-like commit ref rejected.
	if _, err := LoadCommitDiff(ctx, dir, "--help"); err == nil {
		t.Fatal("expected option-like ref to be rejected")
	}
}

func TestCommitDiffTypeChangeKeepsFollowingFilesAligned(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", "hello\nworld\n")
	writeRepoFile(t, dir, "b.txt", "b1\n")
	writeRepoFile(t, dir, "c.txt", "c1\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "before type change")
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b.txt", filepath.Join(dir, "a.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	writeRepoFile(t, dir, "b.txt", "b2\n")
	writeRepoFile(t, dir, "c.txt", "c2\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-m", "file becomes symlink")
	oid := mustGit(t, dir, "rev-parse", "HEAD")

	res, err := LoadCommitDiff(ctx, dir, oid)
	if err != nil {
		t.Fatalf("LoadCommitDiff: %v", err)
	}
	if len(res.Files) != 3 {
		t.Fatalf("files = %+v", res.Files)
	}
	byPath := map[string]CommitFileDiff{}
	for _, f := range res.Files {
		byPath[f.Path] = f
	}
	a := byPath["a.txt"]
	if !strings.Contains(a.Text, "-hello") || !strings.Contains(a.Text, "+b.txt") {
		t.Fatalf("type-changed file lost one of its two diff sections: %q", a.Text)
	}
	if b := byPath["b.txt"]; !strings.Contains(b.Text, "-b1") || !strings.Contains(b.Text, "+b2") || strings.Contains(b.Text, "a.txt") {
		t.Fatalf("b.txt got the wrong diff: %q", b.Text)
	}
	if c := byPath["c.txt"]; !strings.Contains(c.Text, "-c1") || !strings.Contains(c.Text, "+c2") || strings.Contains(c.Text, "b.txt") {
		t.Fatalf("c.txt got the wrong diff: %q", c.Text)
	}
}

func TestSequencerInProgressFindsLinkedWorktree(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	writeRepoFile(t, dir, "a.txt", "a\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "initial")
	wt := filepath.Join(t.TempDir(), "linked")
	mustGit(t, dir, "worktree", "add", "-b", "linked-branch", wt, "HEAD")
	p := mustGit(t, wt, "rev-parse", "--git-path", "sequencer")
	if !filepath.IsAbs(p) {
		p = filepath.Join(wt, p)
	}
	if SequencerInProgress(ctx, wt) {
		t.Fatal("reported a sequencer with none in progress")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("todo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !SequencerInProgress(ctx, wt) {
		t.Fatalf("did not find sequencer at %s in linked worktree", p)
	}
	if InProgressOperation(ctx, wt) != "多提交序列" {
		t.Fatalf("operation = %q", InProgressOperation(ctx, wt))
	}
}

func TestCommitActions(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	writeRepoFile(t, dir, "file.txt", "v1\n")
	mustGit(t, dir, "add", "file.txt")
	mustGit(t, dir, "commit", "-m", "c1")
	c1 := mustGit(t, dir, "rev-parse", "HEAD")

	// Create branch at c1.
	res, err := CreateBranch(ctx, dir, "release/v1", c1)
	if err != nil || res.Outcome != OutcomeLanded || res.Branch != "release/v1" {
		t.Fatalf("CreateBranch failed: res=%+v err=%v", res, err)
	}
	// Duplicate branch refused.
	dup, err := CreateBranch(ctx, dir, "release/v1", c1)
	if err != nil || dup.Outcome != OutcomeRefused {
		t.Fatalf("expected duplicate branch refused, got res=%+v err=%v", dup, err)
	}

	// Commit c2 on main.
	writeRepoFile(t, dir, "extra.txt", "extra\n")
	mustGit(t, dir, "add", "extra.txt")
	mustGit(t, dir, "commit", "-m", "c2 add extra")
	c2 := mustGit(t, dir, "rev-parse", "HEAD")

	// CheckoutBranch to release/v1.
	sw, err := CheckoutBranch(ctx, dir, Ref{ID: "refs/heads/release/v1", Name: "release/v1", Category: RefBranch})
	if err != nil || sw.Outcome != OutcomeLanded || sw.Branch != "release/v1" {
		t.Fatalf("CheckoutBranch failed: res=%+v err=%v", sw, err)
	}

	// CherryPick c2 onto release/v1 -> lands new commit.
	cp, err := CherryPick(ctx, dir, c2)
	if err != nil || cp.Outcome != OutcomeLanded || cp.CommitID == "" || cp.CommitID == c1 {
		t.Fatalf("CherryPick failed: res=%+v err=%v", cp, err)
	}

	// CherryPick c2 again -> empty (already applied).
	cp2, err := CherryPick(ctx, dir, c2)
	if err != nil || cp2.Outcome != OutcomeEmpty {
		t.Fatalf("expected empty cherry-pick, got res=%+v err=%v", cp2, err)
	}

	// Revert the cherry-picked commit -> lands new revert commit.
	rev, err := Revert(ctx, dir, cp.CommitID)
	if err != nil || rev.Outcome != OutcomeLanded || rev.CommitID == cp.CommitID {
		t.Fatalf("Revert failed: res=%+v err=%v", rev, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "extra.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("expected extra.txt removed after revert")
	}

	// CheckoutCommit (detached HEAD) at c1.
	det, err := CheckoutCommit(ctx, dir, c1)
	if err != nil || det.Outcome != OutcomeLanded || det.CommitID != c1 {
		t.Fatalf("CheckoutCommit failed: res=%+v err=%v", det, err)
	}

	// Test conflict + AbortOperation.
	mustGit(t, dir, "checkout", "main")
	writeRepoFile(t, dir, "file.txt", "main-change\n")
	mustGit(t, dir, "add", "file.txt")
	mustGit(t, dir, "commit", "-m", "main edit")

	mustGit(t, dir, "checkout", "-b", "side", c1)
	writeRepoFile(t, dir, "file.txt", "side-change\n")
	mustGit(t, dir, "add", "file.txt")
	mustGit(t, dir, "commit", "-m", "side edit")
	sideOID := mustGit(t, dir, "rev-parse", "HEAD")

	mustGit(t, dir, "checkout", "main")
	conf, err := CherryPick(ctx, dir, sideOID)
	if err != nil || conf.Outcome != OutcomeConflicted {
		t.Fatalf("expected conflicted cherry-pick, got res=%+v err=%v", conf, err)
	}
	if InProgressOperation(ctx, dir) != "cherry-pick" {
		t.Fatalf("expected InProgressOperation=cherry-pick, got %q", InProgressOperation(ctx, dir))
	}
	if err := AbortOperation(ctx, dir, "cherry-pick"); err != nil {
		t.Fatalf("AbortOperation failed: %v", err)
	}
	if op := InProgressOperation(ctx, dir); op != "" {
		t.Fatalf("expected empty operation after abort, got %q", op)
	}
}

func TestBlameFile(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)

	p := writeRepoFile(t, dir, "src/app.go", "package app\n\nfunc a() {}\n")
	mustGit(t, dir, "add", "src/app.go")
	mustGit(t, dir, "commit", "--author", "Alice <alice@example.com>", "-m", "first commit")
	c1 := mustGit(t, dir, "rev-parse", "HEAD")

	writeRepoFile(t, dir, "src/app.go", "package app\n\nfunc a() {}\nfunc b() {}\n")
	mustGit(t, dir, "add", "src/app.go")
	mustGit(t, dir, "commit", "--author", "Bob <bob@example.com>", "-m", "add func b")
	c2 := mustGit(t, dir, "rev-parse", "HEAD")

	// Clean file matches HEAD commits exactly.
	b1 := BlameFile(ctx, p)
	if b1.Kind != BlameReady || len(b1.Lines) != 4 {
		t.Fatalf("unexpected blame result: kind=%s lines=%d", b1.Kind, len(b1.Lines))
	}
	if b1.Commits[b1.Lines[0].CommitIndex].OID != c1 || b1.Commits[b1.Lines[3].CommitIndex].OID != c2 {
		t.Fatalf("wrong blame attribution: line0=%+v line3=%+v commits=%+v", b1.Lines[0], b1.Lines[3], b1.Commits)
	}

	// Uncommitted working-tree edit: add a new line and modify line 3, with CRLF.
	writeRepoFile(t, dir, "src/app.go", "\xef\xbb\xbfpackage app\r\n\r\nfunc aEdited() {}\r\nfunc b() {}\r\n// uncommitted\r\n")
	b2 := BlameFile(ctx, p)
	if b2.Kind != BlameReady || len(b2.Lines) != 5 {
		t.Fatalf("unexpected edited blame result: kind=%s lines=%d", b2.Kind, len(b2.Lines))
	}
	if b2.Lines[0].Uncommitted || b2.Commits[b2.Lines[0].CommitIndex].OID != c1 {
		t.Fatalf("line 1 should stay attributed to c1 despite BOM/CRLF: %+v", b2.Lines[0])
	}
	if !b2.Lines[2].Uncommitted {
		t.Fatalf("line 3 should be uncommitted: %+v", b2.Lines[2])
	}
	if b2.Lines[3].Uncommitted || b2.Commits[b2.Lines[3].CommitIndex].OID != c2 {
		t.Fatalf("line 4 should remain attributed to c2: %+v", b2.Lines[3])
	}
	if !b2.Lines[4].Uncommitted {
		t.Fatalf("line 5 should be uncommitted: %+v", b2.Lines[4])
	}

	// Untracked file.
	untracked := writeRepoFile(t, dir, "newfile.txt", "hello\n")
	bu := BlameFile(ctx, untracked)
	if bu.Kind != BlameUntracked {
		t.Fatalf("expected BlameUntracked, got %s", bu.Kind)
	}

	// Outside any git repo.
	plainDir := t.TempDir()
	plainFile := writeRepoFile(t, plainDir, "x.txt", "plain\n")
	bp := BlameFile(ctx, plainFile)
	if bp.Kind != BlameUnavailable {
		t.Fatalf("expected BlameUnavailable outside repo, got %s", bp.Kind)
	}
}

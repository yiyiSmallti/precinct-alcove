package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
)

// The size of a repository's index says nothing about the size of its
// changes: one whose file list exceeds the output limit still opens,
// stages and commits, and a commit still notices a changed index.
func TestMobileGitLargeIndex(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "Test")
		t.Setenv("GIT_"+who+"_EMAIL", "user@example.invalid")
	}
	git := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("", "init", "-b", "topic")
	blob := strings.TrimSpace(git("same", "hash-object", "-w", "--stdin"))
	var entries, names strings.Builder
	long := strings.Repeat("n", 200)
	for i := range 20_000 {
		name := fmt.Sprintf("d%03d/%s%05d", i%200, long, i)
		fmt.Fprintf(&entries, "100644 %s\t%s\x00", blob, name)
		names.WriteString(name + "\x00")
	}
	if entries.Len() <= 4<<20 {
		t.Fatalf("index listing is only %d bytes", entries.Len())
	}
	git(entries.String(), "update-index", "-z", "--index-info")
	git("", "commit", "-q", "-m", "base")
	// Not checked out, as in a sparse worktree: nothing has changed.
	git(names.String(), "update-index", "-z", "--skip-worktree", "--stdin")

	status := func() ([]mobileResult, mobileRequest) {
		t.Helper()
		got, err := mobileGit(ctx, dir, mesh.MethodGitStatus, mobileRequest{})
		if err != nil {
			t.Fatal(err)
		}
		r := got.(mobileResult)
		return r["files"].([]mobileResult), mobileRequest{Message: "change", Branch: r["branch"].(string), Revision: r["revision"].(string)}
	}
	files, clean := status()
	if len(files) != 0 {
		t.Fatal("clean repository has changes", len(files))
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mobileGit(ctx, dir, mesh.MethodGitStage, mobileRequest{Paths: []string{"new.txt"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mobileGit(ctx, dir, mesh.MethodGitCommit, clean); err == nil {
		t.Fatal("committed an index the phone had not seen")
	}
	files, seen := status()
	if len(files) != 1 || files[0]["path"] != "new.txt" {
		t.Fatal(files)
	}
	if _, err := mobileGit(ctx, dir, mesh.MethodGitCommit, seen); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(git("", "show", "--name-only", "--format=", "HEAD")); got != "new.txt" {
		t.Fatal(got)
	}
}

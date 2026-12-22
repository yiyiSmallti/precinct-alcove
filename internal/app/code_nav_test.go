package app

import (
	"path/filepath"
	"testing"
)

// A task's copy has its project's answer only for commits the default branch
// holds: a pull request's code is asked about on its own.
func TestCodeTrustOfCopies(t *testing.T) {
	a := invApp(t)
	repo, copyDir := t.TempDir(), t.TempDir()
	git := func(args ...string) string {
		return gitAt(t, repo, args...)
	}
	git("init", "-q", "-b", "main")
	git("commit", "--allow-empty", "-qm", "merged")
	merged := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", merged)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	git("commit", "--allow-empty", "-qm", "someone's")
	theirs := git("rev-parse", "HEAD")

	check := func(what, dir, base string, want CodeTrust) {
		t.Helper()
		if got := a.CodeTrustOf(dir, repo, base); got != want {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	check("a new project", repo, "", CodeTrustUnasked)
	if err := a.SetCodeTrust(repo, CodeTrustAllowed); err != nil {
		t.Fatal(err)
	}
	check("the project", repo, "", CodeTrustAllowed)
	check("a copy of merged code", copyDir, merged, CodeTrustAllowed)
	check("a copy of other code", copyDir, theirs, CodeTrustUnasked)
	check("a copy of unknown code", copyDir, "", CodeTrustUnasked)
	check("another project", filepath.Join(copyDir, "x"), "", CodeTrustUnasked)
	if err := a.SetCodeTrust(copyDir, CodeTrustDenied); err != nil {
		t.Fatal(err)
	}
	check("a copy with its own answer", copyDir, merged, CodeTrustDenied)
	// The answer sits beside the project's other settings.
	if err := a.updateProject(repo, map[string]any{"trusted": "x"}); err != nil {
		t.Fatal(err)
	}
	check("after another setting", repo, "", CodeTrustAllowed)
}

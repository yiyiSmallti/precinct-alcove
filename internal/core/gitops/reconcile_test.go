package gitops

import (
	"strings"
	"testing"
)

func TestPullPatchCollision(t *testing.T) {
	for _, action := range []Action{Pull, Sync} {
		t.Run(string(action), func(t *testing.T) {
			r, peer := published(t)
			r.git("config", "pull.rebase", "true")
			if action == Sync {
				r.git("config", "pull.rebase", "false")
				r.git("config", "branch.main.rebase", "merges")
			}
			r.write("a", "name = \"AB\"\n")
			r.git("commit", "-am", "local")
			head := r.git("rev-parse", "HEAD")
			peer.write("a", "name = \"A B\"\n")
			peer.git("commit", "-am", "remote")
			peer.git("push")
			if action == Sync {
				r.git("fetch")
			}
			err := r.load().Execute(t.Context(), Request{Action: action})
			if err == nil || r.load().Operation != "merge" || r.git("rev-parse", "HEAD") != head || r.git("rev-parse", "MERGE_HEAD") != peer.git("rev-parse", "HEAD") {
				t.Fatalf("local edit not retained for merge: %v", err)
			}
			if body := r.read("a"); !strings.Contains(body, "\"AB\"") || !strings.Contains(body, "\"A B\"") {
				t.Fatal(body)
			}
		})
	}
}

func TestPullExactTwinKeepsRebase(t *testing.T) {
	r, peer := published(t)
	r.git("config", "pull.rebase", "true")
	r.write("a", "same\n")
	r.git("commit", "-am", "local twin")
	r.write("local", "local")
	r.git("add", "local")
	r.git("commit", "-m", "mine")
	peer.write("a", "same\n")
	peer.git("commit", "-am", "remote twin")
	peer.git("push")
	r.git("fetch")
	if r.load().patchCollision(t.Context(), peer.git("rev-parse", "HEAD")) {
		t.Fatal("identical patch reported as collision")
	}
	r.apply(Request{Action: Pull})
	if got := r.git("log", "--format=%s", "origin/main..HEAD"); got != "mine" || r.git("rev-parse", "HEAD^") != peer.git("rev-parse", "HEAD") {
		t.Fatal(got)
	}
}

func TestRebaseOriginalForkPoint(t *testing.T) {
	r, peer := published(t)
	peer.write("obsolete", "dropped")
	peer.git("add", "obsolete")
	peer.git("commit", "-m", "old upstream")
	peer.git("push")
	r.git("fetch")
	r.git("switch", "--no-track", "-c", "topic", "origin/main")
	r.write("feature", "keep")
	r.git("add", "feature")
	r.git("commit", "-m", "feature")
	// Replace the upstream commit from the peer, leaving the local
	// tracking ref at the original fork point until rebase fetches.
	peer.git("rm", "obsolete")
	peer.write("replacement", "new base")
	peer.git("add", "replacement")
	peer.git("commit", "--amend", "-m", "rewritten upstream")
	peer.git("push", "--force-with-lease")
	r.write("a", "pending")
	r.apply(Request{Action: Rebase, Name: "origin/main", Confirmed: true})
	if got := r.git("log", "--format=%s", "origin/main..HEAD"); got != "feature" || r.git("ls-files", "obsolete") != "" || r.read("replacement") != "new base" || r.read("feature") != "keep" || r.read("a") != "pending" {
		t.Fatal(got)
	}
	if refs := r.git("for-each-ref", "refs/alcove/rebase"); refs != "" {
		t.Fatal(refs)
	}
}

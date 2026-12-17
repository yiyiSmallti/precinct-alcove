package filepreview

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

func TestServerInlineBlameEndpointAndToggle(t *testing.T) {
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Blame Tester",
			"GIT_AUTHOR_EMAIL=blame@example.com",
			"GIT_COMMITTER_NAME=Blame Tester",
			"GIT_COMMITTER_EMAIL=blame@example.com",
			"LC_ALL=C",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "commit.gpgsign", "false")

	codePath := filepath.Join(dir, "demo.go")
	if err := os.WriteFile(codePath, []byte("package demo\n\nfunc Hi() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "demo.go")
	run("commit", "-m", "add demo.go")

	// Add an uncommitted line on disk.
	if err := os.WriteFile(codePath, []byte("package demo\n\nfunc Hi() {}\nfunc New() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	u := srv.URLWithBlame(codePath, false, true)
	resp, body := httpGet(t, u, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("blame preview status = %d", resp.StatusCode)
	}
	if !strings.Contains(body, `id="blameBtn"`) || !strings.Contains(body, `var blameOn = true;`) {
		t.Fatalf("expected inline blame controls enabled in HTML")
	}

	baseNoQuery, _, _ := strings.Cut(u, "?")
	resp, rawJSON := httpGet(t, baseNoQuery+"/blame", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/blame status = %d", resp.StatusCode)
	}
	var got githistory.BlameResult
	if err := json.Unmarshal([]byte(rawJSON), &got); err != nil {
		t.Fatalf("unmarshal blame json: %v\n%s", err, rawJSON)
	}
	if got.Kind != githistory.BlameReady || len(got.Commits) != 1 || len(got.Lines) != 4 {
		t.Fatalf("unexpected blame result: %+v", got)
	}
	if got.Commits[0].Author != "Blame Tester" || got.Commits[0].Summary != "add demo.go" {
		t.Fatalf("unexpected commit metadata: %+v", got.Commits[0])
	}
	if got.Lines[0].Uncommitted || !got.Lines[3].Uncommitted {
		t.Fatalf("expected line 1 committed and line 4 uncommitted: %+v", got.Lines)
	}

	// Wrong token on /blame must return 404.
	badTokenURL := strings.Replace(baseNoQuery, srv.token, strings.Repeat("0", len(srv.token)), 1) + "/blame"
	resp, _ = httpGet(t, badTokenURL, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for bad token on /blame, got %d", resp.StatusCode)
	}
}

func TestBlameSnapshotIsBoundToRenderedFile(t *testing.T) {
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "notes.md")
	before := []byte("# Old\n")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	u := srv.URLWithBlame(path, true, true)
	_, body := httpGet(t, u, nil)
	snapshot := "?snapshot=" + blameDigest(before)
	if !strings.Contains(body, snapshot) || !strings.Contains(body, "blameCard") {
		t.Fatal("missing snapshot for markup source view")
	}
	if err := os.WriteFile(path, []byte("inserted\n# Old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base, _, _ := strings.Cut(u, "?")
	_, raw := httpGet(t, base+"/blame"+snapshot, nil)
	var result githistory.BlameResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Kind != "stale" || len(result.Lines) > 0 {
		t.Fatalf("mismatched snapshot: %s, %v", raw, err)
	}
	_, body = httpGet(t, srv.URLWithBlame(path, true, false), nil)
	if strings.Contains(body, "blameCard") {
		t.Fatal("blame leaked into normal markdown view")
	}
}

package shell

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/githistory"
)

func initShellGitRepo(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=UI Tester",
			"GIT_AUTHOR_EMAIL=ui@example.com",
			"GIT_COMMITTER_NAME=UI Tester",
			"GIT_COMMITTER_EMAIL=ui@example.com",
			"LC_ALL=C",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	run("config", "commit.gpgsign", "false")

	f1 := filepath.Join(dir, "main.go")
	if err := os.WriteFile(f1, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go")
	run("commit", "-m", "feat: initial setup")
	c1 := run("rev-parse", "HEAD")

	f2 := filepath.Join(dir, "helper.go")
	if err := os.WriteFile(f2, []byte("package main\n\nfunc helper() string { return \"ok\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "helper.go")
	run("commit", "-m", "feat: add helper function")
	c2 := run("rev-parse", "HEAD")

	return dir, c1, c2
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestGitHistoryOverlayE2E(t *testing.T) {
	s, tt := newShell(t)

	var copyMu sync.Mutex
	var copied []string
	s.CopyText = func(text string) {
		copyMu.Lock()
		copied = append(copied, text)
		copyMu.Unlock()
	}

	v := openWorkspace(s, "rt-githistory")
	dir, c1, c2 := initShellGitRepo(t)
	s.mu.Lock()
	v.ws.Dir = dir
	s.mu.Unlock()

	s.OpenGitHistory(v.ws.ID)

	// Wait for history rows and commit diff to load.
	waitForCondition(t, 4*time.Second, "git history rows and diff", func() bool {
		tt.Frame()
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.gitHistory != nil && len(s.gitHistory.rows) == 2 && s.gitHistory.diffRes != nil
	})

	tt.Frame()
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, "feat: add helper function") || !strings.Contains(texts, "feat: initial setup") {
		t.Fatalf("expected commit subjects in view, got:\n%s", texts)
	}
	if !strings.Contains(texts, "helper.go") {
		t.Fatalf("expected changed file helper.go in commit details, got:\n%s", texts)
	}

	// Copy commit hash.
	if err := tt.Click("复制哈希"); err != nil {
		t.Fatalf("click 复制哈希: %v", err)
	}
	copyMu.Lock()
	gotCopy := append([]string(nil), copied...)
	copyMu.Unlock()
	if len(gotCopy) == 0 || gotCopy[0] != c2 {
		t.Fatalf("copied = %v, want [%s]", gotCopy, c2)
	}

	// Create branch from selected commit via confirm strip.
	if err := tt.Click("建分支"); err != nil {
		t.Fatalf("click 建分支: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	if s.gitHistory == nil || s.gitHistory.pending == nil {
		s.mu.Unlock()
		t.Fatal("expected create-branch confirm strip to be open")
	}
	s.gitHistory.pending.branchName = "feat/from-ui"
	s.mu.Unlock()
	tt.Frame()

	if err := tt.Click("确认创建分支"); err != nil {
		t.Fatalf("click 确认创建分支: %v", err)
	}
	waitForCondition(t, 4*time.Second, "branch feat/from-ui created", func() bool {
		tt.Frame()
		cmd := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/feat/from-ui")
		cmd.Dir = dir
		return cmd.Run() == nil
	})

	// While branch references are refreshing the checkout controls stay disabled.
	until(t, tt, s, func() bool { return s.gitHistory != nil && !s.gitHistory.blocked() && s.gitHistory.diffRes != nil })

	// Checkout c1 (detached HEAD) via confirm strip.
	s.mu.Lock()
	s.selectGitCommit(s.gitHistory, c1)
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("检出"); err != nil {
		t.Fatalf("click 检出: %v", err)
	}
	tt.Frame()
	if err := tt.Click("确认检出提交"); err != nil {
		t.Fatalf("click 确认检出提交: %v", err)
	}
	waitForCondition(t, 4*time.Second, "checkout detached c1", func() bool {
		tt.Frame()
		cmd := exec.Command("git", "rev-parse", "HEAD")
		cmd.Dir = dir
		out, err := cmd.Output()
		return err == nil && strings.TrimSpace(string(out)) == c1
	})

	until(t, tt, s, func() bool {
		return s.gitHistory != nil && !s.gitHistory.blocked() && s.gitHistory.currentRef != nil && s.gitHistory.currentRef.Revision == c1
	})

	// Explain commit with agent should close overlay and trigger a new task.
	if err := tt.Click("让 Agent 解释"); err != nil {
		t.Fatalf("click 让 Agent 解释: %v", err)
	}
	tt.Frame()
	s.mu.Lock()
	closed := s.gitHistory == nil
	s.mu.Unlock()
	if !closed {
		t.Fatal("expected Git history overlay to close after clicking 让 Agent 解释")
	}
	explainSettled(t, tt, s, v)
}

func TestFilePreviewInlineBlameToggleE2E(t *testing.T) {
	s, tt := newShell(t)
	defer s.ClosePreviewServer()

	v := openWorkspace(s, "rt-blame")
	dir, _, _ := initShellGitRepo(t)
	goFile := filepath.Join(dir, "main.go")
	s.mu.Lock()
	v.ws.Dir = dir
	s.mu.Unlock()

	go s.openFilePreview(v.ws.ID, goFile, nil, 0)
	waitForCondition(t, 4*time.Second, "file preview opened", func() bool {
		tt.Frame()
		s.mu.Lock()
		defer s.mu.Unlock()
		fp := s.previewOf(v)
		return fp != nil && fp.url != ""
	})

	// The button may come some frames after the preview does.
	waitForCondition(t, 10*time.Second, "Blame toggle clicked", func() bool {
		tt.Frame()
		return tt.Click("显示 Blame") == nil
	})

	var blameURL string
	waitForCondition(t, 4*time.Second, "preview URL reloaded with blame=1", func() bool {
		tt.Frame()
		s.mu.Lock()
		defer s.mu.Unlock()
		fp := s.previewOf(v)
		if fp != nil && fp.blame && strings.Contains(fp.url, "blame=1") {
			blameURL = fp.url
			return true
		}
		return false
	})

	baseNoQuery, _, _ := strings.Cut(blameURL, "?")
	resp, err := http.Get(baseNoQuery + "/blame")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/blame status = %d", resp.StatusCode)
	}
	var got githistory.BlameResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal blame: %v", err)
	}
	if got.Kind != githistory.BlameReady || len(got.Commits) != 1 || got.Commits[0].Author != "UI Tester" {
		t.Fatalf("unexpected blame payload: %+v", got)
	}
}

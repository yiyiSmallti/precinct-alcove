//go:build e2e && !windows

package shell

// The terminal side panel's 改动 for a session whose folder is a
// subdirectory of a Git repository (alcove#110). Failure modes, written
// before the e2e: git status lists repository-relative paths ("sub/a.txt")
// that the panel then reads relative to the session folder, so a changed
// file's diff comes back empty and an untracked file is looked for at
// sub/sub/new.txt; paths outside the folder show up.
//
// Real git on a temporary repository, the panel's own refresh and patch
// loading. Writes e2e/report/terminal-changes-subdir.md (or
// ALCOVE_TERMINAL_CHANGES_REPORT).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalChangesSubdirEndToEnd(t *testing.T) {
	s, tt := newShell(t)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	os.WriteFile(filepath.Join(repo, "sub", "a.txt"), []byte("one\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "top.txt"), []byte("top\n"), 0o644)
	git("add", ".")
	git("commit", "-qm", "init")
	os.WriteFile(filepath.Join(repo, "sub", "a.txt"), []byte("one\ntwo\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "sub", "new.txt"), []byte("fresh\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "top.txt"), []byte("top changed\n"), 0o644)

	var lines []string
	step := func(name string, ok bool, detail string) {
		t.Helper()
		res := "PASS"
		if !ok {
			res = "FAIL"
			t.Errorf("%s: %s", name, detail)
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s |", name, res, strings.ReplaceAll(detail, "|", "/")))
	}
	defer func() {
		dir := os.Getenv("ALCOVE_TERMINAL_CHANGES_REPORT")
		if dir == "" {
			dir = filepath.Join("..", "..", "e2e", "report")
		}
		body := fmt.Sprintf("# 终端会话侧栏「改动」：会话文件夹是仓库子目录（alcove#110）\n\n%s/%s · %s\n\n复现：`go test -p 2 -tags e2e ./internal/shell -run '^TestTerminalChangesSubdirEndToEnd$' -count=1 -v`。临时仓库里 sub/a.txt 改动、sub/new.txt 未跟踪、top.txt（子目录外）改动；会话文件夹为 sub，走面板自己的 refreshChanges 与 loadPatch。\n\n| 步骤 | 结果 | 说明 |\n| --- | --- | --- |\n%s\n",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339), strings.Join(lines, "\n"))
		os.WriteFile(filepath.Join(dir, "terminal-changes-subdir.md"), []byte(body), 0o644)
	}()

	tk := &taskView{meta: tasks.Task{ID: "term-subdir", Runtime: tasks.RuntimeTerminal, Terminal: &tasks.Terminal{Program: termsess.Shell}}}
	tk.term = &termState{dir: filepath.Join(repo, "sub"), patches: map[string]string{}}
	ts := tk.term
	s.mu.Lock()
	ts.changesAt = time.Now().Add(-time.Hour)
	s.refreshChanges(tk)
	s.mu.Unlock()
	until(t, tt, s, func() bool { return !ts.changesBusy })
	s.mu.Lock()
	var paths []string
	for _, c := range ts.changes {
		paths = append(paths, c.code+" "+c.path)
	}
	s.mu.Unlock()
	got := strings.Join(paths, ", ")
	step("改动列表按会话文件夹列出、不含文件夹外的文件", len(paths) == 2 && strings.Contains(got, "M a.txt") && strings.Contains(got, "?? new.txt") && !strings.Contains(got, "top.txt"), got)

	s.mu.Lock()
	s.loadPatch(tk, "a.txt")
	s.loadPatch(tk, "new.txt")
	s.mu.Unlock()
	until(t, tt, s, func() bool { return ts.patches["a.txt"] != "…" && ts.patches["new.txt"] != "…" })
	s.mu.Lock()
	pa, pn := ts.patches["a.txt"], ts.patches["new.txt"]
	s.mu.Unlock()
	step("已跟踪文件的 diff 有内容", strings.Contains(pa, "+two") && strings.Contains(pa, "sub/a.txt"), firstLines(pa, 6))
	step("未跟踪文件读到内容", strings.Contains(pn, "+fresh"), firstLines(pn, 3))
}

func firstLines(s string, n int) string {
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, " ⏎ ")
}

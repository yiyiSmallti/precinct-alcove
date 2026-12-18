//go:build e2e

// End-to-end checks for the diff view (SPEC 3.4, ADR 0008, M6 block 3):
// a worktree task's diff against its base, driven through the shell model
// and rendered off screen. Writes e2e/report/diff.md.
//
// Ways this can fail:
//
//	D1  a committed change, an uncommitted edit, a deletion, a rename and
//	    an untracked file are not each listed with the right status
//	D2  binary previews or on-demand loading of large changes fail
//	D3  the node_modules dependency link is listed as a change
//	D4  refresh after another edit does not show it
//	D5  a task without a worktree does not show the no-worktree message
package e2e

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

func TestDiff(t *testing.T) {
	ctx := context.Background()
	work := shortTemp(t)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	r := &report{t: t, title: "diff 查看 e2e（ADR 0008 · M6 block 3）", file: "diff.md"}
	defer r.write(fmt.Sprintf("Index · %s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	// The workspace is a git repository with an ignored dependency dir.
	wsDir := filepath.Join(work, "repo")
	os.MkdirAll(filepath.Join(wsDir, "node_modules", "pkg"), 0o755)
	os.WriteFile(filepath.Join(wsDir, "node_modules", "pkg", "index.js"), []byte("module.exports=1\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, "file.txt"), []byte("line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, "edit.txt"), []byte("aa\nbb\ncc\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, "gone.txt"), []byte("bye\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, "old.txt"), []byte("r1\nr2\nr3\nr4\nr5\nr6\n"), 0o644)
	os.WriteFile(filepath.Join(wsDir, ".gitignore"), []byte("node_modules/\n"), 0o644)
	mustGit(t, wsDir, "init")
	mustGit(t, wsDir, "-c", "user.email=t@t", "-c", "user.name=t", "add", ".")
	mustGit(t, wsDir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init")

	sh := shell.New(nil)
	pub, _, _ := ed25519.GenerateKey(nil)
	a := testApp(t, work, app.Config{
		TrustedKeys: []ed25519.PublicKey{pub},
		Answerer:    &scriptedAnswerer{outcome: "allowed-once"}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
	})
	defer a.Close()
	sh.App = a
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}

	w, err := a.CreateWorkspace(ctx, "仓库", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// A worktree task.
	tkID := "chat-diff-" + fmt.Sprint(time.Now().UnixNano())
	wt, err := a.PrepareWorktree(w, tkID)
	if err != nil {
		t.Fatal(err)
	}
	tk := tasks.Task{ID: tkID, Title: "diff 任务", Runtime: "index", Worktree: wt, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := a.Tasks.Put(w.ID, tk); err != nil {
		t.Fatal(err)
	}

	// In the worktree: a committed change and a committed rename, an
	// uncommitted edit, a deletion, an untracked file, a binary file, an
	// oversized file.
	wtDir := wt.Path
	os.WriteFile(filepath.Join(wtDir, "file.txt"), []byte("line1\nCHANGED\nline3\nline4\nline5\nline6\nline7\nline8\nNEWLINE\n"), 0o644)
	mustGit(t, wtDir, "mv", "old.txt", "renamed.txt")
	mustGit(t, wtDir, "-c", "user.email=t@t", "-c", "user.name=t", "add", "-A")
	mustGit(t, wtDir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "work")
	// Uncommitted now: edit edit.txt, delete gone.txt, new untracked files.
	os.WriteFile(filepath.Join(wtDir, "edit.txt"), []byte("aa\ndocument diff --git a/example b/example\ncc\n"), 0o644)
	os.Remove(filepath.Join(wtDir, "gone.txt"))
	os.WriteFile(filepath.Join(wtDir, "untracked.txt"), []byte("u1\nu2\n"), 0o644)
	bin := make([]byte, 64)
	bin[3] = 0
	os.WriteFile(filepath.Join(wtDir, "bin.dat"), bin, 0o644)
	var big strings.Builder
	for i := 0; i < 10100; i++ {
		fmt.Fprintf(&big, "big line %d\n", i)
	}
	os.WriteFile(filepath.Join(wtDir, "big.txt"), []byte(big.String()), 0o644)

	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 1600)
	see := func(cond func() bool, d time.Duration) error {
		for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
			tt.Frame()
			if cond() {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("not seen in %s; on screen: %s", d, strings.Join(tt.Texts(), " | "))
			}
		}
	}
	has := func(sub string) bool {
		for _, x := range tt.Texts() {
			if strings.Contains(x, sub) {
				return true
			}
		}
		return false
	}

	// Exercise the render callbacks with the same lock held as a window frame.
	tt.Frame()
	if err := tt.Click("看板"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("查看改动"); err != nil {
		t.Fatal(err)
	}
	err = see(func() bool {
		return has("file.txt") && has("edit.txt") && has("gone.txt") && has("renamed.txt") && has("untracked.txt") && has("二进制文件") && has("加载大文件") && has("document diff --git a/example b/example")
	}, 10*time.Second)
	r.step("查看改动列出提交内、未提交、删除、重命名、未跟踪文件", err, "")
	if err != nil {
		return
	}

	// (D1) Statuses.
	err = nil
	for _, want := range []string{"新增", "修改", "删除", "重命名"} {
		if !has(want) {
			err = fmt.Errorf("missing status %q", want)
		}
	}
	// The patch's own line stays one line of edit.txt's diff: a diff line
	// draws its sign in a column of its own, so the words come without the
	// + and the sign stands beside them, and no file named example is listed.
	if err == nil && !has("document diff --git a/example b/example") {
		err = fmt.Errorf("patch text is not a line of edit.txt's diff")
	}
	if err == nil && slices.Contains(tt.Texts(), "example") {
		err = fmt.Errorf("patch text was split into a spurious file")
	}
	if err == nil && !addedLine(tt.Texts(), "document diff --git a/example b/example") {
		err = fmt.Errorf("patch text is not drawn as an added line")
	}
	if err == nil && !has("有未提交的改动") {
		err = fmt.Errorf("missing uncommitted note")
	}
	if err == nil && !has("alcove/"+tkID) {
		err = fmt.Errorf("missing branch")
	}
	if err == nil && !has("+2 −1") { // file.txt: one line changed, one added
		err = fmt.Errorf("missing +2 −1 count")
	}
	if err == nil && !has("old.txt → renamed.txt") {
		err = fmt.Errorf("missing rename row")
	}
	r.step("文件状态、分支、未提交标注正确（D1）", err, "")

	// (D2) Placeholders.
	err = nil
	if !has("二进制文件") {
		err = fmt.Errorf("no binary placeholder")
	}
	if err == nil && !has("加载大文件") {
		err = fmt.Errorf("no oversize placeholder")
	}
	if err == nil && has("big line 100") {
		err = fmt.Errorf("oversized content shown")
	}
	// The small sections load on their own goroutines and, with no window
	// Post here, land between frames: one landing above big.txt between
	// finding the button and the press moves the button, and the click
	// misses it. Wait for every small section to be drawn, then press again
	// whenever the button is still there.
	if err == nil {
		err = see(func() bool {
			texts := tt.Texts()
			for _, line := range []string{"NEWLINE", "bye", "r6", "u2"} {
				if !slices.Contains(texts, line) {
					return false
				}
			}
			return true
		}, 10*time.Second)
	}
	if err == nil {
		const load = "加载大文件（10100 行改动）"
		var clickErr error
		pressed := time.Time{}
		err = see(func() bool {
			if has("big line 0") {
				return true
			}
			if time.Since(pressed) > time.Second && has(load) {
				clickErr, pressed = tt.Click(load), time.Now()
			}
			return clickErr != nil
		}, 10*time.Second)
		if err == nil {
			err = clickErr
		}
	}
	r.step("二进制显示占位，大文件点击后显示内容（D2）", err, "")

	// (D2) A huge untracked file is counted, not read whole.
	err = nil
	huge := filepath.Join(wtDir, "huge.txt")
	hf, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(strings.Repeat("x", 1023) + "\n")
	for i := 0; i < 64<<10; i++ { // 64 MiB
		hf.Write(line)
	}
	hf.Close()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	d, err := worktree.DiffWorktree(wt)
	runtime.ReadMemStats(&after)
	if err == nil {
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 16<<20 {
			err = fmt.Errorf("diff allocated %d MiB for a 64 MiB untracked file", grew>>20)
		}
	}
	if err == nil {
		i := slices.IndexFunc(d.Files, func(f worktree.FileDiff) bool { return f.Path == "huge.txt" })
		if i < 0 || !d.Files[i].TooBig || d.Files[i].Added != 64<<10 {
			err = fmt.Errorf("huge.txt not counted as too big: %+v", d.Files)
		}
	}
	os.Remove(huge)
	r.step("超大未跟踪文件只数行、不整读进内存（D2）", err, "")

	// (D3) The dependency link is not a change.
	err = nil
	if has("node_modules") {
		err = fmt.Errorf("node_modules listed")
	}
	r.step("node_modules 依赖链接不在改动里（D3）", err, "")

	// (D4) Refresh after another edit.
	os.WriteFile(filepath.Join(wtDir, "later.txt"), []byte("late\n"), 0o644)
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	err = see(func() bool { return has("later.txt") }, 10*time.Second)
	r.step("刷新后看到新改动（D4）", err, "")

	// (D5) A task without a worktree.
	plainID := "chat-plain-" + fmt.Sprint(time.Now().UnixNano())
	plain := tasks.Task{ID: plainID, Title: "普通任务", Runtime: "index", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := a.Tasks.Put(w.ID, plain); err != nil {
		t.Fatal(err)
	}
	sh.OpenTaskDiff(w.ID, plainID)
	err = see(func() bool { return has("这个任务没在独立副本里跑，没有改动可以对比") }, 10*time.Second)
	r.step("无 worktree 的任务显示提示（D5）", err, "")
}

// addedLine reports whether the diff draws text as a line it added: the sign
// column beside its words holds +, and its old number's column is empty, as a
// line the change brings has no line before it. A diff line draws its sign in
// a column of its own, so the words alone never carry the +.
func addedLine(texts []string, text string) bool {
	for i, x := range texts {
		if x != text {
			continue
		}
		// The row reads: its label, its old number, its new number, its sign,
		// then its words.
		if i < 3 {
			return false
		}
		return texts[i-1] == "+" && texts[i-3] == ""
	}
	return false
}

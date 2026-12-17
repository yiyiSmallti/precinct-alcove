//go:build e2e && !windows

package shell

// Terminal sessions, phase 2, end to end (ADR 0014「分期」第 2 期 and
// 「验收」8; ADR 0011「在终端里接手」). Fake claude (e2e/faketerm) runs in
// the terminal and, behind a fake native executor (e2e/fakeruntime, kind
// claude-code-native), as `claude -p --resume <id>` per turn.
//
// Failure modes: a choice shows no card, the card's answer does not reach
// claude as the hook's updatedInput, or 在终端里回答 still answers; the 「/」
// menu misses the user's own command, a click does not put it in, or a
// picker command does not switch to the terminal; an attached image does
// not reach the program as a path, or its message shows no picture; 转成
// 任务 leaves the terminal's program running while the task's runtime
// takes the session, resumes another agent session, or changes the
// repository sessionId; 在终端里打开 starts the terminal before the runtime
// let go, the task still takes input while held, or the hold stays after
// the terminal is turned back; the ledger starts a second record or its
// seq jumps.
//
// ALCOVE_TERMINAL_P2_REPORT names the folder of the report; a temporary
// one otherwise.

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/sessexport"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalSessionsPhase2EndToEnd(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the hooks need it")
	}
	work := t.TempDir()
	report := os.Getenv("ALCOVE_TERMINAL_P2_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report))
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report}
	defer func() {
		var b strings.Builder
		b.WriteString("# 终端会话第 2 期 e2e（ADR 0014 第 2 期、验收 8；ADR 0011 在终端里接手）\n\n")
		fmt.Fprintf(&b, "%s/%s · %s · 假 `claude`（e2e/faketerm）在终端里跑；假本机执行者（e2e/fakeruntime，kind claude-code-native）每轮跑 `claude -p --resume <id>`。\n\n", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339))
		b.WriteString("复现：`ALCOVE_TERMINAL_P2_REPORT=$PWD/e2e/report/terminal-sessions-p2 go test -p 2 -tags e2e ./internal/shell -run TestTerminalSessionsPhase2EndToEnd -count=1`\n\n")
		b.WriteString("| 验收 | 步骤 | 结果 | 证据 |\n|---|---|---|---|\n")
		for _, s := range r.steps {
			b.WriteString(s + "\n")
		}
		os.WriteFile(filepath.Join(report, "report.md"), []byte(b.String()), 0o644)
	}()

	// The fake programs, the fake executor, a login shell that keeps the
	// test's PATH, and their homes.
	bin := filepath.Join(work, "bin")
	must(os.MkdirAll(bin, 0o755))
	for out, pkg := range map[string]string{filepath.Join(bin, "claude"): "./e2e/faketerm", filepath.Join(work, "fakeruntime"): "./e2e/fakeruntime"} {
		build := exec.Command("go", "build", "-o", out, pkg)
		build.Dir = filepath.Join("..", "..")
		if b, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, b)
		}
	}
	loginsh := filepath.Join(bin, "loginsh")
	must(os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755))
	fake := filepath.Join(work, "fake")
	must(os.MkdirAll(fake, 0o755))
	rtLog := filepath.Join(fake, "runtime.log")
	defer func() {
		for _, f := range []string{"claude.input", "claude.args", "claude.hooks", "claude.holders", "runtime.log"} {
			if b, err := os.ReadFile(filepath.Join(fake, f)); err == nil {
				os.MkdirAll(filepath.Join(report, "fake"), 0o755)
				os.WriteFile(filepath.Join(report, "fake", f), b, 0o644)
			}
		}
	}()
	claudeHome := filepath.Join(work, "claude-home")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fake)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("CODEX_HOME", filepath.Join(work, "codex-home"))
	// The user's own command, in Claude Code's personal commands folder.
	must(os.MkdirAll(filepath.Join(claudeHome, "commands"), 0o755))
	must(os.WriteFile(filepath.Join(claudeHome, "commands", "my-cmd.md"), []byte("---\ndescription: 我自己的命令\n---\n做点什么\n"), 0o644))
	// An image to attach, its name with a space as in Alcove's data folder.
	pic := filepath.Join(work, "截图 一.png")
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	img.Set(3, 3, color.RGBA{0xd0, 0x30, 0x30, 0xff})
	f, err := os.Create(pic)
	must(err)
	must(png.Encode(f, img))
	must(f.Close())

	wsDir := filepath.Join(work, "个人项目")
	must(os.MkdirAll(wsDir, 0o755))
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n"), 0o644))
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=e@e", "-c", "user.name=e", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", wsDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	data := filepath.Join(work, "data")
	index := filepath.Join(work, "index.js")
	must(os.WriteFile(index, nil, 0o600))
	a, err := app.New(app.Config{DataDir: data, AlcoveVersion: "0.1.0", IndexBin: index, Node: node, Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	t.Cleanup(a.Close)
	must(a.Start(context.Background())) // the host channel a runtime is launched with
	must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "claude-code-native", Title: "Claude Code（本机）", Plugin: "@precinct/e2e", Command: filepath.Join(work, "fakeruntime"),
		Env: []string{"FAKE_RUNTIME_LOG=" + rtLog, "FAKE_RUNTIME_STATUS=1", "FAKE_RUNTIME_BUSY_MS=300", "FAKE_RUNTIME_AGENT=" + filepath.Join(bin, "claude"),
			"FAKE_TERM_DIR=" + fake, "CLAUDE_CONFIG_DIR=" + claudeHome},
		Mode: "native", ReadOnly: true}))
	s := New(a)
	s.Load()
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	tt := ui.NewTester(s.View, 1280, 860)
	ws, err := a.Workspaces.Create("个人项目", wsDir)
	must(err)
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	s.mu.Unlock()

	shot := func(name string) string {
		t.Helper()
		tt.Frame()
		tt.Advance(600 * time.Millisecond)
		tt.Frame()
		r.shots++
		file := fmt.Sprintf("%02d-%s.png", r.shots, name)
		f, err := os.Create(filepath.Join(report, file))
		must(err)
		must(png.Encode(f, tt.Image()))
		must(f.Close())
		return file
	}
	wait := func(what string, cond func() bool) error {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); ; {
			s.mu.Lock()
			ok := cond()
			s.mu.Unlock()
			tt.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	fakeLog := func(file string) string {
		b, _ := os.ReadFile(filepath.Join(fake, file))
		return string(b)
	}
	status := func(tk *taskView) string {
		_, w := s.termStatus(v, tk)
		return w
	}
	send := func(text string) {
		t.Helper()
		must(tt.Click("消息"))
		tt.Type(text)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	hasEntry := func(tk *taskView, kind events.Kind, sub string) bool {
		for _, e := range tk.session.Entries {
			if e.Kind == kind && strings.Contains(e.Text+e.Args+e.ToolName, sub) {
				return true
			}
		}
		return false
	}
	stop := func(err error) {
		t.Helper()
		if err != nil {
			t.FailNow()
		}
	}

	// ── A terminal session of Claude Code ────────────────────────────────
	s.mu.Lock()
	ctk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return ctk.term.sessionStarted })
	stop(err)
	send("第一句")
	err = wait("the first turn", func() bool { return hasEntry(ctk, events.Assistant, "收到：第一句") && status(ctk) == "空闲" })
	r.step("前置", "开一个 Claude Code 终端会话，第一轮对话完成", err, shot("claude-first-turn"))
	stop(err)

	// ── 1. A choice answered on a card ───────────────────────────────────
	send("提问一下")
	err = wait("the question card", func() bool { _, qs := v.pending(ctk); return len(qs) == 1 })
	card := shot("question-card")
	if err == nil && (!tt.HasText("红色还是蓝色？") || !tt.HasText("蓝色") || !tt.HasText("在终端里回答")) {
		err = fmt.Errorf("the card lacks the question, its options or 在终端里回答: %v", tt.Texts())
	}
	r.step("第 2 期·提问", "AskUserQuestion 的 PreToolUse 在对话视图出选择题卡片（问题、选项、「在终端里回答」）", err, card)
	if err == nil {
		err = tt.Click("蓝色")
		tt.Frame()
	}
	if err == nil {
		err = tt.Click("提交")
	}
	if err == nil {
		err = wait("the answer to reach claude", func() bool {
			return strings.Contains(fakeLog("claude.input"), `ANSWER {"红色还是蓝色？":"蓝色"}`) && hasEntry(ctk, events.Assistant, "收到：提问一下") && status(ctk) == "空闲"
		})
	}
	if err == nil && (ctk.term.needsTerminal || termView(ctk) != viewConversation || strings.Contains(fakeLog("claude.input"), "CHOICE")) {
		err = fmt.Errorf("answered on the card, yet needsTerminal %v, view %s", ctk.term.needsTerminal, termView(ctk))
	}
	r.step("第 2 期·提问", "选「蓝色」点「提交」：hook 输出 allow + updatedInput.answers，假 claude 收到 {红色还是蓝色？: 蓝色}，不在终端里再问，留在对话视图", err, shot("question-answered"), "fake/claude.input")

	send("再提问一下")
	err = wait("the second card", func() bool { _, qs := v.pending(ctk); return len(qs) == 1 })
	if err == nil {
		err = tt.Click("在终端里回答")
	}
	if err == nil {
		err = wait("the terminal view", func() bool {
			return termView(ctk) == viewTerminal && ctk.term.needsTerminal && ctk.term.why == "在终端里回答它的提问"
		})
	}
	inTerm := shot("question-in-terminal")
	if err == nil {
		ctk.term.term.Send([]byte("1"))
		err = wait("the terminal answer", func() bool {
			return strings.Contains(fakeLog("claude.input"), "CHOICE 1") && hasEntry(ctk, events.Assistant, "收到：再提问一下") && !ctk.term.needsTerminal
		})
	}
	r.step("第 2 期·提问", "点「在终端里回答」：hook 不给结论，视图切到终端，在终端里答 1，提示消失", err, inTerm, "fake/claude.input")
	if err == nil {
		err = tt.Click("切到对话视图")
	}

	// ── 1b. Comments on the session's changes (ADR 0018 决定 4) ─────────
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\nWORLD\n"), 0o644))
	s.mu.Lock()
	s.openTerminalDiff(v, ctk)
	s.mu.Unlock()
	err = wait("the session's diff", func() bool { return s.diff != nil && s.diff.res != nil && len(s.diff.res.Files) == 1 })
	if err == nil {
		err = tt.Click("README.md:2") // the line added
	}
	if err == nil {
		tt.Frame()
		if s.diff.selFile == "" {
			err = fmt.Errorf("the click picked no line")
		} else {
			err = tt.Click("评论内容")
		}
		tt.Type("别用大写")
		tt.Frame()
	}
	if err == nil {
		err = tt.Click("添加评论")
		tt.Frame()
	}
	reviewShot := shot("review-comment")
	if err == nil {
		err = tt.Click("发给 agent（1）")
	}
	if err == nil {
		err = wait("the comment in the TUI", func() bool {
			return strings.Contains(fakeLog("claude.input"), "README.md:2") && strings.Contains(fakeLog("claude.input"), "别用大写") && s.diff.comments[0].Sent()
		})
	}
	r.step("ADR 0018·评论", "在终端会话的改动里点一行写评论，「发给 agent」：评论（文件:行、原文、评论）经括号粘贴进 TUI，评论标为已发出", err, reviewShot, "fake/claude.input")
	s.mu.Lock()
	s.diff = nil
	s.mu.Unlock()
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n"), 0o644))
	err = wait("the turn of the comments", func() bool { return status(ctk) == "空闲" })

	// ── 2. The 「/」 menu ─────────────────────────────────────────────────
	err = tt.Click("消息")
	tt.Type("/")
	err = wait("the commands", func() bool { return len(ctk.term.commands) > 0 })
	menu := shot("slash-menu")
	if err == nil {
		for _, want := range []string{"/compact", "/model", "/my-cmd", "我自己的命令", "自定义", "在终端里打开"} {
			if !tt.HasText(want) {
				err = fmt.Errorf("the menu lacks %q: %v", want, tt.Texts())
				break
			}
		}
	}
	r.step("第 2 期·命令", "输入「/」出命令菜单：内置命令（/compact、/model 标「在终端里打开」）和用户自己的 /my-cmd（标「自定义」，说明取自 front matter）", err, menu)
	if err == nil {
		tt.Type("my")
		tt.Frame()
		filtered := shot("slash-menu-filtered")
		if _, found := tt.Find("/compact"); found {
			err = fmt.Errorf("the menu does not filter: %v", tt.Texts())
		}
		if err == nil {
			err = tt.Click("/my-cmd")
		}
		if err == nil && ctk.input != "/my-cmd " {
			err = fmt.Errorf("composer %q after the click", ctk.input)
		}
		if err == nil {
			tt.Type("参数")
			tt.Key(0, ui.KeyEnter)
			err = wait("the command to reach claude", func() bool { return strings.Contains(fakeLog("claude.input"), "PASTE /my-cmd 参数") })
		}
		r.step("第 2 期·命令", "输入「/my」只剩 /my-cmd；点它填进输入框，发出后原样粘贴到 TUI", err, filtered, "fake/claude.input")
	}
	err = wait("idle", func() bool { return status(ctk) == "空闲" })
	if err == nil {
		send("/model")
		err = wait("the terminal view", func() bool {
			return termView(ctk) == viewTerminal && strings.Contains(fakeLog("claude.input"), "PASTE /model")
		})
	}
	r.step("第 2 期·命令", "发 /model（会打开 TUI 自己的选择器）后自动切到终端视图", err, shot("model-switches-to-terminal"))
	// The fake has no picker: it answers /model as a message.
	wait("idle", func() bool { return hasEntry(ctk, events.Assistant, "收到：/model") && status(ctk) == "空闲" })
	if termView(ctk) == viewTerminal {
		tt.Click("切到对话视图")
	}

	// ── 3. An image ──────────────────────────────────────────────────────
	s.mu.Lock()
	s.attachImage(ctk, pic)
	s.mu.Unlock()
	tt.Frame()
	attached := shot("image-attached")
	err = nil
	if _, found := tt.Find("移除图片 " + filepath.Base(pic)); !found {
		err = fmt.Errorf("no attachment chip: %v", tt.Texts())
	}
	if err == nil {
		send("看这张图")
		err = wait("the image turn", func() bool {
			for _, e := range ctk.session.Entries {
				if e.Kind == events.User && e.Text == "看这张图" && len(e.Images) == 1 {
					return hasEntry(ctk, events.Assistant, "收到：看这张图")
				}
			}
			return false
		})
	}
	in := fakeLog("claude.input")
	attachDir := filepath.Join(a.TerminalDir(ctk.meta.ID), "attachments")
	if err == nil && (!strings.Contains(in, "IMAGE "+attachDir) || len(ctk.term.attach) != 0) {
		err = fmt.Errorf("claude.input %q, attach %v", in, ctk.term.attach)
	}
	imgShot := shot("image-sent")
	if _, found := tt.Find("图片"); err == nil && !found {
		err = fmt.Errorf("the message shows no picture")
	}
	r.step("第 2 期·图片", "附一张图（文件名带空格）：复制进会话目录、路径按拖放转义、各自单独粘贴在消息前；假 claude 读到图片，转录里是 image 块；对话视图的用户消息带缩略图", err, attached, imgShot, "fake/claude.input")

	// ── 4. 转成任务 (验收 8) ──────────────────────────────────────────────
	err = wait("idle", func() bool { return status(ctk) == "空闲" && s.convertBlocked(v, ctk) == "" })
	agent, repo, termID := ctk.meta.Terminal.AgentSession, ctk.meta.Terminal.RepoSession, ctk.meta.ID
	termPid := strings.Fields(fakeLog("claude.pid"))
	if err == nil {
		err = tt.Click("转成任务")
	}
	var k *taskView
	if err == nil {
		err = wait("the task", func() bool {
			k = s.linkedTask(v, ctk)
			return k != nil && !k.starting && k.runtimeID != "" && ctk.term.term == nil
		})
	}
	if err == nil && k.err != "" {
		err = fmt.Errorf("task error: %s", k.err)
	}
	if err == nil && (k.meta.Runtime != "claude-code-native" || k.meta.RepoSession != repo || v.current != k.meta.ID) {
		err = fmt.Errorf("task %+v, repo %s", k.meta, repo)
	}
	if err == nil && !strings.Contains(fakeLog("runtime.log"), "resume "+k.meta.ID+" "+agent) {
		err = fmt.Errorf("runtime.log: %s", fakeLog("runtime.log"))
	}
	if err == nil && len(termPid) > 0 && exec.Command("kill", "-0", termPid[len(termPid)-1]).Run() == nil {
		err = fmt.Errorf("the terminal's claude %s still runs", termPid[len(termPid)-1])
	}
	converted := shot("converted-to-task")
	if err == nil && !hasEntry(k, events.Assistant, "收到：第一句") {
		err = fmt.Errorf("the task does not show the conversation so far")
	}
	r.step("8", "「转成任务」：终端里的 claude 挂断后，本机执行者以 session/resume{agentSessionId} 接上同一个 agent 会话；任务沿用终端会话的仓库 sessionId，显示之前的整段对话", err, converted, "fake/runtime.log")
	stop(err)
	send("任务里说一句")
	err = wait("the native turn", func() bool {
		return strings.Contains(fakeLog("claude.input"), "PRINT 任务里说一句") && !k.session.Running() && !k.starting
	})
	if err == nil && !strings.Contains(fakeLog("claude.args"), "-p --resume "+agent) {
		err = fmt.Errorf("claude.args: %s", fakeLog("claude.args"))
	}
	r.step("8", "任务里发一句：执行者以 claude -p --resume <同一 agent 会话> 跑这一轮，写进同一份转录", err, shot("task-turn"), "fake/claude.args")

	// ── 5. 在终端里打开 (ADR 0011 接手) ───────────────────────────────────
	err = clickOpenInTerminal(tt)
	if err == nil {
		err = wait("the terminal again", func() bool {
			return ctk.term.term != nil && ctk.term.sessionStarted && k.meta.HeldBy == termID && v.current == termID
		})
	}
	if err == nil && !strings.Contains(fakeLog("runtime.log"), "release "+k.meta.ID+" "+agent) {
		err = fmt.Errorf("runtime.log: %s", fakeLog("runtime.log"))
	}
	if err == nil {
		args := strings.Split(strings.TrimSpace(fakeLog("claude.args")), "\n")
		if last := args[len(args)-1]; !strings.Contains(last, "--resume "+agent) || strings.Contains(last, " -p ") {
			err = fmt.Errorf("the terminal's claude ran as %q", last)
		}
	}
	if err == nil && (ctk.meta.Terminal.RepoSession != repo || a.HeldBy(ws.ID, k.meta.ID) != termID) {
		err = fmt.Errorf("repo %s → %s, held by %q", repo, ctk.meta.Terminal.RepoSession, a.HeldBy(ws.ID, k.meta.ID))
	}
	r.step("ADR 0011", "任务上点「在终端里打开」：执行者 session/release 放开会话后，同一个终端会话以 claude --resume <同一 agent 会话> 重开；任务标为人工接手", err, shot("opened-in-terminal"), "fake/runtime.log", "fake/claude.args")
	stop(err)
	// The task takes nothing while held: its composer, and plugins.
	s.mu.Lock()
	before := fakeLog("claude.input")
	s.send(v, k, "接手期间不该到的话")
	held := k.err
	s.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	err = nil
	switch {
	case !strings.Contains(held, "人工接手"):
		err = fmt.Errorf("the task's send said %q", held)
	case a.HeldBy(ws.ID, k.meta.ID) != termID:
		// What App.promptPluginSession checks before a plugin's prompt.
		err = fmt.Errorf("App.HeldBy %q", a.HeldBy(ws.ID, k.meta.ID))
	case fakeLog("claude.input") != before || strings.Count(fakeLog("runtime.log"), "prompt "+k.meta.ID) != 1:
		err = fmt.Errorf("input reached the session while held")
	}
	s.mu.Lock()
	v.current = k.meta.ID
	s.mu.Unlock()
	heldShot := shot("task-held")
	if err == nil && !tt.HasText("你正在终端里接手这个任务") {
		err = fmt.Errorf("the task page does not say it is held: %v", tt.Texts())
	}
	s.mu.Lock()
	k.input, k.err = "", "" // the refused text stays in its composer; not for this run
	s.mu.Unlock()
	r.step("ADR 0011", "接手期间任务不收输入：自己的输入框被拒；App.HeldBy 标着接手的终端（插件、引擎的 session/prompt 据此回 ErrHeld）；执行者没有收到新的一轮", err, heldShot)
	s.mu.Lock()
	v.current = termID
	s.mu.Unlock()
	tt.Frame() // the page of the session, not the task's held composer
	send("终端里接着说")
	err = wait("the terminal turn", func() bool {
		return hasEntry(ctk, events.Assistant, "收到：终端里接着说") && status(ctk) == "空闲"
	})
	if err != nil {
		s.mu.Lock()
		err = fmt.Errorf("%v (composer %q, error %q, view %s, term %v, started %v, needs %v %q, running %v)", err, ctk.input, ctk.term.err, termView(ctk),
			ctk.term.term != nil, ctk.term.sessionStarted, ctk.term.needsTerminal, ctk.term.why, ctk.session.Running())
		s.mu.Unlock()
	}
	if err == nil && !hasEntry(ctk, events.Assistant, "收到：任务里说一句") {
		err = fmt.Errorf("the terminal does not show the task's turn")
	}
	r.step("ADR 0011", "终端里接着对话；对话视图里也有任务那一轮（同一份转录）", err, shot("terminal-continues"))

	// ── 6. Back to the task ──────────────────────────────────────────────
	err = tt.Click("转成任务")
	if err == nil {
		err = wait("the task back", func() bool { return ctk.term.term == nil && !k.starting && k.meta.HeldBy == "" && k.runtimeID != "" })
	}
	if err == nil && (k.err != "" || a.HeldBy(ws.ID, k.meta.ID) != "" || s.linkedTask(v, ctk) != k) {
		err = fmt.Errorf("task error %q, held by %q", k.err, a.HeldBy(ws.ID, k.meta.ID))
	}
	if err == nil {
		send("回到任务")
		err = wait("the task's turn", func() bool {
			return strings.Contains(fakeLog("claude.input"), "PRINT 回到任务") && !k.session.Running()
		})
	}
	r.step("8", "再「转成任务」回到同一个任务（不新建），接手解除，任务又能发话", err, shot("back-to-task"), "fake/claude.input")

	// One holder at a time.
	type mark struct {
		start bool
		pid   string
		at    int64
	}
	var marks []mark
	for _, l := range strings.Split(strings.TrimSpace(fakeLog("claude.holders")), "\n") {
		f := strings.Fields(l)
		if len(f) != 4 || f[1] != agent {
			continue
		}
		at, _ := strconv.ParseInt(f[3], 10, 64)
		marks = append(marks, mark{f[0] == "start", f[2], at})
	}
	sort.SliceStable(marks, func(i, j int) bool { return marks[i].at < marks[j].at })
	err = nil
	open, peak, starts := 0, 0, 0
	for _, m := range marks {
		if m.start {
			open++
			starts++
		} else {
			open--
		}
		peak = max(peak, open)
	}
	if peak != 1 || starts != 4 {
		err = fmt.Errorf("peak %d holders, %d starts: %v", peak, starts, marks)
	}
	r.step("8", fmt.Sprintf("claude.holders：同一 agent 会话先后 %d 个进程（终端、-p、终端、-p），任何时刻最多一个", starts), err, "fake/claude.holders")

	// The repository sees one conversation (ADR 0013 §1, S5).
	err = nil
	m := sessexport.Meta{SessionID: repo, Title: ctk.meta.Title}
	one := []events.Entry{{Kind: events.User, Text: "第一句"}, {Kind: events.Assistant, Text: "收到：第一句"}}
	rec1, _, e1 := a.Export.AppendEntries(ws.ID, termID, 0, one, m, sessexport.StatusIdle)
	two := []events.Entry{{Kind: events.User, Text: "任务里说一句"}}
	m.SessionID = k.meta.RepoSession
	rec2, _, e2 := a.Export.AppendEntries(ws.ID, k.meta.ID, 0, two, m, sessexport.StatusIdle)
	rec3, _, e3 := a.Export.AppendEntries(ws.ID, termID, 0, []events.Entry{{Kind: events.User, Text: "终端里接着说"}}, sessexport.Meta{SessionID: ctk.meta.Terminal.RepoSession}, sessexport.StatusIdle)
	for _, e := range []error{e1, e2, e3} {
		if e != nil && err == nil {
			err = e
		}
	}
	lines, _, _ := a.Export.Read(ws.ID, repo, 0, 100, 1<<20)
	var seqs []int
	for _, l := range lines {
		var h struct {
			Seq int `json:"seq"`
		}
		json.Unmarshal(l, &h)
		seqs = append(seqs, h.Seq)
	}
	recs, _ := a.Export.List(ws.ID, time.Time{})
	if err == nil && (rec1.SessionID != repo || rec2.SessionID != repo || rec3.SessionID != repo || fmt.Sprint(seqs) != "[1 2 3 4]" || len(recs) != 1) {
		err = fmt.Errorf("records %s %s %s, seqs %v, %d records", rec1.SessionID, rec2.SessionID, rec3.SessionID, seqs, len(recs))
	}
	if err == nil && (rec3.Task != termID || strings.Join(rec3.Earlier, ",") != termID+","+k.meta.ID) {
		err = fmt.Errorf("record tasks %s earlier %v", rec3.Task, rec3.Earlier)
	}
	led, _ := json.MarshalIndent(map[string]any{"record": rec3, "seqs": seqs}, "", "  ")
	os.WriteFile(filepath.Join(report, "ledger.json"), led, 0o644)
	r.step("8 / 0013 S5", "会话台账：终端 → 任务 → 终端写入同一个仓库 sessionId，一条记录，seq 连续 1…4，earlier 记下两边的任务 id", err, "ledger.json")

	man, _ := os.ReadFile(filepath.Join(a.TerminalDir(termID), termsess.ManifestName))
	os.WriteFile(filepath.Join(report, "claude.manifest.json"), man, 0o644)
	var mf termsess.Manifest
	err = json.Unmarshal(man, &mf)
	if err == nil && (mf.ID != repo || strings.Join(mf.Tasks, ",") != termID+","+k.meta.ID) {
		err = fmt.Errorf("manifest %+v", mf)
	}
	r.step("8", "终端会话的 manifest.json：仓库 sessionId 不变，tasks 列出终端会话和它转成的任务", err, "claude.manifest.json")
	if b, err := os.ReadFile(ctk.meta.Terminal.Transcript); err == nil {
		os.WriteFile(filepath.Join(report, "claude.transcript.jsonl"), b, 0o644)
	}
}

// clickOpenInTerminal picks 在终端里打开 from the task page's 更多操作.
func clickOpenInTerminal(tt *ui.Tester) error {
	tt.Frame()
	if err := tt.Click("更多操作"); err != nil {
		return err
	}
	tt.Frame()
	err := tt.Click("在终端里打开")
	tt.Frame()
	return err
}

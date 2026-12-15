//go:build e2e && !windows

package shell

// Terminal sessions end to end (ADR 0014「验收」1–7、10; 9 is in
// e2e/executors_test.go). Fake claude and codex (e2e/faketerm) sit on
// PATH behind a fake login shell: they write their transcripts, call the
// hooks Alcove gives them, ring OSC 9 and log what reaches them.
//
// Failure modes: the conversation view misses or misorders the user's
// message, the reply, a command and its output, or an edit's diff; the
// status does not go running → idle; text typed in Alcove does not reach
// the program as typed, or a message sent mid-turn is lost; 停止 does not
// send the interrupt key; a permission request shows no card, 允许 does
// not reach the program, 在终端里回答 still answers or does not switch the
// view, or no decision row is kept; switching views restarts the program
// or loses what was typed in the terminal; a waiting TUI shows no banner
// or the composer still sends; an unreadable transcript is not explained
// or leaves the conversation view up; quitting leaves the program running;
// after a restart the session is lost, not marked exited, its history is
// gone, or 继续 does not resume the same agent session.
//
// ALCOVE_TERMINAL_REPORT names the folder of the report (report.md,
// screenshots, entry snapshots, transcripts); a temporary one otherwise.

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type termReport struct {
	t     *testing.T
	dir   string
	steps []string
	shots int
	// title and intro replace the report's heading and first line.
	title, intro string
}

func (r *termReport) step(accept, what string, err error, files ...string) {
	r.t.Helper()
	mark := "通过"
	if err != nil {
		mark = "失败：" + err.Error()
	}
	var links []string
	for _, f := range files {
		links = append(links, fmt.Sprintf("[%s](%s)", f, f))
	}
	r.steps = append(r.steps, fmt.Sprintf("| %s | %s | %s | %s |", accept, what, mark, strings.Join(links, " ")))
	if err != nil {
		r.t.Error(accept, what, err)
	}
}

func (r *termReport) write() {
	var b strings.Builder
	title, intro := r.title, r.intro
	if title == "" {
		title, intro = "终端会话 e2e（ADR 0014 验收 1–7、10）", "假 `claude`、`codex`（e2e/faketerm）经假登录 shell 拉起。"
	}
	b.WriteString("# " + title + "\n\n")
	fmt.Fprintf(&b, "%s/%s · %s · %s\n\n", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339), intro)
	b.WriteString("| 验收 | 步骤 | 结果 | 证据 |\n|---|---|---|---|\n")
	for _, s := range r.steps {
		b.WriteString(s + "\n")
	}
	os.WriteFile(filepath.Join(r.dir, "report.md"), []byte(b.String()), 0o644)
}

func TestTerminalSessionsEndToEnd(t *testing.T) {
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
	report := os.Getenv("ALCOVE_TERMINAL_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report)) // the report of this run alone
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report}
	defer r.write()

	// The fake programs, a login shell that keeps the test's PATH, and
	// their homes.
	bin := filepath.Join(work, "bin")
	must(os.MkdirAll(bin, 0o755))
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude"), "./e2e/faketerm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	exe, err := os.ReadFile(filepath.Join(bin, "claude"))
	must(err)
	must(os.WriteFile(filepath.Join(bin, "codex"), exe, 0o755))
	loginsh := filepath.Join(bin, "loginsh")
	must(os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755))
	fake := filepath.Join(work, "fake")
	must(os.MkdirAll(fake, 0o755))
	// What reached the fake programs, kept with the report, failed or not.
	defer func() {
		for _, f := range []string{"claude.input", "claude.decisions", "claude.pid", "claude.args", "claude.hooks", "codex.input", "codex.decisions", "codex.pid", "codex.hooks"} {
			if b, err := os.ReadFile(filepath.Join(fake, f)); err == nil {
				os.MkdirAll(filepath.Join(report, "fake"), 0o755)
				os.WriteFile(filepath.Join(report, "fake", f), b, 0o644)
			}
		}
	}()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fake)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(work, "claude-home"))
	t.Setenv("CODEX_HOME", filepath.Join(work, "codex-home"))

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
	secrets := &memSecrets{m: map[string][]byte{}} // the Keychain, across the restart
	open := func() (*app.App, *Shell, *ui.Tester) {
		a, err := app.New(app.Config{DataDir: data, AlcoveVersion: "0.1.0", IndexBin: index, Node: node, Secrets: secrets})
		must(err)
		s := New(a)
		s.Load()
		return a, s, ui.NewTester(s.View, 1280, 860)
	}
	a, s, tt := open()
	ws, err := a.Workspaces.Create("个人项目", wsDir)
	must(err)
	if ws.OwnerName() != workspace.Personal {
		t.Fatal("expected a personal workspace")
	}
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	s.mu.Unlock()

	shot := func(name string) string {
		t.Helper()
		tt.Frame()
		tt.Advance(600 * time.Millisecond) // let cards and fades finish
		tt.Frame()
		r.shots++
		file := fmt.Sprintf("%02d-%s.png", r.shots, name)
		f, err := os.Create(filepath.Join(report, file))
		must(err)
		must(png.Encode(f, tt.Image()))
		must(f.Close())
		return file
	}
	snap := func(name string, tk *taskView) string {
		t.Helper()
		s.mu.Lock()
		b, _ := json.MarshalIndent(tk.session.Entries, "", "  ")
		s.mu.Unlock()
		file := name + ".entries.json"
		must(os.WriteFile(filepath.Join(report, file), b, 0o644))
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
	current := func() *taskView { return v.tasks[v.current] }
	// When a step fails, the rest of its session would only time out too.
	stop := func(err error) {
		t.Helper()
		if err != nil {
			t.FailNow()
		}
	}

	// ── 1. Claude Code from 看板's 新建 ───────────────────────────────
	// The sidebar lists no workspaces (IA v2): a new session starts from
	// 看板's 新建, on the workspace new tasks go to. The entry is the one
	// in the page's bar; the board's empty state has its own 新任务.
	//
	// The menu is walked by the keys. A click lands on the center of the
	// box an item reports, and on Linux those boxes are not where the rows
	// are drawn (#265: the click on 新会话 landed on the 交给 Mason row
	// above it, read off 01-sidebar-plus-menu.png), so End goes to 新会话,
	// the last item, and Right opens its submenu. Its items name the
	// program and 会话, so a bot of the same name in 交给 is a different
	// row.
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	must(tt.Click("新建"))
	menu := shot("new-entry-menu")
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	sub := shot("new-session-submenu")
	var sessions []string
	for _, x := range tt.Texts() {
		// The submenu's items show in order, each twice: its row, its text.
		if strings.HasSuffix(x, " 会话") && !slices.Contains(sessions, x) {
			sessions = append(sessions, x)
		}
	}
	at := slices.Index(sessions, sessionItem(termsess.Claude))
	if at < 0 {
		t.Fatalf("no Claude Code in 新会话: %v, on screen %v", sessions, tt.Texts())
	}
	// Right put the highlight on the submenu's first item, so Down skips
	// the ones before Claude Code and Enter takes it.
	for i := 0; i < at; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	var ctk *taskView
	err = wait("claude to start", func() bool {
		ctk = current()
		return ctk != nil && ctk.term != nil && ctk.term.sessionStarted
	})
	if err == nil && ctk.meta.Terminal.Program != termsess.Claude {
		err = fmt.Errorf("started %q, want a Claude Code session", ctk.meta.Terminal.Program)
	}
	r.step("1", "看板「新建 › 新会话 › Claude Code 会话」开会话，SessionStart hook 到达，默认对话视图", err, menu, sub, shot("claude-opened"))
	stop(err)

	send("慢一点：跑命令再改文件")
	err = wait("running", func() bool { return status(ctk) == "运行中" })
	running := shot("claude-running")
	if err == nil && !strings.Contains(strings.Join(tt.Texts(), "\n"), "运行中") {
		err = fmt.Errorf("运行中 is not on screen")
	}
	r.step("1", "发消息后侧栏状态为「运行中」，对话里有「正在回复」", err, running)
	err = wait("idle with the reply", func() bool {
		return status(ctk) == "空闲" && hasEntry(ctk, events.Assistant, "收到：慢一点：跑命令再改文件")
	})
	if err == nil {
		var kinds []string
		for _, e := range ctk.session.Entries {
			kinds = append(kinds, string(e.Kind)+":"+e.ToolName)
		}
		want := []string{"user:", "tool:Bash", "tool:Edit", "assistant:"}
		if strings.Join(kinds, ",") != strings.Join(want, ",") {
			err = fmt.Errorf("entries %v, want %v", kinds, want)
		}
	}
	if err == nil {
		for _, e := range ctk.session.Entries {
			if e.Kind == events.Tool && e.ToolName == "Bash" && (!e.Done || !strings.Contains(e.Result, "hi from claude")) {
				err = fmt.Errorf("the command step has no output: %+v", e)
			}
		}
	}
	r.step("1", "对话视图依次为用户消息、命令一步和输出、README.md 的改动、回复；状态回到「空闲」", err, shot("claude-idle"), snap("claude-turn1", ctk))
	// The steps fold into one line: open it, then the edit.
	var diffShot string
	if err == nil {
		err = tt.Click("运行了 echo hi from claude，改了 README.md")
		tt.Frame()
		if err == nil && !tt.HasText("hello from claude") {
			for _, l := range tt.Texts() {
				if strings.Contains(l, "README.md") && !strings.Contains(l, "运行了") && tt.Click(l) == nil {
					tt.Frame()
					if tt.HasText("hello from claude") {
						break
					}
				}
			}
		}
		diffShot = shot("claude-edit-diff")
		if err == nil && !tt.HasText("hello from claude") {
			err = fmt.Errorf("the edit's diff is not on screen: %v", tt.Texts())
		}
	}
	r.step("1", "展开步骤，改动一步显示 diff（hello → hello from claude）", err, diffShot)

	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	panel := shot("task-panel")
	err = nil
	if !tt.HasText("慢一点：跑命令再改文件") || !tt.HasText("Claude Code") || !tt.HasText("空闲") {
		err = fmt.Errorf("task panel lacks the terminal row: %v", tt.Texts())
	}
	r.step("9", "任务面板：这一行在执行者列标「Claude Code」，状态「空闲」", err, panel)
	must(tt.Click("筛选 终端会话"))
	filtered := shot("task-panel-filter")
	must(tt.Click(ctk.meta.Title))
	err = wait("the session page", func() bool {
		return s.page != PageTasks && v.current == ctk.meta.ID && termView(ctk) == viewConversation
	})
	r.step("1", "任务面板「终端会话」筛选；点这一行回到对话视图", err, filtered, shot("claude-back-from-panel"))
	s.mu.Lock()
	s.panelFilter = ""
	s.mu.Unlock()

	// ── 2. Send while running, and stop ──────────────────────────────────
	send("慢 第一句")
	err = wait("running", func() bool { return status(ctk) == "运行中" })
	send("第二句")
	if err == nil {
		err = wait("the queued message's turn", func() bool { return hasEntry(ctk, events.Assistant, "收到：第二句") })
	}
	if err == nil {
		in := fakeLog("claude.input")
		if !strings.Contains(in, "PASTE 慢 第一句") || !strings.Contains(in, "PASTE 第二句") {
			err = fmt.Errorf("claude.input: %q", in)
		}
		users := []string{}
		for _, e := range ctk.session.Entries {
			if e.Kind == events.User {
				users = append(users, e.Text)
			}
		}
		if err == nil && strings.Join(users[len(users)-2:], "|") != "慢 第一句|第二句" {
			err = fmt.Errorf("user messages %v", users)
		}
	}
	r.step("2", "输入框的文字以括号粘贴原样到达；运行中发的第二句排队，在下一轮到达", err, shot("claude-queued"), "fake/claude.input")
	err = wait("idle", func() bool { return status(ctk) == "空闲" })
	if err == nil {
		send("慢 要停下的一句")
		err = wait("running", func() bool { return status(ctk) == "运行中" })
	}
	stopShot := shot("claude-stop-button")
	if err == nil {
		err = tt.Click("停止")
	}
	if err == nil {
		err = wait("the interrupt", func() bool { return strings.Contains(fakeLog("claude.input"), "ESC") && status(ctk) == "空闲" })
	}
	r.step("2", "「停止」让假程序收到中断键（Esc），这一轮结束", err, stopShot, shot("claude-stopped"))

	// ── 3. Permission card ───────────────────────────────────────────────
	send("要权限的一步")
	err = wait("the card", func() bool { a, _ := v.pending(ctk); return len(a) == 1 })
	card := shot("claude-permission-card")
	if err == nil && (status(ctk) != "等你确认" || !tt.HasText("在终端里回答")) {
		err = fmt.Errorf("status %q", status(ctk))
	}
	r.step("3", "PermissionRequest 出确认卡，侧栏标「等你确认」", err, card)
	if err == nil {
		err = tt.Click("允许")
	}
	if err == nil {
		err = wait("allow to reach claude", func() bool {
			return strings.Contains(fakeLog("claude.decisions"), "hook=allow") && status(ctk) == "空闲"
		})
	}
	r.step("3", "点「允许」后假程序收到同意（hook 输出 behavior=allow）", err, shot("claude-allowed"), "fake/claude.decisions")

	send("再要一次权限")
	err = wait("the card", func() bool { a, _ := v.pending(ctk); return len(a) == 1 })
	if err == nil {
		err = tt.Click("在终端里回答")
	}
	if err == nil {
		err = wait("the terminal view", func() bool {
			return termView(ctk) == viewTerminal && strings.Contains(fakeLog("claude.decisions"), "hook=\n")
		})
	}
	inTerm := shot("claude-answer-in-terminal")
	if err == nil {
		ctk.term.term.Send([]byte("y"))
		err = wait("the terminal answer", func() bool {
			return strings.Contains(fakeLog("claude.decisions"), "terminal=allow") && status(ctk) == "空闲"
		})
	}
	r.step("3", "点「在终端里回答」后 hook 不给结论，视图切到终端，在终端里答 y", err, inTerm, "fake/claude.decisions")
	err = wait("decision rows", func() bool {
		ds, _ := termsess.Decisions(a.TerminalDir(ctk.meta.ID))
		return len(ds) == 2 && ds[0].AnsweredIn == "alcove" && ds[0].Outcome == "allow" && ds[1].AnsweredIn == "terminal" && ds[1].Outcome == "allow"
	})
	dec, _ := os.ReadFile(filepath.Join(a.TerminalDir(ctk.meta.ID), termsess.DecisionsName))
	must(os.WriteFile(filepath.Join(report, "claude.decisions.jsonl"), dec, 0o644))
	r.step("3", "decisions.jsonl 两行：alcove/allow、terminal/allow（ADR 0013 answeredIn）", err, "claude.decisions.jsonl")

	// ── 4. Switch without restarting ─────────────────────────────────────
	starts := ctk.term.starts
	var shots4 []string
	err = nil
	for i := 0; i < 3 && err == nil; i++ {
		for _, to := range []string{"对话", "终端"} {
			if termView(ctk) == map[string]string{"对话": viewConversation, "终端": viewTerminal}[to] {
				continue
			}
			if err = tt.Click("切到" + to + "视图"); err != nil {
				break
			}
			tt.Frame()
		}
		if i == 0 {
			shots4 = append(shots4, shot("claude-switch"))
		}
	}
	if err == nil {
		// Type a line in the terminal view.
		if termView(ctk) != viewTerminal {
			err = tt.Click("切到终端视图")
		}
		tt.Frame()
		tt.ClickAt(450, 450)
		tt.Type("终端里打的话")
		tt.Key(0, ui.KeyEnter)
		err = wait("the typed line", func() bool { return hasEntry(ctk, events.Assistant, "收到：终端里打的话") })
	}
	shots4 = append(shots4, shot("claude-typed-in-terminal"))
	if err == nil {
		err = tt.Click("切到对话视图")
		tt.Frame()
	}
	if err == nil && !tt.HasText("终端里打的话") {
		err = fmt.Errorf("the conversation does not show the line typed in the terminal")
	}
	pids := strings.Fields(fakeLog("claude.pid"))
	if err == nil && (len(pids) != 1 || ctk.term.starts != starts) {
		err = fmt.Errorf("pids %v, starts %d → %d", pids, starts, ctk.term.starts)
	}
	r.step("4", "对话、终端来回切三次，pid 不变（"+strings.Join(pids, ",")+"）；终端里打的一句话在对话视图里", err, append(shots4, shot("claude-typed-shown"), "fake/claude.pid")...)

	// ── 5. What the conversation cannot show ─────────────────────────────
	send("等待一下")
	err = wait("the banner", func() bool { return ctk.term.needsTerminal })
	banner := shot("claude-needs-terminal")
	if err == nil && !tt.HasText("需要在终端里操作：claude is waiting for your input") {
		err = fmt.Errorf("banner or paused composer missing: %v", tt.Texts())
	}
	if err == nil {
		before := fakeLog("claude.input")
		s.mu.Lock()
		s.terminalSend(v, ctk, "不该发出的话")
		s.mu.Unlock()
		time.Sleep(300 * time.Millisecond)
		if fakeLog("claude.input") != before {
			err = fmt.Errorf("the composer sent while the TUI waited")
		}
	}
	r.step("5", "Notification hook 和 OSC 9 后出「需要在终端里操作」，输入框暂停发送", err, banner)
	if err == nil {
		err = tt.Click("去终端")
	}
	if err == nil {
		ctk.term.term.Send([]byte("x"))
		err = wait("the turn", func() bool { return hasEntry(ctk, events.Assistant, "收到：等待一下") })
	}
	if err == nil {
		err = tt.Click("切到对话视图")
	}
	if err == nil {
		err = wait("the banner gone", func() bool { return !ctk.term.needsTerminal })
	}
	r.step("5", "「去终端」处理后回到对话视图，提示消失", err, shot("claude-banner-cleared"))

	// Phase 2 puts the choice on a card; 在终端里回答 leaves it to the TUI.
	send("提问一下")
	err = wait("the question card", func() bool { _, qs := v.pending(ctk); return len(qs) == 1 })
	if err == nil {
		err = tt.Click("在终端里回答")
	}
	if err == nil {
		err = wait("the question's banner", func() bool {
			return ctk.term.needsTerminal && ctk.term.why == "在终端里回答它的提问" && termView(ctk) == viewTerminal
		})
	}
	question := shot("claude-question-needs-terminal")
	if err == nil {
		ctk.term.term.Send([]byte("2"))
		err = wait("the answer", func() bool {
			return !ctk.term.needsTerminal && hasEntry(ctk, events.Assistant, "收到：提问一下") && strings.Contains(fakeLog("claude.input"), "CHOICE 2")
		})
	}
	r.step("5", "选择题（AskUserQuestion 的 PreToolUse）卡片上点「在终端里回答」：hook 不给结论，切到终端出「需要在终端里操作」，在终端里答完（PostToolUse）提示消失", err, question, shot("claude-question-answered"))
	if termView(ctk) == viewTerminal {
		tt.Click("切到对话视图")
	}

	// ── 6. A transcript Alcove cannot read ───────────────────────────────
	t.Setenv("FAKE_TERM_FORMAT", "garbage")
	s.mu.Lock()
	gtk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("the garbage session", func() bool { return gtk.term.sessionStarted })
	if err == nil {
		s.mu.Lock()
		s.terminalSend(v, gtk, "第一句")
		s.mu.Unlock()
		err = wait("a turn", func() bool { return strings.Contains(fakeLog("claude.input"), "SUBMIT 第一句") })
		time.Sleep(time.Second)
		s.mu.Lock()
		s.terminalSend(v, gtk, "第二句话")
		s.mu.Unlock()
	}
	if err == nil {
		err = wait("unreadable", func() bool { return gtk.term.unreadable != "" && termView(gtk) == viewTerminal })
	}
	unread := shot("unreadable")
	if _, found := tt.Find("切到对话视图"); err == nil && found {
		err = fmt.Errorf("the view switch is still offered")
	}
	if err == nil {
		gtk.term.term.Paste("终端照常可用")
		gtk.term.term.Send([]byte("\r"))
		err = wait("the terminal input", func() bool { return strings.Contains(fakeLog("claude.input"), "SUBMIT 终端照常可用") })
	}
	r.step("6", "转录是不认识的格式：说明原因、换成终端视图、不再给切换，终端照常可用", err, unread, shot("unreadable-terminal"))
	t.Setenv("FAKE_TERM_FORMAT", "")
	s.mu.Lock()
	s.hangUp(v, gtk)
	s.mu.Unlock()

	// ── 7. Codex from the new task page's destination picker ─────────────
	s.mu.Lock()
	s.newTask(ws.ID)
	s.mu.Unlock()
	tt.Frame()
	must(tt.Click("运行时"))
	tt.Frame()
	if err := tt.Click("Codex（我的账号）"); err != nil {
		t.Fatalf("%v; texts %v", err, tt.Texts())
	}
	tt.Frame()
	picker := shot("new-task-picker-codex")
	send("跑命令再改文件")
	var xtk *taskView
	err = wait("codex's first turn", func() bool {
		xtk = current()
		return xtk != nil && xtk.term != nil && hasEntry(xtk, events.Assistant, "收到：跑命令再改文件") && status(xtk) == "空闲"
	})
	if err == nil {
		var kinds []string
		for _, e := range xtk.session.Entries {
			kinds = append(kinds, string(e.Kind)+":"+e.ToolName)
		}
		if want := "user:,tool:shell,tool:apply_patch,assistant:"; strings.Join(kinds, ",") != want {
			err = fmt.Errorf("entries %v, want %s", kinds, want)
		}
	}
	if err == nil && (xtk.meta.Terminal.AgentSession == "" || xtk.meta.Terminal.AgentSession == "memory-agent" || !strings.Contains(xtk.meta.Terminal.Transcript, xtk.meta.Terminal.AgentSession)) {
		err = fmt.Errorf("codex session %q, transcript %q", xtk.meta.Terminal.AgentSession, xtk.meta.Terminal.Transcript)
	}
	r.step("7", "新任务页的去处选「Codex（我的账号）」；Codex 启动时没有 SessionStart，看到输入框底部就算就绪，首句随会话发出；另一目录里的后台 agent 的 hook 不算这个会话的；对话来自 Codex 的转录和 hooks", err, picker, shot("codex-turn1"), snap("codex-turn1", xtk))
	stop(err)
	send("要权限")
	err = wait("the card", func() bool { a, _ := v.pending(xtk); return len(a) == 1 })
	card = shot("codex-permission-card")
	if err == nil {
		err = tt.Click("允许")
	}
	if err == nil {
		err = wait("allow to reach codex", func() bool {
			return strings.Contains(fakeLog("codex.decisions"), "hook=allow") && status(xtk) == "空闲"
		})
	}
	r.step("7", "Codex 的 PermissionRequest 出确认卡，「允许」到达", err, card, shot("codex-allowed"))
	err = nil
	for i := 0; i < 3 && err == nil; i++ {
		if err = tt.Click("切到终端视图"); err == nil {
			tt.Frame()
			err = tt.Click("切到对话视图")
		}
	}
	pids = strings.Fields(fakeLog("codex.pid"))
	if err == nil && len(pids) != 1 {
		err = fmt.Errorf("codex pids %v", pids)
	}
	r.step("7", "Codex 来回切三次，pid 不变", err, shot("codex-switched"))
	codexTranscript := xtk.meta.Terminal.Transcript
	if b, err := os.ReadFile(codexTranscript); err == nil {
		os.WriteFile(filepath.Join(report, "codex.rollout.jsonl"), b, 0o644)
	}
	if b, err := os.ReadFile(ctk.meta.Terminal.Transcript); err == nil {
		os.WriteFile(filepath.Join(report, "claude.transcript.jsonl"), b, 0o644)
	}

	// ── 10. Quit and restart ─────────────────────────────────────────────
	claudeID, claudeSession := ctk.meta.ID, ctk.meta.Terminal.AgentSession
	entries := len(ctk.session.Entries)
	if n := s.RunningTerminals(); n != 2 {
		r.step("10", "退出前数出运行中的终端会话", fmt.Errorf("RunningTerminals = %d, want 2", n))
	}
	pid := strings.Fields(fakeLog("claude.pid"))[0]
	s.HangUpTerminals()
	err = wait("hung up", func() bool { return ctk.term.term == nil && xtk.term.term == nil })
	if err == nil {
		time.Sleep(200 * time.Millisecond)
		if exec.Command("kill", "-0", pid).Run() == nil {
			err = fmt.Errorf("claude %s still runs", pid)
		}
	}
	r.step("10", "退出确认后挂断：两个会话的程序都结束", err)
	s.inboxSaves.Wait()
	s.saves.pending.Wait()
	a.Close()

	a, s, tt = open()
	t.Cleanup(a.Close)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	s.mu.Lock()
	v = s.view(ws.ID)
	s.focus(ws.ID)
	s.page = PageTasks
	s.mu.Unlock()
	panel = shot("restart-task-panel")
	err = nil
	if !tt.HasText("已退出") {
		err = fmt.Errorf("no 已退出 in the task panel: %v", tt.Texts())
	}
	r.step("10", "重启后任务面板里这个会话标「已退出」", err, panel)
	s.mu.Lock()
	s.openTask(v, claudeID)
	ctk = v.tasks[claudeID]
	s.mu.Unlock()
	err = wait("the history", func() bool { return len(ctk.session.Entries) == entries })
	r.step("10", fmt.Sprintf("点开，对话视图显示完整历史（%d 条）", entries), err, shot("restart-history"), snap("claude-after-restart", ctk))
	if err == nil {
		err = tt.Click("继续")
	}
	if err == nil {
		err = wait("the resumed program", func() bool { return ctk.term.term != nil && ctk.term.sessionStarted })
	}
	if err == nil && !strings.Contains(fakeLog("claude.args"), "--resume "+claudeSession) {
		err = fmt.Errorf("claude.args: %s", fakeLog("claude.args"))
	}
	if err == nil {
		send("接着说")
		err = wait("the resumed turn", func() bool {
			return hasEntry(ctk, events.Assistant, "收到：接着说") && len(ctk.session.Entries) > entries
		})
	}
	r.step("10", "「继续」以 claude --resume <同一会话> 重开，接着对话", err, shot("restart-resumed"), "fake/claude.args")
	s.mu.Lock()
	s.hangUp(v, ctk)
	s.mu.Unlock()

	// Records for ADR 0013.
	man, _ := os.ReadFile(filepath.Join(a.TerminalDir(claudeID), termsess.ManifestName))
	os.WriteFile(filepath.Join(report, "claude.manifest.json"), man, 0o644)
	var m termsess.Manifest
	err = json.Unmarshal(man, &m)
	if err == nil && (m.Kind != "terminal" || m.ID == "" || m.ID == claudeID || m.Workspace != ws.ID || len(m.Tasks) != 1 || m.Tasks[0] != claudeID || len(m.AgentSessions) == 0 || m.Runtime != "claude") {
		err = fmt.Errorf("manifest %+v", m)
	}
	r.step("9", "manifest.json：仓库 sessionId 与任务 id 分开，带工作区和 agent 会话（ADR 0013）", err, "claude.manifest.json")

}

//go:build e2e && !windows

package shell

// ADR 0014 验收 11: the real claude and codex, found as the user's login
// shell finds them, through acceptance 1–5. It uses the user's own
// accounts and models, so it runs only with ALCOVE_TERMINAL_REAL=1, never
// in CI; ALCOVE_TERMINAL_REPORT names the folder of its report.
//
// Codex runs with a CODEX_HOME of its own (the user's config.toml and
// auth.json copied in, removed with the test), so that trusting Alcove's
// hook does not touch ~/.codex. Claude Code runs with the user's own
// configuration: Alcove only adds its hooks with --settings.

import (
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

func TestTerminalSessionsReal(t *testing.T) {
	if os.Getenv("ALCOVE_TERMINAL_REAL") != "1" {
		t.Skip("ALCOVE_TERMINAL_REAL=1 runs the real claude and codex")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	node, err := exec.LookPath("node")
	must(err)
	work := t.TempDir()
	report := os.Getenv("ALCOVE_TERMINAL_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report))
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report}
	defer func() {
		var b strings.Builder
		b.WriteString("# 终端会话：真实 claude、codex（ADR 0014 验收 11）\n\n")
		v1, _ := exec.Command(termsess.LoginShell(), "-l", "-c", "claude --version; codex --version").Output()
		fmt.Fprintf(&b, "%s · 不进 CI，`ALCOVE_TERMINAL_REAL=1` 手动跑。版本：%s\n\n", time.Now().Format(time.RFC3339), strings.Join(strings.Fields(strings.ReplaceAll(string(v1), "\n", " · ")), " "))
		b.WriteString("| 验收 | 步骤 | 结果 | 证据 |\n|---|---|---|---|\n")
		for _, s := range r.steps {
			b.WriteString(s + "\n")
		}
		os.WriteFile(filepath.Join(report, "report.md"), []byte(b.String()), 0o644)
	}()

	// Alcove opened from the Dock has none of the variables of the Claude
	// Code session this test may run in (CLAUDECODE, CLAUDE_CODE_SIMPLE,
	// CLAUDE_CODE_SESSION_ID…), which make claude a child session that
	// keeps no transcript and runs no hooks.
	for _, kv := range os.Environ() {
		k, val, _ := strings.Cut(kv, "=")
		if k == "CLAUDECODE" || k == "CLAUDE_PID" || k == "CLAUDE_EFFORT" || strings.HasPrefix(k, "CLAUDE_CODE_") || strings.HasPrefix(k, "CLAUDE_AGENT_SDK_") || strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "CODEX_") && k != "CODEX_HOME" {
			os.Unsetenv(k)
			t.Cleanup(func() { os.Setenv(k, val) })
		}
	}

	// Codex's own home, with the user's login and configuration.
	home, _ := os.UserHomeDir()
	codexHome := filepath.Join(work, "codex-home")
	must(os.MkdirAll(codexHome, 0o700))
	for _, f := range []string{"config.toml", "auth.json"} {
		if b, err := os.ReadFile(filepath.Join(home, ".codex", f)); err == nil {
			must(os.WriteFile(filepath.Join(codexHome, f), b, 0o600))
		}
	}
	t.Setenv("CODEX_HOME", codexHome)

	wsDir := filepath.Join(work, "real-ws")
	must(os.MkdirAll(wsDir, 0o755))
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n"), 0o644))
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=e@e", "-c", "user.name=e", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", wsDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// The user's own mode may approve on its own (auto): this folder's
	// settings ask, so that the confirmation card has something to show.
	must(os.MkdirAll(filepath.Join(wsDir, ".claude"), 0o755))
	must(os.WriteFile(filepath.Join(wsDir, ".claude", "settings.json"), []byte(`{"permissions":{"defaultMode":"default"}}`), 0o644))
	must(os.MkdirAll(filepath.Join(wsDir, ".codex"), 0o755))
	must(os.WriteFile(filepath.Join(wsDir, ".codex", "config.toml"), []byte("approval_policy = \"on-request\"\nsandbox_mode = \"workspace-write\"\n"), 0o644))
	index := filepath.Join(work, "index.js")
	must(os.WriteFile(index, nil, 0o600))
	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0", IndexBin: index, Node: node, Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	t.Cleanup(a.Close)
	s := New(a)
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	s.Load()
	tt := ui.NewTester(s.View, 1280, 860)
	ws, err := a.Workspaces.Create("真实命令", wsDir)
	must(err)
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	s.mu.Unlock()

	shot := func(name string) string {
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
	wait := func(what string, d time.Duration, cond func() bool) error {
		for deadline := time.Now().Add(d); ; {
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
			time.Sleep(50 * time.Millisecond)
		}
	}
	screen := func(tk *taskView) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		if tk.term == nil || tk.term.term == nil {
			return ""
		}
		return tk.term.term.Text()
	}
	saveScreen := func(name string, tk *taskView) string {
		file := name + ".terminal.txt"
		os.WriteFile(filepath.Join(report, file), []byte(screen(tk)), 0o644)
		return file
	}
	// codexKeys answers codex's startup dialogs as the user would.
	codexKeys := func(sc string) string {
		switch {
		case strings.Contains(sc, "Trust all and continue"):
			return "2\r"
		case strings.Contains(sc, "Trust this folder?"), strings.Contains(sc, "trust") && strings.Contains(sc, "director"):
			return "\r" // 1. Trust and continue
		}
		return ""
	}
	dialogSeen := false
	send := func(tk *taskView, text string) {
		// What the TUI asks first is answered in the terminal, as the
		// banner says; then the message goes.
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); {
			s.mu.Lock()
			waits, why := tk.term.needsTerminal, tk.term.why
			s.mu.Unlock()
			tt.Frame()
			if !waits {
				break
			}
			if k := codexKeys(screen(tk)); k != "" && tk.meta.Terminal.Program == termsess.Codex {
				if !dialogSeen {
					dialogSeen = true
					r.step("11·7", "Codex：弹出它自己的对话框，对话视图提示「"+why+"」并暂停发送；在终端里确认", nil, shot("codex-dialog"), saveScreen("codex-dialog", tk))
				}
				s.mu.Lock()
				tk.term.term.Send([]byte(k))
				s.mu.Unlock()
				time.Sleep(2 * time.Second)
			}
			time.Sleep(200 * time.Millisecond)
		}
		s.mu.Lock()
		s.terminalSend(v, tk, text)
		s.mu.Unlock()
	}
	reply := func(tk *taskView, after int) bool {
		for _, e := range tk.session.Entries[min(after, len(tk.session.Entries)):] {
			if e.Kind == events.Assistant && strings.TrimSpace(e.Text) != "" {
				return true
			}
		}
		return false
	}
	idle := func(tk *taskView) bool { _, w := s.termStatus(v, tk); return w == "空闲" }

	// start opens program's session and gets it past what it asks in the
	// terminal first (trusting the folder, codex's hook review), as the
	// user would there.
	start := func(program, accept string, keys func(screen string) string) *taskView {
		s.mu.Lock()
		tk := s.newTerminal(v, program, false, "")
		s.mu.Unlock()
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			ok := false
			s.mu.Lock()
			ok = tk.term.sessionStarted
			s.mu.Unlock()
			tt.Frame()
			if ok {
				break
			}
			if k := keys(screen(tk)); k != "" {
				shot(program + "-asks-in-terminal")
				saveScreen(program+"-asks-in-terminal", tk)
				s.mu.Lock()
				tk.term.term.Send([]byte(k))
				s.mu.Unlock()
				time.Sleep(2 * time.Second)
			}
			time.Sleep(200 * time.Millisecond)
		}
		var err error
		s.mu.Lock()
		if !tk.term.sessionStarted {
			err = fmt.Errorf("no SessionStart hook (program running: %v)", tk.term.term != nil)
		}
		s.mu.Unlock()
		r.step(accept, termsess.Title(program)+"：从登录 shell 拉起，SessionStart hook 到达", err, shot(program+"-started"), saveScreen(program+"-started", tk))
		return tk
	}

	// ── Claude Code ─────────────────────────────────────────────────────
	ctk := start(termsess.Claude, "11·1", func(sc string) string {
		if strings.Contains(sc, "trust this folder") {
			return "\x1b[B\r" // down to 「Yes, I trust this folder」
		}
		return ""
	})
	if !ctk.term.sessionStarted {
		t.FailNow()
	}
	n := len(ctk.session.Entries)
	send(ctk, "用一句中文介绍你自己。不要调用任何工具。")
	err = wait("claude's reply", 3*time.Minute, func() bool { return reply(ctk, n) && idle(ctk) })
	r.step("11·1", "Claude Code：对话视图出用户消息和回复，状态回到「空闲」", err, shot("claude-reply"))

	n = len(ctk.session.Entries)
	send(ctk, "用 Bash 工具运行这条命令：touch from-claude.txt，然后只回复「完成」。")
	err = wait("claude's permission card", 3*time.Minute, func() bool { a, _ := v.pending(ctk); return len(a) > 0 || reply(ctk, n) && idle(ctk) })
	card := shot("claude-permission")
	asked := false
	s.mu.Lock()
	if a, _ := v.pending(ctk); len(a) > 0 {
		asked = true
	}
	s.mu.Unlock()
	if err == nil && !asked {
		err = fmt.Errorf("claude ran it without asking (the user's permission settings allow it)")
	}
	if err == nil {
		err = tt.Click("允许")
	}
	if err == nil {
		err = wait("the command", 3*time.Minute, func() bool { return reply(ctk, n) && idle(ctk) })
	}
	if _, serr := os.Stat(filepath.Join(wsDir, "from-claude.txt")); err == nil && serr != nil {
		err = fmt.Errorf("from-claude.txt was not made")
	}
	r.step("11·3", "Claude Code：PermissionRequest 出确认卡，点「允许」后命令执行", err, card, shot("claude-allowed"))

	starts := ctk.term.starts
	err = nil
	for i := 0; i < 3 && err == nil; i++ {
		if err = tt.Click("切到终端视图"); err == nil {
			tt.Frame()
			if i == 0 {
				shot("claude-terminal-view")
			}
			err = tt.Click("切到对话视图")
		}
	}
	if err == nil && ctk.term.starts != starts {
		err = fmt.Errorf("the program restarted")
	}
	r.step("11·4", "Claude Code：对话、终端来回切三次，程序不重开", err, shot("claude-switched"))

	n = len(ctk.session.Entries)
	send(ctk, "请用 AskUserQuestion 工具问我：喜欢红色还是蓝色？")
	err = wait("the banner or the question", 3*time.Minute, func() bool { return ctk.term.needsTerminal })
	banner := shot("claude-needs-terminal")
	r.step("11·5", "Claude Code：TUI 里的选择题让对话视图出「需要在终端里操作」", err, banner, saveScreen("claude-needs-terminal", ctk))
	if err == nil {
		s.mu.Lock()
		ctk.term.term.Send([]byte("\r"))
		s.mu.Unlock()
		wait("the turn", 3*time.Minute, func() bool { return reply(ctk, n) && idle(ctk) })
	}
	s.mu.Lock()
	s.hangUp(v, ctk)
	s.mu.Unlock()

	// ── Codex ───────────────────────────────────────────────────────────
	xtk := start(termsess.Codex, "11·7", codexKeys)
	if !xtk.term.sessionStarted {
		t.FailNow()
	}
	n = len(xtk.session.Entries)
	send(xtk, "用一句中文介绍你自己。不要运行任何命令。")
	err = wait("codex's reply", 3*time.Minute, func() bool { return reply(xtk, n) && idle(xtk) })
	r.step("11·7", "Codex：对话视图来自 rollout 转录，出用户消息和回复", err, shot("codex-reply"))

	n = len(xtk.session.Entries)
	send(xtk, "运行这条需要联网的命令：curl -sI https://example.com ，沙盒拦住就申请提升权限，然后只回复状态码。")
	err = wait("codex's permission card", 4*time.Minute, func() bool { a, _ := v.pending(xtk); return len(a) > 0 || reply(xtk, n) && idle(xtk) })
	card = shot("codex-permission")
	asked = false
	s.mu.Lock()
	if a, _ := v.pending(xtk); len(a) > 0 {
		asked = true
	}
	s.mu.Unlock()
	if err == nil && !asked {
		err = fmt.Errorf("codex did not ask (its approval policy did not need to)")
	}
	if err == nil {
		err = tt.Click("允许")
	}
	if err == nil {
		err = wait("the command", 4*time.Minute, func() bool { return reply(xtk, n) && idle(xtk) })
	}
	r.step("11·7", "Codex：PermissionRequest 出确认卡，点「允许」后到达", err, card, shot("codex-allowed"), saveScreen("codex-allowed", xtk))

	starts = xtk.term.starts
	err = nil
	for i := 0; i < 3 && err == nil; i++ {
		if err = tt.Click("切到终端视图"); err == nil {
			tt.Frame()
			if i == 0 {
				shot("codex-terminal-view")
			}
			err = tt.Click("切到对话视图")
		}
	}
	if err == nil && xtk.term.starts != starts {
		err = fmt.Errorf("the program restarted")
	}
	r.step("11·7", "Codex：来回切三次，程序不重开", err, shot("codex-switched"))
	if b, err := os.ReadFile(filepath.Join(xtk.term.rec.Dir, termsess.DecisionsName)); err == nil {
		os.WriteFile(filepath.Join(report, "codex.decisions.jsonl"), b, 0o644)
	}
	if b, err := os.ReadFile(filepath.Join(ctk.term.rec.Dir, termsess.DecisionsName)); err == nil {
		os.WriteFile(filepath.Join(report, "claude.decisions.jsonl"), b, 0o644)
	}
	s.mu.Lock()
	s.hangUp(v, xtk)
	s.mu.Unlock()
}

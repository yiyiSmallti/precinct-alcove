//go:build e2e && !windows

package shell

// Terminal sessions in the session ledger, end to end (Charter ADR 0013
// S5, ADR 0014 第 1、2 期). An organization workspace is owned by the e2e
// fake plugin (e2e/fakeplugin), which declares session_export: it hears
// onSessionChanged and reads every conversation back with sessions.read
// and a redaction key, through its own JSON-RPC connection. Fake claude
// (e2e/faketerm) runs in the terminal and, behind a fake native executor
// (e2e/fakeruntime, kind claude-code-native), per turn as the task.
//
// Failure modes: a terminal session's turns never reach the ledger, or
// reach it twice (a resumed transcript replays the task's turns and the
// session's earlier ones, the task's view is exported again after the
// conversation came back to it); seq has a gap or restarts; turning into
// a task and back makes a second repository session; an approval answered
// in the terminal is missing, unknown or allow; the manifest misses the
// kinds, the task ids or the agent session; a plain shell or an unreadable
// transcript uploads entries or its scrollback, or no diff at the end.
//
// ALCOVE_TERMINAL_LEDGER_REPORT names the folder of the report; a
// temporary one otherwise.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const ledgerPlugin = "@precinct/alcove-e2e"

func TestTerminalSessionsLedgerEndToEnd(t *testing.T) {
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
	report := os.Getenv("ALCOVE_TERMINAL_LEDGER_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report))
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report, title: "终端会话进组织会话台账 e2e（ADR 0013 S5，ADR 0014）",
		intro: "组织工作区归假插件（e2e/fakeplugin，声明 session_export）所有，插件经自己的 JSON-RPC 连接收 onSessionChanged、用 sessions.read（带脱敏密钥）读回；假 `claude`（e2e/faketerm）在终端里跑，假本机执行者（e2e/fakeruntime，claude-code-native）每轮跑 `claude -p --resume <id>`。复现：`ALCOVE_TERMINAL_LEDGER_REPORT=$PWD/e2e/report/terminal-sessions-ledger go test -p 2 -tags e2e ./internal/shell -run TestTerminalSessionsLedgerEndToEnd -count=1`"}
	defer r.write()

	// The fake programs, the fake executor, the fake plugin, a login shell
	// that keeps the test's PATH, and their homes.
	bin := filepath.Join(work, "bin")
	must(os.MkdirAll(bin, 0o755))
	for out, pkg := range map[string]string{filepath.Join(bin, "claude"): "./e2e/faketerm", filepath.Join(work, "fakeruntime"): "./e2e/fakeruntime",
		filepath.Join(work, "fakeplugin"): "./e2e/fakeplugin"} {
		build := exec.Command("go", "build", "-o", out, pkg)
		build.Dir = filepath.Join("..", "..")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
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
		for _, f := range []string{"claude.input", "claude.args", "claude.decisions", "runtime.log"} {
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
	t.Setenv("FAKE_TERM_FORMAT", "")

	wsDir := filepath.Join(work, "组织项目")
	must(os.MkdirAll(wsDir, 0o755))
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n"), 0o644))
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=e@e", "-c", "user.name=e", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", wsDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	pub, priv, _ := ed25519.GenerateKey(nil)
	data := filepath.Join(work, "data")
	index := filepath.Join(work, "index.js")
	must(os.WriteFile(index, nil, 0o600))
	a, err := app.New(app.Config{DataDir: data, AlcoveVersion: "0.1.0", IndexBin: index, Node: node, Secrets: &memSecrets{m: map[string][]byte{}},
		TrustedKeys: []ed25519.PublicKey{pub}})
	must(err)
	t.Cleanup(a.Close)
	var logMu sync.Mutex
	var logs []string
	a.Sidecars.Services.Log = func(plugin, level, msg string) {
		logMu.Lock()
		logs = append(logs, msg)
		logMu.Unlock()
	}
	must(a.Start(context.Background()))
	must(a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "claude-code-native", Title: "Claude Code（本机）", Plugin: "@precinct/e2e", Command: filepath.Join(work, "fakeruntime"),
		Env: []string{"FAKE_RUNTIME_LOG=" + rtLog, "FAKE_RUNTIME_STATUS=1", "FAKE_RUNTIME_BUSY_MS=300", "FAKE_RUNTIME_AGENT=" + filepath.Join(bin, "claude"),
			"FAKE_TERM_DIR=" + fake, "CLAUDE_CONFIG_DIR=" + claudeHome,
			`FAKE_RUNTIME_REPLIES=[["任务里说一句","收到：任务里说一句"],["回到任务","收到：回到任务"]]`},
		Mode: "native", ReadOnly: true}))
	ws, err := a.CreateWorkspace(context.Background(), "组织项目", wsDir)
	must(err)

	// The organization plugin: owns the workspace, exports its sessions.
	has := func(prefix string) (string, bool) {
		logMu.Lock()
		defer logMu.Unlock()
		for _, l := range logs {
			if strings.HasPrefix(l, prefix) {
				return l, true
			}
		}
		return "", false
	}
	waitFor := func(what string, cond func() bool) error {
		for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
		}
		return nil
	}
	calls, _ := json.Marshal([]map[string]any{
		{"method": "runtime.registerLaunchHook", "params": map[string]any{}},
		{"method": "workspace.attach", "params": map[string]any{"workspaceId": ws.ID}},
		{"method": "sessions.configure", "params": map[string]any{"workspaceId": ws.ID, "upload": "required", "notice": "这个工作区里的会话会上传到连廊（E2E 组织）"}},
	})
	cmdDir := filepath.Join(work, "plugincmds")
	must(os.MkdirAll(cmdDir, 0o755))
	a.Sidecars.Env = []string{"FAKE_PLUGIN_CALLS=" + string(calls), "FAKE_PLUGIN_CMDDIR=" + cmdDir}
	sidecarBin, err := os.ReadFile(filepath.Join(work, "fakeplugin"))
	must(err)
	tgz := ledgerPack(t, work, sidecarBin)
	sg, err := sig.Sign(tgz, priv)
	must(err)
	must(os.WriteFile(tgz+".sig", []byte(sg), 0o644))
	plan, err := a.Plugins.Prepare(context.Background(), tgz)
	if err == nil && !plan.OK() {
		err = fmt.Errorf("problems: %v", plan.Problems)
	}
	if err == nil {
		_, err = a.InstallPlugin(context.Background(), plan)
	}
	if err == nil {
		err = waitFor("the plugin's calls", func() bool { _, ok := has("calls done"); return ok })
	}
	for i := 0; i < 3 && err == nil; i++ {
		if l, _ := has(fmt.Sprintf("result %d ", i)); !strings.Contains(l, " ok ") {
			err = fmt.Errorf("plugin call %d: %q", i, l)
		}
	}
	must(err)

	s := New(a)
	s.Load()
	t.Cleanup(s.inboxSaves.Wait)
	t.Cleanup(s.saves.pending.Wait)
	tt := ui.NewTester(s.View, 1280, 860)
	s.reload()
	s.mu.Lock()
	v := s.view(ws.ID)
	s.focus(ws.ID)
	owner := v.ws.OwnerName()
	s.mu.Unlock()
	if owner != ledgerPlugin || !a.ExportsSessions(ws.ID) {
		t.Fatalf("workspace owner %q, exports %v", owner, a.ExportsSessions(ws.ID))
	}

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
	// What the plugin heard: onSessionChanged of a repository session.
	changed := func(sessionID string) []map[string]any {
		logMu.Lock()
		defer logMu.Unlock()
		var out []map[string]any
		for _, l := range logs {
			if rest, ok := strings.CutPrefix(l, "sessionChanged "); ok {
				var ev map[string]any
				json.Unmarshal([]byte(rest), &ev)
				if ev["sessionId"] == sessionID {
					out = append(out, ev)
				}
			}
		}
		return out
	}
	heard := func(sessionID, reason string) bool {
		for _, ev := range changed(sessionID) {
			if ev["reason"] == reason {
				return true
			}
		}
		return false
	}
	// The plugin's own call on the host, through its JSON-RPC connection.
	cmdN := 0
	call := func(method string, params map[string]any) (json.RawMessage, error) {
		cmdN++
		name := fmt.Sprintf("c%02d", cmdN)
		body, _ := json.Marshal(map[string]any{"method": method, "params": params})
		os.WriteFile(filepath.Join(cmdDir, name+".tmp"), body, 0o600)
		os.Rename(filepath.Join(cmdDir, name+".tmp"), filepath.Join(cmdDir, name+".json"))
		var line string
		if err := waitFor(method, func() bool { l, ok := has("cmd " + name + " "); line = l; return ok }); err != nil {
			return nil, err
		}
		rest := strings.TrimPrefix(line, "cmd "+name+" ")
		if strings.HasPrefix(rest, "err ") {
			return nil, errors.New(rest)
		}
		return json.RawMessage(strings.TrimPrefix(rest, "ok ")), nil
	}
	key := base64.StdEncoding.EncodeToString([]byte("org-session-key-e2e-32-bytes!!!!"))
	type page struct {
		Manifest map[string]any   `json:"manifest"`
		Events   []map[string]any `json:"events"`
		LastSeq  int              `json:"lastSeq"`
		More     bool             `json:"more"`
	}
	read := func(sessionID, file string) (page, error) {
		var pg page
		out, err := call("sessions.read", map[string]any{"workspaceId": ws.ID, "sessionId": sessionID, "fromSeq": 1, "limit": 2000,
			"redaction": map[string]any{"key": key, "kinds": map[string]string{}}})
		if err == nil {
			err = json.Unmarshal(out, &pg)
		}
		if err == nil && file != "" {
			var pretty bytes.Buffer
			json.Indent(&pretty, out, "", "  ")
			os.WriteFile(filepath.Join(report, file), pretty.Bytes(), 0o644)
		}
		if err == nil {
			for i, ev := range pg.Events {
				if n, _ := ev["seq"].(float64); int(n) != i+1 {
					return pg, fmt.Errorf("event %d has seq %v", i, ev["seq"])
				}
			}
			if pg.LastSeq != len(pg.Events) || pg.More {
				return pg, fmt.Errorf("lastSeq %d, %d events, more %v", pg.LastSeq, len(pg.Events), pg.More)
			}
		}
		return pg, err
	}
	// messages counts each message event by role and text.
	messages := func(pg page) map[string]int {
		out := map[string]int{}
		for _, ev := range pg.Events {
			if ev["type"] == "message" {
				out[fmt.Sprint(ev["role"], ":", ev["text"])]++
			}
		}
		return out
	}
	approvals := func(pg page) []map[string]any {
		var out []map[string]any
		for _, ev := range pg.Events {
			if ev["type"] == "approval" {
				out = append(out, ev)
			}
		}
		return out
	}
	strs := func(v any) string {
		var out []string
		for _, x := range v.([]any) {
			out = append(out, fmt.Sprint(x))
		}
		return strings.Join(out, ",")
	}

	// ── 1. A Claude Code terminal session's turns ────────────────────────
	s.mu.Lock()
	ctk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return ctk.term.sessionStarted })
	stop(err)
	agent, repo, termID := ctk.meta.Terminal.AgentSession, ctk.meta.Terminal.RepoSession, ctk.meta.ID
	send("第一句")
	err = wait("the first turn", func() bool { return hasEntry(ctk, events.Assistant, "收到：第一句") && status(ctk) == "空闲" })
	if err == nil {
		send("命令 跑一下")
		err = wait("the second turn", func() bool {
			return hasEntry(ctk, events.Assistant, "收到：命令 跑一下") && status(ctk) == "空闲"
		})
	}
	if err == nil {
		err = waitFor("the turns in the ledger", func() bool {
			pg, err := read(repo, "")
			return err == nil && messages(pg)["assistant:收到：命令 跑一下"] == 1
		})
	}
	var pg page
	if err == nil {
		pg, err = read(repo, "01-terminal-turns.json")
	}
	if err == nil {
		m := messages(pg)
		tools := 0
		for _, ev := range pg.Events {
			if ev["type"] == "tool" && ev["tool"] == "Bash" && strings.Contains(fmt.Sprint(ev["result"]), "hi from claude") {
				tools++
			}
		}
		switch {
		case m["user:第一句"] != 1 || m["assistant:收到：第一句"] != 1 || m["user:命令 跑一下"] != 1 || tools != 1:
			err = fmt.Errorf("messages %v, %d Bash tool events", m, tools)
		case !heard(repo, "turn"):
			err = fmt.Errorf("no onSessionChanged(turn) for %s: %v", repo, changed(repo))
		case pg.Manifest["kind"] != "terminal" || pg.Manifest["runtime"] != "claude" || strs(pg.Manifest["agentSessions"]) != agent:
			err = fmt.Errorf("manifest %v", pg.Manifest)
		}
	}
	r.step("1", "组织工作区开 Claude Code 终端会话跑两轮：每轮结束插件收到 onSessionChanged(turn)；sessions.read 读回 message、tool 事件，seq 从 1 连续，清单 kind=terminal、agentSessions 是 claude 的会话 id", err,
		shot("claude-turns"), "01-terminal-turns.json")
	stop(err)

	// ── 2. 允许 in Alcove ────────────────────────────────────────────────
	send("要权限的一步")
	err = wait("the card", func() bool { a, _ := v.pending(ctk); return len(a) == 1 })
	card := shot("permission-card")
	if err == nil {
		err = tt.Click("允许")
	}
	if err == nil {
		err = wait("allow to reach claude", func() bool {
			return strings.Contains(fakeLog("claude.decisions"), "hook=allow") && status(ctk) == "空闲"
		})
	}
	if err == nil {
		err = waitFor("the approval in the ledger", func() bool { return heard(repo, "approval") })
	}
	r.step("2", "终端会话的权限确认在 Alcove 里点「允许」：hook 放行，插件收到 onSessionChanged(approval)", err, card, shot("allowed"), "fake/claude.decisions")
	stop(err)

	// ── 3. 转成任务, a turn of the task ───────────────────────────────────
	err = wait("idle", func() bool { return status(ctk) == "空闲" && s.convertBlocked(v, ctk) == "" })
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
	if err == nil && (k.err != "" || k.meta.RepoSession != repo) {
		err = fmt.Errorf("task error %q, repo %s", k.err, k.meta.RepoSession)
	}
	if err == nil {
		send("任务里说一句")
		err = wait("the native turn", func() bool {
			return strings.Contains(fakeLog("claude.input"), "PRINT 任务里说一句") && !k.session.Running() && !k.starting
		})
	}
	if err == nil {
		err = waitFor("the task's turn in the ledger", func() bool {
			pg, err := read(repo, "")
			return err == nil && messages(pg)["assistant:收到：任务里说一句"] == 1
		})
	}
	if err == nil {
		pg, err = read(repo, "03-converted.json")
	}
	if err == nil && (strs(pg.Manifest["tasks"]) != termID+","+k.meta.ID || pg.Manifest["kind"] != "task" || strs(pg.Manifest["kinds"]) != "terminal,task") {
		err = fmt.Errorf("manifest %v", pg.Manifest)
	}
	r.step("3", "「转成任务」后任务跑一轮：写进同一个仓库 sessionId，seq 接着往下编；清单 tasks 两边的 id，kind=task、kinds=[terminal, task]", err, shot("task-turn"), "03-converted.json")
	stop(err)

	// ── 4. 在终端里打开, 拒绝 answered in the terminal ────────────────────
	err = clickOpenInTerminal(tt)
	if err == nil {
		err = wait("the terminal again", func() bool {
			return ctk.term.term != nil && ctk.term.sessionStarted && k.meta.HeldBy == termID && v.current == termID
		})
	}
	if err == nil {
		if termView(ctk) == viewTerminal {
			tt.Click("切到对话视图")
		}
		send("终端里要权限")
		err = wait("the card", func() bool { a, _ := v.pending(ctk); return len(a) == 1 })
	}
	if err == nil {
		err = tt.Click("在终端里回答")
	}
	if err == nil {
		err = wait("the terminal view", func() bool {
			return termView(ctk) == viewTerminal && strings.Count(fakeLog("claude.decisions"), "hook=\n") == 1
		})
	}
	inTerm := shot("answer-in-terminal")
	if err == nil {
		ctk.term.term.Send([]byte("n"))
		err = wait("the terminal's no", func() bool {
			return strings.Contains(fakeLog("claude.decisions"), "terminal=deny") && hasEntry(ctk, events.Assistant, "收到：终端里要权限") && status(ctk) == "空闲"
		})
		if err != nil {
			s.mu.Lock()
			err = fmt.Errorf("%v: decisions %q, reply %v, status %q, input tail %q", err, fakeLog("claude.decisions"),
				hasEntry(ctk, events.Assistant, "收到：终端里要权限"), status(ctk), lastN(fakeLog("claude.input"), 200))
			s.mu.Unlock()
		}
	}
	if err == nil {
		err = wait("the decision row", func() bool {
			ds, _ := termsess.Decisions(a.TerminalDir(termID))
			return len(ds) == 2 && ds[1].AnsweredIn == "terminal" && ds[1].Outcome == "deny"
		})
	}
	if err == nil {
		tt.Click("切到对话视图")
		err = waitFor("the terminal's turn in the ledger", func() bool {
			pg, err := read(repo, "")
			return err == nil && messages(pg)["assistant:收到：终端里要权限"] == 1 && len(approvals(pg)) == 2
		})
	}
	r.step("4", "任务上「在终端里打开」，终端里再要一次权限，卡片上点「在终端里回答」后在终端里答 n：结果从转录推断为 deny", err, inTerm, shot("denied-in-terminal"), "fake/claude.decisions")
	stop(err)

	// ── 5. Back to the task, and the whole conversation read back ────────
	err = wait("idle", func() bool { return status(ctk) == "空闲" && s.convertBlocked(v, ctk) == "" })
	if err == nil {
		err = tt.Click("转成任务")
	}
	if err == nil {
		err = wait("the task back", func() bool { return ctk.term.term == nil && !k.starting && k.meta.HeldBy == "" && k.runtimeID != "" })
	}
	if err == nil {
		send("回到任务")
		err = wait("the task's turn", func() bool {
			return strings.Contains(fakeLog("claude.input"), "PRINT 回到任务") && !k.session.Running()
		})
	}
	if err == nil {
		err = waitFor("the last turn in the ledger", func() bool {
			pg, err := read(repo, "")
			return err == nil && messages(pg)["assistant:收到：回到任务"] == 1
		})
	}
	// Late writes (a duplicate would come with the next flush): settle.
	time.Sleep(time.Second)
	if err == nil {
		pg, err = read(repo, "05-conversation.json")
	}
	var dup []string
	if err == nil {
		for text, n := range messages(pg) {
			if n != 1 {
				dup = append(dup, fmt.Sprintf("%s ×%d", text, n))
			}
		}
		want := []string{"user:第一句", "assistant:收到：第一句", "user:命令 跑一下", "assistant:收到：命令 跑一下", "user:要权限的一步",
			"assistant:收到：要权限的一步", "assistant:收到：任务里说一句", "user:终端里要权限", "assistant:收到：终端里要权限", "assistant:收到：回到任务"}
		// The fake executor reports its replies only, not the prompt.
		optional := []string{"user:任务里说一句", "user:回到任务"}
		m := messages(pg)
		for _, w := range want {
			if m[w] == 0 {
				dup = append(dup, "missing "+w)
			}
		}
		for text := range m {
			if !slices.Contains(want, text) && !slices.Contains(optional, text) {
				dup = append(dup, "unexpected "+text)
			}
		}
	}
	if err == nil && len(dup) > 0 {
		err = fmt.Errorf("messages: %v", dup)
	}
	r.step("5 / 不重复", "再「转成任务」回到任务跑一轮：整段对话读回来每条消息恰好一次（终端重开时转录里重放的任务那一轮、终端前一段，以及任务回来后它的旧条目，都不再导出），seq 1…"+fmt.Sprint(pg.LastSeq)+" 连续", err,
		shot("back-to-task"), "05-conversation.json")

	err = nil
	ap := approvals(pg)
	switch {
	case len(ap) != 2:
		err = fmt.Errorf("approvals %v", ap)
	case ap[0]["answeredIn"] != "alcove" || ap[0]["outcome"] != "allow" || ap[0]["tool"] != "Bash":
		err = fmt.Errorf("first approval %v", ap[0])
	case ap[1]["answeredIn"] != "terminal" || ap[1]["outcome"] != "deny" || ap[1]["tool"] != "Bash" || ap[1]["device"] == nil:
		err = fmt.Errorf("second approval %v", ap[1])
	case !heard(repo, "approval"):
		err = fmt.Errorf("no approval notice")
	}
	r.step("2 / 4", fmt.Sprintf("两条 approval 事件都在这个会话里：转换前 Alcove 里点的 answeredIn=alcove、outcome=allow（seq %v），转回终端后终端里答的 answeredIn=terminal、outcome=deny（seq %v）", seqOf(ap, 0), seqOf(ap, 1)), err, "05-conversation.json")

	err = nil
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	out, lerr := call("sessions.list", map[string]any{"workspaceId": ws.ID})
	if lerr == nil {
		lerr = json.Unmarshal(out, &list)
	}
	ids := map[string]bool{}
	for _, ss := range list.Sessions {
		ids[fmt.Sprint(ss["sessionId"])] = true
	}
	switch {
	case lerr != nil:
		err = lerr
	case len(list.Sessions) != 1 || !ids[repo]:
		err = fmt.Errorf("sessions %v", list.Sessions)
	case strs(pg.Manifest["tasks"]) != termID+","+k.meta.ID:
		err = fmt.Errorf("tasks %v", pg.Manifest["tasks"])
	case strs(pg.Manifest["agentSessions"]) != agent:
		err = fmt.Errorf("agentSessions %v", pg.Manifest["agentSessions"])
	case pg.Manifest["kind"] != "task" || strs(pg.Manifest["kinds"]) != "terminal,task" || pg.Manifest["id"] != repo:
		err = fmt.Errorf("manifest %v", pg.Manifest)
	}
	r.step("5 / 一个会话", "终端 → 任务 → 终端 → 任务始终一个仓库 sessionId（sessions.list 只有一条）；清单 tasks=[终端, 任务]、agentSessions=[claude 会话 id]、kind=task（当前）、kinds=[terminal, task]", err, "05-conversation.json")

	statusOf := func(repo string) string {
		pg, err := read(repo, "")
		if err != nil {
			return ""
		}
		return fmt.Sprint(pg.Manifest["status"])
	}

	// ── 6. A plain shell: manifest and a diff, never the scrollback ──────
	s.mu.Lock()
	stk := s.newTerminal(v, termsess.Shell, false, "")
	s.mu.Unlock()
	err = wait("the shell", func() bool { return stk.term.term != nil })
	shellRepo := stk.meta.Terminal.RepoSession
	if err == nil {
		stk.term.term.Send([]byte("echo SCROLLBACK-MARK > shell-made.txt\r"))
		err = waitFor("the shell's file", func() bool {
			b, _ := os.ReadFile(filepath.Join(wsDir, "shell-made.txt"))
			return strings.Contains(string(b), "SCROLLBACK-MARK")
		})
	}
	if err == nil {
		// A command reporting its work (OSC 7501): running while it works,
		// idle again once it ended.
		stk.term.term.Send([]byte(`printf '\033]7501;state=working:app=sh\033\\'` + "\r"))
		err = waitFor("the shell running in the ledger", func() bool { return statusOf(shellRepo) == "running" })
		if err == nil {
			stk.term.term.Send([]byte(`printf '\033]7501;state=idle:app=sh\033\\'` + "\r"))
			err = waitFor("the shell idle in the ledger", func() bool { return statusOf(shellRepo) == "idle" })
		}
	}
	if err == nil {
		// A shell that still saves a file as it handles the hang-up: the
		// diff at the end is taken once it is gone, so the file is in it.
		stk.term.term.Send([]byte("trap 'sleep 1; echo LATE > shell-late.txt; exit 0' HUP\r"))
		time.Sleep(300 * time.Millisecond)
	}
	shellShot := shot("plain-shell")
	if err == nil {
		// Hung up and continued at once, while the shell still handles the
		// hang-up: the new run starts only once the last one's end is in.
		s.mu.Lock()
		s.hangUp(v, stk)
		s.launchTerminal(v, stk, false, false, "")
		s.mu.Unlock()
		err = wait("the shell's end", func() bool { return heard(shellRepo, "end") })
	}
	var shellAgain string
	if err == nil {
		err = wait("the shell again", func() bool { return stk.term.term != nil })
		shellAgain = stk.meta.Terminal.RepoSession
	}
	if err == nil && (shellAgain == shellRepo || shellAgain == "") {
		err = fmt.Errorf("the continued shell's repository session %q (last %q)", shellAgain, shellRepo)
	}
	if err == nil {
		pg, err = read(shellRepo, "06-shell.json")
	}
	if err == nil {
		err = onlyDiff(pg, "shell", "shell-made.txt")
	}
	if err == nil && !strings.Contains(mustJSON(pg), `"path":"shell-late.txt"`) {
		err = fmt.Errorf("the diff lacks the file the shell saved as it was hung up: %s", mustJSON(pg.Events))
	}
	if shellAgain != "" {
		s.mu.Lock()
		s.hangUp(v, stk)
		s.mu.Unlock()
		if e := waitFor("the continued shell's end", func() bool { return heard(shellAgain, "end") }); err == nil {
			err = e
		}
	}
	r.step("6", "普通 shell（runtime shell）：开始就有清单（kind=shell）；命令报 OSC 7501 working 时台账 running，报 idle 后回到 idle；结束时只有一条 diff 制品（列出它新建的 shell-made.txt，以及挂断时它在 HUP 处理里 1 秒后才写的 shell-late.txt；挂断后立刻「继续」也等这份 diff 写完才起新一轮，新一轮换新的仓库 sessionId），没有对话条目，滚屏里的 SCROLLBACK-MARK 不出现在事件里；插件收到 end", err, shellShot, "06-shell.json")
	must(os.Remove(filepath.Join(wsDir, "shell-made.txt")))
	os.Remove(filepath.Join(wsDir, "shell-late.txt"))

	// ── 7. A transcript Alcove cannot read: manifest and a diff ──────────
	t.Setenv("FAKE_TERM_FORMAT", "garbage")
	s.mu.Lock()
	gtk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("the garbage session", func() bool { return gtk.term.sessionStarted })
	garbageRepo := gtk.meta.Terminal.RepoSession
	if err == nil {
		s.mu.Lock()
		s.terminalSend(v, gtk, "改文件 一句")
		s.mu.Unlock()
		err = wait("unreadable", func() bool {
			return gtk.term.unreadable != "" && strings.Contains(fakeLog("claude.input"), "SUBMIT 改文件 一句") && status(gtk) == "空闲"
		})
	}
	unread := shot("unreadable")
	if err == nil {
		s.mu.Lock()
		s.hangUp(v, gtk)
		s.mu.Unlock()
		err = waitFor("the garbage session's end", func() bool { return heard(garbageRepo, "end") })
	}
	if err == nil {
		pg, err = read(garbageRepo, "07-unreadable.json")
	}
	if err == nil {
		err = onlyDiff(pg, "terminal", "README.md")
	}
	if err == nil && strings.Contains(mustJSON(pg.Events), "改文件 一句") {
		err = fmt.Errorf("the unreadable session's words are in the ledger")
	}
	r.step("7", "转录读不懂的 Claude Code 终端会话：结束时只有清单和一条 diff 制品（README.md 被改），没有对话条目；插件收到 end", err, unread, "07-unreadable.json")
	t.Setenv("FAKE_TERM_FORMAT", "")

	revises := func(pg page) int {
		n := 0
		for _, ev := range pg.Events {
			if ev["type"] == "revise" {
				n++
			}
		}
		return n
	}
	tsend := func(tk *taskView, text string) {
		s.mu.Lock()
		s.terminalSend(v, tk, text)
		s.mu.Unlock()
	}

	// ── 8. /clear, the start's status, an agent's failed end (window) ────
	s.mu.Lock()
	ktk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return ktk.term.sessionStarted })
	stop(err)
	clearRepo := ktk.meta.Terminal.RepoSession
	startStatus := ""
	err = waitFor("the record at the start", func() bool { startStatus = statusOf(clearRepo); return startStatus != "" })
	var firstTranscript string
	if err == nil {
		tsend(ktk, "清空前一句")
		err = wait("the turn before /clear", func() bool {
			return hasEntry(ktk, events.Assistant, "收到：清空前一句") && status(ktk) == "空闲"
		})
	}
	if err == nil {
		s.mu.Lock()
		firstTranscript = ktk.meta.Terminal.Transcript
		s.mu.Unlock()
		tsend(ktk, "/clear")
		err = wait("the new transcript", func() bool { return ktk.meta.Terminal.Transcript != firstTranscript })
	}
	if err == nil {
		tsend(ktk, "清空后一句")
		err = wait("the turn after /clear", func() bool {
			return hasEntry(ktk, events.Assistant, "收到：清空后一句") && status(ktk) == "空闲"
		})
	}
	if err == nil {
		err = waitFor("the turn after /clear in the ledger", func() bool {
			pg, err := read(clearRepo, "")
			return err == nil && messages(pg)["assistant:收到：清空后一句"] == 1
		})
	}
	clearShot := shot("after-clear")
	if err == nil {
		tsend(ktk, "退出")
		err = wait("the failed end", func() bool { return heard(clearRepo, "end") })
	}
	if err == nil {
		pg, err = read(clearRepo, "08-clear.json")
	}
	if err == nil {
		m := messages(pg)
		switch {
		case startStatus != "idle":
			err = fmt.Errorf("the record started %q, not idle", startStatus)
		case revises(pg) != 0:
			err = fmt.Errorf("%d revise events after /clear", revises(pg))
		case m["user:清空前一句"] != 1 || m["assistant:收到：清空前一句"] != 1 || m["user:清空后一句"] != 1 || m["assistant:收到：清空后一句"] != 1 || m["assistant:再见"] != 1:
			err = fmt.Errorf("messages %v", m)
		case pg.Manifest["status"] != "failed":
			err = fmt.Errorf("an agent that exited with 3 ended %v", pg.Manifest["status"])
		case len(strings.Split(strs(pg.Manifest["agentSessions"]), ",")) != 2:
			err = fmt.Errorf("agentSessions %v", pg.Manifest["agentSessions"])
		}
	}
	r.step("8", "窗口终端会话：记录开始时是 idle（还没有第一句）；/clear 换了转录文件后台账只追加、没有 revise 事件，前后每条消息恰好一次，agentSessions 记下两个 claude 会话；claude 退出码 3 结束为 failed", err, clearShot, "08-clear.json")

	// ── 9. A restart whose last run's follower is stuck (window) ─────────
	s.mu.Lock()
	rtk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return rtk.term.sessionStarted })
	stop(err)
	oldRepo := rtk.meta.Terminal.RepoSession
	tsend(rtk, "卡住前一句")
	err = wait("the turn", func() bool {
		return hasEntry(rtk, events.Assistant, "收到：卡住前一句") && status(rtk) == "空闲"
	})
	if err == nil {
		err = waitFor("the turn in the ledger", func() bool {
			pg, err := read(oldRepo, "")
			return err == nil && messages(pg)["assistant:收到：卡住前一句"] == 1
		})
	}
	var newRepo string
	var endAfter time.Duration
	var oldEnd, oldLater page
	if err == nil {
		// The last run's follower holds its last read for 14 s: longer than
		// the 10 s a restart waits for it.
		t.Setenv("ALCOVE_E2E_FOLLOW_END_DELAY", "14s")
		s.mu.Lock()
		s.hangUp(v, rtk)
		s.mu.Unlock()
		err = wait("the program's end", func() bool { return rtk.meta.Terminal.Exited })
		time.Sleep(time.Second) // the follower is in its delay now
		t.Setenv("ALCOVE_E2E_FOLLOW_END_DELAY", "")
	}
	restarted := time.Now()
	if err == nil {
		s.mu.Lock()
		s.launchTerminal(v, rtk, true, false, "")
		s.mu.Unlock()
		err = wait("the last run's end in the ledger", func() bool { return heard(oldRepo, "end") })
		endAfter = time.Since(restarted)
	}
	if err == nil {
		err = wait("the new run", func() bool { return rtk.term.term != nil && rtk.term.sessionStarted })
		newRepo = rtk.meta.Terminal.RepoSession
	}
	if err == nil {
		oldEnd, err = read(oldRepo, "")
	}
	if err == nil {
		// The stuck follower returns (14 s after its stop) and must write
		// nothing more to the run that ended.
		time.Sleep(time.Until(restarted.Add(16 * time.Second)))
		oldLater, err = read(oldRepo, "09-restart-old.json")
	}
	if err == nil {
		switch {
		case newRepo == "" || newRepo == oldRepo:
			err = fmt.Errorf("the new run's repository session %q (old %q)", newRepo, oldRepo)
		case endAfter > 13*time.Second:
			err = fmt.Errorf("the last run ended %v after the restart: its follower ended it, not the start", endAfter)
		case oldEnd.Manifest["status"] != "done" || oldLater.Manifest["status"] != "done":
			err = fmt.Errorf("the last run ended %v / %v", oldEnd.Manifest["status"], oldLater.Manifest["status"])
		case len(oldLater.Events) != len(oldEnd.Events):
			err = fmt.Errorf("the stuck follower wrote after the end: %d → %d events", len(oldEnd.Events), len(oldLater.Events))
		case messages(oldLater)["user:卡住前一句"] != 1 || messages(oldLater)["assistant:收到：卡住前一句"] != 1:
			err = fmt.Errorf("messages %v", messages(oldLater))
		}
	}
	restartShot := shot("restart-after-stuck")
	if err == nil {
		s.mu.Lock()
		s.hangUp(v, rtk)
		s.mu.Unlock()
		err = wait("the new run's end", func() bool { return heard(newRepo, "end") })
	}
	r.step("9", fmt.Sprintf("窗口终端会话结束后上一轮的转录读取卡住 14 秒（超过重开时最多等的 10 秒）：重开时自己把上一轮结束写进台账（%v 后收到 end，status=done），再换新的仓库 sessionId；卡住的读取结束后不再往上一轮写任何东西", endAfter.Round(time.Second)),
		err, restartShot, "09-restart-old.json")

	// ── 10. The resident host's terminal session ─────────────────────────
	ctx := context.Background()
	terms := app.NewHostTerminals(a)
	defer terms.HangUp()
	hid, err := terms.Start(ctx, ws.ID, termsess.Claude)
	stop(err)
	hostMeta, _ := a.Tasks.Get(ws.ID, hid)
	hostRepo := hostMeta.Terminal.RepoSession
	hsend := func(text string) error {
		if err := terms.RemoteTerminalSend(ctx, ws.ID, hid, text); err != nil {
			return err
		}
		return waitFor("claude to take "+text, func() bool { return strings.Contains(fakeLog("claude.input"), "SUBMIT "+text+"\n") })
	}
	hostStatus := func() string {
		for _, i := range terms.RemoteTerminalInfos() {
			if i.SessionID == hid {
				return i.Status
			}
		}
		return ""
	}
	hostStart := ""
	err = waitFor("the record at the start", func() bool { hostStart = statusOf(hostRepo); return hostStart != "" })
	if err == nil {
		err = hsend("宿主第一句")
	}
	if err == nil {
		err = waitFor("the first turn in the ledger", func() bool {
			pg, err := read(hostRepo, "")
			return err == nil && messages(pg)["assistant:收到：宿主第一句"] == 1
		})
	}
	if err == nil {
		err = hsend("/clear")
		time.Sleep(time.Second) // its SessionStart names the new transcript
	}
	var waiting page
	if err == nil {
		err = hsend("等待 宿主")
	}
	if err == nil {
		err = waitFor("the host session to wait", func() bool { return hostStatus() == "waiting" })
	}
	if err == nil {
		// The turn's first lines are in the transcript; the follower reads
		// every 500 ms. The turn is not over while it waits on the user.
		time.Sleep(2 * time.Second)
		waiting, err = read(hostRepo, "10-host-waiting.json")
	}
	if err == nil && (waiting.Manifest["status"] != "running" || messages(waiting)["user:等待 宿主"] != 0) {
		err = fmt.Errorf("while waiting on the user: status %v, messages %v", waiting.Manifest["status"], messages(waiting))
	}
	if err == nil {
		err = terms.Input(hid, []byte("x"))
	}
	if err == nil {
		err = waitFor("the turn after the wait in the ledger", func() bool {
			pg, err := read(hostRepo, "")
			return err == nil && messages(pg)["assistant:收到：等待 宿主"] == 1 && pg.Manifest["status"] == "idle"
		})
	}
	if err == nil {
		// The turn's end clears what it waited on, as a window's does.
		err = waitFor("the host session idle, waiting on nothing", func() bool {
			for _, i := range terms.RemoteTerminalInfos() {
				if i.SessionID == hid {
					return i.Status == "idle" && i.Why == "" && !i.NeedsTerminal
				}
			}
			return false
		})
	}
	if err == nil {
		err = hsend("退出")
	}
	if err == nil {
		err = waitFor("the host session's end", func() bool { return heard(hostRepo, "end") })
	}
	if err == nil {
		pg, err = read(hostRepo, "10-host.json")
	}
	if err == nil {
		m := messages(pg)
		last := pg.Events[len(pg.Events)-1]
		switch {
		case hostStart != "idle":
			err = fmt.Errorf("the host record started %q, not idle", hostStart)
		case revises(pg) != 0:
			err = fmt.Errorf("%d revise events", revises(pg))
		case m["user:宿主第一句"] != 1 || m["assistant:收到：宿主第一句"] != 1 || m["user:等待 宿主"] != 1 || m["assistant:收到：等待 宿主"] != 1 || m["user:退出"] != 1 || m["assistant:再见"] != 1:
			err = fmt.Errorf("messages %v", m)
		case pg.Manifest["status"] != "failed":
			err = fmt.Errorf("the host agent that exited with 3 ended %v", pg.Manifest["status"])
		case len(strings.Split(strs(pg.Manifest["agentSessions"]), ",")) != 2:
			err = fmt.Errorf("agentSessions %v", pg.Manifest["agentSessions"])
		case last["type"] != "message" || last["text"] != "再见":
			err = fmt.Errorf("the last event %v: a write after the conversation's last entry", last)
		}
	}
	r.step("10", "常驻宿主的终端会话（手机端走的路径）：记录开始是 idle；/clear 后只追加、没有 revise；等用户按键时台账仍是 running、这一轮还没导出，按键后这一轮导出、变 idle，会话上等待的说明也清掉；claude 退出码 3 结束为 failed；写入按状态顺序排队，最后一条事件是最后一句话", err, "10-host-waiting.json", "10-host.json")

	// ── 11. The resident host's plain shell, its folder unchanged ─────────
	if out, gerr := exec.Command("git", "-C", wsDir, "checkout", "--", "README.md").CombinedOutput(); gerr != nil {
		t.Fatalf("git checkout: %v\n%s", gerr, out)
	}
	sid, err := terms.Start(ctx, ws.ID, termsess.Shell)
	stop(err)
	shellMeta, _ := a.Tasks.Get(ws.ID, sid)
	hostShellRepo := shellMeta.Terminal.RepoSession
	err = waitFor("the shell's record", func() bool { return statusOf(hostShellRepo) != "" })
	if err == nil {
		time.Sleep(500 * time.Millisecond)
		err = terms.RemoteTerminalSend(ctx, ws.ID, sid, `printf '\033]7501;state=working:app=sh\033\\'`)
	}
	if err == nil {
		err = waitFor("the host shell running in the ledger", func() bool { return statusOf(hostShellRepo) == "running" })
	}
	if err == nil {
		err = terms.RemoteTerminalSend(ctx, ws.ID, sid, `printf '\033]7501;state=idle:app=sh\033\\'`)
	}
	if err == nil {
		err = waitFor("the host shell idle in the ledger", func() bool { return statusOf(hostShellRepo) == "idle" })
	}
	if err == nil {
		_, err = terms.RemoteTerminalStop(ctx, ws.ID, sid)
	}
	if err == nil {
		err = waitFor("the host shell's end", func() bool { return heard(hostShellRepo, "end") })
	}
	if err == nil {
		pg, err = read(hostShellRepo, "11-host-shell.json")
	}
	if err == nil && (pg.Manifest["status"] != "done" || pg.Manifest["kind"] != "shell" || len(pg.Events) != 0) {
		err = fmt.Errorf("the host shell: manifest %v, events %v", pg.Manifest, pg.Events)
	}
	r.step("11", "常驻宿主的普通 shell：命令报 working 时台账 running、报 idle 后回到 idle；被挂断（信号结束）：结束为 done，不算 failed；文件夹没有改动时不写空的 diff 制品，事件为空", err, "11-host-shell.json")

	// ── 12. The resident host's session resumed after its program ended ──
	err = terms.Resume(ctx, ws.ID, hid)
	var resumed page
	var resumedRepo string
	if err == nil {
		err = waitFor("the resumed session", func() bool {
			m, _ := a.Tasks.Get(ws.ID, hid)
			resumedRepo = m.Terminal.RepoSession
			return !m.Terminal.Exited && resumedRepo != hostRepo && statusOf(resumedRepo) != ""
		})
	}
	if err == nil {
		time.Sleep(time.Second) // its SessionStart: it takes input
		err = hsend("继续后一句")
	}
	if err == nil {
		err = waitFor("the resumed turn in the ledger", func() bool {
			pg, err := read(resumedRepo, "")
			return err == nil && messages(pg)["assistant:收到：继续后一句"] == 1
		})
	}
	if err == nil {
		// Its transcript rewritten shorter (read again from the start):
		// the ledger compares what it has, nothing taken twice or revised.
		err = hsend("压缩转录")
	}
	if err == nil {
		err = waitFor("the turn after the rewrite in the ledger", func() bool {
			pg, err := read(resumedRepo, "")
			return err == nil && messages(pg)["assistant:收到：压缩转录"] == 1
		})
	}
	var before page
	if err == nil {
		before, err = read(hostRepo, "")
	}
	if err == nil {
		resumed, err = read(resumedRepo, "12-host-resumed.json")
	}
	if err == nil {
		m := messages(resumed)
		switch {
		case before.Manifest["status"] != "failed":
			err = fmt.Errorf("the last run's record is %v now", before.Manifest["status"])
		case len(m) != 4 || m["user:继续后一句"] != 1 || m["user:压缩转录"] != 1 || m["assistant:收到：压缩转录"] != 1:
			err = fmt.Errorf("the resumed run's record has %v: the last run's entries again, or the rewritten transcript's", m)
		case strings.Contains(mustJSON(resumed.Events), `"type":"revise"`):
			err = fmt.Errorf("the rewritten transcript revised the record: %s", mustJSON(resumed.Events))
		case !strings.Contains(fakeLog("claude.input"), "COMPACTED"):
			err = fmt.Errorf("the fake did not rewrite its transcript")
		}
	}
	if err == nil {
		_, err = terms.RemoteTerminalStop(ctx, ws.ID, hid) // Esc: the session goes on
	}
	r.step("12", "常驻宿主的会话结束后「继续」（claude 接着原会话）：换新的仓库 sessionId，上一轮的记录保持结束（failed）；新记录只有继续后的这一轮，转录里上一轮的条目不再导出；之后转录被改写变短（从头重读）：每条仍只一次，没有 revise", err, "12-host-resumed.json")

	// ── 13. A window session Alcove crashed with, continued ──────────────
	// A second Shell on the same data loads the task as a crashed Alcove
	// would after a restart: the program was running, no follower of it
	// read the run's end.
	s.mu.Lock()
	xtk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return xtk.term.sessionStarted })
	stop(err)
	crashRepo := xtk.meta.Terminal.RepoSession
	tsend(xtk, "崩溃前一句")
	err = wait("the turn", func() bool {
		return hasEntry(xtk, events.Assistant, "收到：崩溃前一句") && status(xtk) == "空闲"
	})
	if err == nil {
		err = waitFor("the turn in the ledger", func() bool {
			pg, err := read(crashRepo, "")
			return err == nil && messages(pg)["assistant:收到：崩溃前一句"] == 1
		})
	}
	s.saves.pending.Wait()
	var s2 *Shell
	var tt2 *ui.Tester
	var v2 *wsView
	var c2 *taskView
	wait2 := func(what string, cond func() bool) error {
		for deadline := time.Now().Add(30 * time.Second); ; {
			s2.mu.Lock()
			ok := cond()
			s2.mu.Unlock()
			tt2.Frame()
			if ok {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	var recovered, crashEnd page
	if err == nil {
		s2 = New(a)
		s2.Load()
		tt2 = ui.NewTester(s2.View, 1280, 860)
		s2.reload()
		s2.mu.Lock()
		v2 = s2.view(ws.ID)
		for _, tk := range v2.tasks {
			if tk.meta.ID == xtk.meta.ID {
				c2 = tk
			}
		}
		if c2 == nil || c2.term == nil || !c2.meta.Terminal.Exited || c2.meta.Terminal.RepoSession != crashRepo {
			err = fmt.Errorf("the reloaded task: %+v", c2)
		}
		s2.mu.Unlock()
	}
	if err == nil {
		// Ended as the restart finds it, before anyone continues it.
		err = wait2("the crashed run's end in the ledger", func() bool { return heard(crashRepo, "end") })
	}
	if err == nil {
		s2.mu.Lock()
		s2.launchTerminal(v2, c2, true, false, "")
		s2.mu.Unlock()
	}
	newCrash := ""
	if err == nil {
		err = wait2("the continued run", func() bool { return c2.term.term != nil && c2.term.sessionStarted })
		newCrash = c2.meta.Terminal.RepoSession
	}
	if err == nil {
		crashEnd, err = read(crashRepo, "13-crash-old.json")
	}
	if err == nil {
		s2.mu.Lock()
		s2.terminalSend(v2, c2, "崩溃后一句")
		s2.mu.Unlock()
		err = wait2("the continued turn in the ledger", func() bool {
			pg, err := read(newCrash, "")
			return err == nil && messages(pg)["assistant:收到：崩溃后一句"] == 1
		})
	}
	if err == nil {
		// Its transcript rewritten shorter, as on the host (step 12).
		s2.mu.Lock()
		s2.terminalSend(v2, c2, "压缩转录")
		s2.mu.Unlock()
		err = wait2("the turn after the rewrite in the ledger", func() bool {
			pg, err := read(newCrash, "")
			return err == nil && messages(pg)["assistant:收到：压缩转录"] == 1
		})
	}
	if err == nil {
		recovered, err = read(newCrash, "13-crash-new.json")
	}
	if err == nil {
		switch {
		case newCrash == "" || newCrash == crashRepo:
			err = fmt.Errorf("the continued run's repository session %q (old %q)", newCrash, crashRepo)
		case crashEnd.Manifest["status"] != "done":
			err = fmt.Errorf("the crashed run ended %v", crashEnd.Manifest["status"])
		case messages(crashEnd)["user:崩溃后一句"] != 0 || messages(crashEnd)["user:崩溃前一句"] != 1:
			err = fmt.Errorf("the crashed run's record has %v", messages(crashEnd))
		case messages(recovered)["user:崩溃前一句"] != 0 || messages(recovered)["user:崩溃后一句"] != 1 || messages(recovered)["user:压缩转录"] != 1:
			err = fmt.Errorf("the continued run's record has %v", messages(recovered))
		case strings.Contains(mustJSON(recovered.Events), `"type":"revise"`):
			err = fmt.Errorf("the rewritten transcript revised the record: %s", mustJSON(recovered.Events))
		}
	}
	if s2 != nil && c2 != nil {
		s2.mu.Lock()
		if c2.term.term != nil {
			s2.hangUp(v2, c2)
		}
		s2.mu.Unlock()
		if newCrash != "" {
			if e := wait2("the continued run's end", func() bool { return heard(newCrash, "end") }); err == nil {
				err = e
			}
		}
		s2.saves.pending.Wait()
		s2.inboxSaves.Wait()
	}
	s.mu.Lock()
	s.hangUp(v, xtk)
	s.mu.Unlock()
	r.step("13", "窗口终端会话跑着时 Alcove 崩溃，重启后「继续」：没人读到结尾的上一轮先在自己的仓库 sessionId 下结束（status=done），再换新的 sessionId；上一轮的记录没有新一轮的条目，新记录也没有上一轮的；之后转录被改写变短（从头重读）：每条仍只一次，没有 revise", err, "13-crash-old.json", "13-crash-new.json")

	// ── 14. What the agent writes as it handles the hang-up (window) ─────
	// A second after SIGHUP the fake claude writes a 9 MiB transcript line
	// (longer than one read) and then a last reply: the final read waits for
	// the process to be gone and drains past the long line.
	t.Setenv("FAKE_TERM_HUP_LAST", "临走前一句")
	s.mu.Lock()
	htk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return htk.term.sessionStarted })
	t.Setenv("FAKE_TERM_HUP_LAST", "") // it started with it
	stop(err)
	hupRepo := htk.meta.Terminal.RepoSession
	tsend(htk, "挂断前一句")
	err = waitFor("the turn in the ledger", func() bool {
		pg, err := read(hupRepo, "")
		return err == nil && messages(pg)["assistant:收到：挂断前一句"] == 1
	})
	var hup page
	if err == nil {
		s.mu.Lock()
		s.hangUp(v, htk)
		s.mu.Unlock()
		err = wait("the end in the ledger", func() bool { return heard(hupRepo, "end") })
	}
	if err == nil {
		hup, err = read(hupRepo, "14-hup-last.json")
	}
	if err == nil {
		m := messages(hup)
		switch {
		case m["assistant:临走前一句"] != 1:
			tp := transcriptPath(htk, htk.term.dir)
			b, _ := os.ReadFile(tp)
			err = fmt.Errorf("the reply written after the hang-up is not in the record: %v (transcript %s: %d bytes, has it %v; fake wrote it %v)", m, tp, len(b), bytes.Contains(b, []byte("临走前一句")), strings.Contains(fakeLog("claude.input"), "HUP-LAST"))
		case hup.Manifest["status"] != "done":
			err = fmt.Errorf("ended %v", hup.Manifest["status"])
		}
	}
	r.step("14", "窗口终端会话被挂断时，claude 在处理 SIGHUP 时 1 秒后才往转录写一行 9 MiB（超过一次读取的上限）和最后一句回复：结束等进程真正退出后再读，读过超长的一行接着读完，最后一句进了台账，status=done", err, "14-hup-last.json")

	// ── 15. The same on the resident host ────────────────────────────────
	t.Setenv("FAKE_TERM_HUP_LAST", "宿主临走前一句")
	h2, err := terms.Start(ctx, ws.ID, termsess.Claude)
	stop(err)
	h2Meta, _ := a.Tasks.Get(ws.ID, h2)
	h2Repo := h2Meta.Terminal.RepoSession
	var hostHup page
	err = waitFor("claude to start on the host", func() bool {
		for _, i := range terms.RemoteTerminalInfos() {
			if i.SessionID == h2 {
				return i.Ready
			}
		}
		return false
	})
	t.Setenv("FAKE_TERM_HUP_LAST", "") // it started with it
	if err == nil {
		err = terms.RemoteTerminalSend(ctx, ws.ID, h2, "宿主挂断前一句")
	}
	if err == nil {
		err = waitFor("the host turn in the ledger", func() bool {
			pg, err := read(h2Repo, "")
			return err == nil && messages(pg)["assistant:收到：宿主挂断前一句"] == 1
		})
	}
	if err == nil {
		terms.HangUpWorkspace(ws.ID)
		err = waitFor("the host end in the ledger", func() bool { return heard(h2Repo, "end") })
	}
	if err == nil {
		hostHup, err = read(h2Repo, "15-host-hup-last.json")
	}
	if err == nil {
		m := messages(hostHup)
		switch {
		case m["assistant:宿主临走前一句"] != 1:
			err = fmt.Errorf("the reply written after the hang-up is not in the record: %v (fake wrote it %v)", m, strings.Contains(fakeLog("claude.input"), "HUP-LAST"))
		case hostHup.Manifest["status"] != "done":
			err = fmt.Errorf("ended %v", hostHup.Manifest["status"])
		}
	}
	if err == nil {
		// The workspace's hang-up kept its screen first, as the host's stop.
		if b, ok := a.LoadTerminalHistory(h2); !ok || !bytes.Contains(b, []byte("ready")) {
			err = fmt.Errorf("the screen kept at the hang-up: %q", b)
		}
	}
	r.step("15", "常驻宿主的终端会话被挂断时同样：claude 处理 SIGHUP 时 1 秒后才写的 9 MiB 一行和最后一句回复，结束等进程真正退出后再读，最后一句进了台账，status=done；挂断工作区前先保存了屏幕（之后打开原始画面有内容）", err, "15-host-hup-last.json")

	// ── 16. An exit code that comes after the terminal's end ─────────────
	// The fake claude lets go of its terminal and exits with code 3 1.5 s
	// later, after the terminal's end stopped waiting for it (1 s): both
	// paths take the code once the process is gone.
	s.mu.Lock()
	slowTk := s.newTerminal(v, termsess.Claude, false, "")
	s.mu.Unlock()
	err = wait("claude to start", func() bool { return slowTk.term.sessionStarted })
	stop(err)
	slowRepo := slowTk.meta.Terminal.RepoSession
	tsend(slowTk, "慢退出")
	var slow page
	err = waitFor("the window end in the ledger", func() bool { return heard(slowRepo, "end") })
	if err == nil {
		slow, err = read(slowRepo, "16-slow-exit.json")
	}
	if err == nil {
		s.mu.Lock()
		code := slowTk.meta.Terminal.ExitCode
		s.mu.Unlock()
		switch {
		case !strings.Contains(fakeLog("claude.input"), "SLOW-EXIT"):
			err = fmt.Errorf("the fake did not take the slow exit")
		case slow.Manifest["status"] != "failed" || code != 3:
			err = fmt.Errorf("window: ended %v with exit code %d, want failed and 3", slow.Manifest["status"], code)
		}
	}
	var hostSlow page
	if err == nil {
		var h3 string
		h3, err = terms.Start(ctx, ws.ID, termsess.Claude)
		stop(err)
		h3Meta, _ := a.Tasks.Get(ws.ID, h3)
		h3Repo := h3Meta.Terminal.RepoSession
		err = waitFor("claude to start on the host", func() bool {
			for _, i := range terms.RemoteTerminalInfos() {
				if i.SessionID == h3 {
					return i.Ready
				}
			}
			return false
		})
		if err == nil {
			err = terms.RemoteTerminalSend(ctx, ws.ID, h3, "慢退出")
		}
		if err == nil {
			err = waitFor("the host end in the ledger", func() bool { return heard(h3Repo, "end") })
		}
		if err == nil {
			hostSlow, err = read(h3Repo, "16-host-slow-exit.json")
		}
		if err == nil {
			m, _ := a.Tasks.Get(ws.ID, h3)
			if hostSlow.Manifest["status"] != "failed" || m.Terminal == nil || m.Terminal.ExitCode != 3 {
				err = fmt.Errorf("host: ended %v with exit code %v, want failed and 3", hostSlow.Manifest["status"], m.Terminal)
			}
		}
	}
	r.step("16", "claude 先放开终端（输出结束），1.5 秒后才以退出码 3 退出（超过终端结束时等它的 1 秒）：窗口和常驻宿主都在进程真正退出后取退出码，结束为 failed、任务上记退出码 3", err, "16-slow-exit.json", "16-host-slow-exit.json")

	// ── 17. The host restarted with a session running ────────────────────
	// A second host on the same data recovers as a restart does: the
	// session it finds running ends in the ledger then (done), not once
	// someone resumes it.
	var hostCrash page
	h4, err := terms.Start(ctx, ws.ID, termsess.Claude)
	stop(err)
	h4Meta, _ := a.Tasks.Get(ws.ID, h4)
	h4Repo := h4Meta.Terminal.RepoSession
	err = waitFor("claude to start on the host", func() bool {
		for _, i := range terms.RemoteTerminalInfos() {
			if i.SessionID == h4 {
				return i.Ready
			}
		}
		return false
	})
	if err == nil {
		err = terms.RemoteTerminalSend(ctx, ws.ID, h4, "宿主重启前一句")
	}
	if err == nil {
		err = waitFor("the host turn in the ledger", func() bool {
			pg, err := read(h4Repo, "")
			return err == nil && messages(pg)["assistant:收到：宿主重启前一句"] == 1
		})
	}
	if err == nil {
		app.NewHostTerminals(a).Recover()
		err = waitFor("the end the restart wrote", func() bool { return heard(h4Repo, "end") })
	}
	if err == nil {
		hostCrash, err = read(h4Repo, "17-host-restart.json")
	}
	if err == nil && hostCrash.Manifest["status"] != "done" {
		err = fmt.Errorf("ended %v", hostCrash.Manifest["status"])
	}
	terms.HangUpWorkspace(ws.ID)
	r.step("17", "常驻宿主带着运行中的会话重启（同一份数据上的新宿主 Recover）：重启时就把这条记录结束为 done，不等有人「继续」", err, "17-host-restart.json")

	// ── 18. A host resume whose last run's follower is stuck ─────────────
	// As step 9 on the window: the last run's follower holds its last read
	// for 14 s, longer than the 10 s a resume waits for it.
	var hostStuckOld, hostStuckLater page
	var hostEndAfter time.Duration
	h5, err := terms.Start(ctx, ws.ID, termsess.Claude)
	stop(err)
	h5Meta, _ := a.Tasks.Get(ws.ID, h5)
	h5Repo := h5Meta.Terminal.RepoSession
	err = waitFor("claude to start on the host", func() bool {
		for _, i := range terms.RemoteTerminalInfos() {
			if i.SessionID == h5 {
				return i.Ready
			}
		}
		return false
	})
	if err == nil {
		err = terms.RemoteTerminalSend(ctx, ws.ID, h5, "宿主卡住前一句")
	}
	if err == nil {
		err = waitFor("the host turn in the ledger", func() bool {
			pg, err := read(h5Repo, "")
			return err == nil && messages(pg)["assistant:收到：宿主卡住前一句"] == 1
		})
	}
	if err == nil {
		t.Setenv("ALCOVE_E2E_FOLLOW_END_DELAY", "14s")
		terms.HangUpWorkspace(ws.ID) // claude's stop is only Esc: hung up
	}
	if err == nil {
		err = waitFor("the host program's end", func() bool {
			m, _ := a.Tasks.Get(ws.ID, h5)
			return m.Terminal != nil && m.Terminal.Exited
		})
		time.Sleep(time.Second) // the follower is in its delay now
		t.Setenv("ALCOVE_E2E_FOLLOW_END_DELAY", "")
	}
	hostRestarted := time.Now()
	var h5New string
	if err == nil {
		err = terms.Resume(ctx, ws.ID, h5)
	}
	if err == nil {
		err = waitFor("the last host run's end in the ledger", func() bool { return heard(h5Repo, "end") })
		hostEndAfter = time.Since(hostRestarted)
	}
	if err == nil {
		m, _ := a.Tasks.Get(ws.ID, h5)
		h5New = m.Terminal.RepoSession
		hostStuckOld, err = read(h5Repo, "")
	}
	if err == nil {
		time.Sleep(time.Until(hostRestarted.Add(16 * time.Second)))
		hostStuckLater, err = read(h5Repo, "18-host-restart-stuck.json")
	}
	if err == nil {
		switch {
		case h5New == "" || h5New == h5Repo:
			err = fmt.Errorf("the resumed run's repository session %q (old %q)", h5New, h5Repo)
		case hostEndAfter > 13*time.Second:
			err = fmt.Errorf("the last run ended %v after the resume: its follower ended it, not the start", hostEndAfter)
		case hostStuckOld.Manifest["status"] != "done" || hostStuckLater.Manifest["status"] != "done":
			err = fmt.Errorf("the last run ended %v / %v", hostStuckOld.Manifest["status"], hostStuckLater.Manifest["status"])
		case len(hostStuckLater.Events) != len(hostStuckOld.Events):
			err = fmt.Errorf("the stuck follower wrote after the end: %d → %d events", len(hostStuckOld.Events), len(hostStuckLater.Events))
		case messages(hostStuckLater)["assistant:收到：宿主卡住前一句"] != 1:
			err = fmt.Errorf("messages %v", messages(hostStuckLater))
		}
	}
	terms.HangUpWorkspace(ws.ID)
	r.step("18", fmt.Sprintf("常驻宿主同样：结束后上一轮的转录读取卡住 14 秒，「继续」等满 10 秒后自己把上一轮结束写进台账（%v 后收到 end，status=done），换新的仓库 sessionId；卡住的读取结束后不再往上一轮写任何东西", hostEndAfter.Round(time.Second)), err, "18-host-restart-stuck.json")

	// ── 19. Approvals answered in the host's terminal ────────────────────
	// No window or phone to ask: claude asks in its terminal; refused, then
	// allowed. The transcript tells each by its call's id, as a window's
	// (toolDenialKind user-rejected → deny), with the window's reason.
	var hostAsk page
	h6, err := terms.Start(ctx, ws.ID, termsess.Claude)
	stop(err)
	h6Meta, _ := a.Tasks.Get(ws.ID, h6)
	h6Repo := h6Meta.Terminal.RepoSession
	err = waitFor("claude to start on the host", func() bool {
		for _, i := range terms.RemoteTerminalInfos() {
			if i.SessionID == h6 {
				return i.Ready
			}
		}
		return false
	})
	for _, key := range []string{"n", "y"} {
		if err != nil {
			break
		}
		n := strings.Count(fakeLog("claude.decisions"), "terminal=")
		asked := strings.Count(fakeLog("claude.decisions"), "hook=\n")
		err = terms.RemoteTerminalSend(ctx, ws.ID, h6, "宿主权限")
		if err == nil {
			err = waitFor("claude to ask in its terminal", func() bool { return strings.Count(fakeLog("claude.decisions"), "hook=\n") > asked })
		}
		if err == nil {
			err = terms.Input(h6, []byte(key))
		}
		if err == nil {
			err = waitFor("the answer in the terminal", func() bool { return strings.Count(fakeLog("claude.decisions"), "terminal=") > n })
		}
		if err == nil {
			want := map[string]int{"n": 1, "y": 2}[key]
			err = waitFor("the approval in the ledger", func() bool {
				pg, err := read(h6Repo, "")
				return err == nil && len(approvals(pg)) == want
			})
		}
	}
	if err == nil {
		// A request without the call's id is unknown at once: its row is in
		// decisions.jsonl before claude has the hook's answer.
		asked := strings.Count(fakeLog("claude.decisions"), "hook=\n")
		err = terms.RemoteTerminalSend(ctx, ws.ID, h6, "宿主权限无ID")
		if err == nil {
			err = waitFor("claude to ask in its terminal", func() bool { return strings.Count(fakeLog("claude.decisions"), "hook=\n") > asked })
		}
		if err == nil {
			b, _ := os.ReadFile(filepath.Join(a.TerminalDir(h6), "decisions.jsonl"))
			if !strings.Contains(string(b), `"outcome":"unknown"`) {
				err = fmt.Errorf("decisions.jsonl when claude had the hook's answer: %s", b)
			}
		}
		if err == nil {
			err = terms.Input(h6, []byte("n"))
		}
		if err == nil {
			err = waitFor("the unknown approval in the ledger", func() bool {
				pg, err := read(h6Repo, "")
				return err == nil && len(approvals(pg)) == 3
			})
		}
	}
	if err == nil {
		hostAsk, err = read(h6Repo, "19-host-approvals.json")
	}
	if err == nil {
		ap := approvals(hostAsk)
		switch {
		case len(ap) != 3:
			err = fmt.Errorf("approvals %v", ap)
		case ap[0]["outcome"] != "deny" || ap[1]["outcome"] != "allow" || ap[2]["outcome"] != "unknown" || ap[0]["answeredIn"] != "terminal" || ap[1]["answeredIn"] != "terminal":
			err = fmt.Errorf("outcomes %v / %v / %v", ap[0], ap[1], ap[2])
		case ap[0]["reason"] != "" || ap[1]["reason"] != "":
			err = fmt.Errorf("reasons %q / %q, want the window's (the tool gave none)", ap[0]["reason"], ap[1]["reason"])
		}
	}
	terms.HangUpWorkspace(ws.ID)
	r.step("19", "常驻宿主没有可问的窗口或手机，claude 在自己的终端里问权限：先答 n 再答 y；按调用 id 从转录判定（toolDenialKind=user-rejected 为 deny），台账记 deny、allow，answeredIn=terminal，reason 与窗口一致；不带调用 id 的请求当场记 unknown，claude 收到 hook 答复时 decisions.jsonl 里已有这一行", err, "19-host-approvals.json")
}

// onlyDiff checks a session that uploads only its manifest and the diff of
// its folder at the end.
func onlyDiff(pg struct {
	Manifest map[string]any   `json:"manifest"`
	Events   []map[string]any `json:"events"`
	LastSeq  int              `json:"lastSeq"`
	More     bool             `json:"more"`
}, kind, file string) error {
	text := mustJSON(pg)
	switch {
	case pg.Manifest["kind"] != kind || pg.Manifest["status"] != "done":
		return fmt.Errorf("manifest %v", pg.Manifest)
	case len(pg.Events) != 1 || pg.Events[0]["type"] != "artifact" || pg.Events[0]["kind"] != "diff":
		return fmt.Errorf("events %v", pg.Events)
	case !strings.Contains(text, `"path":"`+file+`"`):
		return fmt.Errorf("the diff lacks %s: %s", file, text)
	case kind == "shell" && strings.Contains(text, "echo SCROLLBACK-MARK"):
		return fmt.Errorf("the scrollback is in the ledger")
	}
	return nil
}

func lastN(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func seqOf(evs []map[string]any, i int) any {
	if i < len(evs) {
		return evs[i]["seq"]
	}
	return nil
}

// ledgerPack writes the fake plugin's package: it owns organization
// workspaces (workspace_session) and exports their sessions.
func ledgerPack(t *testing.T, work string, sidecar []byte) string {
	pj := map[string]any{
		"name": ledgerPlugin, "version": "1.0.0", "description": "Alcove e2e test plugin",
		"alcove": map[string]any{
			"protocol": 1, "host": ">=0.1.0",
			"capabilities": []any{"runtime_launch_hook", "provider_endpoint", "workspace_session", "session_export"},
			"profiles":     []any{"worker"}, "sidecar": map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"},
		},
	}
	pjBytes, _ := json.MarshalIndent(pj, "", "  ")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, mode int64, data []byte) {
		tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: mode, Size: int64(len(data)), ModTime: time.Unix(499162500, 0), Typeflag: tar.TypeReg})
		tw.Write(data)
	}
	add("package.json", 0o644, pjBytes)
	add("bin/alcove-e2e.exe", 0o755, sidecar)
	tw.Close()
	gz.Close()
	out := filepath.Join(work, "alcove-e2e-1.0.0.tgz")
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

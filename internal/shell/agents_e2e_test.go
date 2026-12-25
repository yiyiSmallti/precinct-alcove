//go:build e2e && !windows

package shell

// The agent page and 切换 Agent 继续 end to end. Fake agents and a fake npm
// sit on PATH behind a fake login shell: the agents log the command line
// and what is typed into them, npm keeps a list of what it "installed" and
// drops or removes a fake command for it.
//
// Failure modes: the page lists an agent the login shell does not find, or
// misses one it does; an agent whose package npm lists is not offered
// update and uninstall, or one it does not list is; 安装 does not run the
// package manager, or the page does not see the new command afterwards;
// 卸载 runs without its confirming second click, or the command stays
// listed; the composer's and the switch menu's agents are not the
// installed ones; switching does not start the chosen agent, starts it
// elsewhere than the task's folder, or without the brief; the brief lacks
// the task, the user's request, the agent's reply or the folder's git
// state; the old task still takes input, or does not point at the new one
// (nor the new at the old); a terminal agent is not hung up before the
// next one starts; a terminal agent's screen is not carried over.
//
// ALCOVE_AGENTS_REPORT names the folder of the report (report.md,
// screenshots, what reached the fake programs); a temporary one otherwise.

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

const fakeAgent = `#!/bin/sh
n=$(basename "$0")
d="$FAKE_TERM_DIR"
printf '%s\n' "$PWD" >> "$d/$n.cwd"
# Older than its ACP support (catalog_extra.go): it runs as a terminal program.
[ "$1" = --version ] && { echo 0.10.0; exit 0; }
# A stubborn one ignores the hang-up and goes on a while.
stubborn=; [ -f "$d/$n.stubborn" ] && { stubborn=1; trap '' HUP; echo $$ > "$d/$n.pid"; }
for a in "$@"; do printf '%s\n' "$a" >> "$d/$n.argv"; done
printf -- '---\n' >> "$d/$n.argv"
# As a TUI reads: line by line, the tty keeps only the first KB of a paste.
stty -icanon
echo "$n ready (fake agent): edited README.md, tests still to run"
printf '%s> ' "$n"
while IFS= read -r line; do printf '%s\n' "$line" >> "$d/$n.input"; printf '%s> ' "$n"; done
[ -n "$stubborn" ] && sleep 20
`

const fakeNPM = `#!/bin/sh
d="$FAKE_TERM_DIR"
state="$d/npm.pkgs"
touch "$state"
echo "npm $*" >> "$d/npm.log"
case "$1" in
ls)
	printf '{"dependencies":{'
	first=1
	while IFS= read -r p; do
		[ "$first" = 1 ] || printf ','
		first=0
		printf '"%s":{"version":"1.0.0"}' "$p"
	done < "$state"
	printf '}}\n' ;;
install)
	pkg="${3%@latest}"
	echo "$pkg" >> "$state"
	[ "$pkg" = "@google/gemini-cli" ] && cp "$FAKE_AGENT_BIN/qwen" "$FAKE_AGENT_BIN/gemini"
	echo "added 1 package in 1s" ;;
uninstall)
	grep -vx "$3" "$state" > "$state.tmp"; mv "$state.tmp" "$state"
	[ "$3" = "@google/gemini-cli" ] && rm -f "$FAKE_AGENT_BIN/gemini"
	echo "removed 1 package in 1s" ;;
esac
`

func TestAgentsEndToEnd(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: claude's hooks need it")
	}
	work := t.TempDir()
	report := os.Getenv("ALCOVE_AGENTS_REPORT")
	if report == "" {
		report = filepath.Join(work, "report")
	}
	must(os.RemoveAll(report))
	must(os.MkdirAll(report, 0o755))
	r := &termReport{t: t, dir: report, title: "Agent 管理与切换 Agent 继续 e2e",
		intro: "假 `claude`（e2e/faketerm）、假 `qwen`（记下命令行和输入的脚本）与假 `npm` 经假登录 shell 拉起，界面在无头窗口里点。"}
	defer r.write()

	bin := filepath.Join(work, "bin")
	must(os.MkdirAll(bin, 0o755))
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude"), "./e2e/faketerm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faketerm: %v\n%s", err, out)
	}
	must(os.WriteFile(filepath.Join(bin, "qwen"), []byte(fakeAgent), 0o755))
	must(os.WriteFile(filepath.Join(bin, "npm"), []byte(fakeNPM), 0o755))
	loginsh := filepath.Join(bin, "loginsh")
	must(os.WriteFile(loginsh, []byte("#!/bin/sh\n[ \"$1\" = -l ] && shift\nif [ \"$1\" = -c ]; then exec /bin/sh -c \"$2\"; fi\nexec /bin/sh\n"), 0o755))
	fake := filepath.Join(work, "fake")
	must(os.MkdirAll(fake, 0o755))
	defer func() {
		for _, f := range []string{"qwen.argv", "qwen.input", "qwen.cwd", "claude.args", "claude.input", "npm.log", "npm.pkgs"} {
			if b, err := os.ReadFile(filepath.Join(fake, f)); err == nil {
				os.MkdirAll(filepath.Join(report, "fake"), 0o755)
				os.WriteFile(filepath.Join(report, "fake", f), b, 0o644)
			}
		}
	}()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", loginsh)
	t.Setenv("FAKE_TERM_DIR", fake)
	t.Setenv("FAKE_AGENT_BIN", bin)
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
	// What the first agent left: an edit not yet committed.
	must(os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello\n\n## 安装\n"), 0o644))

	a, err := app.New(app.Config{DataDir: filepath.Join(work, "data"), AlcoveVersion: "0.1.0", IndexBin: filepath.Join(work, "index.js"), Node: node, Secrets: &memSecrets{m: map[string][]byte{}}})
	must(err)
	must(os.WriteFile(filepath.Join(work, "index.js"), nil, 0o600))
	s := New(a)
	s.Load()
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
			time.Sleep(20 * time.Millisecond)
		}
	}
	fakeLog := func(file string) string {
		b, _ := os.ReadFile(filepath.Join(fake, file))
		return string(b)
	}
	find := func(id string) (st struct{ installed, managed bool }) {
		if s.agents.report == nil {
			return
		}
		a, _ := s.agents.report.Find(id)
		st.installed, st.managed = a.Installed(), a.Managed
		return
	}
	click := func(labels ...string) error {
		for _, l := range labels {
			tt.Frame()
			if err := tt.Click(l); err != nil {
				return fmt.Errorf("click %q: %w", l, err)
			}
			tt.Frame()
		}
		return nil
	}

	// 1. The page finds what the login shell finds.
	s.mu.Lock()
	s.page, s.prefs.tab = PageSettings, tabAgents
	s.mu.Unlock()
	err = wait("the first detection", func() bool { return s.agents.report != nil })
	if err == nil {
		s.mu.Lock()
		c, q, g := find(termsess.Claude), find("qwen"), find("gemini")
		s.mu.Unlock()
		switch {
		case !c.installed || !q.installed:
			err = errors.New("claude or qwen not found")
		case g.installed:
			err = errors.New("gemini found, though not on PATH")
		case c.managed || q.managed:
			err = errors.New("an agent npm does not list is taken as npm's")
		}
	}
	top := shot("agents-detected")
	// The rest of the list, its logos, and the page in the dark.
	tt.Scroll(700, 500, 0, 4000)
	bottom := shot("agents-bottom")
	tt.SetDark(true)
	dark := shot("agents-bottom-dark")
	tt.SetDark(false)
	tt.Scroll(700, 500, 0, -4000)
	r.step("检测", "设置 › Agent 列出登录 shell 找到的 claude、qwen，没有 gemini；npm 没列的不算可一键管理；每个 Agent 带图标", err, top, bottom, dark)

	// 2. 安装 runs npm; the page sees the new command. Installable agents
	// sit in a group that starts collapsed.
	err = click("可以安装", "安装 Gemini CLI")
	if err == nil {
		err = wait("gemini installed", func() bool {
			g := find("gemini")
			return g.installed && g.managed && !s.agents.detecting
		})
	}
	if err == nil && !strings.Contains(fakeLog("npm.log"), "npm install -g @google/gemini-cli@latest") {
		err = errors.New("npm install not run: " + fakeLog("npm.log"))
	}
	r.step("安装", "点「安装」经登录 shell 跑 npm install -g，完成后重新检测到 gemini 且可更新、卸载", err, shot("agents-installed"))

	// 3. 卸载 waits for its second click.
	err = click("卸载 Gemini CLI")
	if err == nil && strings.Contains(fakeLog("npm.log"), "uninstall") {
		err = errors.New("uninstalled on the first click")
	}
	if err == nil {
		shot("agents-confirm-uninstall")
		err = click("确认卸载 Gemini CLI")
	}
	if err == nil {
		err = wait("gemini removed", func() bool { return !find("gemini").installed && !s.agents.detecting })
	}
	r.step("卸载", "「卸载」要再点「确认卸载」才跑 npm uninstall -g，之后 gemini 不再列出", err, shot("agents-uninstalled"))

	// 4. The menus offer the installed agents.
	s.mu.Lock()
	var kinds []string
	for _, d := range s.agentDestinations() {
		kinds = append(kinds, d.kind)
	}
	s.mu.Unlock()
	err = nil
	if !strings.Contains(strings.Join(kinds, " "), draftTerminal+"qwen") || strings.Contains(strings.Join(kinds, " "), "gemini") {
		err = fmt.Errorf("destinations %v", kinds)
	}
	r.step("调度", "新终端与切换菜单列出已装的 Agent（含 qwen，不含已卸载的 gemini）", err)

	// 5. A task midway goes on with qwen, from the runtime chip.
	s.mu.Lock()
	s.page = pageWS + ws.ID
	old := s.addTask(v, tasks.Task{ID: "chat-handoff", Title: "给 README 加一节安装说明", Runtime: "index"})
	old.session.Entries = []*events.Entry{
		{Key: "e1", Kind: events.User, Text: "给 README 加一节安装说明，写清楚 npm 和 brew 两种装法"},
		{Key: "e2", Kind: events.Tool, ToolName: "edit", Args: `{"path":"README.md"}`, Done: true},
		{Key: "e3", Kind: events.Assistant, Text: "我已经加了「安装」标题，接下来写 npm 的装法。"},
	}
	v.current = old.meta.ID
	s.mu.Unlock()
	shot("task-before-switch")
	err = click("运行时", "切换 Agent 继续", "Qwen Code（我的账号）")
	var qwenTask *taskView
	if err == nil {
		err = wait("qwen takes over", func() bool {
			for _, tk := range v.tasks {
				if tk.isTerminal() && tk.meta.HandedFrom == old.meta.ID {
					qwenTask = tk
				}
			}
			return qwenTask != nil && old.meta.HandedTo == qwenTask.meta.ID && strings.Contains(fakeLog("qwen.input"), "然后继续。")
		})
	}
	// Pasted once its screen settles, whole: the catalog gives qwen no Prompt.
	brief := fakeLog("qwen.input")
	if err == nil {
		for _, want := range []string{"你接手一个进行到一半的任务", "给 README 加一节安装说明", "npm 和 brew 两种装法", "我已经加了「安装」标题", "工具 `edit`", "M README.md", "内置执行者", "请先用一两句话说明你对当前进度的理解，然后继续。"} {
			if !strings.Contains(brief, want) {
				err = fmt.Errorf("qwen's input lacks %q", want)
				break
			}
		}
	}
	// The last line: the detection's --version calls come first.
	cwds := strings.Split(strings.TrimSpace(fakeLog("qwen.cwd")), "\n")
	if cwd := cwds[len(cwds)-1]; err == nil && cwd != wsDir {
		if real, _ := filepath.EvalSymlinks(wsDir); cwd != real {
			err = fmt.Errorf("qwen ran in %q", cwd)
		}
	}
	r.step("切换", "点任务的运行时 › 切换 Agent 继续 › Qwen Code：qwen 在同一目录里启动，画好界面后收到完整的交接说明（任务、用户原话、助手回复、工具调用、git 现状）", err, shot("switched-to-qwen"), "fake/qwen.input")

	// 6. The old task takes no more input and points at the new one.
	s.mu.Lock()
	v.current = old.meta.ID
	s.mu.Unlock()
	file := shot("old-task-handed")
	s.mu.Lock()
	s.send(v, old, "再改一下")
	refused := strings.Contains(old.err, "切换")
	s.mu.Unlock()
	err = nil
	if !refused || !tt.HasText("已经切换给 Qwen Code") {
		err = fmt.Errorf("old task: refused=%v err=%q", refused, old.err)
	}
	r.step("交接", "原任务显示「已经切换给 Qwen Code」并拒收新消息", err, file)

	// 6b. What keeps two agents off the folder at once: the phone's
	// message to the old task is refused by the host too, a task still
	// starting cannot be handed over, and a turn that cannot be cancelled
	// leaves the handover undone.
	err = wait("old task saved as handed", func() bool {
		saved, ok := a.Tasks.Get(ws.ID, old.meta.ID)
		return ok && saved.HandedTo == qwenTask.meta.ID
	})
	phone := mesh.TrustedPeer{DeviceID: "phone", DeviceName: "iPhone", Role: mesh.RoleFull}
	if err == nil {
		b, _ := json.Marshal(mesh.TaskSendRequest{WorkspaceID: ws.ID, SessionID: old.meta.ID, Text: "手机上再改一下"})
		if _, rerr := a.HandleRemoteRequest(context.Background(), phone, mesh.MethodTaskSend, b); !errors.Is(rerr, app.ErrHanded) {
			err = fmt.Errorf("phone's message to the handed task: %v", rerr)
		}
	}
	if err == nil {
		snap, serr := a.BuildSnapshot(mesh.RoleFull)
		raw, _ := json.Marshal(snap)
		if serr != nil || !strings.Contains(string(raw), `"handedTo":"`+qwenTask.meta.ID+`"`) {
			err = fmt.Errorf("the phone's snapshot does not say the task was handed over (%v)", serr)
		}
	}
	s.mu.Lock()
	starting := s.addTask(v, tasks.Task{ID: "chat-starting", Title: "还在启动", Runtime: "index"})
	starting.starting = true
	why := s.switchBlocked(starting)
	stuck := s.addTask(v, tasks.Task{ID: "chat-stuck", Title: "停不下来的一轮", Runtime: "index"})
	stuck.session.Status = "running"
	s.switchAgent(v, stuck, draftTerminal+"qwen")
	s.mu.Unlock()
	if err == nil && why == "" {
		err = errors.New("a starting task could be handed over")
	}
	if err == nil {
		err = wait("the stuck handover undone", func() bool {
			return strings.Contains(stuck.err, "没有切换") && stuck.meta.HandedTo == "" && !stuck.stopping
		})
	}
	if err == nil {
		for _, tk := range v.tasks {
			if tk.meta.HandedFrom == stuck.meta.ID {
				err = errors.New("a new task started though the old turn was not stopped")
			}
		}
	}
	// A terminal opened from a task (在终端里打开) hands that task over
	// with it: hanging the terminal up must not give the task back.
	s.mu.Lock()
	linked := s.addTask(v, tasks.Task{ID: "chat-linked", Title: "在终端里打开过", Runtime: "claude-code-native"})
	opened := s.addTask(v, tasks.Task{ID: "term-linked", Title: "在终端里打开过", Runtime: tasks.RuntimeTerminal,
		Terminal: &tasks.Terminal{Program: termsess.Claude, Task: linked.meta.ID, Exited: true}})
	s.switchAgent(v, opened, draftTerminal+"qwen")
	s.mu.Unlock()
	var linkedTo *taskView
	if err == nil {
		err = wait("the linked task handed over with its terminal", func() bool {
			for _, tk := range v.tasks {
				if tk.meta.HandedFrom == opened.meta.ID {
					linkedTo = tk
				}
			}
			return linkedTo != nil && opened.meta.HandedTo == linkedTo.meta.ID && linked.meta.HandedTo == linkedTo.meta.ID
		})
	}
	s.mu.Lock()
	if err == nil && s.handoverBlocked(v, linked) != "-" {
		err = errors.New("the linked task still offers 在终端里打开")
	}
	s.send(v, linked, "再改一下")
	if err == nil && !strings.Contains(linked.err, "切换") {
		err = fmt.Errorf("the linked task took a message: %q", linked.err)
	}
	if linkedTo != nil && linkedTo.term != nil && linkedTo.term.term != nil {
		s.hangUp(v, linkedTo)
	}
	s.mu.Unlock()
	// A terminal that went on as a task (转成任务) is not handed over while
	// that task works: the task would go on beside the new agent.
	s.mu.Lock()
	busy := s.addTask(v, tasks.Task{ID: "chat-busy", Title: "转成任务后在跑", Runtime: "claude-code-native"})
	busy.session.Status = "running"
	exitedTerm := s.addTask(v, tasks.Task{ID: "term-busy", Title: "转成任务后在跑", Runtime: tasks.RuntimeTerminal,
		Terminal: &tasks.Terminal{Program: termsess.Claude, Task: busy.meta.ID, Exited: true}})
	busyWhy := s.switchBlocked(exitedTerm)
	s.mu.Unlock()
	if err == nil && !strings.Contains(busyWhy, "转成的任务正在执行") {
		err = fmt.Errorf("a terminal whose task runs could be handed over (%q)", busyWhy)
	}

	// Alcove quit halfway through a handover: read back, the task is its
	// own again, in the store too (the phone and the host read it there).
	interrupted := tasks.Task{ID: "chat-interrupted", Title: "交接到一半退出", Runtime: "index", HandedTo: "-"}
	must(a.Tasks.Put(ws.ID, interrupted))
	s.mu.Lock()
	s.index[ws.ID] = append(s.index[ws.ID], interrupted)
	back := s.addTask(v, interrupted)
	s.mu.Unlock()
	if err == nil && back.meta.HandedTo != "" {
		err = errors.New("the interrupted handover was not undone")
	}
	if err == nil {
		err = wait("the undone handover saved", func() bool {
			saved, ok := a.Tasks.Get(ws.ID, interrupted.ID)
			return ok && saved.HandedTo == ""
		})
	}
	r.step("拦下", "手机发给已交接任务的消息被宿主拒收、快照带 handedTo；正在启动的任务不能切换；取消不了正在跑的一轮时不交接、原任务恢复；从任务「在终端里打开」的终端切换时，那个任务一起交出、不再收消息；交接到一半退出的任务重开后在存档里也复原；转成任务的终端在那个任务执行时不能切换", err)

	// 7. And on again, from qwen's terminal to Claude Code: qwen is hung
	// up, its screen goes in the brief.
	if qwenTask == nil {
		t.Fatal("no qwen session")
	}
	err = wait("qwen draws", func() bool { return qwenTask.term != nil && qwenTask.term.term != nil && qwenTask.term.sessionStarted })
	s.mu.Lock()
	v.current = qwenTask.meta.ID
	s.mu.Unlock()
	if err == nil {
		err = click("更多", "切换 Agent 继续", "Claude Code（我的账号）")
	}
	var claudeTask *taskView
	if err == nil {
		err = wait("claude takes over", func() bool {
			for _, tk := range v.tasks {
				if tk.isTerminal() && tk.meta.HandedFrom == qwenTask.meta.ID {
					claudeTask = tk
				}
			}
			return claudeTask != nil && qwenTask.term.term == nil && strings.Contains(fakeLog("claude.input"), "你接手一个进行到一半的任务")
		})
	}
	if err == nil {
		in := fakeLog("claude.input")
		for _, want := range []string{"Qwen Code", "qwen ready (fake agent)", "M README.md"} {
			if !strings.Contains(in, want) {
				err = fmt.Errorf("claude's first message lacks %q", want)
				break
			}
		}
	}
	r.step("再切换", "终端里的 Qwen Code › 更多 › 切换 Agent 继续 › Claude Code：qwen 先挂断，claude 收到带 qwen 屏幕内容的交接说明", err, shot("switched-to-claude"), "fake/claude.input")

	// 8. A program that ignores the hang-up keeps the folder until it is
	// killed: the new agent starts only once it is gone.
	must(os.WriteFile(filepath.Join(fake, "qwen.stubborn"), nil, 0o644))
	s.mu.Lock()
	stubborn := s.newTerminal(v, "qwen", false, "")
	s.mu.Unlock()
	err = nil
	if stubborn == nil {
		err = errors.New("no stubborn qwen session")
	} else {
		err = wait("stubborn qwen draws", func() bool {
			return stubborn.term != nil && stubborn.term.term != nil && stubborn.term.sessionStarted && fakeLog("qwen.pid") != ""
		})
	}
	var after *taskView
	var took time.Duration
	if err == nil {
		at := time.Now()
		s.mu.Lock()
		s.switchAgent(v, stubborn, draftTerminal+termsess.Claude)
		s.mu.Unlock()
		err = wait("claude takes over from the stubborn qwen", func() bool {
			for _, tk := range v.tasks {
				if tk.meta.HandedFrom == stubborn.meta.ID {
					after = tk
				}
			}
			return after != nil
		})
		took = time.Since(at)
	}
	if err == nil {
		pid := strings.TrimSpace(fakeLog("qwen.pid"))
		if exec.Command("kill", "-0", pid).Run() == nil {
			err = fmt.Errorf("claude started while the stubborn qwen (%s) still ran", pid)
		} else if took < 2*time.Second {
			err = fmt.Errorf("claude started after %v, before the hang-up's kill", took)
		}
	}
	os.Remove(filepath.Join(fake, "qwen.stubborn"))
	r.step("不退出", "终端里的程序挂断后不退出（忽略 SIGHUP）：约 2 秒后被强制结束，新 Agent 等它真的退出后才启动", err)
	s.mu.Lock()
	if after != nil && after.term != nil && after.term.term != nil {
		s.hangUp(v, after)
	}
	s.mu.Unlock()
	s.mu.Lock()
	if claudeTask != nil && claudeTask.term != nil && claudeTask.term.term != nil {
		s.hangUp(v, claudeTask)
	}
	s.mu.Unlock()
}

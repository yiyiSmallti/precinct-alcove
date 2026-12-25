package shell

// Shared test helpers: ev feeds runtime events for a task, clickLine clicks a
// line by its first words, demo fills the shell with an example workspace.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/catalog"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

type ev struct {
	sid string
	seq int
	rt  string // the runtime the events come from, rt1 when ""
}

// runtime is the runtime e's events come from.
func (e *ev) runtime() string {
	if e.rt != "" {
		return e.rt
	}
	return "rt1"
}

// demoModel is the model the demo's runtime names in its replies: the one the
// organization gateway resolves auto to, in the screenshots.
const demoModel = "gpt-6.1-sol"

func (e *ev) emit(s *Shell, typ string, data any) {
	e.seq++
	d, _ := json.Marshal(data)
	p := fmt.Sprintf(`{"sessionId":%q,"event":{"type":%q,"seq":%d,"data":%s}}`, e.sid, typ, e.seq, d)
	s.OnEvent(e.runtime(), alrt.Event{Method: "session.event", Params: json.RawMessage(p)})
}

func (e *ev) status(s *Shell, st string) {
	s.OnEvent(e.runtime(), alrt.Event{Method: "session.status", Params: json.RawMessage(fmt.Sprintf(`{"sessionId":%q,"status":%q}`, e.sid, st))})
}

func (e *ev) user(s *Shell, text string) {
	e.emit(s, "user/message", map[string]any{"role": "user", "source": map[string]string{"kind": "user"}, "content": []map[string]string{{"type": "text", "text": text}}})
}

func (e *ev) say(s *Shell, turn, step int, text string) {
	// A real runtime names the model that answered; the screens read it to
	// say what actually runs, so the fixture names one too.
	e.emit(s, "assistant/message", map[string]any{"turn": turn, "step": step, "model": demoModel, "message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": text}}}})
}

func (e *ev) tool(s *Shell, id, name, args, result string, done bool) {
	e.emit(s, "tool/call", map[string]string{"callId": id, "name": name, "arguments": args})
	if done {
		e.emit(s, "tool/result", map[string]any{"message": map[string]any{"toolCallId": id, "content": []map[string]string{{"type": "text", "text": result}}}})
	}
}

// clickLine clicks the line whose text starts with prefix: a turn's folded
// line and a queue's rows carry counts and times after their first words.
func clickLine(t *testing.T, tt *ui.Tester, prefix string) {
	t.Helper()
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, prefix) {
			if err := tt.Click(s); err != nil {
				t.Fatalf("click %q: %v", s, err)
			}
			return
		}
	}
	t.Fatalf("no line starts with %q; texts: %v", prefix, tt.Texts())
}

// demo fills the shell with a workspace of example tasks.
func demo(t *testing.T, s *Shell) *wsView {
	dir := filepath.Join(t.TempDir(), "quarterly")
	for _, f := range []string{"data/2026-07.csv", "data/2026-08.csv", "data/2026-09.csv", "data/notes.md", "report/Q3.md", "summarize.py", "README.md"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	page := `{"id":"org","type":"settings_page","title":"组织","sections":[
		{"title":"组织","description":"已加入组织 Precinct（liuliu），本设备已批准，已连接。","fields":[]},
		{"title":"组织工作区","description":"内容同步到组织云端，可以派到云端运行。","fields":[
			{"id":"sync","type":"button","label":"同步「季度报表」"},
			{"id":"task","type":"text","label":"派到云端：要完成的任务","placeholder":"例如：把 data/ 下的报表汇总成季度报告"},
			{"id":"run","type":"button","label":"派到云端","style":"primary"}]}]}`
	s.Register("@precinct/cloister", sidecar.Contribution{ID: "org", Type: "settings_page", Raw: json.RawMessage(page)})
	// Two services on the personal side, and one model chosen among them:
	// every screen that names a model reads these, so no two screenshots
	// can name different ones.
	s.creds = []credentials.Credential{
		{ID: "c1", Label: "DeepSeek 个人", Provider: "deepseek-official", Model: "deepseek-v4-pro", Models: []string{"deepseek-v4-flash", "deepseek-v4-pro"}},
		{ID: "c2", Label: "OpenAI 工作", Provider: "openai", Model: "gpt-6.1-sol", Models: []string{"gpt-6.1-sol", "gpt-5.5", "gpt-5.4-mini"}, Context: map[string]int{"gpt-6.1-sol": 1050000}},
	}
	s.settings.DefaultCredential = "c2"
	// Model facts the runtime would give it: the ids above in a provider
	// file's shape, so the window shows their friendly names.
	s.App.Catalog = &catalog.Catalog{Dir: "testdata/providers"}
	s.mu.Lock()
	w := workspace.Workspace{ID: "w1", Name: "季度报表", Dir: dir, Profile: "ws-w1", Owner: "@precinct/cloister"}
	s.workspaces = []workspace.Workspace{w, {ID: "w2", Name: "precinct-alcove", Dir: t.TempDir(), Profile: "ws-w2", Owner: "personal"},
		{ID: "w0", Name: app.Scratch, Dir: "/Users/liuliu/Alcove", Profile: "ws-w0", Owner: "personal"}}
	s.scratchID = "w0"
	sv := s.view("w0")
	for _, m := range []tasks.Task{
		{ID: "chat-r1", Title: "翻译这段合同条款", UpdatedAt: time.Now().UTC().Add(-3 * time.Hour)},
		{ID: "chat-r2", Title: "把截图里的表格转成 Excel", UpdatedAt: time.Now().UTC().Add(-26 * time.Hour)},
	} {
		s.addTask(sv, m)
	}
	v := s.view("w1")
	v.runtimeID = "rt1"
	s.byRuntime["rt1"] = "w1"
	s.focus("w1")
	now := time.Now().UTC()
	for i, m := range []tasks.Task{
		{ID: "chat-old1", Title: "整理 9 月的发票", Runtime: "index", UpdatedAt: now.Add(-50 * time.Hour)},
		{ID: "chat-old2", Title: "修复 build.sh 在 macOS 上的路径问题", UpdatedAt: now.Add(-30 * time.Hour)},
		{ID: "task-a2", Title: "总结 README", Source: "@precinct/cloister", UpdatedAt: now.Add(-2 * time.Hour)},
		{ID: "chat-today", Title: "把会议纪要整理成待办清单", UpdatedAt: now.Add(-40 * time.Minute)},
	} {
		_ = i
		s.addTask(v, m)
	}
	s.mu.Unlock()

	r := &ev{sid: "chat-report"}
	r.status(s, "running")
	r.user(s, "把 data/ 下的报表汇总成季度报告，输出到 report/Q3.md，再转一份 docx 放桌面")
	r.say(s, 1, 1, "好的。我先看一下 data/ 里有哪些报表，再按月份汇总。")
	r.tool(s, "c1", "bash", `{"command":"ls data/","description":"列出报表"}`, "2026-07.csv\n2026-08.csv\n2026-09.csv\nnotes.md", true)
	r.tool(s, "c2", "read", `{"file_path":"data/2026-07.csv"}`, "月份,收入,支出\n7,128400,96200", true)
	r.tool(s, "c3", "write", `{"file_path":"report/Q3.md","content":"# 第三季度报告\n..."}`, "Created file", true)
	r.say(s, 1, 2, "汇总好了：第三季度收入 **41.2 万**，比上季度多 8%。报告写在 `report/Q3.md`。\n\n接下来把它转成 docx。")
	r.tool(s, "c5", "edit", `{"file_path":"summarize.py","old_string":"a","new_string":"b"}`, "ok", true)
	r.tool(s, "c4", "bash", `{"command":"pandoc report/Q3.md -o ~/Desktop/Q3.docx"}`, "", false)
	// Two subagents: one finished with its answer, one still at work.
	agent := func(child, method, extra string) {
		s.OnEvent("rt1", alrt.Event{Method: method, Params: json.RawMessage(`{"parentSessionId":"chat-report","childSessionId":"` + child + `"` + extra + `}`)})
	}
	agent("sub-2", "subagent.started", "")
	r.tool(s, "c7", "subagent", `{"description":"核对 7 月的退款","prompt":"找出 data/2026-07.csv 里的退款"}`, "started subagent sub-2", true)
	(&ev{sid: "sub-2"}).tool(s, "t1", "grep", `{"pattern":"退款","path":"data/2026-07.csv"}`, "3 matches", true)
	agent("sub-2", "subagent.finished", `,"status":"ok","lastAssistantMessage":[{"type":"text","text":"7 月有 3 笔退款，共 4,820 元，已从收入里扣除。"}]`)
	agent("sub-1", "subagent.started", "")
	r.tool(s, "c6", "subagent", `{"description":"核对三个月的支出","prompt":"逐月核对 data/ 下的支出"}`, "started subagent sub-1", true)
	sub := &ev{sid: "sub-1"}
	sub.tool(s, "s1", "read", `{"file_path":"data/2026-08.csv"}`, "月份,收入,支出", true)
	sub.tool(s, "s2", "bash", `{"command":"python3 summarize.py --check"}`, "", false)

	b := &ev{sid: "task-c"}
	b.status(s, "running")
	b.user(s, "慢慢分析 README.md，等我补充要求")

	d := &ev{sid: "chat-today"}
	d.user(s, "把会议纪要整理成待办清单")
	d.tool(s, "d1", "read", `{"file_path":"notes/meeting.md"}`, "# 周会纪要\n- 周五前交 Q3 报告\n- 下周一评审报销流程", true)
	d.tool(s, "d2", "write", `{"file_path":"notes/todo.md","content":"- [ ] 周五前交 Q3 报告\n- [ ] 下周一评审报销流程"}`, "Created file", true)
	d.say(s, 1, 1, "整理好了：5 条待办，写在 [notes/todo.md](notes/todo.md)。")

	f := &ev{sid: "chat-old2"}
	f.user(s, "修一下 build.sh：在 macOS 上找不到 dist 目录")
	f.tool(s, "f1", "bash", `{"command":"./build.sh"}`, "readlink: illegal option -- f\nusage: readlink [-n] [file ...]\nexit status 1", true)
	// As dsh gives them: a failure, and a stop of the user's.
	f.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "error",
		"error": map[string]any{"message": "529 overloaded: the model provider is busy, retried 3 times", "code": "OVERLOADED", "status": 529}}})
	o := &ev{sid: "chat-old1"}
	o.user(s, "把 9 月的发票按部门汇总")
	o.tool(s, "o1", "glob", `{"pattern":"invoices/2026-09/*.pdf"}`, "42 files", true)
	o.say(s, 1, 1, "找到 42 张发票，先逐张读出金额和部门。")
	o.emit(s, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "aborted", "reason": map[string]string{"kind": "user"}}})

	go s.Approve(context.Background(), "rt1", alrt.ApprovalRequest{RequestID: "r1", SessionID: "chat-report", ToolName: "bash", CallID: "c4",
		Reason: "write outside", DisplayReason: alrt.LocalText{"zh": "命令要写工作区外的 ~/Desktop/Q3.docx"}})
	for deadline := time.Now().Add(5 * time.Second); ; {
		s.mu.Lock()
		n := len(v.approvals)
		s.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return v
}

// screenBots gives the screens one fixed set of bots, the same on every
// shot: the ones Alcove ships, and Claude Code and Codex as the coding CLIs
// this computer has. The settings page would otherwise look the machine
// running the tests over and add whatever it finds, part way through.
func screenBots(t *testing.T, s *Shell, tt *ui.Tester) {
	t.Helper()
	report := &agents.Report{}
	for _, id := range []string{"claude", "codex"} {
		a, ok := agents.Get(id)
		if !ok {
			t.Fatalf("no %s in the agent catalog", id)
		}
		report.Agents = append(report.Agents, agents.Status{Agent: a, Path: "/usr/local/bin/" + id})
	}
	if _, err := s.App.SyncLocalAgentBots(report.InstalledAgents()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.agents.report = report
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if s.bots.loading {
			return false
		}
		seen := map[string]bool{}
		for _, ct := range s.bots.contacts {
			seen[ct.ID] = true
		}
		return seen["claude"] && seen["codex"]
	})
}

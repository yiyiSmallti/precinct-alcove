package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/forge"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

func overviewRepo(t *testing.T, name, branch string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := filepath.Join(t.TempDir(), name)
	if out, err := exec.Command("git", "init", "-b", branch, dir).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	return dir
}

func TestOverviewSessionsAndGit(t *testing.T) {
	dir := overviewRepo(t, "quarterly-reports", "reports")
	for _, file := range []string{"季度报告.md", "退款明细.csv", "未关联文件.txt"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("done"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, tt := newShell(t)
	tt.SetSize(1560, 930)
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-review"}
	r.status(s, "running")
	r.user(s, "核对第三季度的退款，整理成报告和明细。")
	openPage(s, v, r.sid)
	r.say(s, 1, 1, "我会核对三个月的流水，再整理报告和明细。")
	r.tool(s, "w", "write", `{"file_path":"季度报告.md","content":"报告"}`, "ok", true)
	r.tool(s, "c1", "subagent", `{"description":"复核汇总公式","prompt":"检查报表中各项公式是否一致。"}`, "started subagent a", true)
	(&ev{sid: "a"}).say(s, 1, 1, "汇总公式一致。")
	finishChild(s, r.sid, "a", "ok", "汇总公式一致。")
	// Index reports the actual tool result only after the child has ended.
	r.tool(s, "c2", "subagent", `{"description":"核对退款流水","prompt":"核对七月至九月的退款流水，按月份导出明细。"}`, "", false)
	s.OnEvent("rt1", alrt.Event{Method: "subagent.started", Params: json.RawMessage(fmt.Sprintf(`{"parentSessionId":%q,"childSessionId":"b"}`, r.sid))})
	b := &ev{sid: "b"}
	b.user(s, "核对七月至九月的退款流水，按月份导出明细。")
	b.say(s, 1, 1, "先按订单编号匹配银行流水，再逐月核对金额。")
	b.tool(s, "read1", "read", `{"file_path":"data/07.csv"}`, "七月退款 4,820 元", true)
	b.say(s, 1, 2, "找到了 3 笔退款，正在写入明细表。")
	b.tool(s, "w", "write", `{"file_path":"退款明细.csv","content":"月份,金额"}`, "ok", true)
	tk := v.tasks[r.sid]
	until(t, tt, s, func() bool { return !tk.overview.git.at.IsZero() })
	tt.Frame()
	timelineShot(t, tt, "overview")
	for _, name := range []string{"Git 状态", "reports", "3 个文件未提交", "本任务改动", "2 个文件 +2", "运行位置", wsKinds[wsFolder].noun, "执行者", "查看输出 季度报告.md", "查看输出 退款明细.csv", "全部 · 2"} {
		if !tt.HasText(name) {
			t.Fatalf("missing %q in %v", name, tt.Texts())
		}
	}
	if tt.HasText("查看最新回复") {
		t.Fatal("reply shortcut appeared alongside output files")
	}
	if tt.HasText("未关联文件.txt") || tt.HasText("先按订单编号") {
		t.Fatalf("unrelated files or child messages leaked: %v", tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("查看 Git 状态")
	if !tt.HasText("未关联文件.txt") {
		t.Fatal("status did not show repository changes")
	}
	click("查看 Git 状态")
	click("全部 · 2")
	if !tt.HasText("子代理 · 2") || tt.HasText("发送") {
		t.Fatalf("not a separate session list: %v", tt.Texts())
	}
	timelineShot(t, tt, "agent-list")
	click("打开子代理 核对退款流水")
	if !tt.HasText("先按订单编号") || tt.HasText("汇总公式一致。") {
		t.Fatalf("child has wrong history: %v", tt.Texts())
	}
	click("data/07.csv")
	if !tt.HasText("七月退款 4,820 元") {
		t.Fatalf("tool result missing: %v", tt.Texts())
	}
	b.say(s, 1, 3, "明细已导出。")
	finishChild(s, r.sid, "b", "ok", "明细已导出。")
	tt.Frame()
	if !hasExact(tt, "明细已导出。") {
		t.Fatal("live child reply missing")
	}
	timelineShot(t, tt, "agent-detail")
	click("打开子代理 复核汇总公式")
	if !tt.HasText("汇总公式一致。") || tt.HasText("先按订单编号") {
		t.Fatal("switch mixed transcripts")
	}
	click("返回主任务")
	if !tt.HasText("我会核对三个月") || tt.HasText("返回主任务") {
		t.Fatal("parent was not restored")
	}
	t.Cleanup(s.ClosePreviewServer)
	click("查看输出 退款明细.csv")
	until(t, tt, s, func() bool { return s.previewOf(v) != nil })
	if s.previewOf(v).path != filepath.Join(dir, "退款明细.csv") {
		t.Fatal("opened the wrong file")
	}
	click("收起右栏")
	click("收起任务概览")
	if tt.HasText("Git 状态") {
		t.Fatal("overview did not close")
	}
	tt.SetSize(820, 870)
	tt.Frame()
	click("显示任务概览")
	timelineShot(t, tt, "overview-narrow")
	click("打开子代理 核对退款流水")
	if !tt.HasText("先按订单编号") || tt.HasText("Git 状态") {
		t.Fatalf("narrow navigation failed: %v", tt.Texts())
	}
}

func TestOverviewTextOnlyHidesOutputs(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1560, 930)
	v := taskPage(t, s, t.TempDir())
	r := &ev{sid: "chat-text"}
	r.status(s, "running")
	r.user(s, "核对一下退款金额。")
	openPage(s, v, r.sid)
	r.say(s, 1, 1, "本月退款金额一致。")
	tt.Frame()
	// The folder is no repository: no Git section either.
	if tt.HasText("Git 状态") || !tt.HasText("本月退款金额一致") || tt.HasText("本任务改动") || tt.HasText("查看最新回复") {
		t.Fatalf("text-only reply should stay in the conversation: %v", tt.Texts())
	}
}

func TestOverviewOutputsFollowPatchAndDeletion(t *testing.T) {
	tk := &taskView{session: events.NewSession("p")}
	tk.session.Entries = []*events.Entry{
		{Kind: events.Tool, ToolName: "apply_patch", Done: true, Args: `{"patch":"*** Begin Patch\n*** Add File: a.md\n+x\n*** Update File: old.md\n*** Move to: renamed.md\n*** End Patch"}`},
		{Kind: events.Tool, ToolName: "write", Done: true, Args: `{"path":"renamed.md"}`},
		{Kind: events.Tool, ToolName: "write", Done: true, IsError: true, Args: `{"path":"failed.md"}`},
		{Kind: events.Tool, ToolName: "bash", Done: true, Args: `{"command":"rm a.md"}`},
	}
	files := taskOutputs(tk, t.TempDir())
	if len(files) != 1 || files[0].path != "renamed.md" {
		t.Fatalf("wrong outputs: %v", files)
	}
}

func TestOverviewSharesTheChangesPanelAndBackground(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1914, 980)
	dir := overviewRepo(t, "billing", "fix/refunds")
	if err := os.WriteFile(filepath.Join(dir, "refund.go"), []byte("package billing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v := taskPage(t, s, dir)
	r := &ev{sid: "chat-billing"}
	r.status(s, "running")
	r.user(s, "修复重复退款的问题，补上回归测试。")
	openPage(s, v, r.sid)
	r.say(s, 1, 1, "我查到了两次回调之间的时间差，正在验证修复。")
	r.tool(s, "edit", "edit", `{"file_path":"refund.go","old_string":"return refund(id)","new_string":"if paid(id) { return nil }\nreturn refundOnce(id)"}`, "ok", true)
	r.tool(s, "check", "subagent", `{"description":"复核并发退款逻辑","prompt":"检查并发请求。"}`, "started subagent review", true)
	r.tool(s, "test", "bash", `{"command":"go test ./billing/..."}`, "", false)
	s.mu.Lock()
	tk := v.tasks[r.sid]
	tk.pr.pr = &forge.PR{Number: 42, Title: "避免重复处理退款回调", Branch: "fix/refunds", Base: "main", State: "open",
		URL: "https://github.com/example/billing/pull/42", Checks: []forge.Check{{Name: "billing / test", State: "pending"}}}
	tk.stepAt = map[string]time.Time{tk.session.Call("test").Key: time.Now().Add(-30 * time.Second)}
	s.mu.Unlock()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	until(t, tt, s, func() bool { return !tk.overview.git.at.IsZero() })
	tt.Frame()
	for _, want := range []string{"1 个文件未提交", "运行位置", "拉取请求 #42", "1 项检查中", "1 个运行中", "1 个文件 +2 −1", "全部 · 1"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
	timelineShot(t, tt, "overview-full")
	click("查看后台任务")
	if tt.HasText("Git 状态") || !strings.Contains(strings.Join(tt.Texts(), "|"), "后台|运行 go test") || frontTitle(t, s, v) != "后台任务" {
		t.Fatalf("wrong background panel: %v", tt.Texts())
	}
	click("显示任务概览")
	if !tt.HasText("Git 状态") || !sideNow(t, s, v).folded {
		t.Fatalf("card overlapped panel: %v", tt.Texts())
	}
	click("查看任务改动")
	if !tt.HasText("浏览全部文件") || tt.HasText("Git 状态") || len(sideNow(t, s, v).tabs) != 2 {
		t.Fatalf("changes did not open alongside retained background tab: %v", tt.Texts())
	}
	click("显示任务概览")
	click("显示右栏")
	if !tt.HasText("浏览全部文件") || tt.HasText("Git 状态") {
		t.Fatalf("last tab was not restored: %v", tt.Texts())
	}
	click("收起右栏")
	for _, w := range []int{1914, 1560, 1440, 1280, 1168} {
		tt.SetSize(w, 860)
		tt.Frame()
		if tt.HasText("收起任务概览") {
			click("收起任务概览")
		}
		before, ok := tt.Find("消息")
		if !ok || before.W < 670 {
			t.Fatalf("width %d squeezed composer: %v", w, before)
		}
		click("显示任务概览")
		after, ok := tt.Find("消息")
		if _, cok := tt.Find("运行位置"); !ok || !cok {
			t.Fatalf("width %d: no overview beside the composer: %v", w, tt.Texts())
		}
		switch {
		case w >= 1560:
			// Room for the pane beside the full column: the box keeps its
			// width and centers cleanly in the body beside the docked pane.
			if before.W != after.W {
				t.Fatalf("width %d changed composer width: %v -> %v", w, before, after)
			}
			if w == 1914 {
				sheetLeft := float32(gutter + railW + gutter + sideW + gutter)
				bodyRight := float32(w-gutter) - sidePanelW - sideEdgeW
				leftGap := after.X - sheetLeft
				rightGap := bodyRight - (after.X + after.W)
				if diff := leftGap - rightGap; diff < -4 || diff > 4 {
					t.Fatalf("width %d composer not centered beside overview: leftGap=%.1f rightGap=%.1f (after=%v)", w, leftGap, rightGap, after)
				}
			}
		case w >= 1280:
			// Docked beside a conversation that gives way, never below the
			// room the pane leaves it; the sidebar stays.
			if after.W >= before.W || after.W < sideConv-2*cardGutter || !tt.HasText("侧栏新任务") {
				t.Fatalf("width %d: overview did not dock beside the composer: %v -> %v", w, before, after)
			}
		default:
			// Too narrow for both, the pane opens over the page: the
			// conversation and its box keep their width.
			if after.W != before.W {
				t.Fatalf("width %d: overview reflowed the composer: %v -> %v", w, before, after)
			}
		}
		click("收起任务概览")
	}
}

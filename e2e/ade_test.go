//go:build e2e

// A6 (PRD 7, ADR 0008 acceptance 1): the single-person ADE. Only @precinct/daily
// is installed. A personal request is accepted by the Index (the daily engine,
// driven by a scripted model) and split into two parallel sub-Tickets, each on
// its own native-mode executor (two fake runtimes registered as native), each in
// its own git worktree. The plan shows on the task panel; moving one running
// sub-Ticket to the other executor makes the engine stop it and run it again
// there; when both are done the parent settles, and the worktree's diff shows
// what the executor wrote.
//
// Ways this can fail, each checked below:
//  1. The engine does not see the executors, so the split cannot name them.
//  2. The sub-Tickets run in the workspace folder, or both in one worktree.
//  3. The panel does not show the parent with its two children and their
//     executors.
//  4. The executor change is applied by the panel alone, or the engine does
//     not stop and relaunch on the new executor.
//  5. The parent never settles once both children are done.
//  6. The diff of a sub-Ticket's worktree misses the executor's file.
//  7. Each sub-Ticket, or the relaunch, asks for a workspace again instead of
//     reusing the one confirmed for the Ticket.
//  8. The Ticket is split while the person still chooses the workspace: the
//     question is withdrawn and asked again, or the Ticket's first Worker
//     starts beside the children and does the work twice.
//
// Approvals of out-of-scope writes by native executors are covered with the
// real Codex and Claude Code adapters in precinct-runtimes (fake runtimes do
// not ask). Needs DOVETAIL_DAILY_TGZ, ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES.
// Writes e2e/report/ade.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/worktree"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// adeModel scripts the Router: accept the request, split it into two
// sub-Tickets on fakea and fakeb, then say so.
type adeModel struct {
	t  *testing.T
	mu sync.Mutex
}

var ticketIDRe = regexp.MustCompile(`\\?"ticket_id\\?":\\?"([^"\\]+)`)

func (m *adeModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	json.Unmarshal(body, &req)
	var trigger, text, ticket string
	calls := 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, calls = card.TriggerID, card.Text, 0
					ticket = ""
				}
			case "tool_use":
				if trigger != "" {
					calls++
				}
			case "tool_result":
				if mm := ticketIDRe.FindStringSubmatch(string(b.Content)); mm != nil && ticket == "" {
					ticket = mm[1]
				}
				if b.IsError {
					m.t.Logf("model: tool error: %s", b.Content)
				}
			}
		}
	}
	if trigger == "" || !strings.Contains(text, "拆成两步") {
		return nil, "好"
	}
	switch calls {
	case 0:
		return &fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{
			"kind": "accept", "trigger_id": trigger, "title": "写 A 和 B 两份说明", "worktree_name": "two-notes",
			"acknowledgement": "好，拆成两步分别交给两个执行者。"}}}}, ""
	case 1:
		if ticket == "" {
			return nil, "没拿到工单"
		}
		// The person merges the two branches, so the parent settles from its
		// children without a Worker of its own (ADR 0016).
		return &fakemodel.ToolCall{Name: "orchestrator_ticket_split", Input: map[string]any{"ticket_id": ticket, "integrator": "person", "children": []any{
			map[string]any{"title": "写 A 说明", "scope": "在 a.md 写 A 的说明", "executor": "fakea", "worktree_name": "part-a"},
			map[string]any{"title": "写 B 说明", "scope": "在 b.md 写 B 的说明", "executor": "fakeb", "worktree_name": "part-b"},
		}}}, ""
	}
	return nil, "已拆成两步，分别交给两个执行者。"
}

func TestADE(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "A6 单人 ADE：个人请求拆成两个并行子 Ticket，各用本机模式执行者与 worktree，面板改派与 diff", file: "ade.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = (&adeModel{t: t}).respond

	// The workspace: a git repository.
	repo := filepath.Join(work, "notes")
	os.MkdirAll(repo, 0o755)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("notes\n"), 0o644)
	git("add", "-A")
	git("commit", "-m", "init")

	pub, priv, _ := ed25519.GenerateKey(nil)
	view := &inboxView{items: map[string]map[string]any{}}
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	dataDir := cfg.DataDir
	var wsID string
	var confirmMu sync.Mutex
	confirms := 0
	var asked []string
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = view.post
	var a *app.App
	// The person takes longer to choose than the model to split: the answer
	// comes once the children are on the panel.
	cfg.ConfirmTask = func(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool) {
		confirmMu.Lock()
		confirms++
		asked = append(asked, req.Title+"/"+req.ReuseOf)
		confirmMu.Unlock()
		err := waitFor(func() bool {
			return ctx.Err() != nil || slices.ContainsFunc(a.PanelTasks(), func(p app.PanelTask) bool { return p.ParentID != "" })
		}, 60*time.Second)
		return wsID, err == nil && ctx.Err() == nil
	}
	a = testApp(t, work, cfg)
	defer a.Close()
	err = a.Start(ctx)
	r.step("启动 Alcove 核心", err, "")
	if err != nil {
		return
	}
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Backoff = 100 * time.Millisecond
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir)
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-ade", ""); err != nil {
		t.Fatal(err)
	}
	w, err := a.CreateWorkspace(ctx, "笔记", repo)
	if err != nil {
		t.Fatal(err)
	}
	wsID = w.ID

	// Two native executors (1): fake runtimes that write a file per prompt
	// and stay busy long enough for a reassignment.
	fakeBin := filepath.Join(work, "fakeruntime")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	logOf := func(kind string) string { return filepath.Join(work, "prompts-"+kind+".log") }
	for _, kind := range []string{"fakea", "fakeb"} {
		if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: kind, Title: "假执行者 " + kind, Plugin: "@precinct/e2e", Command: fakeBin,
			Env: []string{"FAKE_RUNTIME_BUSY_MS=15000", "FAKE_RUNTIME_WRITE=1", "FAKE_RUNTIME_LOG=" + logOf(kind)}, Mode: "native", ReadOnly: true}); err != nil {
			t.Fatal(err)
		}
	}

	tgz := filepath.Join(work, filepath.Base(src))
	err = copyFile(src, tgz)
	if err == nil {
		s, serr := sig.Sign(tgz, priv)
		err = serr
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
	}
	if err == nil {
		plan, perr := a.Plugins.Prepare(ctx, tgz)
		err = perr
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = a.InstallPlugin(ctx, plan)
		}
	}
	if err == nil {
		err = waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	r.step("安装 daily（只装它）并握手", err, "")
	if err != nil {
		return
	}
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s\ninbox: %s", strings.Join(rec.logs, "\n"), strings.Join(view.texts(), " | "))
			rec.mu.Unlock()
		}
	}()

	if err := a.Sidecars.InboxInput(ctx, dailyPlugin, "in-ade", "把这件事拆成两步：写 A 和 B 两份说明", time.Now()); err != nil {
		t.Fatal(err)
	}
	// 3: the plan on the panel.
	var parent app.PanelTask
	var children []app.PanelTask
	err = waitFor(func() bool {
		parent, children = app.PanelTask{}, nil
		for _, p := range a.PanelTasks() {
			if p.Plugin != dailyPlugin {
				continue
			}
			if p.ParentID == "" && strings.Contains(p.Title, "两份说明") {
				parent = p
			}
		}
		for _, p := range a.PanelTasks() {
			if parent.ID != "" && p.ParentID == parent.ID {
				children = append(children, p)
			}
		}
		sort.Slice(children, func(i, j int) bool { return children[i].Order < children[j].Order })
		return len(children) == 2 && children[0].Executor == "fakea" && children[1].Executor == "fakeb"
	}, 120*time.Second)
	r.step("面板上是父 Ticket 和两个子 Ticket，各带执行者 fakea、fakeb", err, fmt.Sprintf("parent %s, children %+v", parent.ID, children))
	if err != nil {
		return
	}
	// 2: two worktrees, both running at once.
	var wts map[string]*worktree.Info
	err = waitFor(func() bool {
		list, _ := a.Tasks.List(w.ID)
		wts = map[string]*worktree.Info{}
		for _, task := range list {
			// The parent's first Worker, stopped by the split, had a worktree of its own; the children's are part-a, part-b.
			if task.Worktree != nil && strings.Contains(task.Worktree.Branch, "part-") {
				wts[task.Worktree.Path] = task.Worktree
			}
		}
		running := 0
		for _, info := range a.Runtimes.List() {
			if strings.Contains(info.Worktree, "part-") {
				running++
			}
		}
		return len(wts) == 2 && running == 2
	}, 60*time.Second)
	r.step("两个子 Ticket 各在自己的 worktree 里、各一个运行时进程同时在跑（不在工作区目录）", err, fmt.Sprintf("worktrees %d", len(wts)))
	if err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(repo, "a.md")); err == nil {
		r.step("工作区目录没被改动", fmt.Errorf("a.md appeared in the workspace folder"), "")
	}

	// 4: move child A to fakeb while it runs.
	before, _ := os.ReadFile(logOf("fakeb"))
	err = a.EditPanelTask(ctx, dailyPlugin, children[0].ID, map[string]any{"executor": "fakeb"})
	if err == nil {
		err = waitFor(func() bool {
			b, _ := os.ReadFile(logOf("fakeb"))
			return strings.Count(string(b), "prompt ") > strings.Count(string(before), "prompt ") && strings.Contains(string(b), "写 A 说明")
		}, 90*time.Second)
	}
	if err == nil {
		err = waitFor(func() bool {
			for _, p := range a.PanelTasks() {
				if p.ID == children[0].ID {
					return p.Executor == "fakeb"
				}
			}
			return false
		}, 30*time.Second)
	}
	detail := ""
	if err != nil {
		for _, p := range a.PanelTasks() {
			if p.ID == children[0].ID {
				detail = fmt.Sprintf("row %+v", p)
			}
		}
		la, _ := os.ReadFile(logOf("fakea"))
		lb, _ := os.ReadFile(logOf("fakeb"))
		detail += fmt.Sprintf(" · fakea log %q · fakeb log %q", la, lb)
	}
	r.step("在面板上把子 Ticket A 改派给 fakeb：引擎停掉原来的，在 fakeb 上重新拉起（同一 worktree 排在原会话之后），面板随引擎更新", err, detail)
	if err != nil {
		return
	}

	// 5: both done, the parent settles.
	err = waitFor(func() bool {
		for _, p := range a.PanelTasks() {
			if p.ID == parent.ID {
				return p.State == "done"
			}
		}
		return false
	}, 120*time.Second)
	r.step("两个子 Ticket 结束后父 Ticket 汇总为完成", err, "")
	if err != nil {
		return
	}

	// 6: the diff of a sub-Ticket's worktree.
	var files []string
	for _, info := range wts {
		d, derr := worktree.DiffWorktree(info)
		if derr != nil {
			err = derr
			break
		}
		for _, f := range d.Files {
			files = append(files, filepath.Base(info.Path)+":"+f.Path)
		}
	}
	if err == nil && (len(files) < 2 || !strings.Contains(strings.Join(files, ","), "out-")) {
		err = fmt.Errorf("diff files %v", files)
	}
	r.step("worktree 的 diff 列出执行者写的文件", err, strings.Join(files, ", "))
	err = nil
	for _, text := range view.texts() {
		if strings.Contains(text, "开始：写 A 和 B 两份说明") {
			err = fmt.Errorf("the parent's own Worker ran: %s", text)
		}
	}
	r.step("还在选文件夹时就拆分：父 Ticket 自己的执行者不再开工，不和子 Ticket 重复干活", err, "")
	confirmMu.Lock()
	var cerr error
	if confirms != 1 {
		cerr = fmt.Errorf("asked %d times", confirms)
	}
	r.step("工作区只在第一次拉起时确认一次，子 Ticket 和改派后的重跑沿用", cerr, fmt.Sprintf("确认 %d 次：%v", confirms, asked))
	confirmMu.Unlock()
}

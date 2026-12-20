//go:build e2e && !windows

package app

// A member's own bot working the organisation's code Issue in the
// organisation's workspace (orgissues.go): its executors run at the owner's
// default for new tasks within the organisation's cap, and 主 Bot 代审
// answers their routine approvals as it does in personal workspaces. A real
// Index runtime runs both the executor and the bot's brain, on a scripted
// model; a shell sidecar owns the workspace and answers the launch hook
// with the organisation's route and cap (PRECINCT_PERMISSION_MAX).
//
// Ways this can fail, each checked below:
//  1. Under a cap of 自动接受编辑 the executor's routine command still
//     goes to the person (代审 skips organisation workspaces), or the bot's
//     brain is never asked.
//  2. With 主 Bot 代审 turned off, the bot answers it anyway.
//  3. Under a cap of 确认每一步 the bot answers it: the review must not
//     bypass the organisation's cap, however wide the task's own tier.
//  4. With no cap and 完全放行 as the default, the executor still asks the
//     person to do what 工作区内放行 asks about (a write to .git/hooks).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const orgPermPlugin = "@test/org-perm"

// countingHuman is the person: it allows what it is asked and counts it.
type countingHuman struct {
	mu    sync.Mutex
	asked []string
}

func (h *countingHuman) Approve(_ context.Context, _ string, r alrt.ApprovalRequest) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, r.Reason)
	return alrt.AllowedOnce, nil
}

func (h *countingHuman) AnswerQuestions(context.Context, string, alrt.QuestionRequest) ([]alrt.Answer, error) {
	return nil, fmt.Errorf("no questions in this test")
}

func (h *countingHuman) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.asked)
}

func TestOrgMemberBotPermission(t *testing.T) {
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	human := &countingHuman{}
	cfg := Config{DataDir: t.TempDir(), MeshListenAddr: "-", Secrets: &memSecrets{m: map[string][]byte{}}, Answerer: human,
		Node: os.Getenv("ALCOVE_E2E_NODE"), IndexBin: os.Getenv("ALCOVE_E2E_INDEX_BIN"), RuntimeModules: os.Getenv("ALCOVE_RUNTIME_MODULES")}
	if cfg.IndexBin == "" || cfg.Node == "" || cfg.RuntimeModules == "" {
		t.Skip("Index runtime not staged")
	}
	hooksDir := filepath.Join(t.TempDir(), "probe")
	var reviewsMu sync.Mutex
	reviews := 0
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		s := string(body)
		if strings.Contains(s, "派单的主 Bot") {
			reviewsMu.Lock()
			reviews++
			reviewsMu.Unlock()
			return nil, `{"decision":"allow"}`
		}
		switch {
		case strings.Contains(s, "tool_result"):
			return nil, "已完成"
		case strings.Contains(s, "【跑命令】"):
			return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": "pwd"}}, ""
		case strings.Contains(s, "【写钩子目录】"):
			return &fakemodel.ToolCall{Name: "write", Input: map[string]any{"file_path": hooksDir, "content": "probe\n"}}, ""
		}
		return nil, "好的"
	}
	reviewed := func() int {
		reviewsMu.Lock()
		defer reviewsMu.Unlock()
		return reviews
	}

	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cred, err := a.Creds.Add("test", "deepseek-official", model.URL, "sk-test", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Settings()
	st.DefaultCredential, st.DefaultPermission = cred.ID, permission.Full
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}

	// The organisation: a git workspace its plugin owns; the launch hook
	// gives its route and, when hook says, its cap.
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	hooksDir = filepath.Join(dir, ".git", "hooks", "e2e-probe")
	w, err := a.Workspaces.Create("组织仓库", dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Workspaces.SetOwner(w.ID, orgPermPlugin); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{orgPermPlugin: map[string]any{"name": orgPermPlugin, "version": "1.0.0"}})
	if err = os.MkdirAll(a.Plugins.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(a.Plugins.Dir, "installed.json"), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(t.TempDir(), "hook")
	setCap := func(max string) {
		env := map[string]string{"DEEPSEEK_API_KEY": "sk-org", "DEEPSEEK_BASE_URL": model.URL}
		if max != "" {
			env["PRECINCT_PERMISSION_MAX"] = max
		}
		raw, _ := json.Marshal(map[string]any{"env": env, "provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"}})
		if err := os.WriteFile(hook, []byte(`"result":`+string(raw)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(t.TempDir(), "sidecar.sh")
	if err = os.WriteFile(script, fmt.Appendf(nil, `id() { printf '%%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p'; }
read -r line
printf '{"jsonrpc":"2.0","id":%%s,"result":{"name":"%s"}}\n' "$(id)"
printf '{"jsonrpc":"2.0","id":900,"method":"runtime.registerLaunchHook","params":{}}\n'
while read -r line; do
  case "$line" in
  *'"method":"shutdown"'*) exit 0;;
  *'"method":"launchHook"'*) printf '{"jsonrpc":"2.0","id":%%s,%%s}\n' "$(id)" "$(cat '%s')";;
  esac
done
`, orgPermPlugin, hook), 0o600); err != nil {
		t.Fatal(err)
	}
	setCap(permission.AcceptEdits)
	if err = a.Sidecars.Start(ctx, sidecar.Spec{Name: orgPermPlugin, Exe: "/bin/sh", Args: []string{script}, Caps: []string{"runtime_launch_hook", "provider_endpoint"}}); err != nil {
		t.Fatal(err)
	}
	defer a.Sidecars.StopAll(context.Background())

	// The member's own bot, 阿桂, holding the organisation's code Issue here,
	// with its brain running (the bots' brain's Index runtime in its folder).
	b, err := a.PutBot(bots.Def{ID: "agui", Name: "阿桂", Source: bots.SourceSelf, Home: a.Identity.ID, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Executors: []string{alrt.KindIndex}, Devices: "home", Workspaces: "ask"}}, "---\nname: 阿桂\n---\n你是阿桂。")
	if err != nil {
		t.Fatal(err)
	}
	brain, err := a.launchWith(ctx, runtimeCmd{kind: alrt.KindIndex, command: cfg.Node, args: []string{cfg.IndexBin, "--home", filepath.Join(b.Dir, ".alcove-index")}}, "daily", b.Dir, nil, nil, "", true, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	a.sessions.mu.Lock()
	a.sessions.handles = map[runtimeGrant]*alrt.Process{{dailyBrain, brain.ID}: brain}
	a.sessions.mu.Unlock()
	card, err := a.Board.Put(board.Card{ID: "issue-7", Title: "修复登录超时", Body: "组织的 Issue #7", Assignee: "agui", Home: a.Identity.ID, Origin: orgIndex,
		State: board.Running, WorkspaceID: w.ID, Project: &board.Project{ProjectID: "p1", IssueID: "7", Repo: "acme/app"}})
	if err != nil {
		t.Fatal(err)
	}
	if !a.memberIssueCard(card) {
		t.Fatal("not a member's Issue card")
	}
	if _, err = a.SandboxOpen(ctx, "agui", card.ID, a.Identity.ID, "仓库在这台", HandNeeds{Executors: []string{alrt.KindIndex}}); err != nil {
		t.Fatal(err)
	}

	audit := func() int {
		raw, _ := os.ReadFile(a.Bridge.AuditLog)
		return strings.Count(string(raw), `"reviewedBy":"bot:agui"`)
	}
	// run starts an executor of the card on brief and waits out its turn.
	n := 0
	run := func(brief string) {
		t.Helper()
		n++
		res, err := a.CardTaskStart(ctx, "agui", card.ID, CardTaskRequest{Executor: alrt.KindIndex, Title: "第 " + fmt.Sprint(n) + " 步", Brief: brief, TaskID: fmt.Sprintf("lead-%d", n)})
		if err != nil {
			t.Fatal(err)
		}
		a.sessions.mu.Lock()
		s := a.sessions.get(res.WorkspaceID, res.SessionID)
		var p *alrt.Process
		if s != nil {
			p = a.Runtimes.ByID(s.runtime)
		}
		a.sessions.mu.Unlock()
		if p == nil {
			t.Fatal("the executor has no runtime")
		}
		if got := p.Spec.Owner; got != orgPermPlugin {
			t.Fatalf("executor on route %q, not the organisation's", got)
		}
		if err := p.Wait(ctx, res.SessionID); err != nil {
			t.Fatal(err)
		}
		if task, _ := a.Tasks.Get(res.WorkspaceID, res.SessionID); task.Permission != permission.Full {
			t.Errorf("executor's task at %q, not the default", task.Permission)
		}
	}
	check := func(what string, wantHuman, wantReview, wantAudit int) {
		t.Helper()
		if h, r, au := human.count(), reviewed(), audit(); h != wantHuman || r != wantReview || au != wantAudit {
			t.Fatalf("%s: person asked %d (want %d), bot asked %d (want %d), bot decisions %d (want %d); asked %q", what, h, wantHuman, r, wantReview, au, wantAudit, human.asked)
		}
	}

	// 1. Cap 自动接受编辑: the command asks, and 阿桂 answers it.
	run("【跑命令】看一下当前目录")
	check("cap accept-edits, review on", 0, 1, 1)

	// 2. 主 Bot 代审 off: the person answers.
	st, _ = a.Settings()
	st.Bots.ManualReview = true
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	run("【跑命令】再看一下当前目录")
	check("review off", 1, 1, 1)
	st.Bots.ManualReview = false
	if err = a.SaveSettings(st); err != nil {
		t.Fatal(err)
	}

	// 3. Cap 确认每一步: the person answers, though the task asks for full.
	setCap(permission.Ask)
	run("【跑命令】第三次看目录")
	check("cap ask", 2, 1, 1)

	// 4. No cap: 完全放行, nothing is asked.
	setCap("")
	run("【写钩子目录】写一个探针文件")
	check("no cap, full", 2, 1, 1)
	if _, err := os.Stat(hooksDir); err != nil {
		t.Fatalf("the write did not happen: %v", err)
	}
}

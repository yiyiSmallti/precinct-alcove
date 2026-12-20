//go:build e2e

// A bot card's executors run at the owner's default for new tasks (ADR
// 0018). Before, a card's executor carried no tier and ran at 工作区内放行
// whatever the owner picked: with 完全放行 as the default it still asked the
// owner for every step beyond its worktree (a probe script in /tmp, a lock
// at the project's root), and the card waited on those approvals.
//
// One Alcove, a fake executor registered as a runtime that keeps to ask and
// full (as the Codex, Claude Code and Pi adapters do) and writes out the
// environment it starts with, and a bot holding a card bound to a git
// workspace. The test opens the card's hands and starts its executors as
// the bots' brain does (card.task.start); a forged peer plays another
// device of the owner's that is the home of a second card.
//
// Ways this can fail, each checked below:
//  1. Under 完全放行 a card's executor, a coding task (taskId) or a plain
//     one, starts without ALCOVE_PERMISSION=full, or its task is saved at
//     another tier.
//  2. A brain asking for a tier looser than the default is let through
//     (it must be refused, saying where the default is changed), or one
//     stricter than the default is widened.
//  3. A project's own stricter tier is ignored for a card's executor.
//  4. A card whose home is another device: this device runs its executor
//     at what the home asked although its own default is stricter, or a
//     home that sends no tier (an older Alcove) gets more than 工作区内放行.
//
// The organisation's cap, and 主 Bot 代审 in an organisation's workspace,
// are internal/app's TestOrgMemberBotPermission. Writes
// e2e/report/bot-permission.md.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/permission"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

func TestBotTaskPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake executor's worktrees and env dump are checked on macOS and Linux")
	}
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "bot 卡片的执行者按默认权限跑：默认档位、只收不放、项目档位、跨设备收窄", file: "bot-permission.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotTaskPermission$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。执行者是登记为运行时的假执行者（声明能守「确认每一步」「完全放行」，启动时把环境写到文件），卡片的手和执行者按 bot 大脑的 card.task.start 起；另一台设备由伪造的配对设备代替。",
		runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	bin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", bin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	dump := filepath.Join(work, "env")
	a := testApp(t, work, app.Config{MeshListenAddr: "-"})
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Creds.Add("假模型", "deepseek-official", "http://127.0.0.1:9", "sk-e2e", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "tiered", Title: "假执行者", Plugin: "@precinct/e2e", Command: bin, ReadOnly: true,
		Permissions: []string{permission.Ask, permission.Full}, Env: []string{"FAKE_RUNTIME_ENV_DUMP=" + dump}}); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(work, "app")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-b", "main"}, {"commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	w, err := a.CreateWorkspace(ctx, "登录页项目", repo)
	if err != nil {
		t.Fatal(err)
	}
	seeded, _ := a.Bots.List()
	for _, b := range seeded {
		a.RemoveBot(b.ID, true)
	}
	coder := bots.Def{ID: "coder", Name: "编码者", Source: bots.SourceSelf, Home: a.Identity.ID, Triggers: []bots.Trigger{{Kind: "card"}},
		Hands: bots.Hands{Executors: []string{"tiered"}, Devices: "home", Workspaces: "ask"}}
	if _, err := a.PutBot(coder, "---\nname: 编码者\n---\n你是编码者。"); err != nil {
		t.Fatal(err)
	}
	card, err := a.Board.Put(board.Card{ID: "card-perm", Title: "修登录页", Assignee: "coder", Home: a.Identity.ID, Origin: "me", State: board.Running, WorkspaceID: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SandboxOpen(ctx, "coder", card.ID, a.Identity.ID, "工作区在这台", app.HandNeeds{Executors: []string{"tiered"}}); err != nil {
		t.Fatal(err)
	}

	setTiers := func(def, project string) {
		t.Helper()
		st, err := a.Settings()
		if err != nil {
			t.Fatal(err)
		}
		st.DefaultPermission = def
		o := st.Project(w.ID)
		o.Permission = project
		st.SetProject(w.ID, o)
		if err := a.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
	}
	// started is the tier the executor's process started with (its
	// ALCOVE_PERMISSION, "" when none: 工作区内放行) and the tier its task
	// was saved at; each executor here has a worktree, so a process of its own.
	started := func(res mesh.TaskStartResponse) (env, saved string, err error) {
		b, rerr := os.ReadFile(dump)
		if rerr != nil {
			return "", "", fmt.Errorf("the executor wrote no environment: %w", rerr)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, app.PermissionEnv+"="); ok {
				env = v
			}
		}
		task, ok := a.Tasks.Get(res.WorkspaceID, res.SessionID)
		if !ok {
			return env, "", fmt.Errorf("no task %s", res.SessionID)
		}
		return env, task.Permission, nil
	}
	start := func(req app.CardTaskRequest) (mesh.TaskStartResponse, error) {
		os.Remove(dump)
		req.Executor = "tiered"
		if req.Brief == "" {
			req.Brief = "修登录页的表单校验"
		}
		return a.CardTaskStart(ctx, "coder", card.ID, req)
	}
	want := func(env, saved string) func(mesh.TaskStartResponse, error) (string, error) {
		return func(res mesh.TaskStartResponse, err error) (string, error) {
			if err != nil {
				return "", err
			}
			gotEnv, gotSaved, err := started(res)
			detail := fmt.Sprintf("ALCOVE_PERMISSION=%q · 任务存的档位 %q", gotEnv, gotSaved)
			if err == nil && (gotEnv != env || gotSaved != saved) {
				err = fmt.Errorf("want ALCOVE_PERMISSION=%q, task tier %q", env, saved)
			}
			return detail, err
		}
	}

	// 1. 完全放行 as the default: both kinds of a card's executor.
	setTiers(permission.Full, "")
	detail, err := want(permission.Full, permission.Full)(start(app.CardTaskRequest{TaskID: "lead", Worktree: "lead"}))
	r.step("默认「完全放行」：卡片的编码任务（taskId）起的执行者带 ALCOVE_PERMISSION=full，任务存为 full", err, detail)
	detail, err = want(permission.Full, permission.Full)(start(app.CardTaskRequest{Worktree: "plain"}))
	r.step("默认「完全放行」：卡片起的普通执行者同样是 full", err, detail)

	// 2. Only narrows: a stricter tier stands, a looser one is refused.
	detail, err = want(permission.Ask, permission.Ask)(start(app.CardTaskRequest{TaskID: "review", Worktree: "review", Permission: permission.Ask}))
	r.step("大脑要更严的「确认每一步」：照它的", err, detail)
	setTiers(permission.Workspace, "")
	_, err = start(app.CardTaskRequest{TaskID: "wide", Worktree: "wide", Permission: permission.Full})
	if err == nil || !strings.Contains(err.Error(), "设置 › 权限") {
		err = fmt.Errorf("a full executor under a workspace default: %v", err)
	} else {
		detail, err = err.Error(), nil
	}
	r.step("默认「工作区内放行」时大脑要「完全放行」：拒绝，并说去哪儿调默认", err, detail)
	detail, err = want("", permission.Workspace)(start(app.CardTaskRequest{TaskID: "plainws", Worktree: "plainws"}))
	r.step("默认「工作区内放行」：执行者不带 ALCOVE_PERMISSION（工作区内放行）", err, detail)

	// 3. The project's own tier narrows the default.
	setTiers(permission.Full, permission.Ask)
	detail, err = want(permission.Ask, permission.Ask)(start(app.CardTaskRequest{TaskID: "project", Worktree: "project"}))
	r.step("默认「完全放行」、项目设了「确认每一步」：执行者按项目的", err, detail)

	// 4. A card whose home is another device of the owner's.
	peer := mesh.TrustedPeer{DeviceID: "home-elsewhere", DeviceName: "书房 Mac", Role: mesh.RoleFull, AuthProvider: "account", PairedAt: time.Now().UTC()}
	ref := mesh.HandRef{BotID: "coder", CardID: "card-remote"}
	call := func(method string, req any) (json.RawMessage, error) {
		raw, _ := json.Marshal(req)
		out, err := a.HandleRemoteRequest(ctx, peer, method, raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	remote := func(taskID, tier string) (mesh.TaskStartResponse, error) {
		os.Remove(dump)
		var res mesh.TaskStartResponse
		raw, err := call(mesh.MethodTaskStart, mesh.TaskStartRequest{HandRef: ref, WorkspaceID: w.ID, Executor: "tiered", Brief: "在这台上改", TaskID: taskID, Worktree: taskID, Permission: tier})
		if err == nil {
			err = json.Unmarshal(raw, &res)
		}
		return res, err
	}
	_, err = call(mesh.MethodSandboxOpen, mesh.SandboxOpenRequest{HandRef: ref, BotName: "编码者", CardTitle: "另一台的卡片", HomeName: peer.DeviceName, Executors: []string{"tiered"}, Workspace: w.ID})
	r.step("另一台设备（卡片的住处）在这台开手", err, "")
	if err != nil {
		return
	}
	setTiers(permission.Ask, "")
	detail, err = want(permission.Ask, permission.Ask)(remote("remote-full", permission.Full))
	r.step("住处要「完全放行」、这台默认「确认每一步」：按这台的收窄", err, detail)
	setTiers(permission.Full, "")
	detail, err = want("", permission.Workspace)(remote("remote-old", ""))
	r.step("住处没带档位（旧版 Alcove）：不放宽，仍是工作区内放行", err, detail)
	detail, err = want(permission.Full, permission.Full)(remote("remote-sent", permission.Full))
	r.step("住处要「完全放行」、这台默认也是：完全放行", err, detail)
}

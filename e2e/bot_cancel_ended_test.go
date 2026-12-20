//go:build e2e

// A bot's executor whose card's hand is gone must still be cancellable,
// replayed from the real one of 2026-12-19: 阿桂 worked an organisation
// Issue in the organisation's workspace, Alcove restarted to update while
// an executor's turn was under way, the card got a new hand, and the daily
// plugin's cancel of the old session was refused ("workspace … does not
// belong to @precinct/daily") every five minutes from then on, across
// restarts, with task.stop failing meanwhile.
//
// The app, the daily plugin (its engine too) and Index are real; the model
// is scripted, the executor is the fake runtime registered as codex, and
// the workspace belongs to the fake plugin, as the organisation's does to
// @precinct/cloister.
//
// Ways this can fail, each a row of the report:
//  1. After the restart the daily plugin's cancel is refused, so the task
//     stays Cancelling and is tried again for ever.
//  2. The first cancel comes before the host noticed the hand went, finds
//     the card's hand without that executor, and is refused.
//  3. A record already stuck (from before the fix), whose card has ended
//     and whose grant is gone, stays stuck.
//  4. The fix lets too much through: an executor that still runs while its
//     bot no longer holds the card is cancelled or reported cancelled, or
//     a plugin gets an answer about a session that is not its own.
//  5. The cancel is reported done while the executor runs on, although the
//     bot still holds the card.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-cancel-ended.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const cancelEndedSoul = "口令青苔"

// cancelEndedModel is the bot's brain: a card becomes a coding task.
func cancelEndedModel(body []byte) (*fakemodel.ToolCall, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if !strings.Contains(string(body), cancelEndedSoul) || json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	trigger, text, calls := "", "", 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			if b.Type == "tool_use" {
				calls++
			}
			if b.Type != "text" || msg.Role != "user" {
				continue
			}
			if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
				trigger, text, calls = card.TriggerID, card.Text, 0
			}
		}
	}
	if trigger == "" {
		return nil, "好"
	}
	plan := []fakemodel.ToolCall{{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{"kind": "ignore", "trigger_id": trigger, "reason": "已直接处理"}}}}}
	if strings.HasPrefix(text, "卡片 ") {
		plan = append([]fakemodel.ToolCall{{Name: "code_task", Input: map[string]any{"op": "start", "trigger_id": trigger, "title": "修复登录超时",
			"goal": "登录超时后能重试", "done": "超时后重试成功"}}}, plan...)
	}
	if calls < len(plan) {
		return &plan[calls], ""
	}
	return nil, "好"
}

func TestBotCancelEnded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hands of bots need Seatbelt or bubblewrap")
	}
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "Bot 的执行者停下以后再取消：一次成功，不再反复重试；还在跑又没有权限的照旧拒绝", file: "bot-cancel-ended.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotCancelEnded$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。Alcove、daily 插件和 Index 是真的；模型是脚本化的假模型，执行者是登记为 codex 的假运行时进程，工作区归 e2e 假插件所有（等同组织工作区）。",
			runtime.GOOS, runtime.GOARCH, filepath.Base(src), time.Now().UTC().Format(time.RFC3339)))
	}()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	issued := make(chan struct{})
	model.Respond = func(body []byte) (*fakemodel.ToolCall, string) {
		<-issued
		return cancelEndedModel(body)
	}
	fakeBin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	repo := filepath.Join(work, "repo")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	// The same device across restarts: one data folder, one set of secrets.
	pub, priv, _ := ed25519.GenerateKey(nil)
	dataDir := filepath.Join(work, "data")
	cfg := testConfig(t, work, app.Config{DataDir: dataDir, MeshListenAddr: "-", BotRetry: time.Second, TrustedKeys: []ed25519.PublicKey{pub},
		Secrets: &memSecrets{m: map[string][]byte{}}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		Answerer: &scriptedAnswerer{outcome: alrt.AllowedOnce}, Inbox: (&inboxView{items: map[string]map[string]any{}}).post})
	hookFile := filepath.Join(work, "hook.json")
	hook, _ := json.Marshal(map[string]any{"env": map[string]string{"DEEPSEEK_API_KEY": "sk-org", "DEEPSEEK_BASE_URL": model.URL},
		"provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"}})
	os.WriteFile(hookFile, hook, 0o600)
	// Every turn of an executor lasts far longer than the test.
	runLog := filepath.Join(work, "codex-log")
	start := func() *app.App {
		a, err := app.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		a.Sidecars.Backoff = 100 * time.Millisecond
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir, "FAKE_PLUGIN_HOOK_FILE="+hookFile,
			`FAKE_PLUGIN_CALLS=[{"method":"runtime.registerLaunchHook","params":{}}]`)
		if err := a.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: fakeBin,
			Env: []string{"FAKE_RUNTIME_LOG=" + runLog, "FAKE_RUNTIME_BUSY_MS=600000", "FAKE_RUNTIME_STATUS=1", "FAKE_RUNTIME_BRIDGE=1"}}); err != nil {
			t.Fatal(err)
		}
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := start()
	defer func() { a.Close() }()
	pluginLog := filepath.Join(a.Layout.Logs(), "plugins.log")
	defer func() {
		if t.Failed() {
			raw, _ := os.ReadFile(pluginLog)
			t.Logf("plugins.log:\n%s", raw)
		}
	}()
	self := a.Identity.ID
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-cancel", ""); err != nil {
		t.Fatal(err)
	}
	seeded, _ := a.Bots.List()
	for _, b := range seeded {
		a.RemoveBot(b.ID, true)
	}
	policy, _ := json.Marshal(map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"}, "alcove_bots": map[string]any{"member_bots_take_code_issues": true}})
	if err := a.Sidecars.Settings.Write(sidecar.PolicyNS, policy); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PutBot(bots.Def{ID: "agui", Name: "阿桂", Source: bots.SourceSelf, Home: self, Triggers: []bots.Trigger{{Kind: "card"}},
		Tools: []string{"memory_*", "card_*", "code_task"}, OrgIssues: &bots.OrgIssues{Repos: []string{"app*"}},
		Hands: bots.Hands{Executors: []string{"codex"}, Devices: "home", Workspaces: "ask"}}, "---\nname: 阿桂\n---\n你是阿桂，"+cancelEndedSoul+"。"); err != nil {
		t.Fatal(err)
	}

	// The organisation's workspace, owned by the fake plugin, and daily.
	install := func(tgz, name string) {
		t.Helper()
		s, err := sig.Sign(tgz, priv)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
		plan, err := a.Plugins.Prepare(ctx, tgz)
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = a.InstallPlugin(ctx, plan)
		}
		if err == nil {
			err = waitFor(func() bool { st, ok := a.Sidecars.Status(name); return ok && st.State == sidecar.Running }, 60*time.Second)
		}
		if err != nil {
			t.Fatalf("installing %s: %v", name, err)
		}
	}
	install(pack(t, work, "1.0.0", buildFakePlugin(t, work), func(pj map[string]any) {
		al := pj["alcove"].(map[string]any)
		al["capabilities"] = []any{"runtime_launch_hook", "provider_endpoint", "workspace_session"}
		al["profiles"] = []any{"worker"}
		al["sidecar"] = map[string]any{runtime.GOOS: "bin/alcove-e2e.exe"}
	}), e2ePlugin)
	w, err := a.CreateWorkspace(ctx, "组织仓库", repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Sidecars.Services.Attach(ctx, e2ePlugin, w.ID); err != nil {
		t.Fatal(err)
	}
	dailyTgz := filepath.Join(work, filepath.Base(src))
	if err := copyFile(src, dailyTgz); err != nil {
		t.Fatal(err)
	}
	install(dailyTgz, dailyPlugin)

	// What the daily plugin keeps of the bot's tasks.
	type dailyTask struct {
		State      string `json:"state"`
		Session    string `json:"session"`
		Cancelling bool   `json:"cancelling"`
	}
	stateFile := filepath.Join(dataDir, "bots", "agui", "alcove-daily-host.json")
	dailyTasks := func() map[string]dailyTask {
		var st struct {
			Tasks map[string]dailyTask `json:"tasks"`
		}
		raw, _ := os.ReadFile(stateFile)
		json.Unmarshal(raw, &st)
		return st.Tasks
	}
	logged := func() int { raw, _ := os.ReadFile(pluginLog); return len(raw) }
	// refusals are the failed cancels of task the plugin logged past from.
	refusals := func(from int, task string) []string {
		raw, _ := os.ReadFile(pluginLog)
		var out []string
		for _, l := range strings.Split(string(raw[min(from, len(raw)):]), "\n") {
			if strings.Contains(l, "local task "+task+": cancel") {
				out = append(out, l)
			}
		}
		return out
	}
	running := func(sid string) bool {
		return slices.ContainsFunc(a.RunningRuntimes(), func(i alrt.Info) bool { return slices.Contains(i.Running, sid) })
	}
	// asIssue makes c the organisation's code Issue card it stands for.
	asIssue := func(c *board.Card) error {
		c.Origin, c.Project = "org:index", &board.Project{ProjectID: "p1", IssueID: c.ID, Repo: "acme/app"}
		return nil
	}

	// ---- 1 and 2: the restart while the executor's turn is under way
	// The organisation's Index starts an Issue's coding task over the cloud.
	// Without one here the card goes to 阿桂 as any other, whose engine
	// starts the task, and is the Issue's before the engine gets to it: to
	// the hands, the workspace and the cancels it is the same card.
	card, err := a.CreateCard(ctx, app.CardInput{Title: "修复登录超时", Body: "超时后要能重试", Assignee: "agui", WorkspaceID: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	waitCardAssigned(t, a, card.ID)
	if _, err := a.Board.Update(card.ID, asIssue); err != nil {
		t.Fatal(err)
	}
	close(issued)
	taskID, task := "", dailyTask{}
	err = waitFor(func() bool {
		for id, x := range dailyTasks() {
			if x.State == "running" && x.Session != "" && running(x.Session) {
				taskID, task = id, x
				return true
			}
		}
		return false
	}, time.Minute)
	if err != nil {
		c, _ := a.Board.Get(card.ID)
		b, _ := json.Marshal(c)
		conv, _ := a.BotConversation(self, "agui")
		logRaw, _ := os.ReadFile(runLog)
		err = fmt.Errorf("%w; card %s; conversation %+v; model %d requests; daily's tasks %+v; codex log %s", err, b, conv.Messages, len(model.Requests()), dailyTasks(), logRaw)
	} else {
		c, _ := a.Board.Get(card.ID)
		if c.Hand == nil || len(c.Hand.Executors) != 1 || c.Hand.Executors[0].SessionID != task.Session || owner(a, w.ID, e2ePlugin) != nil {
			err = fmt.Errorf("card %+v", c.Hand)
		}
	}
	r.step("阿桂拿到组织 Issue 的卡片，用 code_task 在组织工作区里起了执行者，这一轮正在跑", err, taskID+" → "+task.Session)
	if err != nil {
		return
	}
	// cleared waits for the cancel to be done, or refused again and again.
	cleared := func(from int) error {
		var bad []string
		done := func() bool { x, ok := dailyTasks()[taskID]; return ok && x.State == "failed" && !x.Cancelling }
		err := waitFor(func() bool { bad = refusals(from, taskID); return len(bad) >= 3 || done() }, time.Minute)
		if err != nil || len(bad) > 0 {
			return fmt.Errorf("cleared %t, %d refusals %s", done(), len(bad), strings.Join(bad, " "))
		}
		return nil
	}
	a.Close()
	from := logged()
	if x := dailyTasks()[taskID]; x.State != "running" {
		t.Fatalf("the daily plugin stopped with the task %+v", x)
	}
	a = start()
	err = cleared(from)
	r.step("Alcove 在这一轮跑到一半时重启，会话已经不在跑、卡片的手换过：daily 的取消一次成功，Cancelling 清掉，日志里没有一次被拒", err,
		fmt.Sprintf("%+v", dailyTasks()[taskID]))

	// ---- 4 and 5: the other way round, on a second card, the only one
	// 阿桂 holds in the workspace from here on
	if _, err := a.Board.Update(card.ID, func(c *board.Card) error { c.State, c.Hand = board.Done, nil; return nil }); err != nil {
		t.Fatal(err)
	}
	// (the engine has it already: nothing but this test drives it).
	live := board.Card{ID: "issue-8", Title: "登录页报错", Assignee: "agui", Home: self, State: board.Running, Delivered: true, WorkspaceID: w.ID}
	asIssue(&live)
	if _, err := a.Board.Put(live); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SandboxOpen(ctx, "agui", live.ID, self, "仓库在这台", app.HandNeeds{Executors: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	cancelAs := func(plugin, sid string) error {
		_, err := a.Sidecars.Services.CancelSession(ctx, plugin, w.ID, sid)
		return err
	}
	launch := func(id string) string {
		t.Helper()
		res, err := a.CardTaskStart(ctx, "agui", live.ID, app.CardTaskRequest{Executor: "codex", Title: id, Brief: "修复登录超时", TaskID: id})
		if err == nil {
			err = waitFor(func() bool { return running(res.SessionID) }, 20*time.Second)
		}
		if err != nil {
			t.Fatalf("starting %s: %v", id, err)
		}
		return res.SessionID
	}
	setCard := func(state string, hand *board.Hand) {
		t.Helper()
		if _, err := a.Board.Update(live.ID, func(c *board.Card) error { c.State, c.Hand = state, hand; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	sid := launch("keep-1")
	opened, _ := a.Board.Get(live.ID)

	// What the card says right after a restart: a hand here, with an
	// executor no hand here has.
	never := strings.TrimSuffix(sid, "keep-1") + "gone-1"
	stale := *opened.Hand
	stale.Executors = []board.HandExec{{WorkspaceID: w.ID, SessionID: never, Executor: "codex"}}
	setCard(board.Running, &stale)
	err = cancelAs(dailyPlugin, never)
	r.step("卡片上记着的执行者，这台设备的手里已经没有（刚重启、主机还没发现手没了）：取消当作完成，不再报「没有执行者」", err, never)

	err = cancelAs("@test/other", sid)
	if errors.Is(err, sidecar.ErrNotPermitted) && running(sid) {
		err = nil
	} else {
		err = fmt.Errorf("answered %v, running %t", err, running(sid))
	}
	setCard(board.Done, nil)
	got := cancelAs(dailyPlugin, sid)
	if err == nil && (!errors.Is(got, sidecar.ErrNotPermitted) || !running(sid)) {
		err = fmt.Errorf("the bot no longer holds the card: answered %v, running %t", got, running(sid))
	}
	r.step("反向：执行者还在跑——不相干的插件来取消、或阿桂在这个工作区已经不持有卡片时来取消，都照旧拒绝，执行者继续跑", err, fmt.Sprint(got))

	setCard(board.Running, nil)
	err = cancelAs(dailyPlugin, sid)
	if err == nil {
		err = waitFor(func() bool { return !running(sid) }, 10*time.Second)
	}
	r.step("执行者还在跑、阿桂持有卡片、只是手的名单里没有它了：取消真的把它停下", err, sid)

	setCard(board.Done, nil)
	err = cancelAs(dailyPlugin, sid)
	if other := cancelAs("@test/other", sid); err == nil && !errors.Is(other, sidecar.ErrNotPermitted) {
		err = fmt.Errorf("another plugin was answered %v", other)
	}
	r.step("同一个会话停下以后，阿桂不再持有卡片也能取消成功；不相干的插件仍然被拒", err, "")

	// ---- 3: a record stuck from before the fix, its card ended above
	a.Close()
	if err := os.WriteFile(a.Layout.TaskGrants(), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	raw, _ := os.ReadFile(stateFile)
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	saved["tasks"].(map[string]any)[taskID].(map[string]any)["cancelling"] = true
	raw, _ = json.Marshal(saved)
	if err := os.WriteFile(stateFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	from = logged()
	a = start()
	err = cleared(from)
	r.step("早先留下的 Cancelling 记录，卡片已结束、授权记录也没了：下次启动一次清掉", err, fmt.Sprintf("%+v", dailyTasks()[taskID]))
}

//go:build e2e

// A bot's follow-up to its executor must still get there after the card's
// hand went, replayed from the real one of 2026-12-21: 阿桂 delivered an
// organisation code Issue and its card waited on the organisation's
// review, Alcove restarted to update meanwhile (the hand went with it, the
// card kept waiting), and 要求修改 in the chat brought 阿桂 back to the
// same executor with task.input. The daily plugin's session.prompt was
// refused ("workspace … does not belong to @precinct/daily"), so the
// executor never saw the change request while the card said 进行中.
//
// The app, the daily plugin and the hands are real; the follow-up is sent
// as the daily plugin sends it (session.prompt), the executor is the fake
// runtime registered as codex, and the workspace belongs to the fake
// plugin, as the organisation's does to @precinct/cloister.
//
// Ways this can fail, each a row of the report:
//  1. After the restart the follow-up is still refused, so the executor
//     never gets the change request.
//  2. The hand opens again but starts another session instead of taking
//     the same executor back: its worktree and what it did are lost.
//  3. The hand opens without that executor, so its turn's end and the
//     delivery after it have no way back to the card.
//  4. The fix lets too much through: another plugin, or the bot once it no
//     longer holds the card, gets a follow-up into the session.
//  5. With two cards of the bot in one workspace (as 阿桂's Issues share
//     the organisation's), the other card's hand opens.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-rework-restart.md.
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

func TestBotReworkAfterRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hands of bots need Seatbelt or bubblewrap")
	}
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "卡片等组织评审时 Alcove 重启过：要求修改仍送到原来的执行者，手为这张卡片重新打开", file: "bot-rework-restart.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotReworkAfterRestart$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。Alcove、daily 插件和手是真的；返工意见按 daily 插件的做法用 session.prompt 发；执行者是登记为 codex 的假运行时进程，工作区归 e2e 假插件所有（等同组织工作区）。",
			runtime.GOOS, runtime.GOARCH, filepath.Base(src), time.Now().UTC().Format(time.RFC3339)))
	}()

	// The brain never gets a turn here: the test drives the cards.
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	model.Respond = func([]byte) (*fakemodel.ToolCall, string) { return nil, "好" }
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

	// The same device across the restart: one data folder, one set of secrets.
	pub, priv, _ := ed25519.GenerateKey(nil)
	dataDir := filepath.Join(work, "data")
	cfg := testConfig(t, work, app.Config{DataDir: dataDir, MeshListenAddr: "-", BotRetry: time.Second, TrustedKeys: []ed25519.PublicKey{pub},
		Secrets: &memSecrets{m: map[string][]byte{}}, SidecarUI: &recorder{ui: map[string]sidecar.Contribution{}},
		Answerer: &scriptedAnswerer{outcome: alrt.AllowedOnce}, Inbox: (&inboxView{items: map[string]map[string]any{}}).post})
	hookFile := filepath.Join(work, "hook.json")
	hook, _ := json.Marshal(map[string]any{"env": map[string]string{"DEEPSEEK_API_KEY": "sk-org", "DEEPSEEK_BASE_URL": model.URL},
		"provider": map[string]string{"route": "deepseek-official", "model": "deepseek-v4-flash"}})
	os.WriteFile(hookFile, hook, 0o600)
	// A turn ends soon: the executor delivered and went idle before the restart.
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
			Env: []string{"FAKE_RUNTIME_LOG=" + runLog, "FAKE_RUNTIME_BUSY_MS=300", "FAKE_RUNTIME_STATUS=1", "FAKE_RUNTIME_BRIDGE=1"}}); err != nil {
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
	if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-rework", ""); err != nil {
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
		Hands: bots.Hands{Executors: []string{"codex"}, Devices: "home", Workspaces: "ask"}}, "---\nname: 阿桂\n---\n你是阿桂。"); err != nil {
		t.Fatal(err)
	}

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

	prompts := func(sid string) int {
		raw, _ := os.ReadFile(runLog)
		n := 0
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, "prompt "+sid+" ") {
				n++
			}
		}
		return n
	}
	cwds := func(sid string) []string {
		raw, _ := os.ReadFile(runLog)
		var out []string
		for _, l := range strings.Split(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(l, "cwd "+sid+" "); ok {
				out = append(out, rest)
			}
		}
		return out
	}
	refused := func() []string {
		raw, _ := os.ReadFile(pluginLog)
		var out []string
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.Contains(l, "does not belong to "+dailyPlugin) {
				out = append(out, l)
			}
		}
		return out
	}
	hand := func(id string) *board.Hand { c, _ := a.Board.Get(id); return c.Hand }
	handSessions := func(h *board.Hand) []string {
		if h == nil {
			return nil
		}
		var out []string
		for _, e := range h.Executors {
			out = append(out, e.SessionID)
		}
		return out
	}
	grants := func() int {
		raw, _ := os.ReadFile(a.Layout.TaskGrants())
		var gs []struct {
			Plugin string `json:"plugin"`
		}
		json.Unmarshal(raw, &gs)
		return len(slices.DeleteFunc(gs, func(g struct {
			Plugin string `json:"plugin"`
		}) bool {
			return !strings.HasPrefix(g.Plugin, "hand:")
		}))
	}

	// Two of 阿桂's organisation code Issues in the one workspace, each
	// delivered by its executor and waiting on the organisation's review
	// (the engine has them already: nothing but this test drives them).
	ids := []string{"issue-41", "issue-42"}
	sids := map[string]string{}
	for i, id := range ids {
		c := board.Card{ID: id, Title: fmt.Sprintf("组织 Issue %d", i+1), Assignee: "agui", Home: self, State: board.Running, Delivered: true, WorkspaceID: w.ID,
			Origin: "org:index", Project: &board.Project{ProjectID: "p1", IssueID: id, Repo: "acme/app"}}
		if _, err := a.Board.Put(c); err != nil {
			t.Fatal(err)
		}
		if _, err := a.SandboxOpen(ctx, "agui", id, self, "仓库在这台", app.HandNeeds{Executors: []string{"codex"}}); err != nil {
			t.Fatal(err)
		}
		res, err := a.CardTaskStart(ctx, "agui", id, app.CardTaskRequest{Executor: "codex", Title: "实现", Brief: "照方案改", TaskID: "code-" + id + "-owner", Worktree: "code-" + id})
		if err == nil {
			err = waitFor(func() bool { return prompts(res.SessionID) == 1 }, 20*time.Second)
		}
		if err != nil {
			t.Fatalf("starting %s's executor: %v", id, err)
		}
		sids[id] = res.SessionID
	}
	for _, id := range ids {
		if _, err := a.Board.Update(id, func(c *board.Card) error { c.State, c.Review = board.Waiting, true; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	a = start()
	err = waitFor(func() bool { return hand(ids[0]) == nil && hand(ids[1]) == nil }, time.Minute)
	if err == nil {
		for _, id := range ids {
			if c, _ := a.Board.Get(id); c.State != board.Waiting || !c.Review {
				err = fmt.Errorf("card %s is %s (review %t) after the restart", id, c.State, c.Review)
			}
		}
	}
	r.step("两张组织 Issue 卡片交付后等组织评审，Alcove 重启：两张卡片的手都没了，卡片仍在等评审", err, fmt.Sprintf("%v", sids))
	if err != nil {
		return
	}

	// 1, 2, 3 and 5: 要求修改 on the second card.
	grantsBefore, from := grants(), len(refused())
	_, err = a.Sidecars.Services.PromptSession(ctx, dailyPlugin, w.ID, sids[ids[1]], "要求修改：重试间隔改成 2 秒")
	if err == nil {
		err = waitFor(func() bool { return prompts(sids[ids[1]]) == 2 }, 30*time.Second)
	}
	if err == nil && len(refused()) > from {
		err = fmt.Errorf("refused: %v", refused()[from:])
	}
	r.step("要求修改：daily 插件按原来的会话发返工意见，送到了原来的执行者（同一个会话收到第 2 条），日志里没有一次被拒", err,
		fmt.Sprintf("%d 条被拒", len(refused())-from))
	err = nil
	if d := cwds(sids[ids[1]]); len(d) != 2 || d[0] != d[1] {
		err = fmt.Errorf("the executor ran in %v", d)
	}
	if err == nil && grants() != grantsBefore {
		err = fmt.Errorf("the hands hold %d grants, %d before: another session started", grants(), grantsBefore)
	}
	got := handSessions(hand(ids[1]))
	if err == nil && !slices.Equal(got, []string{sids[ids[1]]}) {
		err = fmt.Errorf("the second card's hand has executors %v, want %s", got, sids[ids[1]])
	}
	r.step("手为这张卡片重新打开，接回的是原来的会话、在原来的 worktree 里（授权记录没有多出一条），手的执行者名单里有它，回合结束和交付都能回到卡片", err, strings.Join(got, ","))
	err = nil
	if hand(ids[0]) != nil {
		err = fmt.Errorf("the first card got a hand %+v", hand(ids[0]))
	}
	r.step("同一个工作区里阿桂的另一张卡片没有被打开手", err, "")

	// 4: what must still be refused, on the first card's executor.
	_, other := a.Sidecars.Services.PromptSession(ctx, "@test/other", w.ID, sids[ids[0]], "插一句")
	err = nil
	if !errors.Is(other, sidecar.ErrNotPermitted) || hand(ids[0]) != nil || prompts(sids[ids[0]]) != 1 {
		err = fmt.Errorf("another plugin was answered %v; hand %+v; %d prompts", other, hand(ids[0]), prompts(sids[ids[0]]))
	}
	r.step("反向：不相干的插件往这个会话发消息，照旧拒绝，不打开手", err, fmt.Sprint(other))
	if _, err := a.Board.Update(ids[0], func(c *board.Card) error { c.State = board.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	_, ended := a.Sidecars.Services.PromptSession(ctx, dailyPlugin, w.ID, sids[ids[0]], "再改一下")
	err = nil
	if !errors.Is(ended, sidecar.ErrNotPermitted) || hand(ids[0]) != nil || prompts(sids[ids[0]]) != 1 {
		err = fmt.Errorf("the ended card's executor was answered %v; hand %+v; %d prompts", ended, hand(ids[0]), prompts(sids[ids[0]]))
	}
	r.step("反向：卡片已经结束，阿桂再往原来的执行者发消息被拒，不打开手", err, fmt.Sprint(ended))
}

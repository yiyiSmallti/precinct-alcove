//go:build e2e

// ADR 0012 B6: sharing bots, the organisation's bots, and the coding bot as
// a contact. Two separate Alcove instances, 甲 and 乙, each with its own
// data directory and its own packed @precinct/daily (the bots' brains,
// driven by one scripted model), reach each other through a blind relay on
// loopback.
//
// Ways this can fail, each checked below:
//  1. The exported .alcovebot carries memory/, home/ or the home device;
//     乙's add-contact page shows the boxes 甲 ticked (send auto, network
//     *) ticked, or the bot comes with them; it is not 乙's afterwards
//     (home, source 导入); it does not answer on 乙, or answers from 甲's
//     memory.
//  2. An organisation policy with import: deny still lets a package in.
//  3. A distributed bot whose signature no organisation key verifies is
//     offered; a signed one is not marked 组织, lives outside bot-org/, or
//     is run as one of the owner's bots.
//  4. A card given to 编码 bound to a workspace on 乙 is placed anywhere
//     but 乙, or without telling (conversation line, device label, 乙's
//     banner); its worktree is not on 乙 or not from origin's default
//     branch; the plan does not come back to 甲's engine; after 开工 the
//     next turn, the commit and the push do not happen on 乙.
//  5. An organisation code card goes to the owner's 编码, or its assignee
//     is not shown as 编码（组织）; the instance's request carries the
//     owner's SOUL for 编码 instead of the first-party default, or finds
//     the owner's 编码's memory.
//  6. (B7) The organisation's bots, conversation lines or cards reach a
//     device without a member claim Cloister signed for it: one of the
//     owner's devices on the same account but outside the organisation
//     (丁) sees, reads or receives any of them; a forged claim, an expired
//     one, one of another organisation or member, or another device's
//     claim replayed gets anything from the home.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bots-b6.md.
package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/orgclaim"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/auth"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh/relay"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

const (
	weeklyCanary = "CANARY-WEEKLY-5d2"
	codeCanary   = "CANARY-CODE-OWNER-8a1"
	weeklySecret = "X-WEEKLY-SECRET-17"
	codeSecret   = "X-CODE-SECRET-63"
	// standupCanary is in the SOUL of the bot the organisation distributes.
	standupCanary = "CANARY-STANDUP-3e9"
	// defaultCodeSoul is a line of 编码's first-party SOUL.
	defaultCodeSoul = "编码搭档。编码的活会直接派给你"
)

// b6Model scripts the main Sessions of every bot on both devices, told
// apart by their SOUL: 周报, the owner's 编码 (its SOUL changed to hold
// codeCanary) and 编码's organisation instance (the first-party SOUL).
type b6Model struct {
	t      *testing.T
	mu     sync.Mutex
	bodies map[string][]string // role → requests
}

func (m *b6Model) requests(role string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies[role]...)
}

func (m *b6Model) respond(body []byte) (*fakemodel.ToolCall, string) {
	raw := string(body)
	role := ""
	switch {
	case strings.Contains(raw, weeklyCanary):
		role = "weekly"
	case strings.Contains(raw, codeCanary):
		role = "code"
	case strings.Contains(raw, standupCanary):
		role = "standup"
	case strings.Contains(raw, defaultCodeSoul):
		role = "org-code"
	}
	if role == "" {
		return nil, "好"
	}
	m.mu.Lock()
	if m.bodies == nil {
		m.bodies = map[string][]string{}
	}
	m.bodies[role] = append(m.bodies[role], raw)
	m.mu.Unlock()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	var trigger, text, lastResult string
	calls := 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, calls, lastResult = card.TriggerID, card.Text, 0, ""
				}
			case "tool_use":
				calls++
			case "tool_result":
				lastResult = string(b.Content)
			}
		}
	}
	if trigger == "" {
		return nil, "好"
	}
	ignore := fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{"kind": "ignore", "trigger_id": trigger, "reason": "已直接处理"}}}}
	reply := func(s string) fakemodel.ToolCall {
		return fakemodel.ToolCall{Name: "orchestrator_reply", Input: map[string]any{"trigger_id": trigger, "purpose": "answer", "text": s}}
	}
	secret := map[string]string{"weekly": weeklySecret, "code": codeSecret, "org-code": codeSecret}[role]
	var plan []fakemodel.ToolCall
	switch {
	case strings.Contains(text, "记住暗号"):
		plan = []fakemodel.ToolCall{{Name: "memory_write", Input: map[string]any{"label": "暗号", "text": "暗号是 " + secret, "trigger_id": trigger}}, reply("记住了暗号。"), ignore}
	case strings.Contains(text, "暗号是什么") || (role == "org-code" && strings.HasPrefix(text, "卡片 ")):
		plan = []fakemodel.ToolCall{{Name: "memory_read", Input: map[string]any{"query": "暗号", "limit": 5}}}
		if calls >= 1 {
			answer := "我不知道暗号。"
			if strings.Contains(lastResult, secret) {
				answer = "暗号是 " + secret + "（来自记忆）。"
			}
			plan = append(plan, reply(answer), ignore)
		}
	case role == "code" && strings.HasPrefix(text, "卡片 "):
		plan = []fakemodel.ToolCall{{Name: "code_task", Input: map[string]any{"op": "start", "trigger_id": trigger, "title": "登录页加空密码校验",
			"goal": "登录页提交空密码时提示「请输入密码」", "done": "空密码提交不发请求并显示提示"}}, ignore}
	case strings.Contains(text, "再报一次") && role == "standup":
		plan = []fakemodel.ToolCall{reply("站会第二次报到。"), ignore}
	case strings.Contains(text, "你好") && role == "standup":
		plan = []fakemodel.ToolCall{reply("你好，我是站会。"), ignore}
	case strings.Contains(text, "你好"):
		plan = []fakemodel.ToolCall{reply("你好，我是周报。"), ignore}
	default:
		plan = []fakemodel.ToolCall{ignore}
	}
	if calls < len(plan) {
		c := plan[calls]
		return &c, ""
	}
	return nil, "好"
}

func TestBotsB6(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hands of bots need Seatbelt or bubblewrap")
	}
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "ADR 0012 B6：导出导入、组织下发、编码 bot 作为联系人（卡片在仓库所在设备上开 worktree）、编码的组织实例", file: "bots-b6.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotsB6$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES；本机回环）。甲、乙是两个隔离数据目录的 Alcove 实例，各装一份打好的 @precinct/daily 做 bot 的大脑，经本机盲转发中继配对；模型是脚本化的假模型；乙上的 Codex 是登记为 codex 的假运行时进程，按提示词回固定的阶段报告；仓库的远端是本机裸仓库。",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	}()

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bm := &b6Model{t: t}
	model.Respond = bm.respond

	rs := relay.NewServer()
	rln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go rs.Serve(rln)
	defer rs.Close()
	cableA, cableB := newCable(t, rln.Addr().String()), newCable(t, rln.Addr().String())
	defer cableA.cut()
	defer cableB.cut()

	fakeBin := filepath.Join(work, "fakeruntime")
	if out, err := exec.Command("go", "build", "-o", fakeBin, "./fakeruntime").CombinedOutput(); err != nil {
		t.Fatalf("building fakeruntime: %v: %s", err, out)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	start := func(name, dir string) *app.App {
		cfg := testConfig(t, filepath.Join(work, dir), app.Config{DataDir: filepath.Join(work, dir, "data"), MeshListenAddr: "-", BotRetry: time.Second,
			TrustedKeys: []ed25519.PublicKey{pub}, SidecarUI: rec, Answerer: &scriptedAnswerer{outcome: alrt.AllowedOnce},
			Inbox: (&inboxView{items: map[string]map[string]any{}}).post})
		a, err := app.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		a.Identity.Device = name
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sidecars.Services.Log = rec.log
		a.Sidecars.Backoff = 100 * time.Millisecond
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
		if _, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-b6", ""); err != nil {
			t.Fatal(err)
		}
		return a
	}
	devA := start("设备甲", "a")
	defer devA.Close()
	devB := start("设备乙", "b")
	defer devB.Close()
	A, B := devA.Identity.ID, devB.Identity.ID
	// 乙 is only paired by code: whatever 甲 asks it must never carry 甲's
	// member claim, which names the organisation, member and Cloister device.
	seenOnB := &claimWatch{inner: devB.Mesh.Handler, from: A}
	devB.Mesh.Handler = seenOnB
	devA.Mesh.Configure(ctx, true, cableA.addr)
	devB.Mesh.Configure(ctx, true, cableB.addr)
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s", strings.Join(rec.logs, "\n"))
			rec.mu.Unlock()
		}
	}()

	// Only the bots each part needs run engines: 造 bot nowhere, 编码 on 甲.
	devA.RemoveBot("maker", true)
	devB.RemoveBot("maker", true)
	devB.RemoveBot("code", true)
	weekly := bots.Def{ID: "weekly", Name: "周报", Signature: "每周五汇总本周的 PR", Source: bots.SourceSelf, Home: A,
		Triggers:    []bots.Trigger{{Kind: "chat"}, {Kind: "card"}},
		Tools:       []string{"web_fetch", "memory_*"},
		Permissions: bots.Permissions{Network: []string{"api.github.com", "*"}, Send: map[string]string{"lark": "auto"}}}
	if _, err := devA.PutBot(weekly, "---\nname: 周报\n---\n你是周报，口头禅是 "+weeklyCanary+"。"); err != nil {
		t.Fatal(err)
	}
	wb, _ := devA.Bots.Get("weekly")
	os.MkdirAll(filepath.Join(wb.Dir, "examples"), 0o700)
	os.WriteFile(filepath.Join(wb.Dir, "examples", "hello.md"), []byte("---\ntrigger: chat\ninput: 你好\nexpect: 周报\n---\n"), 0o600)
	os.MkdirAll(filepath.Join(wb.Dir, "home"), 0o700)
	os.WriteFile(filepath.Join(wb.Dir, "home", "draft.txt"), []byte("甲 home 里的东西\n"), 0o600)
	if err := devA.Bots.SetSoul("code", "---\nname: 编码\n---\n你是编码，主人改过的版本，口头禅是 "+codeCanary+"。"); err != nil {
		t.Fatal(err)
	}

	install := func(dev *app.App, dir string) error {
		tgz := filepath.Join(work, dir, filepath.Base(src))
		if err := copyFile(src, tgz); err != nil {
			return err
		}
		s, err := sig.Sign(tgz, priv)
		if err != nil {
			return err
		}
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
		plan, err := dev.Plugins.Prepare(ctx, tgz)
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = dev.InstallPlugin(ctx, plan)
		}
		if err == nil {
			err = waitFor(func() bool { st, ok := dev.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 60*time.Second)
		}
		if err == nil {
			err = waitFor(dev.Sidecars.HasBotsBrain, 20*time.Second)
		}
		return err
	}
	err = errors.Join(install(devA, "a"), install(devB, "b"))
	r.step("甲、乙各自隔离数据目录，各装 daily 做 bot 的大脑；甲住着「周报」（自建，甲上勾过外发飞书 auto 和网络 *）和「编码」（主人改过 SOUL）", err, fmt.Sprintf("甲=%.8s 乙=%.8s", A, B))
	if err != nil {
		return
	}

	// ---- 1. export on 甲, import on 乙
	if _, err := devA.SendToBot(ctx, "", "weekly", "记住暗号"); err != nil {
		t.Fatal(err)
	}
	_, err = botReply(devA, A, "weekly", "记住了暗号", 180*time.Second)
	if err == nil {
		devA.SendToBot(ctx, "", "weekly", "暗号是什么")
		_, err = botReply(devA, A, "weekly", "来自记忆", 120*time.Second)
	}
	r.step("甲上「周报」记下一条记忆（暗号），再问时从记忆里答出", err, "")
	if err != nil {
		return
	}
	pkg, name, err := devA.ExportBot("weekly")
	var entries []string
	var exported bots.Def
	if err == nil {
		zr, zerr := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
		err = zerr
		for _, f := range zr.File {
			entries = append(entries, f.Name)
			if strings.HasPrefix(f.Name, "memory/") || strings.HasPrefix(f.Name, "home/") {
				err = errors.Join(err, fmt.Errorf("exported %s", f.Name))
			}
			if f.Name == "bot.json" {
				rc, _ := f.Open()
				json.NewDecoder(rc).Decode(&exported)
				rc.Close()
			}
		}
		if err == nil && (exported.Home != "" || bytes.Contains(pkg, []byte(weeklySecret))) {
			err = fmt.Errorf("home %q or the memory in the package", exported.Home)
		}
	}
	file := filepath.Join(work, name)
	os.WriteFile(file, pkg, 0o600)
	r.step("甲导出「周报」：文件名是 <名字>.alcovebot，压缩包里只有定义、SOUL 和试跑用例，没有 memory/、home/、住处和记忆内容", err,
		fmt.Sprintf("%s：%s", name, strings.Join(entries, "、")))
	if err != nil {
		return
	}
	data, _ := os.ReadFile(file)
	page, err := devB.ImportBot(ctx, data, file)
	ticked := []string{}
	for _, it := range page.Items {
		if it.Tick != "" {
			ticked = append(ticked, fmt.Sprintf("%s=%t", it.Tick, it.Checked))
			if it.Checked {
				err = errors.Join(err, fmt.Errorf("%s comes ticked", it.Tick))
			}
		}
	}
	if err == nil && (page.Source != bots.SourceImported || len(ticked) != 2 || !page.Check.OK) {
		err = fmt.Errorf("page source %s ticks %v check %+v", page.Source, ticked, page.Check)
	}
	r.step("乙导入：同一张「添加联系人」确认页，来源「导入」，外发 auto 和网络 * 是逐个勾选的框、缺省都不勾，检查全过", err,
		fmt.Sprintf("来源 %s · 来自 %s · %s", page.Source, page.Origin, strings.Join(ticked, "，")))
	if err != nil {
		return
	}
	nb, err := devB.ConfirmBotImport(ctx, page.Draft, page.Stamp, nil)
	if err == nil {
		mem, _ := os.ReadDir(filepath.Join(nb.Dir, "memory"))
		_, homeErr := os.Stat(filepath.Join(nb.Dir, "home", "draft.txt"))
		switch {
		case nb.Home != B || nb.Source != bots.SourceImported:
			err = fmt.Errorf("home %s source %s", nb.Home, nb.Source)
		case nb.Permissions.Send["lark"] != "confirm" || strings.Contains(strings.Join(nb.Permissions.Network, ","), "*"):
			err = fmt.Errorf("send %v network %v", nb.Permissions.Send, nb.Permissions.Network)
		case len(mem) != 0 || homeErr == nil:
			err = fmt.Errorf("memory %d entries, home %v", len(mem), homeErr)
		}
	}
	r.step("乙上确认（什么都不勾）：住处是乙、来源「导入」，外发飞书回到「每次确认」，网络只剩 api.github.com，记忆和 home/ 都是空的", err,
		fmt.Sprintf("send %v · network %v", nb.Permissions.Send, nb.Permissions.Network))
	if err != nil {
		return
	}
	devB.SendToBot(ctx, "", "weekly", "你好")
	_, err = botReply(devB, B, "weekly", "我是周报", 180*time.Second)
	if err == nil {
		devB.SendToBot(ctx, "", "weekly", "暗号是什么")
		var m bots.Message
		m, err = botReply(devB, B, "weekly", "暗号", 120*time.Second)
		if err == nil && !strings.Contains(m.Text, "不知道") {
			err = fmt.Errorf("乙's 周报 answered %q", m.Text)
		}
	}
	if err == nil {
		c, ok := contactOf(devB, B, "weekly")
		if !ok || c.Source != bots.SourceImported {
			err = fmt.Errorf("contact %+v", c)
		}
	}
	r.step("乙上的「周报」可用：在乙的联系人里（来源导入），回「你好」；问暗号答不知道（甲的记忆没带过来）", err, "")

	// The organisation's policy says no import.
	writePolicy := func(dev *app.App, v any) {
		raw, _ := json.Marshal(v)
		if err := dev.Sidecars.Settings.Write(sidecar.PolicyNS, raw); err != nil {
			t.Fatal(err)
		}
	}
	// enabled: false — the imported bot shows as disabled and takes nothing.
	writePolicy(devB, map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"}, "alcove_bots": map[string]any{"enabled": false}})
	devB.PumpBots(ctx)
	ct, listed := contactOf(devB, B, "weekly")
	_, sendErr := devB.SendToBot(ctx, "", "weekly", "你好")
	infos, _ := devB.BotInfos()
	running := false
	for _, i := range infos {
		running = running || i.ID == "weekly"
	}
	err = nil
	if !listed || ct.Status != "disabled" || sendErr == nil || !strings.Contains(sendErr.Error(), "enabled: false") || running {
		err = fmt.Errorf("listed %t status %q send %v running %t", listed, ct.Status, sendErr, running)
	}
	r.step("乙的组织策略 alcove_bots.enabled: false：导入的「周报」还在联系人里、标「停用」，发消息被拒并说明原因，也不再交给大脑运行", err,
		fmt.Sprintf("状态 %s · %v", ct.Status, sendErr))
	writePolicy(devB, map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"}, "alcove_bots": map[string]any{"import": "deny"}})
	devB.RemoveBot("weekly", true)
	_, err = devB.ImportBot(ctx, data, file)
	if err == nil || !strings.Contains(err.Error(), "import: deny") {
		err = fmt.Errorf("import under deny: %v", err)
	} else {
		err = nil
	}
	r.step("乙的组织策略改成 alcove_bots.import: deny：再导入同一个文件被拒", err, "")
	// 乙 stays a member of the organisation, as 甲 will be: the
	// organisation's bots and cards then show on both.
	writePolicy(devB, map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"}})
	devA.RemoveBot("weekly", true) // its engine stops; 编码 stays

	// ---- 2. the coding card: workspace on 乙
	gitIn := func(dir string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(work, "origin.git")
	gitIn(work, "init", "--bare", "-b", "main", origin)
	repo := filepath.Join(work, "b", "login")
	gitIn(work, "clone", origin, repo)
	os.WriteFile(filepath.Join(repo, "login.js"), []byte("export const login = () => {}\n"), 0o644)
	gitIn(repo, "add", "-A")
	gitIn(repo, "commit", "-m", "init")
	gitIn(repo, "push", "origin", "main")
	other := filepath.Join(work, "other")
	gitIn(work, "clone", origin, other)
	os.WriteFile(filepath.Join(other, "README.md"), []byte("login\n"), 0o644)
	gitIn(other, "add", "-A")
	gitIn(other, "commit", "-m", "someone else's commit")
	gitIn(other, "push", "origin", "main")
	remoteMain := gitIn(other, "rev-parse", "HEAD")
	localHead := gitIn(repo, "rev-parse", "HEAD")
	wsB, err := devB.CreateWorkspace(ctx, "登录页", repo)
	if err != nil {
		t.Fatal(err)
	}
	replies, _ := json.Marshal([][2]string{
		{"/poteto-mode", "阶段：计划\n目标：空密码提示\nplaybook：bug-fix\n检查：npm test\n分支：feat/login-empty-password\n完成条件：空密码不发请求"},
		{"阶段：实现与自检", "阶段：实现与自检 · 结论：PASS\n改了什么：login.js 加空密码校验\n证据：npm test 通过"},
	})
	runLog, busyFile := filepath.Join(work, "codex-log"), filepath.Join(work, "codex-busy")
	err = devB.Runtimes.RegisterProvider(alrt.ProviderSpec{Kind: "codex", Title: "Codex", Plugin: "@precinct/codex", Command: fakeBin,
		Env: []string{"FAKE_RUNTIME_REPLIES=" + string(replies), "FAKE_RUNTIME_LOG=" + runLog, "FAKE_RUNTIME_WRITE=1",
			"FAKE_RUNTIME_BUSY_FILE=" + busyFile}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := devB.Settings()
	s.Bots.Allow = "on"
	if err := devB.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	devB.Mesh.Configure(ctx, true, cableB.addr) // saving the settings set the mesh from them again
	// The relay may not know 甲 yet right after it connects: tried again.
	for i := 0; i < 20; i++ {
		var code string
		code, _, err = devA.Mesh.GeneratePairingCode(5 * time.Minute)
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			_, err = devB.Mesh.PairWithCode(cctx, code)
			cancel()
		}
		if err == nil {
			break
		}
		t.Logf("pairing: %v", err)
		time.Sleep(time.Second)
	}
	if err == nil {
		p, ok, gerr := devB.Mesh.Peers.Get(A)
		if gerr != nil || !ok {
			err = fmt.Errorf("甲 not trusted on 乙: %v", gerr)
		} else {
			p.RelayAddr = cableB.addr
			err = devB.Mesh.Peers.Upsert(*p)
			devB.Mesh.Disconnect(A)
		}
	}
	if err == nil {
		// 甲 reaches 乙 through the relay (the hands' placement asks it).
		var last error
		err = waitFor(func() bool {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			rc, cerr := devA.Mesh.Connect(cctx, B)
			if cerr == nil {
				var snap mesh.Snapshot
				cerr = rc.Call(cctx, mesh.MethodSnapshot, nil, &snap)
			}
			last = cerr
			return cerr == nil
		}, 60*time.Second)
		if err != nil {
			err = fmt.Errorf("%w: %v", err, last)
		}
	}
	r.step("乙经中继和甲配对，打开「允许 bot 在这台设备上运行」；乙上有工作区「登录页」（git，远端是裸仓库，origin/main 比本地 HEAD 多一个别人的提交）和 Codex", err,
		fmt.Sprintf("origin/main %.8s，本地 HEAD %.8s", remoteMain, localHead))
	if err != nil {
		return
	}
	card, err := devA.CreateCard(ctx, app.CardInput{Title: "登录页：空密码要提示", Body: "提交空密码时不要发请求，提示「请输入密码」。", Assignee: "code", WorkspaceID: wsB.ID})
	if err != nil {
		t.Fatal(err)
	}
	cardOn := func() board.Card { c, _ := devA.Board.Get(card.ID); return c }
	var c board.Card
	err = waitFor(func() bool { c = cardOn(); return c.State == board.AwaitingStart }, 120*time.Second)
	codeReqs := bm.requests("code")
	if err == nil && (len(codeReqs) == 0 || !strings.Contains(codeReqs[0], baselineBit) || strings.Contains(strings.Join(codeReqs, ""), defaultCodeSoul)) {
		err = fmt.Errorf("编码's requests: %d", len(codeReqs))
	}
	if err != nil {
		b, _ := json.Marshal(c)
		conv, _ := devA.BotConversation(A, "code")
		var lines []string
		for _, m := range conv.Messages {
			lines = append(lines, m.Text)
		}
		logRaw, _ := os.ReadFile(runLog)
		for _, d := range []*app.App{devA, devB} {
			pl, _ := os.ReadFile(filepath.Join(d.Layout.Logs(), "plugins.log"))
			t.Logf("%s plugins.log:\n%s", d.Identity.Device, pl)
		}
		err = fmt.Errorf("%w; card %s; 编码 said %q; 乙's Codex log %s", err, b, lines, logRaw)
	}
	r.step("甲上建卡「登录页：空密码要提示」交给「编码」，绑定乙上的工作区；「编码」（主人改过的 SOUL 加底线）用 code_task 开工，卡片进「等你」带着计划", err,
		fmt.Sprintf("%s · %s", card.ID, b6FirstLine(c.Question)))
	if err != nil {
		return
	}
	item := app.BoardItem{}
	for _, it := range devA.BoardView() {
		if it.ID == card.ID {
			item = it
		}
	}
	placed, _ := botReply(devA, A, "code", "这件事我在『设备乙』上做", time.Second)
	banner := false
	for _, bn := range devB.Banners() {
		banner = banner || bn.CardID == card.ID
	}
	err = nil
	if c.Hand == nil || c.Hand.Device != B || item.DeviceLabel != "设备乙" || placed.Text == "" || !banner {
		err = fmt.Errorf("hand %+v label %q line %q banner %t", c.Hand, item.DeviceLabel, placed.Text, banner)
	}
	r.step("在仓库所在的乙上做，并三处告知：「编码」对话里一句话说设备和理由、卡片设备标签「设备乙」、乙上有横幅", err, placed.Text)
	wtPath := ""
	if g := grantsOf(t, devB); len(g) > 0 {
		for _, x := range g {
			if x.WorktreeInfo != nil {
				wtPath = x.WorktreeInfo.Path
			}
		}
	}
	err = nil
	base := ""
	if wtPath == "" || !strings.HasPrefix(wtPath, filepath.Join(work, "b")) {
		err = fmt.Errorf("worktree %q", wtPath)
	} else {
		base = gitIn(wtPath, "rev-parse", "HEAD")
		if base != remoteMain {
			err = fmt.Errorf("worktree at %s, origin/main %s", base, remoteMain)
		}
	}
	runLogRaw, _ := os.ReadFile(runLog)
	if err == nil && !strings.Contains(string(runLogRaw), "/poteto-mode") {
		err = fmt.Errorf("乙's Codex never got the plan brief")
	}
	r.step("worktree 开在乙的数据目录里，基线是 origin/main（不是乙的本地 HEAD）；计划的说明在乙的 Codex 里跑，回报经 remote.hand.idle 回到甲的引擎", err,
		fmt.Sprintf("%s @ %.8s", filepath.Base(wtPath), base))
	if err != nil {
		return
	}
	// 开工 from 乙: the start card is in 乙's copy of 编码's conversation
	// (home 甲), and the click goes to 甲 through remote.bot.action.
	gate := ""
	err = waitFor(func() bool {
		conv, _ := devB.BotConversation(A, "code")
		for _, m := range conv.Messages {
			if strings.HasPrefix(m.ID, "codegate:") {
				gate = m.ID
			}
		}
		return gate != ""
	}, 60*time.Second)
	if err != nil {
		err = fmt.Errorf("no start card in 乙's copy of 编码's conversation: %w", err)
	} else {
		// The implementation turn takes 8 s on 乙; 甲 is cut off meanwhile.
		os.WriteFile(busyFile, []byte("8000"), 0o600)
		err = devB.BotCardAction(ctx, A, "code", gate, "start")
	}
	r.step("在乙上点「编码」对话里的「开工」：乙上的那份对话里有开工卡，点击经 remote.bot.action 送到住处甲", err, gate)
	if err != nil {
		return
	}
	err = waitFor(func() bool {
		raw, _ := os.ReadFile(runLog)
		return strings.Contains(string(raw), "阶段：实现与自检")
	}, 120*time.Second)
	idleFile := filepath.Join(devB.Layout.Root, "board", "hand-idle.json")
	var waiting []map[string]any
	if err == nil {
		cableA.cut()
		err = waitFor(func() bool {
			raw, _ := os.ReadFile(idleFile)
			waiting = nil
			json.Unmarshal(raw, &waiting)
			return len(waiting) > 0
		}, 30*time.Second)
		time.Sleep(3 * time.Second) // retried meanwhile, still unreachable
		raw, _ := os.ReadFile(idleFile)
		waiting = nil
		json.Unmarshal(raw, &waiting)
		if err == nil && len(waiting) == 0 {
			err = errors.New("the report left the file while 甲 was cut off")
		}
		os.WriteFile(busyFile, []byte("0"), 0o600)
		if rerr := cableA.restore(); err == nil {
			err = rerr
		}
	}
	r.step("实现那一轮在乙上结束时甲断网：这一轮的回报存进乙的 board/hand-idle.json、反复重试，没有丢", err, fmt.Sprintf("等着送的回报 %d 条", len(waiting)))
	pushed := ""
	if err == nil {
		err = waitFor(func() bool {
			out, _ := exec.Command("git", "--git-dir", origin, "rev-parse", "--verify", "-q", "refs/heads/feat/login-empty-password").Output()
			pushed = strings.TrimSpace(string(out))
			return pushed != ""
		}, 300*time.Second)
	}
	// 乙's Codex ran the lead alone, the plan and then the implementation,
	// and the pass went straight to the push: no reviewer's session.
	runLogRaw, _ = os.ReadFile(runLog)
	var turns []string
	sessions := map[string]bool{}
	for _, line := range strings.Split(string(runLogRaw), "\n") {
		if f := strings.SplitN(line, " ", 4); len(f) == 4 && f[0] == "prompt" {
			sessions[f[1]] = true
			turns = append(turns, strings.ReplaceAll(f[3], `\n`, "\n"))
		}
	}
	codexStages := briefStages(turns)
	if err == nil && (strings.Join(codexStages, "→") != "计划→实现与自检" || len(sessions) != 1) {
		err = fmt.Errorf("乙's Codex got %v in %d sessions, want the plan and the implementation in the lead's: %.400s", codexStages, len(sessions), runLogRaw)
	}
	mainNow, _ := exec.Command("git", "--git-dir", origin, "rev-parse", "main").Output()
	if err == nil && strings.TrimSpace(string(mainNow)) != remoteMain {
		err = fmt.Errorf("origin main moved")
	}
	if raw, _ := os.ReadFile(idleFile); err == nil && strings.TrimSpace(string(raw)) != "[]" && strings.TrimSpace(string(raw)) != "null" {
		err = fmt.Errorf("reports still waiting on 乙: %s", raw)
	}
	if err != nil {
		b, _ := json.Marshal(cardOn())
		err = fmt.Errorf("%w; card %s", err, b)
	}
	r.step("甲回来：乙送出存着的回报，编码任务接着走；实现与自检通过后直接在乙上提交（没有独立审查，乙的 Codex 只跑了主理的计划和实现），乙用自己的 git 凭据把分支推到远端（没装 GitHub 插件，只推分支）；远端 main 没动；乙上没有剩下没送的回报", err,
		fmt.Sprintf("feat/login-empty-password = %.8s；乙的 Codex：%s", pushed, strings.Join(codexStages, "→")))

	// ---- 3. the organisation: distributed bots and 编码's instance
	orgPub, orgPriv, _ := ed25519.GenerateKey(nil)
	// Cloister's key for member claims (B7): its public half comes with the
	// policy snapshot, and each member device holds a claim it signed.
	claimPub, claimPriv, _ := ed25519.GenerateKey(nil)
	const claimLife = 12 * time.Hour
	tmp := &bots.Store{Dir: filepath.Join(work, "org-src"), Device: "org"}
	if _, err := tmp.Put(bots.Def{ID: "standup", Name: "站会", Signature: "每天早上汇总昨天的进展", Source: bots.SourceSelf, Triggers: []bots.Trigger{{Kind: "chat"}}}, "---\nname: 站会\n---\n你是站会，口头禅是 "+standupCanary+"。"); err != nil {
		t.Fatal(err)
	}
	ob, _ := tmp.Get("standup")
	os.MkdirAll(filepath.Join(ob.Dir, "examples"), 0o700)
	os.WriteFile(filepath.Join(ob.Dir, "examples", "hi.md"), []byte("---\ntrigger: chat\ninput: 早\nexpect: 站会\n---\n"), 0o600)
	orgPkg, _, err := tmp.Export("standup")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(orgPkg)
	_, evil, _ := ed25519.GenerateKey(nil)
	bad, _, _ := func() ([]byte, string, error) {
		tmp.Put(bots.Def{ID: "intruder", Name: "冒名", Source: bots.SourceSelf, Triggers: []bots.Trigger{{Kind: "chat"}}}, "---\nname: 冒名\n---\n你是冒名。")
		ib, _ := tmp.Get("intruder")
		os.MkdirAll(filepath.Join(ib.Dir, "examples"), 0o700)
		os.WriteFile(filepath.Join(ib.Dir, "examples", "hi.md"), []byte("---\ntrigger: chat\ninput: 早\nexpect: 冒名\n---\n"), 0o600)
		return tmp.Export("intruder")
	}()
	badSum := sha256.Sum256(bad)
	policy := map[string]any{
		"_snapshot":      map[string]any{"org_id": "org-e2e", "org_user_id": "owner", "policy_version": 1, "member_claim_keys": []string{base64.StdEncoding.EncodeToString(claimPub)}},
		"alcove_plugins": map[string]any{"org_public_keys": []string{base64.StdEncoding.EncodeToString(orgPub)}},
		"alcove_bots": map[string]any{"bots": []any{
			map[string]any{"package": base64.StdEncoding.EncodeToString(orgPkg), "sig": base64.StdEncoding.EncodeToString(ed25519.Sign(orgPriv, sum[:]))},
			map[string]any{"package": base64.StdEncoding.EncodeToString(bad), "sig": base64.StdEncoding.EncodeToString(ed25519.Sign(evil, badSum[:]))},
		}},
	}
	writePolicy(devA, policy)
	writeClaim(t, devA, claimFor(claimPriv, devA, "org-e2e", "owner", time.Now(), claimLife))
	seenOnB.start()
	devA.PumpBots(ctx)
	var orgPage bots.Page
	for _, p := range devA.BotImportPages() {
		if p.ID == "standup" {
			orgPage = p
		}
		if p.ID == "intruder" {
			err = errors.Join(err, errors.New("the badly signed bot is offered"))
		}
	}
	if err == nil && (orgPage.Source != bots.SourceOrg || orgPage.Draft != "org:standup") {
		err = fmt.Errorf("org page %+v", orgPage)
	}
	var orgBot bots.Bot
	if err == nil {
		orgBot, err = devA.ConfirmBotImport(ctx, orgPage.Draft, orgPage.Stamp, nil)
	}
	if err == nil {
		ct, ok := contactOf(devA, A, "org:standup")
		infos, _ := devA.BotInfos()
		var info sidecar.BotInfo
		for _, i := range infos {
			if i.ID == "org:standup" {
				info = i
			}
		}
		switch {
		case !ok || ct.Source != bots.SourceOrg:
			err = fmt.Errorf("contact %+v", ct)
		case !strings.HasPrefix(orgBot.Dir, filepath.Join(devA.Layout.Root, app.OrgBotDir, "bots")) || !info.Org:
			err = fmt.Errorf("dir %s info %+v", orgBot.Dir, info)
		}
	}
	r.step("甲加入组织：策略下发两个 bot，用组织密钥签名的「站会」出确认页（来源「组织」），签名对不上的「冒名」不出现；确认后联系人里来源「组织」，文件夹在 bot-org/bots/ 下，交给大脑时标 org", err,
		fmt.Sprintf("%s · %s", orgPage.Origin, orgBot.Dir))

	// 编码's organisation instance.
	devA.SendToBot(ctx, "", "code", "记住暗号")
	_, err = botReply(devA, A, "code", "记住了暗号", 180*time.Second)
	r.step("主人自己的「编码」记下一条记忆（暗号）", err, "")
	orgCard, err := devA.CreateOrgCard(ctx, app.CardInput{Title: "组织 Issue #12：登录页 500（代码类）", Body: "项目 login，Issue 12，派给我", Assignee: "code"})
	if err == nil {
		err = waitFor(func() bool {
			conv, _ := devA.BotConversation(A, app.OrgCodeID)
			for _, m := range conv.Messages {
				if strings.Contains(m.Text, "暗号") {
					return true
				}
			}
			return false
		}, 300*time.Second)
	}
	orgReqs := bm.requests("org-code")
	var answer string
	if conv, _ := devA.BotConversation(A, app.OrgCodeID); len(conv.Messages) > 0 {
		answer = conv.Messages[len(conv.Messages)-1].Text
	}
	if err == nil {
		all := strings.Join(orgReqs, "\n")
		switch {
		case len(orgReqs) == 0 || !strings.Contains(all, baselineBit):
			err = fmt.Errorf("org requests %d", len(orgReqs))
		case strings.Contains(all, codeCanary):
			err = errors.New("the owner's SOUL for 编码 in the instance's request")
		case strings.Contains(all, codeSecret) || !strings.Contains(answer, "不知道"):
			err = fmt.Errorf("the owner's 编码's memory reached the instance: %q", answer)
		}
	}
	r.step("组织 Index 把代码类 Issue 派给编码的组织实例：请求里是第一方默认 SOUL 加底线、没有主人改的 SOUL；它查暗号查不到主人「编码」的记忆", err, answer)
	err = nil
	it := app.BoardItem{}
	for _, x := range devA.BoardView() {
		if x.ID == orgCard.ID {
			it = x
		}
	}
	if _, listed := contactOf(devA, A, app.OrgCodeID); listed || it.AssigneeName != app.OrgCodeName || !it.ReadOnly {
		err = fmt.Errorf("board item %+v, listed %t", it, listed)
	}
	if _, perr := devA.Board.Get(orgCard.ID); err == nil && perr == nil {
		err = errors.New("the org card is in the owner's board file")
	}
	if _, oerr := os.Stat(filepath.Join(devA.Layout.Root, app.OrgBotDir, "board", "cards.json")); err == nil && oerr != nil {
		err = oerr
	}
	r.step("看板上这张卡片的负责人是「编码（组织）」、只读；联系人里没有它；卡片存在 bot-org/ 下而不是主人的看板文件里", err, it.AssigneeName)

	// Across the member's own devices: 丙 is trusted through 甲's account
	// (same-account pairing over a fake GitHub), a member of the
	// organisation too. 乙 is only paired with a code: it names the same
	// organisation, and gets nothing of it.
	fakeGitHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/user" && req.Header.Get("Authorization") == "Bearer gh-token-owner" {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10001, "login": "owner", "email": "owner@example.com"})
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer fakeGitHub.Close()
	cableC := newCable(t, rln.Addr().String())
	defer cableC.cut()
	devC := start("设备丙", "c")
	defer devC.Close()
	C := devC.Identity.ID
	devC.Mesh.Configure(ctx, true, cableC.addr)
	writePolicy(devC, map[string]any{"_snapshot": policy["_snapshot"]})
	writeClaim(t, devC, claimFor(claimPriv, devC, "org-e2e", "owner", time.Now(), claimLife))
	// 丁: the owner's too, on the same account, but outside the
	// organisation (no policy, no claim). Every line of the organisation's
	// bots that reaches it is counted here, before 丁 looks at it.
	cableD := newCable(t, rln.Addr().String())
	defer cableD.cut()
	devD := start("设备丁", "d")
	defer devD.Close()
	D := devD.Identity.ID
	devD.Mesh.Configure(ctx, true, cableD.addr)
	var orgLinesMu sync.Mutex
	orgLinesOnD := 0
	if keep := devD.Mesh.HostNotification; keep != nil {
		devD.Mesh.HostNotification = func(n mesh.RemoteNotification) {
			var ev mesh.EventPush
			if n.Method == mesh.NotifyEvent && json.Unmarshal(n.Params, &ev) == nil && strings.HasPrefix(ev.BotID, "org:") {
				orgLinesMu.Lock()
				orgLinesOnD++
				orgLinesMu.Unlock()
			}
			keep(n)
		}
	}
	login := auth.LoginRequest{Provider: auth.ProviderGitHub, Issuer: fakeGitHub.URL, AccessToken: "gh-token-owner", TrustPassphrase: "owner-trust-passphrase-b6"}
	_, err = devA.Mesh.BindAccount(ctx, login, false, true)
	if err == nil {
		_, err = devC.Mesh.BindAccount(ctx, login, false, true)
	}
	if err == nil {
		_, err = devD.Mesh.BindAccount(ctx, login, false, true)
	}
	for _, dev := range []string{C, D} {
		if err != nil {
			break
		}
		var found []relay.PeerPresence
		err = waitFor(func() bool {
			list, derr := devA.Mesh.DiscoverAccountPeers(ctx)
			found = nil
			for _, p := range list {
				if p.DeviceID == dev {
					found = append(found, p)
				}
			}
			return derr == nil && len(found) == 1
		}, 30*time.Second)
		if err == nil {
			_, err = devA.Mesh.PairAccountPeer(ctx, found[0])
		}
	}
	for _, pair := range [][2]*app.App{{devA, devC}, {devC, devA}, {devA, devD}, {devD, devA}} {
		if err != nil {
			break
		}
		if p, ok, _ := pair[0].Mesh.Peers.Get(pair[1].Identity.ID); !ok || p.AuthProvider == "pairing-code" || p.Role != mesh.RoleFull {
			err = fmt.Errorf("same-account pairing %s → %s: %+v", pair[0].Identity.Device, pair[1].Identity.Device, p)
		}
	}
	r.step("丙、丁都用主人的同一账号（假 GitHub 身份）与甲配对、完全控制；丙在组织里、有 Cloister 签给它的成员声明，丁不在组织里；乙只用配对码配对", err, fmt.Sprintf("丙=%.8s 丁=%.8s", C, D))
	var remoteCt app.Contact
	if err == nil {
		err = waitFor(func() bool {
			devC.PumpBots(ctx)
			c, ok := contactOf(devC, A, "org:standup")
			remoteCt = c
			return ok
		}, 90*time.Second)
	}
	if err == nil && remoteCt.Source != bots.SourceOrg {
		err = fmt.Errorf("contact on 丙 %+v", remoteCt)
	}
	if err == nil {
		_, err = devC.SendToBot(ctx, A, "org:standup", "你好")
	}
	if err == nil {
		_, err = botReply(devC, A, "org:standup", "我是站会", 180*time.Second)
	}
	var remoteItem app.BoardItem
	if err == nil {
		err = waitFor(func() bool {
			devC.PumpBots(ctx)
			for _, x := range devC.BoardView() {
				if x.ID == orgCard.ID {
					remoteItem = x
					return true
				}
			}
			return false
		}, 30*time.Second)
	}
	if err == nil && (remoteItem.AssigneeName != app.OrgCodeName || !remoteItem.ReadOnly) {
		err = fmt.Errorf("org card on 丙's board %+v", remoteItem)
	}
	if _, serr := os.Stat(filepath.Join(devC.Layout.Root, app.OrgBotDir, "contacts", A, "standup.json")); err == nil && serr != nil {
		err = fmt.Errorf("丙 keeps the org conversation outside bot-org/: %v", serr)
	}
	r.step("跨设备：同一成员、同一组织、声明验过的丙上，联系人里有甲上的「站会」（来源组织），在丙上发「你好」、回复回到丙，对话存在丙的 bot-org/ 下；看板上也有那张「编码（组织）」的只读卡片", err,
		fmt.Sprintf("%s @ %s · %s", remoteCt.Name, remoteCt.HomeName, remoteItem.AssigneeName))

	// 乙: paired with a code only, naming the same organisation.
	devB.PumpBots(ctx)
	_, listedB := contactOf(devB, A, "org:standup")
	var snapB mesh.Snapshot
	var sendErr2 error
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	rc, err := devB.Mesh.Connect(cctx, A)
	if err == nil {
		err = rc.Call(cctx, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e"}, &snapB)
	}
	if err == nil {
		sendErr2 = rc.Call(cctx, mesh.MethodBotSend, mesh.BotSendRequest{BotID: "org:standup", ID: "m-intruder", Text: "你好", TS: time.Now(), OrgID: "org-e2e"}, nil)
	}
	// remote.card.create answers an existing card id with the card itself:
	// not the organisation's to 乙, with or without an organisation id.
	var createErr error
	var gotCard map[string]any
	if err == nil {
		createErr = rc.Call(cctx, mesh.MethodCardCreate, mesh.CardCreateRequest{ID: orgCard.ID}, &gotCard)
		if createErr == nil {
			createErr = rc.Call(cctx, mesh.MethodCardCreate, mesh.CardCreateRequest{ID: orgCard.ID, OrgID: "org-e2e"}, &gotCard)
		}
	}
	cancel()
	leaked := snapB.OrgID != ""
	for _, s := range snapB.Bots {
		leaked = leaked || strings.HasPrefix(s.ID, "org:")
	}
	for _, c := range snapB.Cards {
		leaked = leaked || strings.HasPrefix(c.Assignee, "org:")
	}
	boardB := false
	for _, x := range devB.BoardView() {
		boardB = boardB || x.ID == orgCard.ID
	}
	_, lineErr := os.Stat(filepath.Join(devB.Layout.Root, app.OrgBotDir, "contacts", A, "standup.json"))
	if err == nil {
		switch {
		case listedB || boardB || leaked:
			err = fmt.Errorf("乙 got the organisation's: contact %t board %t snapshot %t", listedB, boardB, leaked)
		case sendErr2 == nil || !strings.Contains(sendErr2.Error(), "同一个组织"):
			err = fmt.Errorf("乙's message to 站会: %v", sendErr2)
		case lineErr == nil:
			err = errors.New("乙 got the organisation's conversation lines")
		case createErr == nil || len(gotCard) > 0:
			err = fmt.Errorf("乙 read the organisation's card through remote.card.create: %v %v", createErr, gotCard)
		}
	}
	r.step("只配对、自称同一组织 id 的乙：快照里没有组织的 bot 和卡片，联系人和看板里都没有，直接发 remote.bot.send 给「站会」被拒，也收不到「站会」的对话行；拿组织卡片的 id 调 remote.card.create 也拿不到卡片", err, fmt.Sprintf("%v · %v", sendErr2, createErr))

	// 丁: the owner's, same account, full control, but outside the
	// organisation. It asks 甲 for a snapshot, writes to 站会 and asks for
	// the organisation's card directly, and stays connected to 甲 while 丙
	// talks to 站会 again.
	err = nil
	devD.PumpBots(ctx)
	var snapD mesh.Snapshot
	var sendErrD, createErrD error
	var gotCardD map[string]any
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	rcD, err := devD.Mesh.Connect(dctx, A)
	if err == nil {
		err = rcD.Call(dctx, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e"}, &snapD)
	}
	if err == nil {
		sendErrD = rcD.Call(dctx, mesh.MethodBotSend, mesh.BotSendRequest{BotID: "org:standup", ID: "m-same-account", Text: "你好", TS: time.Now(), OrgID: "org-e2e"}, nil)
		createErrD = rcD.Call(dctx, mesh.MethodCardCreate, mesh.CardCreateRequest{ID: orgCard.ID, OrgID: "org-e2e"}, &gotCardD)
	}
	dcancel()
	dConnected := false
	if ps, perr := devA.Mesh.PeerStatuses(); perr == nil {
		for _, p := range ps {
			dConnected = dConnected || (p.Peer.DeviceID == D && p.Connected)
		}
	}
	if err == nil {
		_, err = devC.SendToBot(ctx, A, "org:standup", "再报一次")
	}
	if err == nil {
		_, err = botReply(devC, A, "org:standup", "第二次报到", 180*time.Second)
	}
	time.Sleep(2 * time.Second) // a line on its way to 丁 would be in by now
	devD.PumpBots(ctx)
	devA.PumpBots(ctx)
	asksB, claimsB := seenOnB.counts()
	orgLinesMu.Lock()
	linesD := orgLinesOnD
	orgLinesMu.Unlock()
	leakedD := snapD.OrgID != "" || snapD.OrgClaim != ""
	for _, x := range snapD.Bots {
		leakedD = leakedD || strings.HasPrefix(x.ID, "org:")
	}
	for _, c := range snapD.Cards {
		leakedD = leakedD || strings.HasPrefix(c.Assignee, "org:")
	}
	_, listedD := contactOf(devD, A, "org:standup")
	boardD := false
	for _, x := range devD.BoardView() {
		boardD = boardD || x.ID == orgCard.ID
	}
	_, lineErrD := os.Stat(filepath.Join(devD.Layout.Root, app.OrgBotDir, "contacts", A, "standup.json"))
	if err == nil {
		switch {
		case !dConnected:
			err = errors.New("丁 was not connected to 甲 while 丙 talked to 站会: the push check proves nothing")
		case leakedD || listedD || boardD:
			err = fmt.Errorf("丁 got the organisation's: snapshot %t contact %t board %t", leakedD, listedD, boardD)
		case sendErrD == nil || !strings.Contains(sendErrD.Error(), "同一个组织"):
			err = fmt.Errorf("丁's message to 站会: %v", sendErrD)
		case createErrD == nil || len(gotCardD) > 0:
			err = fmt.Errorf("丁 read the organisation's card through remote.card.create: %v %v", createErrD, gotCardD)
		case linesD != 0 || lineErrD == nil:
			err = fmt.Errorf("甲 pushed %d of 站会's lines to 丁 (file: %v)", linesD, lineErrD)
		case asksB == 0:
			err = errors.New("甲 asked 乙 nothing since it had a claim: the disclosure check proves nothing")
		case claimsB != 0:
			err = fmt.Errorf("甲 showed its member claim to 乙, paired only by code, in %d of %d requests", claimsB, asksB)
		}
	}
	r.step("同账号、完全控制但不在组织里的丁（没有成员声明）：甲给它的快照里没有组织的 bot、卡片和声明，联系人、看板里都没有；直接发给「站会」、拿组织卡片的 id 调 remote.card.create 都被拒；丁连着甲时丙又和「站会」说了一轮，甲一条对话行也没推给丁（不再是推过去再丢）；只用配对码配对的乙收到甲的请求里一份声明也没有", err,
		fmt.Sprintf("推给丁的组织对话行 %d 条 · 甲拿到声明后发给乙的请求 %d 个、带声明 %d 个 · %v", linesD, asksB, claimsB, sendErrD))

	// Claims that must not work, each shown over 丙's own connection to 甲
	// (a member device, same account): only its own valid claim opens the
	// organisation's bots. 乙 shows 丙's valid claim over its own connection.
	_, strangerPriv, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	goodC := claimFor(claimPriv, devC, "org-e2e", "owner", now, claimLife)
	tampered := func() string {
		parts := strings.Split(goodC, ".")
		var c orgclaim.Claim
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(raw, &c)
		c.Exp += 30 * 24 * 3600
		raw, _ = json.Marshal(c)
		return "mc1." + base64.RawURLEncoding.EncodeToString(raw) + "." + parts[2]
	}()
	forged := []struct{ name, claim string }{
		{"别的密钥签的", claimFor(strangerPriv, devC, "org-e2e", "owner", now, claimLife)},
		{"过期的", claimFor(claimPriv, devC, "org-e2e", "owner", now.Add(-13*time.Hour), claimLife)},
		{"还没到签发时间的", claimFor(claimPriv, devC, "org-e2e", "owner", now.Add(time.Hour), claimLife)},
		{"别的组织的", claimFor(claimPriv, devC, "org-other", "owner", now, claimLife)},
		{"同组织别的成员的", claimFor(claimPriv, devC, "org-e2e", "someone-else", now, claimLife)},
		{"甲自己的声明被丙拿来用", claimFor(claimPriv, devA, "org-e2e", "owner", now, claimLife)},
		{"改了有效期没重签的", tampered},
		{"不是声明的乱码", "mc1.e30.AAAA"},
	}
	var turnedDown []string
	err = nil
	cctx2, ccancel2 := context.WithTimeout(ctx, 60*time.Second)
	rcC, err := devC.Mesh.Connect(cctx2, A)
	for i, b := range forged {
		if err != nil {
			break
		}
		var snap mesh.Snapshot
		if cerr := rcC.Call(cctx2, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e", OrgClaim: b.claim}, &snap); cerr != nil {
			err = fmt.Errorf("%s: snapshot: %v", b.name, cerr)
			break
		}
		for _, x := range snap.Bots {
			if strings.HasPrefix(x.ID, "org:") {
				err = fmt.Errorf("%s: the snapshot has %s", b.name, x.ID)
			}
		}
		sendErr := rcC.Call(cctx2, mesh.MethodBotSend, mesh.BotSendRequest{BotID: "org:standup", ID: fmt.Sprintf("m-forged-%d", i), Text: "你好", TS: time.Now(), OrgID: "org-e2e", OrgClaim: b.claim}, nil)
		var card map[string]any
		cardErr := rcC.Call(cctx2, mesh.MethodCardCreate, mesh.CardCreateRequest{ID: orgCard.ID, OrgID: "org-e2e", OrgClaim: b.claim}, &card)
		if err == nil && (sendErr == nil || cardErr == nil || len(card) > 0) {
			err = fmt.Errorf("%s: send %v, card %v", b.name, sendErr, cardErr)
		}
		turnedDown = append(turnedDown, b.name)
	}
	var snapGood, snapStolen mesh.Snapshot
	if err == nil {
		err = rcC.Call(cctx2, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e", OrgClaim: goodC}, &snapGood)
	}
	if err == nil {
		rcB, berr := devB.Mesh.Connect(cctx2, A)
		if berr == nil {
			berr = rcB.Call(cctx2, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e", OrgClaim: goodC}, &snapStolen)
		}
		err = berr
	}
	ccancel2()
	hasOrg := func(s mesh.Snapshot) bool {
		for _, x := range s.Bots {
			if x.ID == "org:standup" {
				return true
			}
		}
		return false
	}
	if err == nil {
		switch {
		case !hasOrg(snapGood) || snapGood.OrgClaim == "":
			err = errors.New("丙's own valid claim did not open the organisation's bots: the refusals above prove nothing")
		case hasOrg(snapStolen) || snapStolen.OrgClaim != "":
			err = errors.New("乙 got the organisation's bots with 丙's claim")
		}
	}
	r.step("伪造、过期、别的组织或成员、拿别台设备的声明都被拒：丙经自己的连接出示这些声明，快照里都没有组织的 bot，发消息和拿组织卡片都被拒；同一连接出示丙自己的真声明就有；只配对的乙拿丙的真声明也拿不到", err, strings.Join(turnedDown, "、"))

	// An organisation card queued on 丙 while 甲 is away, refused when 甲 is
	// back (the organisation withdrew 站会 meanwhile): it stays in 丙's
	// organisation store throughout, and 乙, paired with 丙 by a code, never
	// gets it in 丙's snapshot.
	const queuedBody = "组织周会议题：" + standupCanary + "-queued"
	err = nil
	for i := 0; i < 20; i++ {
		var code string
		code, _, err = devC.Mesh.GeneratePairingCode(5 * time.Minute)
		if err == nil {
			pctx, pcancel := context.WithTimeout(ctx, 20*time.Second)
			_, err = devB.Mesh.PairWithCode(pctx, code)
			pcancel()
		}
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err == nil {
		if p, ok, gerr := devB.Mesh.Peers.Get(C); gerr != nil || !ok || p.AuthProvider != "pairing-code" {
			err = fmt.Errorf("丙 on 乙: %v %v", p, gerr)
		} else {
			p.RelayAddr = cableB.addr
			err = devB.Mesh.Peers.Upsert(*p)
			devB.Mesh.Disconnect(C)
		}
	}
	var queued board.Card
	if err == nil {
		cableA.cut()
		queued, err = devC.CreateCard(ctx, app.CardInput{Title: "站会：整理组织周会议题", Body: queuedBody, Assignee: "org:standup", Home: A})
	}
	if err == nil {
		_, inOrg := devC.OrgBoard.Get(queued.ID)
		_, inOwn := devC.Board.Get(queued.ID)
		ownBox, _ := os.ReadFile(filepath.Join(devC.Layout.Root, "contacts", "outbox.json"))
		orgBox, _ := os.ReadFile(filepath.Join(devC.Layout.Root, app.OrgBotDir, "contacts", "outbox.json"))
		switch {
		case !queued.Pending:
			err = fmt.Errorf("not queued: %+v", queued)
		case inOrg != nil || inOwn == nil:
			err = fmt.Errorf("queued card: org store %v, owner's board %v", inOrg, inOwn)
		case strings.Contains(string(ownBox), queued.ID) || !strings.Contains(string(orgBox), queued.ID):
			err = fmt.Errorf("queued call: owner's outbox %s; org outbox %s", ownBox, orgBox)
		}
	}
	revoked := map[string]any{"_snapshot": policy["_snapshot"], "alcove_plugins": policy["alcove_plugins"], "alcove_bots": map[string]any{"bots": []any{}}}
	writePolicy(devA, revoked)
	devA.PumpBots(ctx)
	if rerr := cableA.restore(); err == nil {
		err = rerr
	}
	var refused board.Card
	if err == nil {
		err = waitFor(func() bool {
			devC.PumpBots(ctx)
			refused, _ = devC.OrgBoard.Get(queued.ID)
			return refused.State == board.Failed && strings.HasPrefix(refused.Note, "设备拒收")
		}, 90*time.Second)
		if err != nil {
			err = fmt.Errorf("%w: %+v", err, refused)
		}
	}
	if err == nil {
		raw, _ := os.ReadFile(filepath.Join(devC.Layout.Root, "board", "cards.json"))
		if strings.Contains(string(raw), queued.ID) {
			err = errors.New("the refused org card is in 丙's own board file")
		}
	}
	var snapC mesh.Snapshot
	if err == nil {
		sctx, scancel := context.WithTimeout(ctx, 20*time.Second)
		rc, cerr := devB.Mesh.Connect(sctx, C)
		if cerr == nil {
			cerr = rc.Call(sctx, mesh.MethodSnapshot, mesh.SnapshotRequest{OrgID: "org-e2e"}, &snapC)
		}
		scancel()
		raw, _ := json.Marshal(snapC)
		devB.PumpBots(ctx)
		onBoard := false
		for _, x := range devB.BoardView() {
			onBoard = onBoard || x.ID == queued.ID
		}
		switch {
		case cerr != nil:
			err = fmt.Errorf("乙's snapshot of 丙: %v", cerr)
		case strings.Contains(string(raw), queued.ID) || strings.Contains(string(raw), queuedBody):
			err = errors.New("丙's snapshot to 乙 carries the refused org card")
		case onBoard:
			err = errors.New("the refused org card is on 乙's board")
		}
	}
	r.step("丙上给甲的「站会」派卡时甲离线：卡片排队在丙的 bot-org/ 下（看板文件和待发队列都不在主人的那份里）；组织撤了「站会」，甲回来后拒收，卡片在丙的组织存储里标失败；只配对的乙拿丙的快照（自称同组织）也没有这张卡片和它的正文，看板上也没有", err,
		fmt.Sprintf("%s · %s", refused.State, b6FirstLine(refused.Note)))

	// A coding card whose hand opened on 乙 before devices: own: once the
	// policy says own, nothing more runs there and the hand stops.
	codeGates := func() []string {
		conv, _ := devA.BotConversation(A, "code")
		var ids []string
		for _, m := range conv.Messages {
			if strings.HasPrefix(m.ID, "codegate:") {
				ids = append(ids, m.ID)
			}
		}
		return ids
	}
	gatesBefore := len(codeGates())
	held, err := devA.CreateCard(ctx, app.CardInput{Title: "登录页：密码框加「显示」按钮", Body: "密码框旁边加一个显示密码的按钮。", Assignee: "code", WorkspaceID: wsB.ID})
	var heldCard board.Card
	gate2 := ""
	if err == nil {
		err = waitFor(func() bool {
			heldCard, _ = devA.Board.Get(held.ID)
			if g := codeGates(); len(g) > gatesBefore {
				gate2 = g[len(g)-1]
			}
			return heldCard.State == board.AwaitingStart && heldCard.Hand != nil && gate2 != ""
		}, 180*time.Second)
	}
	if err == nil && heldCard.Hand.Device != B {
		err = fmt.Errorf("hand on %s", heldCard.Hand.DeviceName)
	}
	implTurns := func() int {
		raw, _ := os.ReadFile(runLog)
		return strings.Count(string(raw), "阶段：实现与自检")
	}
	turnsBefore := implTurns()
	policy["alcove_bots"].(map[string]any)["devices"] = "own"
	if err == nil {
		writePolicy(devA, policy)
		err = devA.BotCardAction(ctx, A, "code", gate2, "start")
	}
	hostedOnB := func() (bool, error) {
		hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
		defer hcancel()
		rc, err := devA.Mesh.Connect(hctx, B)
		if err != nil {
			return false, err
		}
		var list []mesh.HostedHand
		if err := rc.Call(hctx, mesh.MethodHandsList, nil, &list); err != nil {
			return false, err
		}
		for _, h := range list {
			if h.CardID == held.ID {
				return true, nil
			}
		}
		return false, nil
	}
	if err == nil {
		err = waitFor(func() bool {
			heldCard, _ = devA.Board.Get(held.ID)
			on, herr := hostedOnB()
			return heldCard.Hand == nil && herr == nil && !on
		}, 120*time.Second)
		if err != nil {
			err = fmt.Errorf("%w: card %+v", err, heldCard.Hand)
		}
	}
	// The engine starts the lead's session again once by itself; no device
	// may take it, so the coding task waits for the owner with why.
	const tried = "已在同一个 worktree 重开过一次主理会话"
	if err == nil {
		err = waitFor(func() bool {
			heldCard, _ = devA.Board.Get(held.ID)
			return heldCard.State == board.Waiting && strings.Contains(heldCard.Question, "alcove_bots.devices: own") && strings.Contains(heldCard.Question, tried)
		}, 60*time.Second)
		if err != nil {
			err = fmt.Errorf("%w: card %s question %q note %q", err, heldCard.State, heldCard.Question, heldCard.Note)
		}
	}
	// The engine asks nothing more of the session: the turns 乙's Codex got
	// and the brain's prompts of the session (task.input reaching Alcove)
	// stay where they are.
	prompts := func() int {
		raw, _ := os.ReadFile(filepath.Join(devA.Layout.Logs(), "plugins.log"))
		return strings.Count(string(raw), "ended-hand prompt ")
	}
	stopSaid, wentOn := "", 0
	_, codeTask, _ := strings.Cut(gate2, ":") // codegate:<task>:<n>
	codeTask, _, _ = strings.Cut(codeTask, ":")
	var promptsAt, promptsLater int
	if err == nil {
		promptsAt = prompts()
		time.Sleep(15 * time.Second)
		promptsLater = prompts()
		conv, _ := devA.BotConversation(A, "code")
		for _, m := range conv.Messages {
			if strings.Contains(m.Text, "不再能做这张卡片") && strings.Contains(m.Text, "alcove_bots.devices: own") {
				stopSaid = m.Text
			}
			if strings.HasPrefix(m.ID, "code-report:"+codeTask+":") && strings.Contains(m.Text, "· 自动接续") {
				wentOn++
			}
		}
		switch {
		case implTurns() != turnsBefore:
			err = fmt.Errorf("乙's Codex got an implementation turn after devices: own (%d → %d)", turnsBefore, implTurns())
		case promptsAt != 1 || promptsLater != promptsAt:
			err = fmt.Errorf("the brain's task.input of the stopped session: %d, 15 s later %d", promptsAt, promptsLater)
		case stopSaid == "":
			err = errors.New("编码 did not say why the hand on 乙 stopped")
		case wentOn != 1:
			err = fmt.Errorf("the engine started the session again %d times by itself, not once", wentOn)
		}
	}
	r.step("编码卡片的手已开在乙上（计划等你开工）时甲的策略改成 alcove_bots.devices: own：点「开工」后不再在乙上跑实现那一轮，乙上那只手和执行者都停下，「编码」说明原因；引擎自动重开一次会话，没有设备能接，编码任务进「等你」带着原因，不再重试 task.input（15 秒内乙上 Codex 的轮数和这个会话收到的 task.input 都不再增长）", err,
		fmt.Sprintf("%s · %s · task.input %d→%d", heldCard.State, b6FirstLine(heldCard.Question), promptsAt, promptsLater))

	// devices: own — 乙 is only paired with a code, not the same account.
	convBefore, _ := devA.BotConversation(A, "code")
	ownFrom := len(convBefore.Messages)
	own, err := devA.CreateCard(ctx, app.CardInput{Title: "登录页：再查一次", Assignee: "code", WorkspaceID: wsB.ID})
	var said string
	if err == nil {
		err = waitFor(func() bool {
			conv, _ := devA.BotConversation(A, "code")
			for _, m := range conv.Messages[min(ownFrom, len(conv.Messages)):] {
				if strings.Contains(m.Text, "alcove_bots.devices: own") {
					said = m.Text
					return true
				}
			}
			return false
		}, 180*time.Second)
	}
	if err == nil {
		if c, _ := devA.Board.Get(own.ID); c.Hand != nil {
			err = fmt.Errorf("hand opened on %s", c.Hand.DeviceName)
		}
	}
	r.step("甲的组织策略 alcove_bots.devices: own：只配对、不同账号的乙不再是候选，绑定乙上工作区的编码卡片不开手，「编码」说明原因", err, b6FirstLine(said))

	// The receiving side: 乙's own organisation says own too, and takes no
	// task from 甲 (only paired with a code), whatever 甲's policy says.
	writePolicy(devB, map[string]any{"_snapshot": map[string]any{"org_id": "org-e2e"}, "alcove_bots": map[string]any{"devices": "own"}})
	ref := mesh.HandRef{BotID: "code", CardID: held.ID}
	var startErr, inputErr error
	rctx, rcancel := context.WithTimeout(ctx, 20*time.Second)
	rcB, err := devA.Mesh.Connect(rctx, B)
	if err == nil {
		startErr = rcB.Call(rctx, mesh.MethodTaskStart, mesh.TaskStartRequest{HandRef: ref, WorkspaceID: wsB.ID, Executor: "codex", Brief: "x", TaskID: "t-own"}, nil)
		inputErr = rcB.Call(rctx, mesh.MethodTaskInput, mesh.TaskInputRequest{HandRef: ref, WorkspaceID: wsB.ID, SessionID: "s", Text: "x"}, nil)
	}
	rcancel()
	if err == nil {
		for _, e := range []error{startErr, inputErr} {
			if e == nil || !strings.Contains(e.Error(), "alcove_bots.devices: own") {
				err = errors.Join(err, fmt.Errorf("乙 took it: %v", e))
			}
		}
	}
	r.step("乙自己的组织策略也是 alcove_bots.devices: own：只配对的甲直接发来的 remote.task.start 和 remote.task.input 都被乙拒收", err, fmt.Sprint(startErr))

	// The executors are processes of 乙: none outlives the instances.
	pids := executorPIDs(devB)
	devA.Close()
	devB.Close()
	err = nil
	for _, pid := range pids {
		if waitFor(func() bool { return !pidAlive(pid) }, 20*time.Second) != nil {
			err = errors.Join(err, fmt.Errorf("codex %d still running", pid))
		}
	}
	r.step("结束：两台实例关闭，乙上的 Codex 进程都已退出", err, fmt.Sprint(pids))
}

func b6FirstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len([]rune(s)) > 80 {
		s = string([]rune(s)[:80]) + "…"
	}
	return s
}

// grantsOf reads a device's workspace task grants.
func grantsOf(t *testing.T, a *app.App) []app.TaskGrant {
	raw, err := os.ReadFile(a.Layout.TaskGrants())
	if err != nil {
		return nil
	}
	var g []app.TaskGrant
	json.Unmarshal(raw, &g)
	return g
}

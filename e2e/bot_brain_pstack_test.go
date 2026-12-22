//go:build e2e

// A bot that gives out coding work thinks with pstack too (ADR 0011 决定 7,
// as its executors do): the owner can ask 阿桂 for /poteto-mode. pstack's
// own profile is personal, and a bot's brain runs in the daily one, so
// before this the brain had none of it.
//
// One Alcove on a real Index runtime and a scripted model. A test plugin
// with the daily profile plays the bots' brain: runtime.ensure in a bot's
// folder, then session.prompt with "/poteto-mode …", as daily does. A signed
// @precinct/pstack package with a poteto-mode skill is installed the way the
// market installs it, beside a personal-only plugin with a skill of its own.
//
// Ways this can fail, each checked below:
//  1. 阿桂 (hands.executors, assign code) gets no pstack: /poteto-mode
//     reaches the model as bare text, without poteto-mode's body.
//  2. The brain is handed pstack's folder but, sealed off from Alcove's
//     data folder (bot memory), may not read it: Index silently skips it.
//  3. An older bot.json that lets a bot give 编码 cards (assign code, no
//     executors) still counts, though bots no longer hand work to each other.
//  4. In an organisation, 编码's organisation instance gets none.
//  5. A bot that gives out no coding work gets pstack, or the skills of
//     another plugin (the personal-only one) come along with it.
//  6. A brain already running keeps its old skills after its bot is given
//     executors.
//  7. pstack Incomplete or not installed: the brain still gets it, or does
//     not start.
//
// Writes e2e/report/bot-brain-pstack.md.
package e2e

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakeopenai"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

const potetoMarker = "POTETO-BODY-7f3a"

func TestBotBrainPstack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the brain fixture is a Node sidecar over Unix sockets")
	}
	ctx, work := standaloneStoreContext(t), shortTemp(t)
	pub, key, err := ed25519.GenerateKey(nil)
	standaloneStoreMust(t, err)
	log := filepath.Join(work, "sidecar.log")
	t.Setenv("MCPE2E_SIDECAR_LOG", log)
	a := testApp(t, work, app.Config{TrustedKeys: []ed25519.PublicKey{pub}, MeshListenAddr: "-"})
	defer a.Close()
	standaloneStoreMust(t, a.Start(ctx))
	model, err := fakeopenai.Start()
	standaloneStoreMust(t, err)
	defer model.Close()
	_, err = a.Creds.AddCustom("fixture", model.URL+"/v1", "openai-completions", "fixture", "fixture-model")
	standaloneStoreMust(t, err)
	r := &report{t: t, title: "派编码活的 bot 大脑也带 pstack：阿桂、只派给编码的、组织的编码；不派编码活的、pstack 缺失或不完整时不带", file: "bot-brain-pstack.md"}
	defer r.write(fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotBrainPstack$' -count=1 -v`（需要 ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。真实 Index 运行时加脚本模型；daily 档的测试插件照 daily 的做法在 bot 文件夹里 runtime.ensure 起大脑、session.prompt 发「/poteto-mode …」；@precinct/pstack 是带 poteto-mode 技能的签名包，按市场的安装流程装上，旁边还装了一个只给个人工作区、自带技能的插件。",
		runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))

	install := func(tgz string) {
		t.Helper()
		plan, err := a.PreparePlugin(ctx, tgz)
		standaloneStoreMust(t, err)
		if !plan.OK() {
			t.Fatalf("prepare %s: %v", filepath.Base(tgz), plan.Problems)
		}
		_, err = a.InstallPlugin(ctx, plan)
		standaloneStoreMust(t, err)
	}
	install(skillPack(t, work, key, "@precinct/pstack", "0.1.1", "poteto-mode", "# Poteto mode\n\n"+potetoMarker+"：先复述目标和最小计划。"))
	install(skillPack(t, work, key, "@precinct/alcove-e2e-notes", "1.0.0", "notes-only", "# 笔记\n\n只给个人工作区。"))
	install(mcpPack(t, work, key, filepath.Join(work, "mcp.log"), mcpArchive{alcove: map[string]any{"profiles": []string{"daily"}, "capabilities": []string{"background"}}}))
	line, err := waitLog(log, func(m map[string]any) bool { return m["port"] != nil })
	standaloneStoreMust(t, err)
	url := fmt.Sprintf("http://127.0.0.1:%v", line["port"])
	recs, err := a.Plugins.List()
	standaloneStoreMust(t, err)
	pstackSkills := ""
	for _, rec := range recs {
		if rec.Name == "@precinct/pstack" {
			pstackSkills, err = filepath.Abs(filepath.Join(a.Plugins.PackageDir(rec), "skills"))
			standaloneStoreMust(t, err)
		}
	}
	if pstackSkills == "" {
		t.Fatal("@precinct/pstack is not installed")
	}
	r.step("装上签名的 @precinct/pstack（只启用于 personal）、另一个只给个人工作区的技能插件、daily 档的大脑插件", nil, pstackSkills)

	seeded, _ := a.Bots.List()
	for _, b := range seeded {
		a.RemoveBot(b.ID, true)
	}
	put := func(d bots.Def) bots.Bot {
		t.Helper()
		d.Source, d.Home, d.Triggers = bots.SourceSelf, a.Identity.ID, []bots.Trigger{{Kind: "chat"}, {Kind: "card"}}
		b, err := a.PutBot(d, "---\nname: "+d.Name+"\n---\n你是"+d.Name+"。")
		standaloneStoreMust(t, err)
		return b
	}
	agui := put(bots.Def{ID: "agui", Name: "阿桂", Hands: bots.Hands{Executors: []string{"codex", "pi"}, Devices: "home", Workspaces: "ask"},
		Permissions: bots.Permissions{Assign: []string{"code"}}})
	dispatcher := put(bots.Def{ID: "dispatcher", Name: "派单员", Permissions: bots.Permissions{Assign: []string{"code"}}})
	writerDef := bots.Def{ID: "writer", Name: "写手"}
	writer := put(writerDef)

	// ask starts (or reuses) the brain in dir as the bots' brain does, has
	// it read "/poteto-mode …" and reports the skill folders it started
	// with and whether poteto-mode's body reached the model with the text.
	n := 0
	ask := func(dir string) (skillDirs string, loaded bool, err error) {
		n++
		h, err := mcpHostCall(url, "runtime.ensure", map[string]any{"profile": "daily", "cwd": dir, "kind": "index"})
		if err != nil {
			return "", false, fmt.Errorf("runtime.ensure: %w", err)
		}
		id, _ := h["runtimeId"].(string)
		p := a.Runtimes.ByID(id)
		if p == nil {
			return "", false, fmt.Errorf("no runtime %q", id)
		}
		for _, kv := range p.Spec.Env {
			if v, ok := strings.CutPrefix(kv, "ALCOVE_PLUGIN_SKILL_DIRS="); ok {
				skillDirs = v
			}
		}
		text := fmt.Sprintf("/poteto-mode 修登录页 #%d", n)
		session := fmt.Sprintf("master:pstack-%d", n)
		if _, err := mcpHostCall(url, "session.prompt", map[string]any{"runtimeId": id, "sessionId": session, "text": text, "messageId": fmt.Sprintf("m%d", n), "mode": "queue",
			"agent": map[string]any{"systemPrompt": "你是 bot 的大脑", "model": "default", "tools": []string{}}}); err != nil {
			return skillDirs, false, fmt.Errorf("session.prompt: %w", err)
		}
		if _, err := waitLog(log, func(m map[string]any) bool {
			p, _ := m["params"].(map[string]any)
			return m["notification"] == "onSessionIdle" && p["sessionId"] == session
		}); err != nil {
			return skillDirs, false, err
		}
		seen := false
		for _, body := range model.Bodies() {
			if strings.Contains(body, text) {
				seen = true
				loaded = loaded || strings.Contains(body, `<skill_content name=\"poteto-mode\">`) && strings.Contains(body, potetoMarker)
			}
		}
		if !seen {
			return skillDirs, false, fmt.Errorf("the model never got %q", text)
		}
		return skillDirs, loaded, nil
	}
	want := func(dir string, withPstack bool) (string, error) {
		got, loaded, err := ask(dir)
		detail := fmt.Sprintf("ALCOVE_PLUGIN_SKILL_DIRS=%q · poteto-mode 正文进了模型请求：%v", got, loaded)
		if err != nil {
			return detail, err
		}
		wantDirs := ""
		if withPstack {
			wantDirs = pstackSkills
		}
		if got != wantDirs || loaded != withPstack {
			return detail, fmt.Errorf("want skill folders %q and poteto-mode loaded %v", wantDirs, withPstack)
		}
		return detail, nil
	}

	// 1, 2: 阿桂.
	detail, err := want(agui.Dir, true)
	r.step("阿桂（hands.executors 有 codex、pi，assign 含 code）的大脑拿到 pstack 的技能目录，且只有它；/poteto-mode 带着 poteto-mode 的正文进了模型请求（隔离了记忆的大脑读得到 pstack 包）", err, detail)
	// 3.
	detail, err = want(dispatcher.Dir, false)
	r.step("旧设定里 assign 含 code、没有 hands.executors 的 bot：bot 之间不再转交，大脑没有 pstack", err, detail)
	// 5.
	detail, err = want(writer.Dir, false)
	r.step("不派编码活的 bot 大脑没有 pstack，也没有只给个人工作区的插件技能；/poteto-mode 只是普通文字", err, detail)
	// 6.
	writerDef.Hands = bots.Hands{Executors: []string{"codex"}, Devices: "home", Workspaces: "ask"}
	put(writerDef)
	detail, err = want(writer.Dir, true)
	r.step("给写手加上 hands.executors 后，它空闲的大脑在下一次 runtime.ensure 时换上带 pstack 的", err, detail)

	// 4. A member of an organisation: 编码's instance there.
	standaloneStoreMust(t, a.Sidecars.Settings.Write(sidecar.PolicyNS, json.RawMessage(`{"_snapshot":{"org_id":"acme","org_user_id":"u1"}}`)))
	orgCode := filepath.Join(a.OrgBots.Dir, "code")
	standaloneStoreMust(t, os.MkdirAll(orgCode, 0o700))
	detail, err = want(orgCode, true)
	r.step("组织成员设备上，编码的组织实例（bot-org/bots/code）的大脑同样拿到 pstack", err, detail)

	// 7. pstack Incomplete, then not installed.
	current := filepath.Join(a.Plugins.Dir, "@precinct", "pstack", "current")
	raw, err := os.ReadFile(current)
	standaloneStoreMust(t, err)
	var rec map[string]any
	standaloneStoreMust(t, json.Unmarshal(raw, &rec))
	rec["incomplete"] = true
	raw, _ = json.Marshal(rec)
	standaloneStoreMust(t, os.WriteFile(current, raw, 0o600))
	detail, err = want(agui.Dir, false)
	r.step("pstack 记录为 Incomplete：阿桂的大脑照常起来，没有 pstack", err, detail)
	standaloneStoreMust(t, a.UninstallPlugin(ctx, "@precinct/pstack"))
	detail, err = want(agui.Dir, false)
	r.step("卸掉 pstack：阿桂的大脑照常起来，没有 pstack", err, detail)
}

// skillPack is a signed content-only plugin with one skill of its own,
// enabled for personal workspaces only, as @precinct/pstack is; its skills
// load only on /name.
func skillPack(t *testing.T, work string, key ed25519.PrivateKey, name, version, skill, body string) string {
	t.Helper()
	manifest, err := json.Marshal(map[string]any{"name": name, "version": version, "alcove": map[string]any{
		"protocol": 1, "host": ">=0.1.0", "capabilities": []string{}, "profiles": []string{"personal"}, "skillDirs": []string{"skills"}}})
	standaloneStoreMust(t, err)
	f, err := os.CreateTemp(work, "skills-*.tgz")
	standaloneStoreMust(t, err)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range []struct{ name, body string }{
		{"package.json", string(manifest)},
		{"skills/" + skill + "/SKILL.md", "---\nname: " + skill + "\ndescription: " + skill + " 的做法\ndisable-model-invocation: true\n---\n\n" + body + "\n"},
	} {
		standaloneStoreMust(t, tw.WriteHeader(&tar.Header{Name: "package/" + file.name, Mode: 0o644, Size: int64(len(file.body)), Typeflag: tar.TypeReg}))
		_, err := io.WriteString(tw, file.body)
		standaloneStoreMust(t, err)
	}
	standaloneStoreMust(t, tw.Close())
	standaloneStoreMust(t, gz.Close())
	standaloneStoreMust(t, f.Close())
	signature, err := sig.Sign(f.Name(), key)
	standaloneStoreMust(t, err)
	standaloneStoreMust(t, os.WriteFile(f.Name()+".sig", []byte(signature), 0o600))
	return f.Name()
}

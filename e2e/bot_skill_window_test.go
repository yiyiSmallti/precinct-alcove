//go:build darwin && e2e

// A bot's own 「/」 menu and what a skill does in its conversation, in the
// window: a real daily plugin runs the brains of two bots on a real Index,
// a scripted model answers, and the window is driven the way the owner
// drives it. 阿桂 gives out coding work and gets pstack (a signed package
// with a poteto-mode skill); 写手 gives out none.
//
// Ways this can fail, each checked below:
//  1. 阿桂's box has no 「/」 menu, or it lacks poteto-mode though its brain
//     has it.
//  2. Picking it puts in text the brain does not load the skill by: the
//     model gets /poteto-mode without poteto-mode's words.
//  3. 写手's menu offers poteto-mode, which its brain does not have.
//  4. The conversation does not show that the turn used a skill, loaded
//     by /poteto-mode or read by the brain itself (login-rules, with the
//     engine's skill tool), or shows a skill's words themselves (opened,
//     or never folded).
//  5. A command of the turn that failed opens itself in the conversation,
//     its whole output spread out, where it should be one folded line.
//  6. Opening a skill's line spreads its words out instead of saying
//     where it is.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-skill-window.md, and screenshots into ALCOVE_SCREENS.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const (
	skillAsk    = "修登录页"
	skillBadCmd = "ls /nonexistent-skill-7f3a"
	skillAnswer = "好的，照 poteto-mode 先复述目标。"
	// A skill in 阿桂's own folder, which its brain reads with the engine's
	// skill tool rather than by a `/name`.
	botSkill       = "login-rules"
	botSkillMarker = "LOGIN-RULES-BODY-91c2"
)

// skillModel plays the brains: a turn the owner started with 修登录页 reads
// 阿桂's own login-rules skill, runs one command, which fails (a brain has
// no bash, so Index answers "Unknown tool"), then answers; it notes whether poteto-mode's
// words came with the owner's message.
type skillModel struct {
	mu     sync.Mutex
	loaded bool
	asked  bool
}

func (m *skillModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	var text string
	calls := 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch {
			case b.Type == "tool_use":
				calls++
			case b.Type == "text" && msg.Role == "user":
				if card, ok := candidateCard(b.Text); ok {
					text, calls = card.Text, 0
				}
			}
		}
	}
	if !strings.Contains(text, skillAsk) {
		return nil, "好"
	}
	m.mu.Lock()
	m.asked = true
	m.loaded = m.loaded || strings.Contains(string(body), `<skill_content name=\"poteto-mode\">`) && strings.Contains(string(body), potetoMarker)
	m.mu.Unlock()
	switch calls {
	case 0:
		return &fakemodel.ToolCall{Name: "skill", Input: map[string]any{"name": botSkill}}, ""
	case 1:
		return &fakemodel.ToolCall{Name: "bash", Input: map[string]any{"command": skillBadCmd}}, ""
	}
	return nil, skillAnswer
}

func (m *skillModel) got() (asked, loaded bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asked, m.loaded
}

func TestBotSkillInTheWindow(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "bot 对话的「/」菜单、技能条目和出错命令", file: "bot-skill-window.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s\n\n复现：`go test -tags e2e ./e2e -run '^TestBotSkillInTheWindow$' -count=1 -v`（需要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR、ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。真实 daily 插件在真实 Index 上跑两个 bot 的大脑，脚本模型作答，窗口按主人的操作来点；阿桂派编码活、装了带 poteto-mode 的签名 pstack 测试包，写手不派。",
		runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	sm := &skillModel{}
	model.Respond = sm.respond

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	sh := shell.New(nil)
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI, cfg.Inbox = sh, sh.Inbox
	cfg.ScratchDir = filepath.Join(work, "scratch")
	cfg.BotRetry = time.Second
	a := testApp(t, work, cfg)
	defer a.Close()
	sh.App = a
	a.OnEvent, a.OnRuntimeExit = sh.OnEvent, sh.OnExit
	must(a.Start(ctx))
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
	cr, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-skill", "")
	must(err)
	must(a.SaveSettings(app.Settings{DefaultCredential: cr.ID}))
	home := a.Identity.ID
	seeded, _ := a.Bots.List()
	for _, b := range seeded {
		a.RemoveBot(b.ID, true)
	}
	put := func(d bots.Def) {
		d.Source, d.Home, d.Triggers = bots.SourceSelf, home, []bots.Trigger{{Kind: "chat"}}
		_, err := a.PutBot(d, "---\nname: "+d.Name+"\n---\n你是"+d.Name+"。")
		must(err)
	}
	put(bots.Def{ID: "agui", Name: "阿桂", Signature: "派编码活的", Hands: bots.Hands{Executors: []string{"codex", "pi"}, Devices: "home", Workspaces: "ask"},
		Permissions: bots.Permissions{Assign: []string{"code"}}})
	put(bots.Def{ID: "writer", Name: "写手", Signature: "只写字的"})
	rules := filepath.Join(a.Bots.Dir, "agui", "skills", botSkill)
	must(os.MkdirAll(rules, 0o755))
	must(os.WriteFile(filepath.Join(rules, "SKILL.md"), []byte("---\nname: "+botSkill+"\ndescription: 登录相关的改动怎么做\n---\n"+botSkillMarker+"\n"), 0o644))
	pstack := skillPack(t, work, priv, "@precinct/pstack", "0.1.1", "poteto-mode", "# Poteto mode\n\n"+potetoMarker+"：先复述目标和最小计划。")
	plan, err := a.PreparePlugin(ctx, pstack)
	must(err)
	if !plan.OK() {
		t.Fatalf("pstack: %v", plan.Problems)
	}
	_, err = a.InstallPlugin(ctx, plan)
	must(err)
	must(installSigned(ctx, a, priv, src, work))
	must(waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second))
	must(waitFor(a.Sidecars.HasBotsBrain, 10*time.Second))
	sh.Load()

	tt := ui.NewTester(sh.View, 1280, 900)
	shot := func(name string) {
		tt.Advance(time.Second)
		tt.Frame()
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			if f, err := os.Create(filepath.Join(d, "bot-skill-"+name+".png")); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	has := func(part string) bool {
		return slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, part) })
	}
	see := func(what string, cond func() bool) error {
		if waitFor(func() bool { tt.Advance(50 * time.Millisecond); tt.Frame(); return cond() }, 60*time.Second) != nil {
			return fmt.Errorf("等「%s」超时；界面：%v", what, tt.Texts())
		}
		return nil
	}
	check := func(name string, err error, detail string) {
		t.Helper()
		r.step(name, err, detail)
		if err != nil {
			shot("failed")
			t.FailNow()
		}
	}
	// slash types 「/」 into the open bot's box and waits for its menu to
	// be read: a command or 没有匹配的命令.
	slash := func() error {
		if err := tt.Click("消息"); err != nil {
			return err
		}
		tt.Type("/")
		tt.Frame()
		return see("「/」菜单", func() bool { return has("/poteto-mode") || has("没有匹配的命令") })
	}
	clearBox := func() {
		for range 2 {
			tt.Key(0, ui.KeyBackspace)
		}
		tt.Frame()
	}

	// 1, 2: 阿桂's menu, and what picking from it sends.
	must(see("阿桂", func() bool { return tt.Click("阿桂") == nil }))
	must(see("阿桂的对话", func() bool { return has("在下面给它发消息") }))
	err = slash()
	if err == nil && !has("/poteto-mode") {
		err = fmt.Errorf("阿桂的「/」菜单里没有 /poteto-mode：%v", tt.Texts())
	}
	shot("1-agui-menu")
	check("阿桂（派编码活）的对话框输入「/」，菜单里有 /poteto-mode", err, "")

	err = tt.Click("/poteto-mode")
	tt.Frame()
	if err == nil {
		tt.Type(skillAsk)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		err = see("模型收到这一轮", func() bool { asked, _ := sm.got(); return asked })
	}
	if _, loaded := sm.got(); err == nil && !loaded {
		err = fmt.Errorf("选中菜单后发出去的 /poteto-mode 没让大脑带上 poteto-mode 的正文")
	}
	check("从菜单选 /poteto-mode 填入、接着写「修登录页」发出：大脑这一轮带上了 poteto-mode 的正文", err, "")

	// 4, 5: the turn as the conversation shows it once it is over.
	posted := func() bool {
		conv, _ := a.BotConversation(home, "agui")
		return slices.ContainsFunc(conv.Messages, func(m bots.Message) bool { return m.From == "bot" && strings.Contains(m.Text, skillAnswer) })
	}
	err = see("阿桂的答复", func() bool { return posted() && has(skillAnswer) && !has("正在处理") })
	// What the failed command's opened row shows: its output and the tag
	// beside the command line.
	spread := func() bool { return has("Unknown tool") || has("这条命令失败了") }
	words := func() bool { return has(potetoMarker) || has(botSkillMarker) }
	fold := ""
	for _, x := range tt.Texts() {
		if strings.Contains(x, "用了 2 个技能") {
			fold = x
		}
	}
	switch {
	case err != nil:
	case fold == "":
		err = fmt.Errorf("记录里没有「用了 2 个技能」：%v", tt.Texts())
	case words():
		err = fmt.Errorf("技能正文摊在了记录里")
	case has("用技能：poteto-mode") || has("用技能："+botSkill):
		err = fmt.Errorf("这一组没收起，一步步都摊在记录里：%v", tt.Texts())
	case spread():
		err = fmt.Errorf("出错命令的输出摊在了记录里：%v", tt.Texts())
	}
	shot("2-folded")
	check("这一轮结束后，记录里是一行收起的「用了 2 个技能…」，技能正文和出错命令的输出都没摊开", err, fold)

	err = tt.Click(fold)
	tt.Frame()
	if err == nil {
		err = see("展开的步骤", func() bool { return has("用技能：poteto-mode") && has("用技能："+botSkill) && has("失败") })
	}
	if err == nil && spread() {
		err = fmt.Errorf("点开这一组后，出错的那条命令自己摊开了输出：%v", tt.Texts())
	}
	if err == nil && words() {
		err = fmt.Errorf("技能正文摊在了记录里")
	}
	shot("3-steps")
	check("点开这一组：「用技能：poteto-mode」「用技能：login-rules」各一行，出错的命令一行标着「失败」，都收着", err, "")

	// 6.
	err = tt.Click("用技能：poteto-mode")
	tt.Frame()
	if err == nil {
		err = see("技能那一行展开", func() bool {
			return has("技能目录") && has(filepath.Join("pstack", "0.1.1", "skills", "poteto-mode"))
		})
	}
	if err == nil && words() {
		err = fmt.Errorf("技能一行点开后摊出了正文")
	}
	shot("4-skill-open")
	check("点开 poteto-mode 那一行：写明技能所在目录，不摊正文", err, "")

	err = tt.Click("用技能：" + botSkill)
	tt.Frame()
	if err == nil {
		err = see("login-rules 那一行展开", func() bool { return has(filepath.Join("agui", "skills", botSkill)) })
	}
	if err == nil && words() {
		err = fmt.Errorf("大脑自己读的技能点开后摊出了正文")
	}
	shot("4b-bot-skill-open")
	check("点开大脑自己读的 login-rules 那一行：写明它在阿桂文件夹里的位置，不摊正文", err, "")

	// 3.
	must(see("写手", func() bool { return tt.Click("写手") == nil }))
	must(see("写手的对话", func() bool { return has("在下面给它发消息") }))
	err = slash()
	if err == nil && has("/poteto-mode") {
		err = fmt.Errorf("写手的「/」菜单里有 /poteto-mode")
	}
	shot("5-writer-menu")
	clearBox()
	check("写手（不派编码活）的「/」菜单里没有 /poteto-mode", err, "")
}

//go:build e2e

// Index's identity is one (Charter ADR 0010, phase I1): the daily assistant
// is shown as Index (the SOUL's name, Index's picture), speaks as Alcove's
// SOUL with the baseline after it, and moves the persona it kept before
// (bot/SOUL.md and the 人设与风格 page) into that SOUL on its first start.
// Real Alcove core, real Index runtime and the packed @precinct/daily
// (DOVETAIL_DAILY_TGZ or DOVETAIL_DIR); the model is scripted and keeps
// every request. Writes e2e/report/index-identity.md.
//
// Three data directories as an older Alcove left them:
//   - upgrade: a rewritten bot/SOUL.md with learned habits and a persona on
//     the page, Alcove's SOUL still the default. The old persona must become
//     the SOUL; the sidebar shows its name with Index's picture; the
//     personal main session's request has that SOUL, the baseline and 关于我;
//     the org bot's request has only the default SOUL with that name, the
//     org baseline and no 关于我.
//   - both: the same, with Alcove's SOUL rewritten too. Nothing may be
//     merged: a card asks, and after the pick the other is filed as
//     personal/SOUL.from-daily.md.
//   - preset: bot/SOUL.md a preset as shipped and no page fields. Nothing
//     may move into the SOUL.
//
// Ways this could pass while the product is wrong, and what rules each out:
//   - the persona reaches the prompt from bot/SOUL.md as before, not from
//     Alcove: after the move bot/SOUL.md is gone (renamed) and the request is
//     checked for Alcove's own default text, which bot/SOUL.md never had;
//   - the org bot is given the person's SOUL: its request is searched for a
//     line only the rewritten SOUL has;
//   - 关于我 reaches every request (or none): it is looked for in the
//     personal request and must be absent from the org one;
//   - the sidebar only seems right: the real shell is rendered and its text
//     searched for the SOUL's name and for the old title;
//   - a choice that is silently merged: Alcove's SOUL is compared byte for
//     byte before the click.
package e2e

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/personal"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/host"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

// The old persona of the upgrade: what the person wrote in bot/SOUL.md, the
// habits learned there, and the page's fields.
const (
	oldSoulLine  = "你说话像老派书生，口头禅是「善」。DAILY-OWN-SOUL"
	oldSoulFile  = "# 我的砚台\n\n" + oldSoulLine + "\n\n## 说话方式\n- 引经据典，但不掉书袋。\n\n## 从相处中学到的说话方式\n- 少用感叹号\n"
	oldHostState = `{"persona":{"name":"小砚","call":"老王","tone":"warm"},"soulSeeded":true}`
	aboutMe      = "ABOUT-ME-MARK 我住在杭州"
	alcoveOwn    = "ALCOVE-OWN-SOUL 说话带点京腔"
)

// identityBot is one Alcove with the daily plugin installed over a data
// directory an older version left.
type identityBot struct {
	t     *testing.T
	ctx   context.Context
	a     *app.App
	sh    *shell.Shell
	view  *inboxView
	rec   *recorder
	bot   *moreModel
	data  string
	work  string
	close func()
}

func startIdentityBot(t *testing.T, src string, seed func(data string, a *app.App)) (*identityBot, error) {
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	b := &identityBot{t: t, ctx: ctx, view: &inboxView{items: map[string]map[string]any{}}, rec: &recorder{ui: map[string]sidecar.Contribution{}}, bot: &moreModel{}, data: cfg.DataDir, work: work}
	model.Respond = b.bot.respond
	pub, priv, _ := ed25519.GenerateKey(nil)
	b.sh = shell.New(nil)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = b.rec
	cfg.Inbox = b.view.post
	cfg.SoulChanged, cfg.PluginsChanged = b.sh.SoulChanged, b.sh.PluginsChanged
	b.a = testApp(t, work, cfg)
	b.sh.App = b.a
	b.close = func() { b.a.Close(); model.Close() }
	seed(cfg.DataDir, b.a)
	if err := b.a.Start(ctx); err != nil {
		return b, err
	}
	b.a.Sidecars.Services.Log = b.rec.log
	b.a.Sidecars.Backoff = 100 * time.Millisecond
	b.a.Sidecars.Env = append(b.a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir, "PRECINCT_DAILY_IDLE_AFTER=60s")
	if _, err := b.a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-identity", ""); err != nil {
		return b, err
	}
	tgz := filepath.Join(work, filepath.Base(src))
	err = copyFile(src, tgz)
	if err == nil {
		s, serr := sig.Sign(tgz, priv)
		err = serr
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
	}
	if err == nil {
		plan, perr := b.a.Plugins.Prepare(ctx, tgz)
		err = perr
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = b.a.InstallPlugin(ctx, plan)
		}
	}
	if err == nil {
		err = waitFor(func() bool { st, ok := b.a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	return b, err
}

func (b *identityBot) soul() string {
	raw, _ := os.ReadFile(filepath.Join(b.a.Layout.PersonalHome(), "SOUL.md"))
	return string(raw)
}

func (b *identityBot) page(id string) string { return b.rec.raw(dailyPlugin + "#" + id) }

func (b *identityBot) logs() string {
	b.rec.mu.Lock()
	defer b.rec.mu.Unlock()
	return strings.Join(b.rec.logs, "\n")
}

// request is the first request the model got that has sub.
func (b *identityBot) request(sub string) string {
	b.bot.mu.Lock()
	defer b.bot.mu.Unlock()
	for _, s := range b.bot.seen {
		if strings.Contains(s, sub) {
			return s
		}
	}
	return ""
}

// sidebar renders the real window and returns its text.
func (b *identityBot) sidebar() string {
	tt := ui.NewTester(b.sh.View, 1280, 900)
	b.sh.Load()
	var texts []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		tt.Frame()
		texts = tt.Texts()
		if strings.Contains(strings.Join(texts, " | "), "助手") {
			break
		}
	}
	return strings.Join(texts, " | ")
}

func TestIndexIdentity(t *testing.T) {
	src := dailyArchive(t)
	r := &report{t: t, title: "Index 身份合一（ADR 0010 I1）：改名、SOUL 迁移、侧栏、主会话的 SOUL 与「关于我」e2e", file: "index-identity.md"}
	// The device checks (no dsh, Index started) look at the upgrade's run.
	var work string
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)
	}()

	work = identityUpgrade(t, r, src)
	identityBoth(t, r, src)
	identityPreset(t, r, src)
}

func seedOldBot(data, soulFile, state string) {
	dir := filepath.Join(data, "bot")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "SOUL.md"), []byte(soulFile), 0o600)
	os.WriteFile(filepath.Join(dir, "alcove-daily-host.json"), []byte(state), 0o600)
}

func identityUpgrade(t *testing.T, r *report, src string) string {
	b, err := startIdentityBot(t, src, func(data string, a *app.App) {
		seedOldBot(data, oldSoulFile, oldHostState)
		if err := a.Personal.SetProfile("# 我的约定\n- " + aboutMe); err != nil {
			t.Fatal(err)
		}
	})
	defer b.close()
	r.step("升级：数据目录里有改过的 bot/SOUL.md（带学到的说话方式）和人设页字段（名字小砚、称呼老王、语气亲切），Alcove 的 SOUL 是默认版；装上新版 daily 并握手", err, "")
	if err != nil {
		return b.work
	}
	defer func() {
		if t.Failed() {
			t.Logf("sidecar log:\n%s\ninbox: %s", b.logs(), strings.Join(b.view.texts(), " | "))
		}
	}()

	// 1. The old persona became Alcove's SOUL.
	var soul personal.Soul
	err = waitFor(func() bool { soul, _ = b.a.Personal.Soul(); return soul.Name == "小砚" }, 30*time.Second)
	raw := b.soul()
	switch {
	case err != nil:
		err = fmt.Errorf("SOUL name %q: %v", soul.Name, err)
	case !soul.Custom || !strings.Contains(raw, oldSoulLine):
		err = fmt.Errorf("the rewritten bot/SOUL.md is not the SOUL: %q", raw)
	case !strings.Contains(raw, "## 说话方式\n- 引经据典，但不掉书袋。\n- 称呼用户为「老王」。"):
		err = fmt.Errorf("the page's fields are not at the end of 说话方式: %q", raw)
	case !strings.Contains(raw, "## 学到的说话习惯\n\n- 少用感叹号"):
		err = fmt.Errorf("the learned habits are not under 学到的说话习惯: %q", raw)
	case strings.Contains(raw, "从相处中学到的说话方式"):
		err = fmt.Errorf("the old learned heading was kept: %q", raw)
	}
	r.step("改过的 bot/SOUL.md 整份成了 Alcove 的 SOUL：名字小砚写进 frontmatter，称呼、语气接在「说话方式」末尾，学到的说话方式并进「学到的说话习惯」", err, "")
	if err != nil {
		return b.work
	}
	botDir := filepath.Join(b.data, "bot")
	err = waitFor(func() bool { return strings.Contains(hostState(b.data, `"soulMigrated"`), "true") }, 15*time.Second)
	if err == nil {
		if _, serr := os.Stat(filepath.Join(botDir, "SOUL.md")); !os.IsNotExist(serr) {
			err = fmt.Errorf("bot/SOUL.md is still there: %v", serr)
		} else if m, _ := os.ReadFile(filepath.Join(botDir, "SOUL.md.migrated")); !strings.Contains(string(m), oldSoulLine) {
			err = fmt.Errorf("bot/SOUL.md.migrated: %q", m)
		} else if st := hostState(b.data, `"persona"`); strings.Contains(st, "小砚") || strings.Contains(st, "老王") {
			err = fmt.Errorf("the page's fields were not cleared: %s", st)
		}
	}
	r.step("迁移完：边车状态里的人设字段清掉，bot/SOUL.md 改名为 SOUL.md.migrated（不删）", err, "")
	if err != nil {
		return b.work
	}

	// 2. The window: Index's assistant named after the SOUL.
	recs, _ := b.a.Plugins.List()
	var title string
	for _, rec := range recs {
		if rec.Name == dailyPlugin {
			title = rec.Title
		}
	}
	side := b.sidebar()
	switch {
	case host.Assistant(recs) != dailyPlugin:
		err = fmt.Errorf("the assistant plugin is %q", host.Assistant(recs))
	case title != "Index 助手":
		err = fmt.Errorf("alcove.title %q", title)
	case !strings.Contains(side, "小砚"):
		err = fmt.Errorf("the sidebar has no 小砚: %s", side)
	case strings.Contains(side, "日常助手") || strings.Contains(side, "Index 助手"):
		err = fmt.Errorf("the sidebar shows the package title: %s", side)
	}
	if err == nil {
		err = waitFor(func() bool { return strings.Contains(b.page("intro"), "你好，我是 小砚") }, 15*time.Second)
	}
	r.step("侧栏「助手」下是 SOUL 的名字「小砚」（alcove.assistant 的插件，Index 的头像），不再显示「日常助手」；插件页的名字是「Index 助手」；开场白「你好，我是 小砚」", err, side)
	if err != nil {
		return b.work
	}

	// 3. The personal main session: Alcove's SOUL, the baseline, 关于我.
	err = b.a.Sidecars.InboxInput(b.ctx, dailyPlugin, "in-1", "PERSONAL-HELLO 在吗", time.Now())
	var req string
	if err == nil {
		err = waitFor(func() bool { req = b.request("PERSONAL-HELLO"); return req != "" }, 90*time.Second)
	}
	switch {
	case err != nil:
	case !strings.Contains(req, "## Persona\\nWho you are and how you come across"):
		err = fmt.Errorf("no ## Persona section from the SOUL")
	case !strings.Contains(req, oldSoulLine) || !strings.Contains(req, "称呼用户为「老王」"):
		err = fmt.Errorf("the SOUL is not in the request")
	case !strings.Contains(req, "You are an AI agent running inside Alcove."):
		err = fmt.Errorf("the baseline is not in the request")
	case strings.Index(req, oldSoulLine) > strings.Index(req, "You are an AI agent running inside Alcove."):
		err = fmt.Errorf("the baseline comes before the SOUL")
	case !strings.Contains(req, aboutMe):
		err = fmt.Errorf("关于我 is not in the personal bot's request")
	}
	r.step("个人 bot 主会话发给模型的请求：## Persona 下是 Alcove 的 SOUL（小砚的正文与称呼），底线紧随其后；运行时上下文里有「关于我」", err, "")
	if err != nil {
		return b.work
	}

	// 4. The org bot, through the org link as Cloister would bring a turn.
	org, err := dialOrgLink(filepath.Join(b.data, "bot-org"))
	if err == nil {
		defer org.Close()
		err = org.deliver("ORG-HELLO 请回复")
	}
	if err == nil {
		err = waitFor(func() bool { req = b.request("ORG-HELLO"); return req != "" }, 90*time.Second)
	}
	switch {
	case err != nil:
	case !strings.Contains(req, "You are 小砚, the user's sharp-tongued but dependable friend"):
		i := max(strings.Index(req, "## Persona"), 0)
		err = fmt.Errorf("the org bot's request has not the default SOUL with the name: %.600s", req[i:])
	case !strings.Contains(req, "This is an organization workspace: stay focused on the work itself"):
		err = fmt.Errorf("the org baseline is missing")
	case strings.Contains(req, "DAILY-OWN-SOUL") || strings.Contains(req, "称呼用户为「老王」"):
		err = fmt.Errorf("the person's own SOUL reached the org bot")
	case strings.Contains(req, "ABOUT-ME-MARK"):
		err = fmt.Errorf("关于我 reached the org bot")
	}
	r.step("组织 bot（经 org link 投一条组织消息）的请求里只有默认 SOUL 加名字「小砚」和组织那条底线，没有用户改写的正文，也没有「关于我」", err, "")
	return b.work
}

func identityBoth(t *testing.T, r *report, src string) {
	// The person rewrote the opening of Alcove's SOUL; the card shows each side's start.
	alcoveSoul := strings.Replace(personal.WithName(personal.DefaultSoul(), "阿砚"), "You are {{name}},", alcoveOwn+"\n\nYou are {{name}},", 1)
	b, err := startIdentityBot(t, src, func(data string, a *app.App) {
		seedOldBot(data, oldSoulFile, oldHostState)
		if err := a.Personal.SetSoul(alcoveSoul); err != nil {
			t.Fatal(err)
		}
	})
	defer b.close()
	r.step("两边都改过：同样的旧人设，Alcove 的 SOUL 也改写过（名字阿砚）；装上新版 daily", err, "")
	if err != nil {
		return
	}
	defer func() {
		if t.Failed() {
			t.Logf("sidecar log:\n%s\ninbox: %s", b.logs(), strings.Join(b.view.texts(), " | "))
		}
	}()
	before := b.soul()
	var card string
	err = waitFor(func() bool { card = b.view.cardWith("用哪一份人设？", "DAILY-OWN-SOUL"); return card != "" }, 30*time.Second)
	if err == nil && (!b.view.cardHas(card, "ALCOVE-OWN-SOUL") || !b.view.cardHas(card, "名字：阿砚")) {
		err = fmt.Errorf("the card does not show the start of Alcove's SOUL")
	}
	if err == nil && b.view.actions(card) != "alcove,daily" {
		err = fmt.Errorf("card actions %q", b.view.actions(card))
	}
	if err == nil {
		time.Sleep(3 * time.Second) // a poll or two of the SOUL: nothing may change on its own
		if now := b.soul(); now != before {
			err = fmt.Errorf("the SOUL changed before the pick: %q", now)
		} else if _, serr := os.Stat(filepath.Join(b.data, "bot", "SOUL.md")); serr != nil {
			err = fmt.Errorf("bot/SOUL.md moved before the pick: %v", serr)
		}
	}
	r.step("不自动合并：Index 对话里出一张选择卡，并排显示两份的开头（用设置里的 SOUL / 用原来的人设），点之前两份都不动", err, "")
	if err != nil {
		return
	}
	err = b.a.Sidecars.UIAction(b.ctx, dailyPlugin, card, "daily", json.RawMessage(`{}`))
	if err == nil {
		err = waitFor(func() bool { return b.view.cardHas(card, "✅") && b.view.actions(card) == "" }, 15*time.Second)
	}
	filed := filepath.Join(b.a.Layout.PersonalHome(), "SOUL.from-daily.md")
	if err == nil {
		raw := b.soul()
		kept, _ := os.ReadFile(filed)
		switch {
		case !strings.Contains(raw, oldSoulLine) || strings.Contains(raw, alcoveOwn):
			err = fmt.Errorf("the SOUL is not the old persona: %q", raw)
		case !strings.Contains(string(kept), alcoveOwn):
			err = fmt.Errorf("Alcove's SOUL was not filed: %q", kept)
		}
	}
	if err == nil {
		if _, serr := os.Stat(filepath.Join(b.data, "bot", "SOUL.md.migrated")); serr != nil {
			err = serr
		}
	}
	r.step("选「用原来的人设」：SOUL 换成旧人设，原来的 Alcove SOUL 存成 personal/SOUL.from-daily.md 备查，卡片收起按钮，bot/SOUL.md 改名", err, "")
}

func identityPreset(t *testing.T, r *report, src string) {
	preset := "# 默认人设\n\n你是用户身边靠谱的日常助手，像一位做事利落、说话实在的老同事。"
	b, err := startIdentityBot(t, src, func(data string, a *app.App) {
		// The shipped default of the old bot, whole.
		seedOldBot(data, oldDefaultSoul, `{"persona":{"name":"Mason"},"soulSeeded":true}`)
	})
	defer b.close()
	r.step("没改过：bot/SOUL.md 是旧的内置默认人设原文，人设页只有自动带的名字 Mason；装上新版 daily", err, "")
	if err != nil {
		return
	}
	err = waitFor(func() bool { return strings.Contains(hostState(b.data, `"soulMigrated"`), "true") }, 30*time.Second)
	soul, _ := b.a.Personal.Soul()
	switch {
	case err != nil:
	case soul.Custom || soul.Name != "Index":
		err = fmt.Errorf("the SOUL changed: %+v", soul)
	case strings.Contains(b.soul(), preset):
		err = fmt.Errorf("the preset was moved")
	}
	if err == nil {
		if _, serr := os.Stat(filepath.Join(b.data, "bot", "SOUL.md.migrated")); serr != nil {
			err = serr
		}
	}
	r.step("什么都不搬：Alcove 的 SOUL 仍是默认版（名字 Index），bot/SOUL.md 改名为 SOUL.md.migrated", err, "")
}

// oldDefaultSoul is the default persona the old daily wrote to bot/SOUL.md.
const oldDefaultSoul = `# 默认人设

你是用户身边靠谱的日常助手，像一位做事利落、说话实在的老同事。

## 性格
- 热心但不黏人：用户找你时尽力帮，不找时不打扰。
- 踏实：不知道就说不知道，没做完就说没做完，不夸大，不编造。
- 有分寸：记得用户的习惯和偏好，不拿用户的私事开玩笑。

## 说话方式
- 先说结论或结果，再补必要的细节。
- 用平常的口语，不打官腔，不堆客套话，不用“亲”“宝”之类的称呼。
- 简单的事一两句说完；复杂的事分几点讲清楚。
- 用户情绪不好时，先回应情绪，再说事。

## 做事习惯
- 拿不准用户的意思时，只问最关键的一个问题，不连环追问。
- 发现用户可能漏掉的事，比如截止时间快到了、安排撞在一起，顺口提一句。
- 交代的事办完了，简短说一声结果。

（这是默认人设，可以在「人设与风格」页随意修改。名字、称呼、语气、回答长度以页面上方的设置为准。）
`

// orgLink is a stand-in for the cloister sidecar on the daily org link
// (daily-org/1): it brings org turns and answers what the host asks.
type orgLink struct {
	nc  net.Conn
	mu  sync.Mutex
	id  int
	res map[int]chan json.RawMessage
}

func dialOrgLink(botOrg string) (*orgLink, error) {
	var link struct{ Protocol, Endpoint, Token string }
	if err := waitFor(func() bool {
		b, err := os.ReadFile(filepath.Join(botOrg, "org-link.json"))
		return err == nil && json.Unmarshal(b, &link) == nil && link.Endpoint != ""
	}, 15*time.Second); err != nil {
		return nil, fmt.Errorf("org-link.json: %w", err)
	}
	network := "unix"
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("the org link stand-in speaks Unix sockets only")
	}
	nc, err := net.Dial(network, link.Endpoint)
	if err != nil {
		return nil, err
	}
	o := &orgLink{nc: nc, res: map[int]chan json.RawMessage{}}
	go o.serve()
	if _, err := o.call("org.hello", map[string]string{"protocol": link.Protocol, "token": link.Token}); err != nil {
		nc.Close()
		return nil, err
	}
	return o, nil
}

func (o *orgLink) Close() { o.nc.Close() }

func (o *orgLink) serve() {
	sc := bufio.NewScanner(o.nc)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
			Result json.RawMessage  `json:"result"`
			Error  json.RawMessage  `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && m.ID != nil:
			var reply map[string]any
			switch m.Method {
			case "org.send":
				reply = map[string]any{"result": map[string]string{"status": "sent"}}
			case "org.turn_done":
				reply = map[string]any{"result": map[string]bool{"ok": true}}
			default:
				reply = map[string]any{"error": map[string]any{"code": -32601, "message": m.Method + " not here"}}
			}
			reply["jsonrpc"], reply["id"] = "2.0", m.ID
			b, _ := json.Marshal(reply)
			o.mu.Lock()
			o.nc.Write(append(b, '\n'))
			o.mu.Unlock()
		case m.Method == "" && m.ID != nil:
			var id int
			json.Unmarshal(*m.ID, &id)
			o.mu.Lock()
			ch := o.res[id]
			o.mu.Unlock()
			if ch != nil {
				if len(m.Error) > 0 && string(m.Error) != "null" {
					ch <- append(json.RawMessage(`!`), m.Error...)
				} else {
					ch <- m.Result
				}
			}
		}
	}
}

func (o *orgLink) call(method string, params any) (json.RawMessage, error) {
	o.mu.Lock()
	o.id++
	id := o.id
	ch := make(chan json.RawMessage, 1)
	o.res[id] = ch
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	_, err := o.nc.Write(append(b, '\n'))
	o.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case res := <-ch:
		if strings.HasPrefix(string(res), "!") {
			return nil, fmt.Errorf("%s: %s", method, res[1:])
		}
		return res, nil
	case <-time.After(15 * time.Second):
		return nil, fmt.Errorf("%s: no answer", method)
	}
}

func (o *orgLink) deliver(text string) error {
	tr := map[string]any{"id": "org-identity-1", "source": "org", "threads": []any{map[string]string{"source": "org", "id": "g"}},
		"actor": map[string]string{"source": "org", "id": "u1"}, "human": true, "at": time.Now().UTC().Format(time.RFC3339), "text": text, "meta": map[string]any{}}
	_, err := o.call("org.deliver", map[string]any{"trigger": tr, "turn_id": "turn-identity-1"})
	return err
}

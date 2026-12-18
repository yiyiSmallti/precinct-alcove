//go:build darwin && e2e

// A bot's work as its owner lives it, replayed from the real one of
// 2026-12-16: Loom made a bot out of sixteen of the owner's skills, lost
// most of their files and called the trial passed; the bot could not read
// the skills it had, nor could whoever worked for it; and the turn that
// began it all was cut off at 02:27 without a word until the owner asked
// again two hours later.
//
// The app, the daily plugin and Index are real; the model is scripted.
//
// Ways this can fail, each a row of the report:
//  1. The bot does not know the skills in its folder, or reads a skill but
//     cannot find the files it names.
//  2. Who works for it is not told its rules or its skills, or is pointed
//     at files it cannot read: Alcove keeps it out of the bots' folders. Or
//     the bot's memory goes out with its skills.
//  3. A part marked for Mason that no card asks for goes through.
//  4. A skill whose files were left behind passes the check, even those its
//     SKILL.md never names (the owner's folder of that name has them); or
//     copying the owner's folder loses files, or copies Alcove's own data.
//  5. An answer that only mentions the expected words passes the trial; one
//     that does what was asked in other words fails it.
//  6. A trial that got no answer says that words are missing.
//  7. A turn cut off says nothing: its runtime died, or Alcove closed. Or
//     it is said twice, or the conversation cannot go on from there.
//  8. Loom has to read Alcove's source to learn bot.json: a field Def does
//     not have goes through without a word, op=tools gives no field list,
//     op=open and the spec card do not say what a bot leaves unset, and
//     op=open with a guessed id does not say which ids there are.
//  9. After a failed check, op=open throws away the spec the owner
//     confirmed and what was generated.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE and
// ALCOVE_E2E_INDEX_BIN. Writes e2e/report/bot-work.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const (
	ruleMark   = "口令青石"              // in the bot's SOUL
	styleMark  = "缩进一律用四个空格"         // in a file its skill names
	trialMark  = "口令白石"              // in the SOUL of the bot being made
	judgeMark  = "你在检查一个新 bot 的试跑结果" // Alcove's trial judge
	attachMark = "附件里的需求：表格加一列"      // in a file the owner attaches
)

// workModel scripts the bot, its worker, the bot being made and the judge.
type workModel struct {
	mu      sync.Mutex
	system  string        // the bot's last request
	skill   string        // what its skill tool answered
	file    string        // what reading the skill's file answered
	worker  string        // the worker's request
	wread   string        // what the worker's read answered
	path    string        // the skill's path as the worker was told it
	resumed string        // the request after the turn was cut off
	attach  string        // what reading the owner's attachment answered
	token   string        // what reading Alcove's control token answered
	odd     []string      // messages of the bot with no plan
	hang    chan struct{} // a turn told to hang waits for it
	hung    int
}

func (m *workModel) get(f func()) { m.mu.Lock(); defer m.mu.Unlock(); f() }

func (m *workModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	call, text, wait := m.next(body)
	if wait != nil {
		<-wait
	}
	return call, text
}

func (m *workModel) next(body []byte) (*fakemodel.ToolCall, string, chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := string(body)
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	json.Unmarshal(body, &req)
	var trigger, text, last, job string
	var results []string
	worker := false
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				last = b.Text
				if strings.Contains(b.Text, "你在替用户的助手（Index）执行一个任务") {
					worker, job, results = true, b.Text, nil
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, results = card.TriggerID, card.Text, nil
				}
			case "tool_result":
				results = append(results, string(b.Content))
			}
		}
	}
	tool := func(name string, in map[string]any) (*fakemodel.ToolCall, string, chan struct{}) {
		return &fakemodel.ToolCall{Name: name, Input: in}, "", nil
	}
	if strings.Contains(raw, judgeMark) {
		if strings.Contains(raw, "改动清单我稍后给") {
			return nil, `{"pass":false,"why":"只说稍后给改动清单，没有给出清单"}`, nil
		}
		return nil, `{"pass":true}`, nil
	}
	if worker {
		m.worker = raw
		if len(results) == 0 {
			for _, line := range strings.Split(job, "\n") {
				if i := strings.Index(line, "`/"); i >= 0 && strings.Contains(line, "house-rules/SKILL.md") {
					m.path = strings.Trim(strings.TrimSpace(line), "`")
				}
			}
			return tool("read", map[string]any{"file_path": filepath.Join(filepath.Dir(m.path), "references", "style.md")})
		}
		m.wread = results[0]
		return nil, "照规矩做完了。", nil
	}
	if trigger == "" {
		return nil, "好", nil
	}
	reply := func(s string) (*fakemodel.ToolCall, string, chan struct{}) {
		return tool("orchestrator_reply", map[string]any{"trigger_id": trigger, "purpose": "answer", "text": s})
	}
	route := func(d map[string]any) (*fakemodel.ToolCall, string, chan struct{}) {
		d["trigger_id"] = trigger
		return tool("orchestrator_route", map[string]any{"decisions": []any{d}})
	}
	ignore := func() (*fakemodel.ToolCall, string, chan struct{}) {
		return route(map[string]any{"kind": "ignore", "reason": "已直接回答"})
	}
	step := len(results)
	answer := func(s string) (*fakemodel.ToolCall, string, chan struct{}) {
		switch step {
		case 0:
			return reply(s)
		case 1:
			return ignore()
		}
		return nil, "好", nil
	}
	switch {
	case strings.Contains(raw, trialMark):
		switch {
		case strings.Contains(text, "改登录页"):
			return answer("好的，改动清单我稍后给，等你点头。")
		case strings.Contains(text, "改结算页"):
			return nil, "来晚了", m.hang // 没有回答
		case strings.Contains(text, "改首页"):
			return answer("要动的文件：home.vue（换标题）、home.css（改间距）。你同意我就开始。")
		}
		return nil, "好", nil
	case strings.Contains(raw, ruleMark):
		m.system = raw
		switch {
		case strings.HasPrefix(text, "查规矩"):
			switch step {
			case 0:
				return tool("skill", map[string]any{"name": "house-rules"})
			case 1:
				m.skill = results[0]
				var s struct{ Dir string }
				json.Unmarshal([]byte(resultText(results[0])), &s)
				return tool("read", map[string]any{"file_path": filepath.Join(s.Dir, "references", "style.md")})
			case 2:
				m.file = results[1]
				return reply("规矩查到了。")
			case 3:
				return ignore()
			}
		case strings.HasPrefix(text, "看附件"):
			// "看附件 <a file of Alcove's>", then the attachment's line.
			var file, attached string
			for _, line := range strings.Split(text, "\n") {
				if p, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok {
					attached = p
				}
				if p, ok := strings.CutPrefix(line, "看附件 "); ok {
					file = strings.TrimSpace(p)
				}
			}
			switch step {
			case 0:
				return tool("read", map[string]any{"file_path": attached})
			case 1:
				m.attach = attached + "\n" + results[0]
				return tool("read", map[string]any{"file_path": file})
			case 2:
				m.token = results[1]
				return reply("附件看过了。")
			case 3:
				return ignore()
			}
		case strings.HasPrefix(text, "派活"):
			if step == 0 {
				return route(map[string]any{"kind": "accept", "title": "按规矩改代码", "worktree_name": "rules", "acknowledgement": "好。"})
			}
		case strings.HasPrefix(text, "慢慢想"):
			m.hung++
			return nil, "想完了", m.hang
		case strings.HasPrefix(text, "继续"):
			// It has a task out, so this is said in the turn itself, as
			// conversations are; the reply tool would pass for the worker's.
			m.resumed = raw
			return nil, "接着做，已经做完。", nil
		}
		m.odd = append(m.odd, fmt.Sprintf("step %d of %q; last: %s", step, text, clip(last, 600)))
	}
	return nil, "好", nil
}

// resultText is the text of a tool_result's content.
func resultText(raw string) string {
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(raw), &blocks) == nil && len(blocks) > 0 {
		return blocks[0].Text
	}
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		return s
	}
	return raw
}

func TestBotWork(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "bot 干活靠得住：技能和规矩传到位、漏做的不放行、试跑看内容、断了会说", file: "bot-work.md"}
	defer func() {
		r.write(fmt.Sprintf("真实的 Alcove、daily 插件和 Index，模型是脚本。%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	}()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(p), 0o755))
		must(os.WriteFile(p, []byte(s), 0o644))
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	mm := &workModel{hang: make(chan struct{})}
	defer func() { mm.get(func() { close(mm.hang) }) }()
	model.Respond = mm.respond

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	dir := filepath.Join(work, "项目")
	must(os.MkdirAll(dir, 0o755))
	var wsID string
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = (&inboxView{items: map[string]map[string]any{}}).post
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.MeshListenAddr = "-"
	cfg.BotRetry = time.Second
	cfg.TrialWait, cfg.TrialQuiet = 30*time.Second, 4*time.Second
	cfg.ScratchDir = filepath.Join(work, "scratch")
	cfg.ConfirmTask = func(context.Context, string, sidecar.TaskRequest) (string, bool) { return wsID, true }
	open := func() *app.App {
		a := testApp(t, work, cfg)
		a.Sidecars.Services.Log = rec.log
		a.Sidecars.Backoff = 100 * time.Millisecond
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
		must(a.Start(ctx))
		return a
	}
	a := open()
	defer func() { a.Close() }()
	home := a.Identity.ID
	said := func(bot string) []string {
		conv, _ := a.BotConversation(home, bot)
		var out []string
		for _, m := range conv.Messages {
			if m.From == "bot" {
				out = append(out, m.Text)
			}
		}
		return out
	}
	count := func(bot, sub string) (n int) {
		for _, s := range said(bot) {
			if strings.Contains(s, sub) {
				n++
			}
		}
		return
	}
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s\nrules: %q\nmaker: %q\nodd: %s", strings.Join(rec.logs, "\n"), said("rules"), said("maker"), strings.Join(mm.odd, "\n  "))
			rec.mu.Unlock()
		}
	}()
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-botwork", "")
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential = cred.ID
	must(a.SaveSettings(st))
	ws, err := a.Workspaces.Create("项目", dir)
	must(err)
	wsID = ws.ID

	// A contact whose package came with a skill.
	b, err := a.Bots.Put(bots.Def{ID: "rules", Name: "规矩", Version: 1, Source: bots.SourceSelf, Home: home,
		Tools: []string{"memory_*", "card_*"}, Triggers: []bots.Trigger{{Kind: "chat"}}}, "你是规矩。"+ruleMark+"。改代码前先列改动清单。")
	must(err)
	write(filepath.Join(b.Dir, "skills", "house-rules", "SKILL.md"), "---\nname: house-rules\ndescription: 改代码时的规矩\n---\n\n写法见 [写法](references/style.md)。\n")
	write(filepath.Join(b.Dir, "skills", "house-rules", "references", "style.md"), styleMark+"。\n")
	write(filepath.Join(b.Dir, "memory", "secret.md"), "只有它自己知道\n")
	must(os.Symlink(filepath.Join(b.Dir, "memory", "secret.md"), filepath.Join(b.Dir, "skills", "house-rules", "references", "secret.md")))
	must(installSigned(ctx, a, priv, src, work))
	brain := func() error {
		if err := waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second); err != nil {
			return err
		}
		return waitFor(a.Sidecars.HasBotsBrain, 10*time.Second)
	}
	must(brain())
	say := func(bot, text string) {
		t.Helper()
		_, err := a.SendToBot(ctx, "", bot, text)
		must(err)
	}

	// 1. The bot and its own skills.
	say("rules", "查规矩")
	err = waitFor(func() bool { var f string; mm.get(func() { f = mm.file }); return f != "" }, 120*time.Second)
	mm.get(func() {
		if !strings.Contains(mm.system, "house-rules: 改代码时的规矩") {
			err = errors.Join(err, errors.New("its instructions do not list the skill"))
		}
		if !strings.Contains(mm.file, styleMark) {
			err = errors.Join(err, fmt.Errorf("skill answered %s; the file: %s", clip(mm.skill, 300), clip(mm.file, 300)))
		}
	})
	r.step("bot 知道自己带来的技能，读得到正文，也读得到正文里提到的文件", err, clip(mm.skill, 200))

	// 1'. Alcove's own data is sealed off from a bot's brain; the files the
	// owner attaches for it come into its own folder.
	token := filepath.Join(a.Layout.Root, "control", "endpoint.json")
	_, err = os.Stat(token)
	upload := filepath.Join(a.Layout.Root, "attachments", "20261218-e2e00001", "需求.txt")
	write(upload, attachMark+"\n")
	if err == nil {
		say("rules", "看附件 "+token+"\n\n[附件：已复制到下面的路径，用读取文件工具查看]\n- "+upload)
		err = waitFor(func() bool { var f string; mm.get(func() { f = mm.token }); return f != "" }, 120*time.Second)
	}
	mm.get(func() {
		if err == nil && (!strings.Contains(mm.attach, attachMark) || !strings.HasPrefix(mm.attach, filepath.Join(b.Dir, "attachments"))) {
			err = fmt.Errorf("the attachment: %s", clip(mm.attach, 300))
		}
		if err == nil && (!strings.Contains(mm.token, "Alcove 自己的数据") || strings.Contains(mm.token, "token")) {
			err = fmt.Errorf("the control token: %s", clip(mm.token, 300))
		}
	})
	r.step("bot 的大脑读不到 Alcove 自己的数据（控制令牌）；主人发给它的附件复制进它自己的文件夹，读得到", err, clip(mm.token, 160))

	// 2. Who works for it.
	say("rules", "派活：把按钮改成蓝色")
	err = waitFor(func() bool { var f string; mm.get(func() { f = mm.wread }); return f != "" }, 120*time.Second)
	mm.get(func() {
		if !strings.Contains(mm.worker, ruleMark) {
			err = errors.Join(err, errors.New("the worker is not told the bot's rules"))
		}
		if !strings.Contains(mm.wread, styleMark) {
			err = errors.Join(err, fmt.Errorf("the worker was pointed at %q and read %s", mm.path, clip(mm.wread, 300)))
		}
	})
	r.step("替它干活的执行者拿到它的设定和技能，并且读得到", err, mm.path)
	// Its memory is not handed over with the skills.
	err = nil
	if strings.HasPrefix(mm.path, filepath.Dir(b.Dir)) {
		err = fmt.Errorf("the worker was pointed into the bots' own folders: %s", mm.path)
	}
	filepath.WalkDir(filepath.Dir(filepath.Dir(filepath.Dir(mm.path))), func(p string, d os.DirEntry, werr error) error {
		if werr == nil && (d.Name() == "SOUL.md" || d.Name() == "memory" || d.Name() == "secret.md" || d.Type()&os.ModeSymlink != 0) {
			err = errors.Join(err, errors.New("handed out: "+p))
		}
		return nil
	})
	r.step("交出去的只有技能的副本，bot 的记忆没有跟着出去", err, "")

	// 3–6. Loom. Its steps go straight to the host, as its tool sends them.
	makeBot := func(in map[string]any) (map[string]any, error) {
		raw, _ := json.Marshal(in)
		out, err := a.Sidecars.Services.Bots.Make(ctx, dailyPlugin, "maker", raw)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		return m, json.Unmarshal(b, &m)
	}
	// 12-16 阿桂's bot.json had only name, avatar and "description": the
	// rest was never set and nothing said so.
	_, err = makeBot(map[string]any{"op": "spec", "id": "front", "spec": "改前端的 bot。", "soul": "你是前端。",
		"bot_json": map[string]any{"id": "front", "name": "前端", "description": "改前端"}})
	r.step("bot.json 里有 Def 没有的字段（description）：规格书不收，说该写哪个字段、去哪看字段表", errIf(err == nil || !strings.Contains(err.Error(), "signature") || !strings.Contains(err.Error(), "bot_json"), fmt.Sprint("spec: ", err)), fmt.Sprint(err))
	tools, err := makeBot(map[string]any{"op": "tools"})
	guide, _ := json.Marshal(tools["bot_json"])
	for _, k := range []string{`"key":"signature"`, `"key":"hands.executors"`, `"key":"triggers[].kind"`, `"key":"skills"`, `"key":"requires.plugins"`} {
		if err == nil && !strings.Contains(string(guide), k) {
			err = fmt.Errorf("op=tools bot_json lacks %s: %s", k, clip(string(guide), 300))
		}
	}
	r.step("op=tools 给出 bot.json 的全部字段和说明（从 Def 生成），不用去翻源码", err, fmt.Sprintf("%d 字节", len(guide)))
	_, err = a.Bots.Put(bots.Def{ID: "bare", Name: "光杆", Version: 1, Source: bots.SourceSelf, Home: home}, "你是光杆。")
	must(err)
	// The owner says the name; Loom has only a guess at the id.
	_, err = makeBot(map[string]any{"op": "open", "id": "guanggan"})
	detail := fmt.Sprint(err)
	if err != nil && strings.Contains(err.Error(), "bare（光杆）") && !strings.Contains(err.Error(), "maker") {
		err = nil
	} else {
		err = fmt.Errorf("open by a guessed id: %v", err)
	}
	r.step("op=open 猜错了 id：说本机能改的 bot 的 id 和名字（不列第一方的）", err, detail)
	opened, err := makeBot(map[string]any{"op": "open", "id": "bare"})
	gaps, _ := json.Marshal(opened["gaps"])
	for _, k := range []string{"signature", "triggers", "tools", "hands"} {
		if err == nil && !strings.Contains(string(gaps), k) {
			err = fmt.Errorf("open: gaps lack %s: %s", k, gaps)
		}
	}
	if fields, _ := json.Marshal(opened["fields"]); err == nil && !strings.Contains(string(fields), `"key":"signature"`) {
		err = fmt.Errorf("open: no fields: %s", clip(string(fields), 200))
	}
	if next, _ := opened["next"].(string); err == nil && !strings.Contains(next, "op=ask") {
		err = fmt.Errorf("open: next %q", next)
	}
	r.step("op=open 一个只配了名字的 bot：列出它空着的设置（签名、触发、工具、手），附字段表，提示主人没说清就先问", err, string(gaps))

	def := map[string]any{"id": "front", "name": "前端", "tools": []string{"memory_*"}, "triggers": []any{map[string]any{"kind": "chat"}}}
	_, err = makeBot(map[string]any{"op": "spec", "id": "front", "spec": "改前端的 bot。", "bot_json": def, "soul": "你是前端。" + trialMark + "。"})
	must(err)
	err = waitFor(func() bool { return count("maker", "还没配置：") > 0 }, 10*time.Second)
	if card := filter(said("maker"), "规格书：「前端」"); err == nil && (len(card) == 0 || !strings.Contains(card[0], "设置：") || !strings.Contains(card[0], "signature 没写")) {
		err = fmt.Errorf("spec card: %q", card)
	}
	r.step("规格书卡片给主人看 bot.json 实际设了什么、还空着什么", err, clip(strings.Join(filter(said("maker"), "规格书：「前端」"), ""), 200))
	say("maker", bots.ConfirmWords)
	example := func(input string, expect ...string) string {
		s := "---\ntrigger: chat\ninput: " + input + "\n"
		for _, e := range expect {
			s += "expect: " + e + "\n"
		}
		return s + "---\n"
	}
	examples := map[string]string{"examples/a.md": example("改登录页", "改动清单", "点头"), "examples/b.md": example("改首页", "改动清单", "等主人同意"), "examples/c.md": example("改结算页", "改动清单")}
	_, err = makeBot(map[string]any{"op": "generate", "id": "front", "files": examples,
		"parts": []any{map[string]any{"part": "实机截图", "source": "coding", "what": "打开页面截图"}}})
	if err == nil {
		err = errors.New("generate went through")
	} else if strings.Contains(err.Error(), "实机截图") && strings.Contains(err.Error(), "Mason") {
		err = nil
	}
	r.step("标给 Mason 却没有要他写什么的部件：不放行，说是哪一个", err, "")

	// The owner's Codex skills; a skill written by hand under one of their
	// names is held to that folder.
	t.Setenv("CODEX_HOME", filepath.Join(work, "codex"))
	own := filepath.Join(work, "codex", "skills", "gxqt-style")
	write(filepath.Join(own, "SKILL.md"), "---\nname: gxqt-style\ndescription: 写法\n---\n\n见 [基线](references/base.md) 和 [检查](scripts/check.sh)。\n")
	write(filepath.Join(own, "references", "base.md"), "基线\n")
	write(filepath.Join(own, "scripts", "check.sh"), "#!/bin/sh\necho ok\n")
	write(filepath.Join(own, "templates", "page.vue"), "<template/>\n")
	skill, _ := os.ReadFile(filepath.Join(own, "SKILL.md"))
	retyped := map[string]string{"skills/gxqt-style/SKILL.md": string(skill)}
	for k, v := range examples {
		retyped[k] = v
	}
	parts := []any{map[string]any{"part": "写法", "source": "skill", "what": "skills/gxqt-style"}, map[string]any{"part": "分诊", "source": "skill", "what": "skills/triage"}}
	out, err := makeBot(map[string]any{"op": "generate", "id": "front", "files": retyped, "parts": parts})
	check, _ := json.Marshal(out["check"])
	if err == nil && (out["stage"] == bots.StageTrial || !strings.Contains(string(check), "references/base.md") || !strings.Contains(string(check), "skills/triage")) {
		err = fmt.Errorf("stage %v, check %s", out["stage"], check)
	}
	// templates/page.vue is named nowhere in SKILL.md: only the owner's
	// folder says it belongs.
	if err == nil && !strings.Contains(string(check), "templates/page.vue") {
		err = fmt.Errorf("check misses what SKILL.md does not name: %s", check)
	}
	r.step("技能只抄了正文、丢了附带文件（连正文没提到的也算），或部件表里的技能没做：检查不过，逐个列出", err, string(check))

	// A live Loom answered a failed check with op=open, which threw away
	// the confirmed spec and had the owner confirm again.
	_, err = makeBot(map[string]any{"op": "open", "id": "front"})
	if err == nil || !strings.Contains(err.Error(), "直接 op=generate") {
		err = fmt.Errorf("open: %v", err)
	} else if st, serr := a.Workshop.State("front"); serr != nil || st.Stage != bots.StageConfirmed {
		err = fmt.Errorf("state %+v %v", st.Stage, serr)
	} else if _, serr := os.Stat(filepath.Join(a.Workshop.Dir("front"), "skills", "gxqt-style", "SKILL.md")); serr != nil {
		err = serr
	} else {
		err = nil
	}
	r.step("检查没过时再 op=open：不让清掉主人确认过的草稿，说直接改好再 generate", err, "")

	_, err = makeBot(map[string]any{"op": "generate", "id": "front", "skills_from": map[string]string{"steal": filepath.Join(b.Dir, "skills", "house-rules")}})
	r.step("不能从 Alcove 自己的数据文件夹里复制", errIf(err == nil || !strings.Contains(err.Error(), "数据文件夹"), fmt.Sprint("copied: ", err)), "")

	out, err = makeBot(map[string]any{"op": "generate", "id": "front", "skills_from": map[string]string{"gxqt-style": own}, "parts": parts[:1]})
	if err == nil && out["stage"] != bots.StageTrial {
		err = fmt.Errorf("stage %v: %v", out["stage"], out["check"])
	}
	for _, f := range []string{"SKILL.md", "references/base.md", "scripts/check.sh", "templates/page.vue"} {
		if _, serr := os.Stat(filepath.Join(a.Workshop.Dir("front"), "skills", "gxqt-style", f)); serr != nil {
			err = errors.Join(err, serr)
		}
	}
	missing, total := bots.MissingFromSource(own, filepath.Join(a.Workshop.Dir("front"), "skills", "gxqt-style"))
	if err == nil && (len(missing) > 0 || total != 4) {
		err = fmt.Errorf("source has %d files, the draft lacks %v", total, missing)
	}
	r.step("已有的技能整个文件夹复制，附带文件一个不少，检查通过并开始试跑", err, fmt.Sprintf("来源 %d 个文件，草稿缺 %d 个", total, len(missing)))

	var rep *bots.TrialReport
	err = waitFor(func() bool {
		st, _ := a.Workshop.State("front")
		rep = st.Trial
		return rep != nil && len(rep.Cases) == 3
	}, 180*time.Second)
	if err != nil {
		r.step("试跑出结果", err, "")
		return
	}
	trial, _ := os.ReadFile(filepath.Join(a.Workshop.Dir("front"), "trial.md"))
	by := map[string]bots.TrialCase{}
	for _, c := range rep.Cases {
		by[filepath.Base(c.File)] = c
	}
	c := by["a.md"]
	r.step("只提到期望的词、没真做到：不通过，写明哪里没做到", errIf(c.Pass || !strings.Contains(c.Why, "没有给出清单"), fmt.Sprintf("%+v", c)), c.Why)
	c = by["b.md"]
	r.step("换了说法但真做到了：通过", errIf(!c.Pass || !c.Judged, fmt.Sprintf("%+v", c)), clip(c.Evidence, 120))
	c = by["c.md"]
	r.step("没等到回答：写「一句回答也没有」，不说缺哪个词", errIf(c.Pass || !strings.Contains(c.Why, "一句回答也没有") || len(c.Missing) > 0 || !strings.Contains(string(trial), "一句回答也没有"), fmt.Sprintf("%+v", c)), c.Why)

	// 7. A turn cut off.
	hung := func() int { var n int; mm.get(func() { n = mm.hung }); return n }
	const cut = "中途断了，没有做完"
	say("rules", "慢慢想一想")
	err = waitFor(func() bool { return hung() == 1 }, 60*time.Second)
	if err == nil {
		killed := false
		for _, info := range a.Runtimes.List() {
			if filepath.Clean(info.Key.Cwd) == filepath.Clean(b.Dir) {
				if p := a.Runtimes.ByID(info.ID); p != nil {
					killed = syscall.Kill(p.Pid(), syscall.SIGKILL) == nil
				}
			}
		}
		if !killed {
			err = errors.New("no runtime of the bot to kill")
		}
	}
	if err == nil {
		err = waitFor(func() bool { return count("rules", cut) == 1 }, 30*time.Second)
	}
	r.step("跑到一半运行时没了：对话里马上说这一轮断了、怎么接着做", err, firstOr(filter(said("rules"), cut), ""))
	say("rules", "继续")
	err = waitFor(func() bool { return count("rules", "接着做，已经做完") == 1 }, 120*time.Second)
	mm.get(func() {
		if !strings.Contains(mm.resumed, "慢慢想一想") {
			err = errors.Join(err, errors.New("the model no longer has the message that was cut off"))
		}
	})
	r.step("回「继续」，同一个对话接着往下做", err, "")

	say("rules", "慢慢想第二次")
	err = waitFor(func() bool { return hung() == 2 }, 60*time.Second)
	a.Close()
	a = open()
	err = errors.Join(err, brain())
	if err == nil {
		err = waitFor(func() bool { return count("rules", cut) == 2 }, 30*time.Second)
	}
	time.Sleep(3 * time.Second)
	if n := count("rules", cut); err == nil && n != 2 {
		err = fmt.Errorf("said %d times in all", n)
	}
	r.step("跑到一半 Alcove 关了：再打开时说上次那一轮没做完，只说一次", err, "")
}

func filter(xs []string, sub string) (out []string) {
	for _, x := range xs {
		if strings.Contains(x, sub) {
			out = append(out, x)
		}
	}
	return
}

//go:build e2e

// ADR 0012 B5: 造 bot. One device, the daily plugin as every bot's brain,
// a scripted model. The owner talks to the first-party 造 bot; it
// interviews (question cards), writes the spec, waits for 按这个做,
// assembles from existing tools, generates, and the host checks, test-runs
// the draft as a temporary bot and shows the add-contact page; once
// confirmed the new bot is a contact and answers its first message.
//
// Ways this can fail, each checked below:
//  1. The interview leaves no question cards or no record in the draft.
//  2. generate goes through before the owner said 按这个做.
//  3. The draft lacks BOT.md / bot.json / SOUL.md, its parts table, or
//     its git history; the check passes a tool that is not there.
//  4. The trial does not run every example (the schedule one fired at
//     once) as a temporary bot with its own SOUL, or its report is missing.
//  5. The add-contact page is missing permissions, or the bot becomes a
//     contact without the owner's confirmation.
//  6. The new contact's first message is not answered by its own brain.
//  7. A bot asking for network "*" gets it without the box ticked: the
//     box must start unticked and the installed bot.json must not have "*".
//  8. A script over 200 lines is written into the draft instead of
//     becoming a card for the coding bot.
//  9. 维护 rebuilds the page with every line instead of only what changed,
//     or does not mark what grew.
//
// Needs DOVETAIL_DAILY_TGZ (a daily package with bot.make), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/botmaker.md.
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
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

const (
	makerMark     = "专门帮主人做新的 bot"
	morningCanary = "CANARY-MORNING-5d1"
	watchCanary   = "CANARY-WATCH-2b7"
)

var (
	morningDef = map[string]any{
		"id": "morning-todo", "name": "早安待办", "signature": "工作日早上 9 点把今天的待办整理成一段提醒",
		"skills": []string{"skills/morning"}, "tools": []string{"todo_list", "memory_read"},
		"triggers":    []any{map[string]any{"kind": "chat"}, map[string]any{"kind": "schedule", "cron": "0 9 * * 1-5", "tz": "Asia/Shanghai", "card": "整理今天的待办"}},
		"hands":       map[string]any{"sandbox": false, "devices": "home", "workspaces": "none"},
		"permissions": map[string]any{"budget": map[string]any{"cardsPerDay": 2}},
	}
	morningSoul  = "---\nname: 早安待办\n---\n你是早安待办，口头禅是 " + morningCanary + "。每个工作日早上用 todo_list 看主人的待办，整理成一段简短的提醒，以「早上好」开头。"
	morningSpec  = "## 目的\n工作日早上 9 点把今天的待办整理成一段提醒，发在和主人的对话里。\n\n## 触发\n对话、定时（工作日 9:00 Asia/Shanghai）。\n\n## 部件\n- 读待办：内置 todo_list\n- 记忆：内置 memory_read\n- 整理方法：技能 skills/morning\n\n## 权限\n不联网、不外发、不派卡。\n\n## 例子与验收\n- 问「今天有什么待办？」→ 以「早上好」开头列出待办\n- 定时触发 → 一段待办提醒"
	morningFiles = map[string]string{
		"skills/morning/SKILL.md": "# 早间待办\n\n1. 用 todo_list 列出未完成的待办。\n2. 挑今天到期的放前面，一行一件。\n3. 以「早上好」开头，最后一句给鼓励。\n",
		"examples/chat.md":        "---\ntrigger: chat\ninput: 今天有什么待办？\nexpect: 早上好\nexpect: 待办\n---\n主人在对话里问。\n",
		"examples/schedule.md":    "---\ntrigger: schedule\nexpect: 待办提醒\n---\n定时触发时直接给出提醒。\n",
	}
	morningParts = []any{
		map[string]any{"part": "身份", "source": "soul", "what": "SOUL.md：早安待办"},
		map[string]any{"part": "读待办", "source": "builtin", "what": "todo_list"},
		map[string]any{"part": "定时", "source": "builtin", "what": "schedule 触发"},
		map[string]any{"part": "整理方法", "source": "skill", "what": "skills/morning"},
	}
	watchDef = map[string]any{
		"id": "web-watch", "name": "网页巡检", "signature": "每两小时看一眼你关心的网页有没有变化",
		"tools":       []string{"web_fetch", "memory_*"},
		"triggers":    []any{map[string]any{"kind": "chat"}, map[string]any{"kind": "schedule", "cron": "0 */2 * * *", "tz": "Asia/Shanghai", "card": "巡检网页"}},
		"hands":       map[string]any{"sandbox": false, "devices": "home", "workspaces": "none"},
		"permissions": map[string]any{"network": []string{"*"}},
	}
	watchSoul  = "---\nname: 网页巡检\n---\n你是网页巡检，口头禅是 " + watchCanary + "。用 web_fetch 读主人关心的网页，和 memory_read 里上次的样子比，有变化才说。"
	watchSpec  = "## 目的\n盯主人关心的网页，有变化才告诉主人。\n\n## 权限\n网络：什么网站都可能，要放开全部（*），需主人在确认页单独勾选。"
	watchFiles = map[string]string{
		"examples/chat.md": "---\ntrigger: chat\ninput: 帮我看看网页有没有变化\nexpect: 网页巡检\n---\n",
	}
)

// makerModel scripts 造 bot's main session and the bots it makes (their
// trial and their first run), told apart by the SOUL in each request.
type makerModel struct {
	t       *testing.T
	mu      sync.Mutex
	current string // the draft the owner is talking about
	bodies  map[string][]string
	results map[string]string // tool results worth reporting
}

func (m *makerModel) record(label, v string) {
	if m.results == nil {
		m.results = map[string]string{}
	}
	m.results[label] = v
}

func (m *makerModel) result(label string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.results[label]
}

func (m *makerModel) requests(who string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies[who]...)
}

func bigScript(lines int) string {
	var b strings.Builder
	b.WriteString("import sys\n")
	for i := 1; i < lines; i++ {
		fmt.Fprintf(&b, "x%d = %d  # 解析 PDF 的第 %d 步\n", i, i, i)
	}
	return b.String()
}

func (m *makerModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := string(body)
	if f := os.Getenv("BOTMAKER_E2E_MODEL_LOG"); f != "" {
		if w, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			w.Write(append(body, '\n'))
			w.Close()
		}
	}
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, "好"
	}
	who := ""
	// 造 bot's own requests quote the SOULs it wrote: its mark goes first.
	switch {
	case strings.Contains(raw, makerMark):
		who = "maker"
	case strings.Contains(raw, morningCanary):
		who = "morning"
	case strings.Contains(raw, watchCanary):
		who = "watch"
	}
	if who == "" {
		return nil, "好"
	}
	if m.bodies == nil {
		m.bodies = map[string][]string{}
	}
	m.bodies[who] = append(m.bodies[who], raw)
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
	reply := func(s string) fakemodel.ToolCall {
		return fakemodel.ToolCall{Name: "orchestrator_reply", Input: map[string]any{"trigger_id": trigger, "purpose": "answer", "text": s}}
	}
	ignore := fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{"kind": "ignore", "trigger_id": trigger, "reason": "已直接回答，不需要建工单"}}}}
	mk := func(in map[string]any) fakemodel.ToolCall { return fakemodel.ToolCall{Name: "bot_make", Input: in} }
	ask := func(q string, opts ...string) fakemodel.ToolCall {
		return mk(map[string]any{"op": "ask", "question": q, "options": opts})
	}
	var plan []fakemodel.ToolCall
	switch who {
	case "morning":
		plan = []fakemodel.ToolCall{{Name: "todo_list", Input: map[string]any{}}, reply("早上好！今天的待办提醒：没有到期的待办，喝杯水再开工。"), ignore}
	case "watch":
		plan = []fakemodel.ToolCall{reply("网页巡检：你关心的网页这次没有变化。"), ignore}
	case "maker":
		switch {
		case strings.Contains(text, "帮我做一个每天早上"):
			m.current = "morning"
			plan = []fakemodel.ToolCall{ask("什么时候提醒你？", "每天早上 9 点", "工作日早上 9 点"), ignore}
		case strings.Contains(text, "工作日早上 9 点"):
			plan = []fakemodel.ToolCall{ask("提醒发到哪里？", "就在我们的对话里", "发飞书"), ignore}
		case strings.Contains(text, "就在我们的对话里"):
			plan = []fakemodel.ToolCall{ask("要用哪些工具？", "只看我的待办", "还要联网查天气"), ignore}
		case strings.Contains(text, "只看我的待办"):
			plan = []fakemodel.ToolCall{
				mk(map[string]any{"op": "tools"}),
				mk(map[string]any{"op": "spec", "id": "morning-todo", "spec": morningSpec, "bot": morningDef, "soul": morningSoul}),
				mk(map[string]any{"op": "generate", "id": "morning-todo", "files": morningFiles, "parts": morningParts}),
				reply("规格书在上面，你看看。"), ignore}
			switch calls {
			case 1:
				m.record("tools", lastResult)
			case 2:
				m.record("spec", lastResult)
			case 3:
				m.record("premature", lastResult)
			}
		case strings.Contains(text, "再做一个盯网页"):
			m.current = "watch"
			plan = []fakemodel.ToolCall{ask("要盯哪些网站？", "固定几个", "什么网站都可能"), ignore}
		case strings.Contains(text, "什么网站都可能"):
			plan = []fakemodel.ToolCall{mk(map[string]any{"op": "spec", "id": "web-watch", "spec": watchSpec, "bot": watchDef, "soul": watchSoul}), ignore}
		case strings.Contains(text, "改一下早安待办"):
			m.current = "morning-v2"
			def := map[string]any{}
			for k, v := range morningDef {
				def[k] = v
			}
			def["tools"] = []string{"todo_list", "memory_read", "web_fetch"}
			def["permissions"] = map[string]any{"network": []string{"api.github.com"}, "budget": map[string]any{"cardsPerDay": 2}}
			soul := morningSoul + "也用 web_fetch 看 api.github.com 上分给主人的 Issue。"
			plan = []fakemodel.ToolCall{mk(map[string]any{"op": "open", "id": "morning-todo"}),
				mk(map[string]any{"op": "spec", "id": "morning-todo", "spec": morningSpec + "\n\n## 第 2 版\n加上 GitHub 上分给主人的 Issue（api.github.com）。", "bot": def, "soul": soul}), ignore}
			if calls == 1 {
				m.record("open", lastResult)
			}
		case strings.Contains(text, "给网页巡检加上读 PDF"):
			m.current = "watch-pdf"
			plan = []fakemodel.ToolCall{mk(map[string]any{"op": "open", "id": "web-watch"}),
				mk(map[string]any{"op": "spec", "id": "web-watch", "spec": watchSpec + "\n\n## 第 2 版\n网页上的 PDF 也读出来比较：要一段解析 PDF 的脚本，约 250 行。", "bot": watchDef, "soul": watchSoul}), ignore}
		case strings.TrimSpace(text) == bots.ConfirmWords || strings.HasSuffix(strings.TrimSpace(text), bots.ConfirmWords):
			var gen map[string]any
			switch m.current {
			case "morning":
				gen = map[string]any{"op": "generate", "id": "morning-todo", "files": morningFiles, "parts": morningParts}
			case "watch":
				gen = map[string]any{"op": "generate", "id": "web-watch", "files": watchFiles,
					"parts": []any{map[string]any{"part": "读网页", "source": "builtin", "what": "web_fetch"}, map[string]any{"part": "记住上次", "source": "builtin", "what": "memory_*"}}}
			case "morning-v2":
				gen = map[string]any{"op": "generate", "id": "morning-todo", "parts": morningParts}
			case "watch-pdf":
				gen = map[string]any{"op": "generate", "id": "web-watch", "files": map[string]string{"scripts/pdf_extract.py": bigScript(250)},
					"parts": []any{map[string]any{"part": "解析 PDF", "source": "coding", "what": "scripts/pdf_extract.py，约 250 行"}}}
			}
			plan = []fakemodel.ToolCall{mk(gen), reply("好，动手了。"), ignore}
			if calls == 1 {
				m.record("generate-"+m.current, lastResult)
			}
		default:
			plan = []fakemodel.ToolCall{ignore}
		}
	}
	if calls < len(plan) {
		c := plan[calls]
		return &c, ""
	}
	return nil, "好"
}

func TestBotMaker(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "ADR 0012 B5：造 bot（访谈、规格书、组装、生成、检查、试跑、确认页、加为联系人、维护）", file: "botmaker.md"}
	var artifacts []string
	defer func() {
		deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)
		if len(artifacts) > 0 {
			dir := os.Getenv("ALCOVE_E2E_REPORT_DIR")
			if dir == "" {
				dir = "report"
			}
			f, err := os.OpenFile(filepath.Join(dir, r.file), os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				f.WriteString("\n" + strings.Join(artifacts, "\n") + "\n")
				f.Close()
			}
		}
	}()
	artifact := func(title, lang, body string) {
		artifacts = append(artifacts, "## "+title+"\n\n```"+lang+"\n"+strings.TrimSpace(body)+"\n```\n")
	}

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	mm := &makerModel{t: t}
	model.Respond = mm.respond

	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = (&inboxView{items: map[string]map[string]any{}}).post
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.MeshListenAddr = "-"
	cfg.BotRetry = time.Second
	cfg.TrialWait = 90 * time.Second
	cfg.TrialQuiet = 5 * time.Second
	cfg.ScratchDir = filepath.Join(work, "scratch")
	dataDir := cfg.DataDir
	devA := testApp(t, work, cfg)
	devA.Identity.Device = "设备A"
	if err := devA.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer devA.Close()
	devA.Sidecars.Services.Log = rec.log
	devA.Sidecars.Backoff = 100 * time.Millisecond
	devA.Sidecars.Env = append(devA.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir)
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s", strings.Join(rec.logs, "\n"))
			rec.mu.Unlock()
		}
	}()
	if _, err := devA.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-maker", ""); err != nil {
		t.Fatal(err)
	}
	home := devA.Identity.ID

	maker, err := devA.Bots.Get("maker")
	if err == nil && !slices.Contains(maker.Tools, bots.MakeTool) {
		err = fmt.Errorf("maker tools %v", maker.Tools)
	}
	r.step("首次启动种下第一方「造 bot」（maker，第 2 版带 bot_make）和「编码」（code）", err, fmt.Sprintf("maker v%d tools %v", maker.Version, maker.Tools))
	if err != nil {
		return
	}

	tgz := filepath.Join(work, filepath.Base(src))
	err = copyFile(src, tgz)
	if err == nil {
		s, serr := sig.Sign(tgz, priv)
		err = serr
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
	}
	if err == nil {
		plan, perr := devA.Plugins.Prepare(ctx, tgz)
		err = perr
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = devA.InstallPlugin(ctx, plan)
		}
	}
	if err == nil {
		err = waitFor(func() bool { st, ok := devA.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	if err == nil {
		err = waitFor(devA.Sidecars.HasBotsBrain, 10*time.Second)
	}
	r.step("安装 daily 并握手：它做各个 bot 的大脑，给「造 bot」声明 botmaker", err, "")
	if err != nil {
		return
	}

	say := func(text string) {
		t.Helper()
		if _, err := devA.SendToBot(ctx, "", "maker", text); err != nil {
			t.Fatal(err)
		}
	}
	makerLine := func(sub string, d time.Duration) (bots.Message, error) { return botReply(devA, home, "maker", sub, d) }
	// expect waits for a new line of 造 bot containing sub: one that was not
	// in the conversation when expect was called.
	expect := func(sub string) func(time.Duration) (bots.Message, error) {
		old := map[string]bool{}
		if conv, err := devA.BotConversation(home, "maker"); err == nil {
			for _, m := range conv.Messages {
				old[m.ID] = true
			}
		}
		return func(d time.Duration) (bots.Message, error) {
			var got bots.Message
			err := waitFor(func() bool {
				conv, _ := devA.BotConversation(home, "maker")
				for _, m := range conv.Messages {
					if m.From == "bot" && !old[m.ID] && strings.Contains(m.Text, sub) {
						got = m
						return true
					}
				}
				return false
			}, d)
			return got, err
		}
	}

	// 1. The interview: three question cards, answered.
	say("帮我做一个每天早上提醒我今天待办的 bot")
	_, err = makerLine("（1/5）什么时候提醒你", 120*time.Second)
	if err == nil {
		say("工作日早上 9 点")
		_, err = makerLine("（2/5）提醒发到哪里", 60*time.Second)
	}
	if err == nil {
		say("就在我们的对话里")
		_, err = makerLine("（3/5）要用哪些工具", 60*time.Second)
	}
	var cards []string
	if conv, cerr := devA.BotConversation(home, "maker"); cerr == nil {
		for _, m := range conv.Messages {
			if m.Kind == "question" && len(m.Card) > 0 {
				cards = append(cards, string(m.Card))
			}
		}
	}
	if err == nil && len(cards) < 3 {
		err = fmt.Errorf("%d question cards", len(cards))
	}
	r.step("访谈：造 bot 用 bot_make ask 发三张带选项的提问卡（第几轮/共五轮），主人逐个回答", err, firstOr(cards, ""))
	if err != nil {
		return
	}

	// 2. The spec; generate is refused until 按这个做.
	say("只看我的待办")
	var specMsg bots.Message
	specMsg, err = makerLine("规格书：「早安待办」", 60*time.Second)
	if err == nil {
		err = waitFor(func() bool { return mm.result("premature") != "" }, 30*time.Second)
	}
	premature := mm.result("premature")
	if err == nil && !strings.Contains(premature, "规格书还没确认") {
		err = fmt.Errorf("generate before 按这个做: %s", premature)
	}
	draft := devA.Workshop.Dir("morning-todo")
	if err == nil {
		for _, f := range []string{"BOT.md", "bot.json", "SOUL.md", "interview.md"} {
			if _, serr := os.Stat(filepath.Join(draft, f)); serr != nil {
				err = errors.Join(err, serr)
			}
		}
	}
	interviewMD, _ := os.ReadFile(filepath.Join(draft, "interview.md"))
	if err == nil && !(strings.Contains(string(interviewMD), "工作日早上 9 点") && strings.Contains(string(interviewMD), "（3/5）")) {
		err = fmt.Errorf("interview.md: %s", interviewMD)
	}
	r.step("规格书：spec 把 BOT.md、bot.json 草稿、SOUL.md 和访谈记录写进草稿区，对话里出「按这个做 / 再改改」", err, firstLine(specMsg.Text))
	r.step("待确认：主人回「按这个做」之前，generate 被宿主拒绝", errIf(err == nil && !strings.Contains(premature, "规格书还没确认"), "not refused"), clip(premature, 160))
	if tools := mm.result("tools"); tools == "" || !strings.Contains(tools, "todo_list") {
		r.step("组装：tools 列出可复用的内置工具与已装插件", fmt.Errorf("tools: %s", clip(tools, 200)), "")
	} else {
		r.step("组装：tools 列出可复用的内置工具与已装插件", nil, clip(tools, 160))
	}
	if err != nil {
		return
	}

	// 3. 按这个做 → generate → check → trial → the add-contact page.
	say(bots.ConfirmWords)
	var done bots.Message
	done, err = makerLine("试跑全过", 240*time.Second)
	gen := mm.result("generate-morning")
	st, _ := devA.Workshop.State("morning-todo")
	if err == nil && (st.Check == nil || !st.Check.OK) {
		err = fmt.Errorf("check %+v", st.Check)
	}
	r.step("生成与检查：按这个做之后 generate 写技能、试跑用例和部件表，第 9 节检查全过", errIf(st.Check == nil || !st.Check.OK, "check failed"), clip(gen, 200))
	parts, _ := os.ReadFile(filepath.Join(draft, "parts.md"))
	gitLog, gerr := exec.Command("git", "-C", draft, "log", "--format=%s").CombinedOutput()
	if gerr == nil && !strings.Contains(string(gitLog), "试跑第 1 轮") {
		gerr = fmt.Errorf("git log: %s", gitLog)
	}
	r.step("草稿区 git 管版本：规格书、生成、试跑各一次提交；部件表注明每个部件的来源", errors.Join(gerr, errIf(!strings.Contains(string(parts), "内置工具"), "parts.md")), strings.ReplaceAll(strings.TrimSpace(string(gitLog)), "\n", " ← "))
	trialMD, terr := os.ReadFile(filepath.Join(draft, "trial.md"))
	if terr == nil && (st.Trial == nil || st.Trial.Passed != 2 || len(st.Trial.Cases) != 2) {
		terr = fmt.Errorf("trial %+v", st.Trial)
	}
	if terr == nil && len(mm.requests("morning")) == 0 {
		terr = errors.New("no request carried the draft's SOUL")
	}
	r.step("试跑：草稿作为临时 bot（自己的 SOUL、空记忆、外发打桩）逐个跑用例，定时用例立即触发，2/2 通过，报告写 trial.md", errors.Join(err, terr), firstLine(done.Text))
	if err != nil || terr != nil {
		return
	}
	gone := waitFor(func() bool {
		_, serr := os.Stat(filepath.Join(devA.Bots.Dir, bots.TrialPrefix+"morning-todo"))
		return serr != nil
	}, 30*time.Second)
	if gone != nil {
		r.step("试跑结束后临时 bot 的文件夹清掉、不进联系人", errors.New("trial folder still there"), "")
	} else if _, ok := contactOf(devA, home, bots.TrialPrefix+"morning-todo"); ok {
		r.step("试跑结束后临时 bot 的文件夹清掉、不进联系人", errors.New("trial bot is a contact"), "")
	} else {
		r.step("试跑结束后临时 bot 的文件夹清掉、不进联系人", nil, "")
	}

	page, err := devA.BotDraftPage("morning-todo")
	if _, ok := contactOf(devA, home, "morning-todo"); ok && err == nil {
		err = errors.New("a contact before the owner confirmed")
	}
	labels := []string{}
	for _, it := range page.Items {
		labels = append(labels, it.Label+"="+it.Value)
	}
	for _, want := range []string{"触发", "工具", "要的插件", "能去哪些设备", "能不能碰工作区", "网络", "密钥", "外发目标", "能给谁派卡", "预算"} {
		if err == nil && !slices.ContainsFunc(page.Items, func(it bots.PermItem) bool { return it.Label == want }) {
			err = fmt.Errorf("page lacks %s", want)
		}
	}
	r.step("确认页：头像、名字、签名、来源和权限清单（触发、工具、插件、设备、工作区、网络、密钥、外发、派卡、预算）；确认前不是联系人", err, strings.Join(labels, "；"))
	pageJSON, _ := json.MarshalIndent(page, "", "  ")

	_, stale := devA.ConfirmBotDraft(ctx, "morning-todo", "r0.0.", nil)
	r.step("过期的确认页（页面版本对不上）确认不了", errIf(stale == nil || !strings.Contains(stale.Error(), "过期"), fmt.Sprint("stale confirm: ", stale)), fmt.Sprint(stale))
	b, err := devA.ConfirmBotDraft(ctx, "morning-todo", page.Stamp, nil)
	if err == nil && (b.Source != bots.SourceSelf || b.Version != 1) {
		err = fmt.Errorf("installed %+v", b.Def)
	}
	if err == nil {
		if c, ok := contactOf(devA, home, "morning-todo"); !ok || c.Source != bots.SourceSelf {
			err = fmt.Errorf("contact %+v", c)
		}
	}
	if err == nil {
		_, err = makerLine("已经加为联系人", 30*time.Second)
	}
	r.step("加为联系人：主人确认后 bot 文件夹装进 bots/morning-todo（来源「自己做的」，第 1 版），造 bot 在对话里说一句", err, b.Dir)
	if err != nil {
		return
	}
	before := len(mm.requests("morning"))
	if _, err = devA.SendToBot(ctx, "", "morning-todo", "今天有什么待办？"); err == nil {
		_, err = botReply(devA, home, "morning-todo", "早上好", 120*time.Second)
	}
	if err == nil {
		reqs := mm.requests("morning")
		if len(reqs) <= before || !strings.Contains(reqs[len(reqs)-1], baselineBit) {
			err = errors.New("the first run's request lacks the SOUL or the baseline")
		}
	}
	r.step("首次运行：给新联系人发「今天有什么待办？」，它自己的大脑（SOUL 加底线）调 todo_list 后回答", err, "")
	artifact("规格书 BOT.md（morning-todo）", "markdown", readOr(filepath.Join(draft, "BOT.md")))
	artifact("访谈记录 interview.md", "markdown", string(interviewMD))
	artifact("部件表 parts.md", "markdown", string(parts))
	artifact("试跑报告 trial.md", "markdown", string(trialMD))
	artifact("添加联系人确认页（morning-todo）", "json", string(pageJSON))

	// 4. A bot that asks for network "*".
	say("再做一个盯网页变化的 bot")
	_, err = makerLine("要盯哪些网站", 60*time.Second)
	if err == nil {
		say("什么网站都可能")
		_, err = makerLine("规格书：「网页巡检」", 60*time.Second)
	}
	if err == nil {
		say(bots.ConfirmWords)
		_, err = makerLine("「网页巡检」试跑全过", 240*time.Second)
	}
	var watchPage bots.Page
	if err == nil {
		watchPage, err = devA.BotDraftPage("web-watch")
	}
	var star *bots.PermItem
	for i := range watchPage.Items {
		if watchPage.Items[i].Tick == bots.TickNetworkAll {
			star = &watchPage.Items[i]
		}
	}
	if err == nil && (star == nil || star.Checked) {
		err = fmt.Errorf("network * item %+v", star)
	}
	starJSON, _ := json.Marshal(star)
	r.step("要 * 网络的 bot：确认页上「网络：放开全部（*）」单独一项，缺省不勾", err, string(starJSON))
	if err == nil {
		var wb bots.Bot
		wb, err = devA.ConfirmBotDraft(ctx, "web-watch", watchPage.Stamp, nil)
		if err == nil && slices.Contains(wb.Permissions.Network, "*") {
			err = fmt.Errorf("installed network %v", wb.Permissions.Network)
		}
		r.step("不勾就确认：装好的 bot.json 里没有 *，网络只走白名单（这里为空）", err, fmt.Sprintf("network %v", wb.Permissions.Network))
	}
	if err != nil {
		return
	}

	// 5. A script over 200 lines becomes a card for the coding bot.
	wait := expect("规格书：「网页巡检」")
	say("给网页巡检加上读 PDF 的本事")
	_, err = wait(60 * time.Second)
	var codeCard board.Card
	if err == nil {
		say(bots.ConfirmWords)
		err = waitFor(func() bool {
			cards, _ := devA.Board.List()
			for _, c := range cards {
				if c.Assignee == "code" && strings.Contains(c.Title, "pdf_extract.py") {
					codeCard = c
					return true
				}
			}
			return false
		}, 120*time.Second)
	}
	if err == nil && (codeCard.State != board.Proposed || codeCard.Origin != "bot:maker" || codeCard.WorkspaceID == "") {
		err = fmt.Errorf("card %+v", codeCard)
	}
	if _, serr := os.Stat(filepath.Join(devA.Workshop.Dir("web-watch"), "scripts", "pdf_extract.py")); err == nil && serr == nil {
		err = errors.New("the 250-line script was written into the draft")
	}
	var wst bots.DraftState
	if err == nil {
		// The card is made inside generate, before the draft's stage is saved.
		_ = waitFor(func() bool { wst, _ = devA.Workshop.State("web-watch"); return wst.Stage == bots.StageCoding }, 10*time.Second)
	}
	if err == nil && wst.Stage != bots.StageCoding {
		err = fmt.Errorf("stage %s", wst.Stage)
	}
	r.step("超过 200 行的脚本：不写进草稿，变成一张派给「编码」的卡片（造 bot 提议，主人点派出才开工），草稿停在等编码；卡片绑定草稿的工作区，派出后执行者有处可跑", err,
		fmt.Sprintf("%s「%s」%s origin %s workspace %s", codeCard.ID, codeCard.Title, codeCard.State, codeCard.Origin, codeCard.WorkspaceID))
	artifact("给编码 bot 的卡片", "markdown", codeCard.Title+"\n\n"+codeCard.Body)

	// 6. 维护: change 早安待办; the page lists only what changed.
	wait = expect("规格书：「早安待办」")
	say("改一下早安待办：也看看 GitHub 上分给我的 Issue")
	_, err = wait(60 * time.Second)
	if err == nil {
		say(bots.ConfirmWords)
		err = waitFor(func() bool {
			s, _ := devA.Workshop.State("morning-todo")
			return s.Stage == bots.StageProposed && s.Base == 1
		}, 240*time.Second)
	}
	var v2 bots.Page
	if err == nil {
		v2, err = devA.BotDraftPage("morning-todo")
	}
	changed := []string{}
	for _, it := range v2.Items {
		changed = append(changed, fmt.Sprintf("%s=%s(expanded=%v)", it.Label, it.Value, it.Expanded))
		if err == nil && (!it.Changed || !it.Expanded) {
			err = fmt.Errorf("item %+v", it)
		}
	}
	if err == nil && (len(v2.Items) != 2 || v2.Base != 1 || v2.Version != 2) {
		err = fmt.Errorf("page base %d version %d items %v", v2.Base, v2.Version, changed)
	}
	r.step("维护：open 打开已有的 bot，重写规格书、生成、试跑；确认页只列变化（工具、网络），扩大的标红", err, strings.Join(changed, "；"))
	if err == nil {
		var nb bots.Bot
		nb, err = devA.ConfirmBotDraft(ctx, "morning-todo", v2.Stamp, nil)
		if err == nil && (nb.Version != 2 || !slices.Contains(nb.Permissions.Network, "api.github.com")) {
			err = fmt.Errorf("installed %+v", nb.Def)
		}
		if err == nil {
			if _, serr := os.Stat(filepath.Join(nb.Dir, "memory")); serr != nil {
				err = serr
			}
		}
		r.step("确认后更新到第 2 版，记忆目录留着", err, fmt.Sprintf("v%d network %v", nb.Version, nb.Permissions.Network))
	}
	v2JSON, _ := json.MarshalIndent(v2, "", "  ")
	artifact("维护时的确认页（只列变化）", "json", string(v2JSON))
}

func firstOr(xs []string, def string) string {
	if len(xs) == 0 {
		return def
	}
	return xs[0]
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func errIf(cond bool, msg string) error {
	if cond {
		return errors.New(msg)
	}
	return nil
}

func readOr(p string) string {
	raw, err := os.ReadFile(p)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

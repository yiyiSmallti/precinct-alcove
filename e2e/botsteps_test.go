//go:build darwin && e2e

// What a bot does shows in its conversation while it does it: a real Index
// runs the daily plugin's brain for a bot, a scripted model thinks, reads,
// sends a subagent and replies, and the window is driven the way the owner
// drives it.
//
// Ways this can fail, each checked below:
//  1. While the bot works nothing shows until its reply lands (the black
//     box): not the files it reads, not that it is at work.
//  2. A subagent is one silent row: not what it was sent to do, nor the
//     steps it takes while it runs.
//  3. The answer is not seen being written: it lands whole once the turn
//     is over; or it shows twice once its message is here; or what the bot
//     says before a call is lost.
//  4. After the reply the steps are gone, still turn, or stand under the
//     reply instead of over it; the folded line does not open again.
//  5. The next turn's steps join the first turn's, or stand over the
//     message that asked for them.
//  6. Index's own conversation stays a black box.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-steps.md, and screenshots into ALCOVE_SCREENS.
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
	stepsChild   = "SUBTASK-7c2"
	stepsThought = "先看说明文件，再派人去数"
	stepsSaid    = "我先看看说明文件"
)

// stepsModel plays a brain and its subagent. gates hold an answer until
// the test has looked at the window.
type stepsModel struct {
	dir   string
	mu    sync.Mutex
	gates map[string]chan struct{}
	at    map[string]bool
}

func (m *stepsModel) hold(name string) {
	m.mu.Lock()
	g := m.gates[name]
	m.at[name] = true
	m.mu.Unlock()
	if g != nil {
		<-g
	}
}

func (m *stepsModel) open(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g := m.gates[name]; g != nil {
		close(g)
		delete(m.gates, name)
	}
}

func (m *stepsModel) reached(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.at[name]
}

func (m *stepsModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	var trigger, text string
	child, calls := false, 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch {
			case b.Type == "tool_use":
				calls++
			case b.Type == "text" && msg.Role == "user":
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, calls = card.TriggerID, card.Text, 0
				} else if strings.Contains(b.Text, stepsChild) {
					child = true
				}
			}
		}
	}
	if child && trigger == "" {
		switch calls {
		case 0:
			return &fakemodel.ToolCall{Name: "glob", Input: map[string]any{"pattern": "*.md", "path": m.dir}}, ""
		case 1:
			return &fakemodel.ToolCall{Name: "read", Input: map[string]any{"file_path": filepath.Join(m.dir, "child.md")}}, ""
		}
		m.hold("child")
		return nil, "一共两份说明。"
	}
	if trigger == "" {
		return nil, "好"
	}
	plan := []fakemodel.ToolCall{{Name: "read", Input: map[string]any{"file_path": filepath.Join(m.dir, "second.md")}}}
	if strings.Contains(text, "第一件") {
		plan = []fakemodel.ToolCall{
			{Name: "read", Input: map[string]any{"file_path": filepath.Join(m.dir, "parent.md")}},
			{Name: "subagent", Input: map[string]any{"description": "数一数说明文件", "prompt": stepsChild + " 数一数说明文件"}},
		}
	}
	if calls < len(plan) {
		return &plan[calls], ""
	}
	m.hold("reply:" + text)
	return nil, stepsAnswer(text)
}

// stepsAnswer is long, so that its pieces take a while to come.
func stepsAnswer(text string) string {
	return "答完「" + text + "」。" + strings.Repeat("这一句是为了让回复写得久一点。", 12) + "到此为止。"
}

func TestBotStepsInTheWindow(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "bot 对话实时显示执行步骤", file: "bot-steps.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	docs := filepath.Join(work, "docs")
	must(os.Mkdir(docs, 0o755))
	for _, n := range []string{"parent.md", "child.md", "second.md"} {
		must(os.WriteFile(filepath.Join(docs, n), []byte("说明 "+n+"\n"), 0o600))
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	sm := &stepsModel{dir: docs, at: map[string]bool{}, gates: map[string]chan struct{}{
		"child": make(chan struct{}), "reply:第一件": make(chan struct{}), "reply:第二件": make(chan struct{}), "reply:问 Index": make(chan struct{}),
	}}
	defer func() {
		for _, n := range []string{"child", "reply:第一件", "reply:第二件", "reply:问 Index"} {
			sm.open(n)
		}
	}()
	model.Respond = sm.respond
	model.Pace = 60 * time.Millisecond
	model.Preamble = func(body []byte) string {
		if strings.Contains(string(body), "parent.md") || strings.Contains(string(body), stepsChild) {
			return ""
		}
		return stepsSaid
	}
	model.Think = func([]byte) string { return stepsThought }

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
	cr, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-steps", "")
	must(err)
	must(a.SaveSettings(app.Settings{DefaultCredential: cr.ID}))
	home := a.Identity.ID
	_, err = a.PutBot(bots.Def{ID: "gamma", Name: "伽马", Signature: "会干活的", Source: bots.SourceSelf, Home: home, Triggers: []bots.Trigger{{Kind: "chat"}}}, "---\nname: 伽马\n---\n你是伽马。")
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
			if f, err := os.Create(filepath.Join(d, name+".png")); err == nil {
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
	all := func(parts ...string) func() bool {
		return func() bool { return !slices.ContainsFunc(parts, func(p string) bool { return !has(p) }) }
	}
	// above is whether part a is drawn over part b.
	order := func(parts ...string) error {
		var at []int
		texts := tt.Texts()
		for _, p := range parts {
			at = append(at, slices.IndexFunc(texts, func(s string) bool { return strings.Contains(s, p) }))
		}
		if slices.Contains(at, -1) || !slices.IsSorted(at) {
			return fmt.Errorf("顺序不对 %v %v；界面：%v", parts, at, texts)
		}
		return nil
	}
	say := func(text string) error {
		if err := tt.Click("消息"); err != nil {
			return err
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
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

	must(see("伽马", func() bool { return tt.Click("伽马") == nil }))
	must(see("伽马的对话", func() bool { return has("在下面给它发消息") }))

	err = say("第一件")
	if err == nil {
		err = see("子代理的步骤", func() bool {
			return sm.reached("child") && all(stepsSaid, "parent.md", "数一数说明文件", "child.md")()
		})
	}
	if err == nil && has("答完「第一件」") {
		err = fmt.Errorf("回复已经到了，看不出是不是实时")
	}
	if err == nil && !has("正在处理") {
		err = fmt.Errorf("标题旁没说正在处理：%v", tt.Texts())
	}
	if err == nil {
		err = order("第一件", stepsSaid, "parent.md", "数一数说明文件", "child.md")
	}
	shot("1-subagent-running")
	check("回复到来之前，就能看到它读的文件、派出的子代理和子代理自己的步骤", err, "")

	sm.open("child")
	err = see("停在写回复之前", func() bool { return sm.reached("reply:第一件") && has("正在") })
	shot("2-before-reply")
	if err == nil && has("答完「第一件」") {
		err = fmt.Errorf("回复先到了")
	}
	check("子代理做完、还没写回复时，仍有一行说它在做", err, "")

	posted := func(text string) bool {
		conv, _ := a.BotConversation(home, "gamma")
		return slices.ContainsFunc(conv.Messages, func(m bots.Message) bool { return m.From == "bot" && strings.Contains(m.Text, "答完「"+text+"」") })
	}
	sm.open("reply:第一件")
	err = see("正在写的答复", func() bool { return has("答完「第一件」") })
	if err == nil && (posted("第一件") || has("到此为止")) {
		err = fmt.Errorf("答复写完才出现，不是边写边显示")
	}
	shot("3-writing")
	check("答复边写边显示，这时消息还没发出来", err, "")

	err = see("答复成了消息", func() bool { return posted("第一件") && has("到此为止") && !has("正在处理") })
	shot("4-replied")
	if err == nil {
		n := 0
		for _, x := range tt.Texts() {
			if strings.Contains(x, "答完「第一件」") {
				n++
			}
		}
		if n != 1 {
			err = fmt.Errorf("答复显示了 %d 次：%v", n, tt.Texts())
		}
	}
	if err == nil {
		err = order("第一件", "数一数说明文件", "答完「第一件」")
	}
	check("消息到了：答复只显示一次，步骤留在它上方且不再转", err, "")

	fold := ""
	for _, x := range tt.Texts() {
		if strings.Contains(x, "数一数说明文件") {
			fold = x
		}
	}
	if !has("child.md") {
		err = tt.Click(fold)
		tt.Frame()
	}
	if err == nil {
		err = see("展开的子代理", all("child.md", "一共两份说明"))
	}
	shot("5-reopened")
	check("收起的子代理点开，能再看它的步骤和回答", err, fold)

	err = say("第二件")
	if err == nil {
		err = see("第二轮的步骤", func() bool { return sm.reached("reply:第二件") && has("second.md") })
	}
	if err == nil {
		err = order("答完「第一件」", "第二件", "second.md")
	}
	shot("6-second-turn")
	check("下一轮的步骤排在它自己那条消息下面，不并进上一轮", err, "")
	sm.open("reply:第二件")
	err = see("第二个回复", func() bool { return posted("第二件") && has("答完「第二件」") })
	check("第二轮正常收尾", err, "")

	sh.OpenInbox(dailyPlugin)
	tt.Frame()
	err = say("问 Index")
	if err == nil {
		err = see("Index 的步骤", func() bool { return sm.reached("reply:问 Index") && has("second.md") })
	}
	shot("7-index")
	if err == nil {
		sm.open("reply:问 Index")
		err = see("Index 的答复成了消息", func() bool {
			return has("到此为止") && !has("正在") && !has("思考中")
		})
	}
	if err == nil {
		// The owner's line, the steps, the answer: each once, in order.
		texts := tt.Texts()
		q, step := slices.Index(texts, "问 Index"), slices.IndexFunc(texts, func(x string) bool { return strings.Contains(x, "second.md") })
		n, ans := 0, -1
		for i, x := range texts {
			if strings.Contains(x, "答完「问 Index」") {
				n, ans = n+1, i
			}
		}
		if n != 1 || q < 0 || q > step || step > ans {
			err = fmt.Errorf("问在 %d、步骤在 %d、答复在 %d（%d 次）：%v", q, step, ans, n, texts)
		}
	}
	shot("8-index-replied")
	check("和 Index 自己的对话也实时显示步骤", err, "")
}

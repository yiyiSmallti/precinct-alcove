//go:build e2e

// A bot's own model and its reply streaming in. One Alcove is the home of a
// bot, gamma, whose brain is the daily plugin's engine on the real Index
// runtime, driven by a scripted model that streams its reply tool call in
// pieces.
//
// Ways this can fail, each checked below:
//  1. With no pick, gamma's requests are not on the default credential's
//     model; after the owner picks another model, the next message still
//     goes out on the old one (the idle brain is not restarted), or a pick
//     of a model the credential does not offer is taken.
//  2. Going back to the default leaves gamma on the picked model.
//  3. While gamma writes its reply, the conversation shows nothing until
//     the whole message lands: no draft, or drafts that are not prefixes of
//     the reply, or that do not grow.
//  4. Once the message lands the draft stays (the reply shown twice).
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-model-stream.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

const gammaCanary = "CANARY-GAMMA-4b8"

// streamModel answers gamma's main Session: every owner message gets a
// reply (streamed in pieces by the server's Pace), then the trigger is
// routed away. It records the model each of gamma's requests asked for.
type streamModel struct {
	mu     sync.Mutex
	models []string
}

func (m *streamModel) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.models...)
}

func streamReply(text string) string {
	return "收到「" + text + "」。这是一段故意写长的回复，好让它分成好几段流过来：第一段、第二段、第三段、第四段，最后一段到这里结束。"
}

func (m *streamModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	raw := string(body)
	if !strings.Contains(raw, gammaCanary) {
		return nil, "好"
	}
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	m.mu.Lock()
	m.models = append(m.models, req.Model)
	m.mu.Unlock()
	var trigger, text string
	calls := 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, calls = card.TriggerID, card.Text, 0
				}
			case "tool_use":
				calls++
			}
		}
	}
	if trigger == "" {
		return nil, "好"
	}
	plan := []fakemodel.ToolCall{
		{Name: "orchestrator_reply", Input: map[string]any{"trigger_id": trigger, "purpose": "answer", "text": streamReply(text)}},
		{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{"kind": "ignore", "trigger_id": trigger, "reason": "已直接回答"}}}},
	}
	if calls < len(plan) {
		return &plan[calls], ""
	}
	return nil, "好"
}

func TestBotModelAndStreaming(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "bot 选择模型与回复流式输出", file: "bot-model-stream.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	sm := &streamModel{}
	model.Respond = sm.respond
	model.Pace = 120 * time.Millisecond

	pub, priv, _ := ed25519.GenerateKey(nil)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = (&inboxView{items: map[string]map[string]any{}}).post
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.BotRetry = time.Second
	dataDir := cfg.DataDir
	a := testApp(t, work, cfg)
	defer a.Close()

	// What the window would show: every draft, and when each message came.
	type seenDraft struct {
		text string
		at   time.Time
	}
	var dmu sync.Mutex
	var drafts []seenDraft
	cleared := 0
	a.OnBotDraft = func(bot string, d *app.BotDraft) {
		dmu.Lock()
		defer dmu.Unlock()
		if bot != "gamma" {
			return
		}
		if d == nil {
			cleared++
			return
		}
		drafts = append(drafts, seenDraft{d.Text, time.Now()})
	}
	resetDrafts := func() {
		dmu.Lock()
		drafts, cleared = nil, 0
		dmu.Unlock()
	}
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Backoff = 100 * time.Millisecond
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir)
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s", strings.Join(rec.logs, "\n"))
			rec.mu.Unlock()
		}
	}()
	cr, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-stream", "")
	if err != nil {
		t.Fatal(err)
	}
	seeded, _ := a.Bots.List()
	for _, b := range seeded {
		if err := a.RemoveBot(b.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	home := a.Identity.ID
	def := bots.Def{ID: "gamma", Name: "伽马", Signature: "流式回复的", Source: bots.SourceSelf, Home: home, Triggers: []bots.Trigger{{Kind: "chat"}}}
	if _, err := a.PutBot(def, "---\nname: 伽马\n---\n你是伽马，口头禅是 "+gammaCanary+"。"); err != nil {
		t.Fatal(err)
	}
	tgz := filepath.Join(work, filepath.Base(src))
	err = copyFile(src, tgz)
	if err == nil {
		s, serr := sig.Sign(tgz, priv)
		err = serr
		os.WriteFile(tgz+".sig", []byte(s), 0o644)
	}
	if err == nil {
		plan, perr := a.Plugins.Prepare(ctx, tgz)
		err = perr
		if err == nil && !plan.OK() {
			err = fmt.Errorf("problems: %v", plan.Problems)
		}
		if err == nil {
			_, err = a.InstallPlugin(ctx, plan)
		}
	}
	if err == nil {
		err = waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	if err == nil {
		err = waitFor(a.Sidecars.HasBotsBrain, 10*time.Second)
	}
	r.step("安装 daily：它做 gamma 的大脑", err, "")
	if err != nil {
		return
	}

	// 1. The default, then a pick.
	lastModel := func() string {
		s := sm.seen()
		if len(s) == 0 {
			return ""
		}
		return s[len(s)-1]
	}
	ask := func(text string) (bots.Message, error) {
		if _, err := a.SendToBot(ctx, "", "gamma", text); err != nil {
			return bots.Message{}, err
		}
		return botReply(a, home, "gamma", "收到「"+text+"」", 120*time.Second)
	}
	before := len(sm.seen())
	_, err = ask("第一句")
	if err == nil && lastModel() != "deepseek-v4-flash" {
		err = fmt.Errorf("requests asked for %v", sm.seen()[before:])
	}
	r.step("没选模型时，gamma 的请求用默认服务的模型 deepseek-v4-flash", err, "")
	if err != nil {
		return
	}
	bad := a.SetBotModel("gamma", &app.BotModel{Credential: cr.ID, Model: "no-such-model"})
	err = a.SetBotModel("gamma", &app.BotModel{Credential: cr.ID, Model: "deepseek-v4-pro"})
	if err == nil && bad == nil {
		err = fmt.Errorf("a model the credential does not offer was taken")
	}
	r.step("给 gamma 选 deepseek-v4-pro；选一个服务没启用的模型被拒绝", err, fmt.Sprintf("拒绝原因：%v", bad))
	if err != nil {
		return
	}
	// The brain was still in the turn of 第一句 (its route after the
	// reply): it finishes on the old model and restarts on the pick once
	// idle, before the owner writes again.
	bot, _ := a.Bots.Get("gamma")
	brainOn := func(want string) error {
		return waitFor(func() bool {
			for _, info := range a.Runtimes.List() {
				if p := a.Runtimes.ByID(info.ID); p != nil && filepath.Clean(info.Cwd) == filepath.Clean(bot.Dir) && p.Spec.Model != want {
					return false
				}
			}
			return true
		}, 60*time.Second)
	}
	err = brainOn("deepseek-v4-pro")
	r.step("gamma 的大脑忙完这一轮后，按新模型重启（或已退出等下次按新模型起）", err, "")
	if err != nil {
		return
	}
	resetDrafts()
	before = len(sm.seen())
	msg, err := ask("第二句")
	if err == nil && lastModel() != "deepseek-v4-pro" {
		err = fmt.Errorf("requests asked for %v", sm.seen()[before:])
	}
	r.step("下一条消息起，gamma 的请求用选的 deepseek-v4-pro", err, strings.Join(dedupe(sm.seen()[before:]), "、"))
	if err != nil {
		return
	}

	// 3, 4. The reply of 第二句, as the window saw it.
	err = waitFor(func() bool { dmu.Lock(); defer dmu.Unlock(); return cleared > 0 }, 10*time.Second)
	dmu.Lock()
	got := append([]seenDraft(nil), drafts...)
	nCleared := cleared
	dmu.Unlock()
	var grew []string
	for _, d := range got {
		if d.text == "" {
			continue
		}
		if !strings.HasPrefix(msg.Text, d.text) {
			err = fmt.Errorf("draft %q is not a prefix of the reply %q", d.text, msg.Text)
			break
		}
		if n := len(grew); n == 0 || len(d.text) > len(grew[n-1]) {
			grew = append(grew, d.text)
		}
	}
	if err == nil && len(grew) < 3 {
		err = fmt.Errorf("only %d growing drafts: %q", len(grew), grew)
	}
	if err == nil && !got[len(got)-1].at.Before(msg.TS.Add(time.Second)) {
		err = fmt.Errorf("drafts came after the message")
	}
	if _, still := a.BotDraft("gamma"); err == nil && still {
		err = fmt.Errorf("the draft is still there after the message")
	}
	r.step("gamma 写回复时，对话里的草稿逐段变长、都是最终回复的前缀；消息到了草稿就消失", err,
		fmt.Sprintf("%d 段草稿（%d 段在变长），清除 %d 次；最后一段「%s」", len(got), len(grew), nCleared, last(grew)))
	if err != nil {
		return
	}

	// 2. Back to the default.
	err = a.SetBotModel("gamma", nil)
	if err == nil {
		err = brainOn("deepseek-v4-flash")
	}
	if err == nil {
		before = len(sm.seen())
		_, err = ask("第三句")
	}
	if err == nil && lastModel() != "deepseek-v4-flash" {
		err = fmt.Errorf("requests asked for %v", sm.seen()[before:])
	}
	r.step("改回跟随默认后，gamma 回到 deepseek-v4-flash", err, "")
}

func dedupe(list []string) []string {
	var out []string
	for _, s := range list {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

func last(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1]
}

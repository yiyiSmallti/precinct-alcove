//go:build e2e

// ADR 0012 B1 and B2: bots as contacts and the board. Device A is the home
// of two bots, alpha and beta, whose brains are the daily plugin's engine
// (one per bot folder) driven by a scripted model; device B is a second,
// separate Alcove instance paired with A on loopback, with no plugin.
//
// Ways this can fail, each checked below:
//  1. A bot's request lacks its own SOUL or Alcove's baseline, or carries
//     the other bot's SOUL.
//  2. A memory alpha writes shows up in beta's requests (one engine store).
//  3. A message sent on B to alpha never reaches A, or alpha's reply never
//     comes back to B.
//  4. With A gone, B still shows alpha online, or loses the message instead
//     of queueing it; once A is back the message is not delivered.
//  5. A card given to alpha does not go queued → running → waiting with
//     the question, or the answer does not reach the work, or it never ends
//     done with its deliverable.
//  6. A card alpha gives beta lands queued instead of proposed, or the
//     fourth level of a card chain is accepted.
//  7. A card bound to a workspace is missing from the task panel.
//  8. A schedule trigger never makes its card.
//
// Needs DOVETAIL_DAILY_TGZ (a daily package with the bots capability),
// ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES.
// Writes e2e/report/bots.md.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sig"
)

const (
	alphaCanary = "CANARY-ALPHA-7f3"
	betaCanary  = "CANARY-BETA-91c"
	secretWord  = "X-SECRET-42"
	baselineBit = "Your persona governs how you speak"
)

// botsModel scripts every session on device A: each bot's main session,
// told apart by the SOUL canary in its request, and the task session a
// card's Ticket runs in.
type botsModel struct {
	t  *testing.T
	mu sync.Mutex
	// bodies are the requests of each bot's main session.
	bodies map[string][]string
	// deep is what card_create answered for the fourth level.
	deep string
	// asked counts the task session's questions.
	asked int
}

var (
	cardIDRe    = regexp.MustCompile(`卡片 (card-[0-9a-f]+)`)
	cardIDAnyRe = regexp.MustCompile(`card-[0-9a-f]{12}`)
)

const taskMarker = "你在替用户的助手（Index）执行一个任务"

func (m *botsModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := string(body)
	if f := os.Getenv("BOTS_E2E_MODEL_LOG"); f != "" {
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
	// The task session of the card's Ticket.
	for _, msg := range req.Messages {
		if msg.Role == "user" && strings.Contains(string(msg.Content), taskMarker) {
			// Its first turn asks; once the answer is in, it delivers.
			answered := false
			for _, mm := range req.Messages {
				if mm.Role == "user" && strings.Contains(string(mm.Content), "发给老板") && !strings.Contains(string(mm.Content), taskMarker) {
					answered = true
				}
			}
			if !answered {
				m.asked++
				return nil, "周报的材料我看过了，还差一件事。\n问用户：周报发给谁？"
			}
			return nil, "周报已整理好，按你说的发给老板。"
		}
	}
	bot := ""
	switch {
	case strings.Contains(raw, alphaCanary):
		bot = "alpha"
	case strings.Contains(raw, betaCanary):
		bot = "beta"
	}
	if bot == "" {
		return nil, "好"
	}
	if m.bodies == nil {
		m.bodies = map[string][]string{}
	}
	m.bodies[bot] = append(m.bodies[bot], raw)

	var trigger, text, lastResult, report, ticket string
	calls, sinceReport := 0, 0
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, calls, report, lastResult = card.TriggerID, card.Text, 0, "", ""
				}
				var notice struct{ Kind string }
				if json.Unmarshal([]byte(b.Text), &notice) == nil && notice.Kind == "worker_report" {
					report, sinceReport = b.Text, 0
				}
			case "tool_use":
				calls++
				sinceReport++
			case "tool_result":
				lastResult = string(b.Content)
				if mm := ticketIDRe.FindStringSubmatch(lastResult); mm != nil {
					ticket = mm[1]
				}
			}
		}
	}
	if report != "" {
		if sinceReport > 0 || !strings.Contains(report, "ready") {
			return nil, "好"
		}
		var rep struct {
			Ticket struct {
				ID string `json:"ticket_id"`
			} `json:"ticket"`
			Summary string `json:"summary"`
		}
		json.Unmarshal([]byte(report), &rep)
		return &fakemodel.ToolCall{Name: "orchestrator_reply", Input: map[string]any{"ticket_id": rep.Ticket.ID, "purpose": "result", "text": "做完了：" + rep.Summary}}, ""
	}
	if trigger == "" {
		return nil, "好"
	}
	reply := func(s string) fakemodel.ToolCall {
		return fakemodel.ToolCall{Name: "orchestrator_reply", Input: map[string]any{"trigger_id": trigger, "purpose": "answer", "text": s}}
	}
	ignore := fakemodel.ToolCall{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{"kind": "ignore", "trigger_id": trigger, "reason": "已直接回答，不需要建工单"}}}}
	var plan []fakemodel.ToolCall
	switch {
	case strings.Contains(trigger, "-a-"):
		// The owner's answer to the card's question: it goes to the card's Ticket.
		if ticket == "" {
			m.t.Logf("model: answer %s without a ticket", trigger)
			return nil, "好"
		}
		plan = []fakemodel.ToolCall{{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{
			"kind": "attach", "trigger_id": trigger, "ticket_id": ticket}}}}}
	case bot == "alpha" && strings.Contains(text, "整理周报"):
		id := ""
		if mm := cardIDRe.FindStringSubmatch(text); mm != nil {
			id = mm[1]
		}
		plan = []fakemodel.ToolCall{
			{Name: "card_create", Input: map[string]any{"title": "核对周报里的数字", "assignee": "beta", "parent": id}},
			{Name: "orchestrator_route", Input: map[string]any{"decisions": []any{map[string]any{
				"kind": "accept", "trigger_id": trigger, "title": "整理周报", "worktree_name": "weekly-report",
				"acknowledgement": "好的，我来整理这周的周报。"}}}},
		}
	case bot == "alpha" && strings.Contains(text, "派第四层"):
		parent := cardIDAnyRe.FindString(text)
		plan = []fakemodel.ToolCall{{Name: "card_create", Input: map[string]any{"title": "第四层卡片", "assignee": "beta", "parent": parent}}}
		if calls == 1 {
			m.deep = lastResult
		}
		if calls >= 1 {
			plan = append(plan, reply("第四层派卡的结果："+m.deep), ignore)
		}
	case strings.Contains(text, "跨设备"):
		plan = []fakemodel.ToolCall{reply("收到你从另一台设备发来的消息。"), ignore}
	case strings.Contains(text, "你好"):
		plan = []fakemodel.ToolCall{reply("你好，我是 " + bot + "。"), ignore}
	case strings.Contains(text, "记住暗号"):
		plan = []fakemodel.ToolCall{
			{Name: "memory_write", Input: map[string]any{"label": "暗号", "text": "暗号是 " + secretWord, "trigger_id": trigger}},
			reply("记住了暗号。"), ignore}
	case strings.Contains(text, "暗号是什么"):
		plan = []fakemodel.ToolCall{{Name: "memory_read", Input: map[string]any{"query": "暗号", "limit": 5}}}
		if calls >= 1 {
			answer := "我不知道暗号。"
			if strings.Contains(lastResult, secretWord) {
				answer = "暗号是 " + secretWord + "（来自记忆）。"
			}
			plan = append(plan, reply(answer), ignore)
		}
	case strings.Contains(text, "离线时"):
		plan = []fakemodel.ToolCall{reply("收到你在我离线时排队的消息。"), ignore}
	default:
		plan = []fakemodel.ToolCall{ignore}
	}
	if calls < len(plan) {
		c := plan[calls]
		return &c, ""
	}
	return nil, "好"
}

func (m *botsModel) requests(bot string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies[bot]...)
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// botReply waits for a bot line containing sub in the conversation home/bot
// as device a keeps it.
func botReply(a *app.App, home, bot, sub string, d time.Duration) (bots.Message, error) {
	var got bots.Message
	err := waitFor(func() bool {
		conv, _ := a.BotConversation(home, bot)
		for _, m := range conv.Messages {
			if m.From == "bot" && strings.Contains(m.Text, sub) {
				got = m
				return true
			}
		}
		return false
	}, d)
	if err != nil {
		conv, _ := a.BotConversation(home, bot)
		b, _ := json.Marshal(conv.Messages)
		err = fmt.Errorf("%w; conversation %s", err, b)
	}
	return got, err
}

func contactOf(a *app.App, home, id string) (app.Contact, bool) {
	for _, c := range a.Contacts() {
		if c.ID == id && c.Home == home {
			return c, true
		}
	}
	return app.Contact{}, false
}

func TestBots(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	cfg := testHost(t, work)
	r := &report{t: t, title: "ADR 0012 B1/B2：bot 联系人、各自 SOUL 与记忆、跨设备收发与离线排队、看板卡片", file: "bots.md"}
	defer deviceReport(r, work, fmt.Sprintf("%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)), true)

	model, err := fakemodel.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	bm := &botsModel{t: t}
	model.Respond = bm.respond

	// The workspace the card's Ticket runs in: a git repository.
	repo := filepath.Join(work, "reports")
	os.MkdirAll(repo, 0o755)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("reports\n"), 0o644)
	git("add", "-A")
	git("commit", "-m", "init")

	// Device A: home of the bots. A fixed port, so that B finds it again
	// after it restarts; the same secrets, so that it is the same device.
	pub, priv, _ := ed25519.GenerateKey(nil)
	secA := &memSecrets{m: map[string][]byte{}}
	var clockOffset atomic.Int64
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	var wsID atomic.Value
	wsID.Store("")
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.SidecarUI = rec
	cfg.Inbox = (&inboxView{items: map[string]map[string]any{}}).post
	cfg.Secrets = secA
	cfg.MeshListenAddr = freePort(t)
	cfg.BotRetry = time.Second
	cfg.Clock = func() time.Time { return time.Now().Add(time.Duration(clockOffset.Load())) }
	cfg.ConfirmTask = func(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool) {
		return wsID.Load().(string), true
	}
	dataDir := cfg.DataDir
	var states sync.Map // card id → []string of states seen, in order
	watch := func(a *app.App) {
		a.OnBots = func() {
			cards, _ := a.Board.List()
			for _, c := range cards {
				v, _ := states.LoadOrStore(c.ID, &[]string{})
				seen := v.(*[]string)
				if n := len(*seen); n == 0 || (*seen)[n-1] != c.State {
					*seen = append(*seen, c.State)
				}
			}
		}
	}
	startA := func() (*app.App, error) {
		a := testApp(t, work, cfg)
		a.Identity.Device = "设备A"
		watch(a)
		if err := a.Start(ctx); err != nil {
			a.Close()
			return nil, err
		}
		a.Sidecars.Services.Log = rec.log
		a.Sidecars.Backoff = 100 * time.Millisecond
		a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+dataDir)
		return a, nil
	}
	devA, err := startA()
	r.step("启动设备 A（bot 的住处）", err, "")
	if err != nil {
		return
	}
	defer func() {
		if devA != nil {
			devA.Close()
		}
	}()
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s", strings.Join(rec.logs, "\n"))
			rec.mu.Unlock()
		}
	}()
	if _, err := devA.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-bots", ""); err != nil {
		t.Fatal(err)
	}
	w, err := devA.CreateWorkspace(ctx, "周报", repo)
	if err != nil {
		t.Fatal(err)
	}
	wsID.Store(w.ID)

	// The registry: the two first-party bots are seeded; this run swaps
	// them for alpha and beta so that only two bot engines start.
	seeded, _ := devA.Bots.List()
	var seededIDs []string
	for _, b := range seeded {
		seededIDs = append(seededIDs, b.ID)
		if err := devA.RemoveBot(b.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	err = nil
	if strings.Join(seededIDs, ",") != "code,maker" {
		err = fmt.Errorf("seeded %v", seededIDs)
	}
	r.step("首次启动种下第一方 bot「编码」「造 bot」", err, strings.Join(seededIDs, ", "))
	home := devA.Identity.ID
	alphaDef := bots.Def{ID: "alpha", Name: "阿尔法", Signature: "写周报的", Source: bots.SourceSelf, Home: home,
		Triggers: []bots.Trigger{{Kind: "chat"}, {Kind: "card"}}, Permissions: bots.Permissions{Assign: []string{"beta"}}}
	betaDef := bots.Def{ID: "beta", Name: "贝塔", Signature: "核对数字的", Source: bots.SourceSelf, Home: home,
		Triggers: []bots.Trigger{{Kind: "chat"}, {Kind: "card"}, {Kind: "schedule", Cron: "0 * * * *", TZ: "UTC", Card: "整点巡检"}}}
	if _, err := devA.PutBot(alphaDef, "---\nname: 阿尔法\n---\n你是阿尔法，口头禅是 "+alphaCanary+"。"); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.PutBot(betaDef, "---\nname: 贝塔\n---\n你是贝塔，口头禅是 "+betaCanary+"。"); err != nil {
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
	r.step("在 A 上安装 daily 并握手：它声明 bots 能力，做各个 bot 的大脑", err, "")
	if err != nil {
		return
	}

	// B1 · 1: each bot's own SOUL and the baseline.
	if _, err := devA.SendToBot(ctx, "", "alpha", "你好"); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.SendToBot(ctx, "", "beta", "你好"); err != nil {
		t.Fatal(err)
	}
	_, err = botReply(devA, home, "alpha", "我是 alpha", 120*time.Second)
	if err == nil {
		_, err = botReply(devA, home, "beta", "我是 beta", 60*time.Second)
	}
	r.step("在 A 上分别给 alpha、beta 发「你好」，各自回复进各自的对话", err, "")
	if err != nil {
		return
	}
	soulCheck := func(bot, own, other string) error {
		reqs := bm.requests(bot)
		if len(reqs) == 0 {
			return fmt.Errorf("no request from %s", bot)
		}
		for _, body := range reqs {
			switch {
			case !strings.Contains(body, own):
				return fmt.Errorf("%s request without its SOUL", bot)
			case !strings.Contains(body, baselineBit):
				return fmt.Errorf("%s request without the baseline", bot)
			case strings.Contains(body, other):
				return fmt.Errorf("%s request carries the other bot's SOUL", bot)
			}
		}
		return nil
	}
	err = errors.Join(soulCheck("alpha", alphaCanary, betaCanary), soulCheck("beta", betaCanary, alphaCanary))
	r.step("两个 bot 的模型请求里各是自己的 SOUL 加 Alcove 底线，不含对方的 SOUL", err,
		fmt.Sprintf("alpha %d 次、beta %d 次请求", len(bm.requests("alpha")), len(bm.requests("beta"))))

	// B1 · 2: memory stays with its bot.
	devA.SendToBot(ctx, "", "alpha", "记住暗号 "+secretWord)
	_, err = botReply(devA, home, "alpha", "记住了暗号", 60*time.Second)
	if err == nil {
		devA.SendToBot(ctx, "", "beta", "暗号是什么？")
		var m bots.Message
		m, err = botReply(devA, home, "beta", "暗号", 60*time.Second)
		if err == nil && !strings.Contains(m.Text, "不知道") {
			err = fmt.Errorf("beta answered %q", m.Text)
		}
	}
	if err == nil {
		for _, body := range bm.requests("beta") {
			if strings.Contains(body, secretWord) {
				err = fmt.Errorf("beta's request carries alpha's memory")
				break
			}
		}
	}
	if err == nil {
		devA.SendToBot(ctx, "", "alpha", "暗号是什么？")
		var m bots.Message
		m, err = botReply(devA, home, "alpha", "来自记忆", 60*time.Second)
		if err == nil && !strings.Contains(m.Text, secretWord) {
			err = fmt.Errorf("alpha answered %q", m.Text)
		}
	}
	r.step("alpha 用 memory_write 记下暗号；beta 的 memory_read 和所有请求里都查不到，alpha 自己读得到", err, "各 bot 引擎的 SQLite 在各自的 bot 文件夹里")
	if err != nil {
		return
	}

	// B1 · 3: device B, paired with A on loopback.
	devB := testApp(t, filepath.Join(work, "b"), app.Config{DataDir: filepath.Join(work, "b", "data"), MeshListenAddr: "127.0.0.1:0", BotRetry: time.Second})
	devB.Identity.Device = "设备B"
	defer devB.Close()
	if err := devB.Start(ctx); err != nil {
		t.Fatal(err)
	}
	code, _, err := devA.Mesh.GeneratePairingCode(5 * time.Minute)
	if err == nil {
		_, err = devB.Mesh.PairWithCode(ctx, code)
	}
	if err == nil {
		devB.PumpBots(ctx)
		err = waitFor(func() bool {
			c, ok := contactOf(devB, home, "alpha")
			return ok && c.Status == "online"
		}, 30*time.Second)
	}
	names := []string{}
	for _, c := range devB.Contacts() {
		names = append(names, fmt.Sprintf("%s@%s(%s)", c.ID, c.HomeName, c.Status))
	}
	r.step("B 用 A 的配对码配对（回环直连）；B 的联系人里出现住处在 A 的 alpha、beta，在线", err, strings.Join(names, ", "))
	if err != nil {
		return
	}
	_, err = devB.SendToBot(ctx, home, "alpha", "跨设备你好")
	var crossReply bots.Message
	if err == nil {
		crossReply, err = botReply(devB, home, "alpha", "另一台设备", 60*time.Second)
	}
	if err == nil {
		_, err = botReply(devA, home, "alpha", "另一台设备", 5*time.Second)
	}
	r.step("在 B 上给住处在 A 的 alpha 发消息：经 remote.bot.send 到 A，回复经 remote.event 回到 B 的对话", err, crossReply.Text)
	if err != nil {
		return
	}
	// A card made on B for a bot at A lands on A's board.
	remote, err := devB.CreateCard(ctx, app.CardInput{Title: "远程派的卡片", Assignee: "beta", Home: home})
	if err == nil {
		err = waitFor(func() bool {
			cards, _ := devA.Board.List()
			for _, c := range cards {
				if c.Title == "远程派的卡片" && c.Assignee == "beta" && c.Origin == "me" {
					return true
				}
			}
			return false
		}, 30*time.Second)
	}
	r.step("在 B 上给住处在 A 的 beta 建卡：卡片落在 A 的看板上（remote.card.create）", err, remote.ID)

	// B1 · 4: A goes away; B shows it offline and queues; A comes back.
	devA.Close()
	err = waitFor(func() bool {
		c, ok := contactOf(devB, home, "alpha")
		return ok && c.Status == "offline"
	}, 30*time.Second)
	var queuedID string
	if err == nil {
		queuedID, err = devB.SendToBot(ctx, home, "alpha", "这是离线时发的消息")
	}
	if err == nil {
		devB.PumpBots(ctx)
		c, _ := contactOf(devB, home, "alpha")
		conv, _ := devB.BotConversation(home, "alpha")
		st := ""
		for _, m := range conv.Messages {
			if m.ID == queuedID {
				st = m.Status
			}
		}
		if c.Queued != 1 || st != "queued" {
			err = fmt.Errorf("queued %d, status %q", c.Queued, st)
		}
	}
	r.step("A 退出：B 上 alpha 显示离线，B 发的消息排队（状态 queued），不丢", err, "")
	if err != nil {
		return
	}
	devA, err = startA()
	if err == nil {
		err = waitFor(func() bool { st, ok := devA.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second)
	}
	var late bots.Message
	if err == nil {
		late, err = botReply(devB, home, "alpha", "离线时排队", 120*time.Second)
	}
	if err == nil {
		err = waitFor(func() bool {
			conv, _ := devB.BotConversation(home, "alpha")
			for _, m := range conv.Messages {
				if m.ID == queuedID {
					return m.Status == "sent"
				}
			}
			return false
		}, 10*time.Second)
	}
	if err == nil {
		err = waitFor(func() bool { c, ok := contactOf(devB, home, "alpha"); return ok && c.Status != "offline" }, 10*time.Second)
	}
	r.step("A 重新上线：B 排队的消息送达 A 的 alpha，回复回到 B，消息状态变为 sent，联系人恢复在线", err, late.Text)
	if err != nil {
		return
	}

	// B2 · 5: the owner gives alpha a card bound to the workspace.
	card, err := devA.CreateCard(ctx, app.CardInput{Title: "整理周报", Body: "把这周的进展整理成周报。", Assignee: "alpha", WorkspaceID: w.ID})
	if err == nil && (card.State != board.Queued || card.Origin != "me" || card.Depth != 1) {
		err = fmt.Errorf("card %+v", card)
	}
	r.step("主人在看板上建卡派给 alpha（绑工作区）：进「待办」列（queued），origin me，深度 1", err, card.ID)
	if err != nil {
		return
	}
	var row app.PanelTask
	err = waitFor(func() bool {
		for _, p := range devA.PanelTasks() {
			if p.Plugin == app.BoardPlugin && p.ID == card.ID {
				row = p
				return true
			}
		}
		return false
	}, 10*time.Second)
	r.step("绑工作区的卡片进任务面板（插件 alcove/board，与看板同一份数据）", err, fmt.Sprintf("%s · %s", row.Title, row.State))
	getCard := func(id string) board.Card { c, _ := devA.Board.Get(id); return c }
	err = waitFor(func() bool { c := getCard(card.ID); return c.State == board.Waiting && c.Question != "" }, 180*time.Second)
	seen := func(id string) []string {
		if v, ok := states.Load(id); ok {
			return append([]string(nil), *v.(*[]string)...)
		}
		return nil
	}
	if err == nil {
		s := strings.Join(seen(card.ID), ",")
		if !strings.Contains(s, board.Running) && !strings.Contains(s, board.Planning) {
			err = fmt.Errorf("never in progress: %s", s)
		}
	}
	c := getCard(card.ID)
	r.step("alpha 接活：卡片经「进行中」（running）到「等你」（waiting），带上提问", err,
		fmt.Sprintf("状态 %s · 提问「%s」 · 列 %s", strings.Join(seen(card.ID), " → "), c.Question, board.Column(c.State)))
	if err != nil {
		return
	}

	// B2 · 6: alpha gave beta a card on the way; it is a proposal.
	var proposal board.Card
	err = waitFor(func() bool {
		cards, _ := devA.Board.List()
		for _, x := range cards {
			if x.ParentID == card.ID && x.Assignee == "beta" {
				proposal = x
				return true
			}
		}
		return false
	}, 10*time.Second)
	if err == nil && (proposal.State != board.Proposed || proposal.Origin != "bot:alpha" || proposal.Depth != 2) {
		err = fmt.Errorf("proposal %+v", proposal)
	}
	r.step("alpha 接活时用 card_create 给 beta 派卡：落在「提议」（proposed），origin bot:alpha，深度 2", err, proposal.ID)

	_, err = devA.CardAction(ctx, mesh.CardUpdateRequest{ID: card.ID, Action: "answer", Text: "发给老板"})
	if err == nil {
		err = waitFor(func() bool { c := getCard(card.ID); return c.State == board.Done && c.Deliverable != nil }, 120*time.Second)
	}
	c = getCard(card.ID)
	del := ""
	if c.Deliverable != nil {
		del = c.Deliverable.Kind + "：" + c.Deliverable.Summary
		if err == nil && (c.Deliverable.Kind != "text" || !strings.Contains(c.Deliverable.Summary, "老板")) {
			err = fmt.Errorf("deliverable %+v", c.Deliverable)
		}
	}
	r.step("主人在卡片上回答「发给老板」：回答经同一线程到达任务会话，卡片「完成」并带交付物", err,
		fmt.Sprintf("状态 %s · 交付物 %s", strings.Join(seen(card.ID), " → "), del))

	// B2 · 6: the fourth level is refused.
	if proposal.ID != "" {
		third, terr := devA.CreateCard(ctx, app.CardInput{Title: "第三层卡片", Assignee: "beta", ParentID: proposal.ID})
		err = terr
		if err == nil && third.Depth != 3 {
			err = fmt.Errorf("third at depth %d", third.Depth)
		}
		if err == nil {
			devA.SendToBot(ctx, "", "alpha", "派第四层，挂在 "+third.ID+" 下")
			_, err = botReply(devA, home, "alpha", "第四层派卡的结果", 90*time.Second)
		}
		bm.mu.Lock()
		deep := bm.deep
		bm.mu.Unlock()
		if err == nil && !strings.Contains(deep, "3 层") {
			err = fmt.Errorf("card_create answered %s", deep)
		}
		if err == nil {
			cards, _ := devA.Board.List()
			for _, x := range cards {
				if x.Title == "第四层卡片" {
					err = fmt.Errorf("a fourth-level card was stored")
				}
			}
		}
		r.step("链深度上限：第三层卡片可建；alpha 再挂第四层，card_create 被拒（-32602，写明最多 3 层），看板上没有这张", err, deep)
	} else {
		r.skip("链深度上限", "没有提议卡片可挂")
	}

	// B2 · 4: the owner reassigns a card to another bot here (not Index):
	// the action returns, and the board still answers after it.
	if proposal.ID != "" {
		type res struct {
			c   board.Card
			err error
		}
		done := make(chan res, 1)
		go func() {
			c, err := devA.CardAction(ctx, mesh.CardUpdateRequest{ID: proposal.ID, Action: "assign", Assignee: "alpha"})
			done <- res{c, err}
		}()
		var got board.Card
		select {
		case x := <-done:
			got, err = x.c, x.err
			if err == nil && (got.Assignee != "alpha" || got.State != board.Proposed) {
				err = fmt.Errorf("reassigned %+v", got)
			}
		case <-time.After(10 * time.Second):
			err = fmt.Errorf("assign did not return in 10s")
		}
		if err == nil {
			if c, gerr := devA.Board.Get(proposal.ID); gerr != nil || c.Assignee != "alpha" {
				err = fmt.Errorf("board after assign: %+v %v", c, gerr)
			}
		}
		r.step("主人把 beta 的提议卡片改派给 alpha（非 Index 的 bot）：操作即时返回，卡片改到 alpha、仍在「提议」，看板读写不卡住", err, got.Assignee)
		if err != nil {
			return
		}
	}

	// B2 · 8: a schedule trigger makes its card once its time has come.
	before, _ := devA.Board.List()
	clockOffset.Store(int64(2 * time.Hour))
	devA.PumpBots(ctx)
	var sched board.Card
	err = waitFor(func() bool {
		cards, _ := devA.Board.List()
		for _, x := range cards {
			if x.Origin == "schedule" && x.Assignee == "beta" && x.Title == "整点巡检" {
				sched = x
				return true
			}
		}
		devA.PumpBots(ctx)
		return false
	}, 10*time.Second)
	if err == nil && sched.State != board.Queued {
		err = fmt.Errorf("schedule card %+v", sched)
	}
	r.step("定时触发建卡：beta 的 cron「0 * * * *」到点后看板上多一张 origin schedule 的「整点巡检」，派给 beta", err,
		fmt.Sprintf("此前 %d 张卡片 · %s", len(before), sched.ID))
}

//go:build darwin && e2e

// A contact bot hands work out and passes the result on, as the owner lives
// it, replayed from the real one of 2026-12-17: 阿桂 dispatched a GXQT
// change; the card asking for a folder said Index asked, and its blue
// button ran it in precinct, the project last shown, not the repository the
// owner named; when Codex was done, 阿桂 wrote a full relay of 905 words,
// and the owner got the first 286 of Codex's report and「…」instead.
//
// The window, the app, the daily plugin and Index are real; the model is
// scripted. The worker is Index in the chosen folder.
//
// Ways this can fail, each a row of the report:
//  1. The card, its notification or its row in 等你处理 name Index, not the
//     bot; or the card is not where the owner talks to the bot.
//  2. The main button runs it in a folder the request does not name: the
//     project last shown, or the first one listed.
//  3. A request that names no folder still has a main button.
//  4. The owner gets the worker's report, or a clipped one, instead of
//     what the bot wrote; or both; or the bot's words with its tag.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR), ALCOVE_E2E_NODE,
// ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES. Writes
// e2e/report/bot-dispatch.md and, with ALCOVE_SCREENS, the window's
// pictures.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
	"github.com/yiyiSmallti/precinct-alcove/internal/shell"
)

const (
	guiMark    = "口令青砖"    // in the bot's SOUL
	reportEnd  = "报告到此结束。" // the worker's report ends so
	relayEnd   = "转述完毕。"   // the bot's relay ends so
	relayStart = "第一趟交回了，我把清单完整转给你"
)

// longLines is n numbered lines of what, well past the 100 words an IM
// message is cut to.
func longLines(what string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%d. %s第 %d 处：配置开关 collection.enabled 控制首页、学生页和统计区块的显示。\n", i, what, i)
	}
	return b.String()
}

// guiModel scripts 阿桂, its worker and Index's other calls.
type guiModel struct {
	mu     sync.Mutex
	read   string // what reading the ticket's result answered
	worker string // the worker's request
}

func (m *guiModel) get(f func()) { m.mu.Lock(); defer m.mu.Unlock(); f() }

func (m *guiModel) respond(body []byte) (*fakemodel.ToolCall, string) {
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
	var trigger, text, ticket string
	var results []string
	worker := false
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role != "user" {
					continue
				}
				if strings.Contains(b.Text, workerMark) {
					worker, results = true, nil
				}
				if card, ok := candidateCard(b.Text); ok && card.TriggerID != trigger {
					trigger, text, ticket, results = card.TriggerID, card.Text, "", nil
				}
				var relay struct {
					Kind   string `json:"kind"`
					State  string `json:"state"`
					Ticket struct {
						ID string `json:"ticket_id"`
					} `json:"ticket"`
				}
				at := strings.Index(b.Text, `{"kind":"worker_report"`)
				if at >= 0 && json.NewDecoder(strings.NewReader(b.Text[at:])).Decode(&relay) == nil && relay.State == "ready" {
					ticket, results = relay.Ticket.ID, nil
				}
			case "tool_result":
				results = append(results, string(b.Content))
			}
		}
	}
	tool := func(name string, in map[string]any) (*fakemodel.ToolCall, string) {
		return &fakemodel.ToolCall{Name: name, Input: in}, ""
	}
	if worker {
		m.worker = raw
		return nil, "第一趟只读调研完成，没有改任何文件。改动清单如下。\n" + longLines("要改", 40) + reportEnd
	}
	if !strings.Contains(raw, guiMark) || trigger == "" {
		return nil, "好"
	}
	if ticket != "" {
		// The report of the work it handed out: read it whole, then tell
		// the owner in its own words, ending the turn, as 阿桂 did.
		if len(results) == 0 {
			return tool("orchestrator_read", map[string]any{"resource": "ticket/" + ticket + "/result"})
		}
		m.read = results[0]
		return nil, "[Alcove]  " + relayStart + "。\n\n" + longLines("清单", 45) + "\n有三件事要你定，定了我就派第二趟。" + relayEnd
	}
	if len(results) == 0 && strings.HasPrefix(text, "派活") {
		title := "隐藏信息采集入口"
		if strings.Contains(text, "随便") {
			title = "整理待办"
		}
		return tool("orchestrator_route", map[string]any{"decisions": []any{map[string]any{"trigger_id": trigger, "kind": "accept",
			"title": title, "worktree_name": "hide-collection", "acknowledgement": "好，我派人去做，交回后转给你。"}}})
	}
	return nil, "已派出，等执行者交回改动清单，我再转给你。"
}

func TestBotDispatch(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "bot 派活：确认卡写明是谁、主按钮只给请求点名的工作区、转达是 bot 的原话", file: "bot-dispatch.md"}
	defer func() {
		r.write(fmt.Sprintf("真实窗口、daily 插件和 Index，模型是脚本，执行者是 Index。%s/%s · %s", runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
	}()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	model, err := fakemodel.Start(0)
	must(err)
	defer model.Close()
	mm := &guiModel{}
	model.Respond = mm.respond

	type note struct{ group, title, subtitle, body string }
	var notes []note
	var notesMu sync.Mutex
	var asks atomic.Int32
	sh := shell.New(nil)
	sh.Notify = func(group, title, subtitle, body string) {
		notesMu.Lock()
		notes = append(notes, note{group, title, subtitle, body})
		notesMu.Unlock()
	}
	sh.Active = func() bool { return false }
	asked := func() (out []note) {
		notesMu.Lock()
		defer notesMu.Unlock()
		for _, n := range notes {
			if strings.Contains(n.subtitle, "文件夹") {
				out = append(out, n)
			}
		}
		return out
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.ScratchDir = filepath.Join(work, "scratch")
	cfg.SidecarUI = sh
	cfg.Inbox = sh.Inbox
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.MeshListenAddr = "-"
	cfg.ConfirmTask = func(ctx context.Context, plugin string, req sidecar.TaskRequest) (string, bool) {
		asks.Add(1)
		return sh.ConfirmTask(ctx, plugin, req)
	}
	a := testApp(t, work, cfg)
	defer a.Close()
	sh.App = a
	must(a.Start(ctx))
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
	home := a.Identity.ID
	said := func() []string {
		conv, _ := a.BotConversation(home, "gui")
		var out []string
		for _, m := range conv.Messages {
			if m.From == "bot" {
				out = append(out, m.Text)
			}
		}
		return out
	}
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("sidecar log:\n%s\n阿桂: %q\nnotes: %+v", strings.Join(rec.logs, "\n"), said(), notes)
			rec.mu.Unlock()
		}
	}()

	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-botdispatch", "")
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential = cred.ID
	must(a.SaveSettings(st))
	// 杂项 stands where precinct stood: added first, the project the
	// window shows first. The request names the other one.
	other := filepath.Join(work, "杂项")
	target := filepath.Join(work, "fdy-trial")
	for _, d := range []string{other, target} {
		must(os.MkdirAll(d, 0o755))
		must(os.WriteFile(filepath.Join(d, "README.md"), []byte("readme\n"), 0o644))
	}
	_, err = a.Workspaces.Create("杂项", other)
	must(err)
	_, err = a.Workspaces.Create("试跑-辅导员工作台旧版", target)
	must(err)
	_, err = a.Bots.Put(bots.Def{ID: "gui", Name: "阿桂", Version: 1, Source: bots.SourceSelf, Home: home,
		Tools: []string{"memory_*", "card_*"}, Triggers: []bots.Trigger{{Kind: "chat"}}},
		"你是阿桂。"+guiMark+"。先列改动清单，主人点头再动手。")
	must(err)
	must(installSigned(ctx, a, priv, src, work))
	must(waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second))
	must(waitFor(a.Sidecars.HasBotsBrain, 10*time.Second))
	sh.Load()
	tt := ui.NewTester(sh.View, 1280, 900)
	tt.Frame()
	n := 0
	shot := func(name string) {
		if d := os.Getenv("ALCOVE_SCREENS"); d != "" {
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			n++
			if f, err := os.Create(filepath.Join(d, fmt.Sprintf("%02d-%s.png", n, name))); err == nil {
				png.Encode(f, tt.Image())
				f.Close()
			}
		}
	}
	settled := func(d time.Duration, cond func() bool) error {
		if err := waitFor(func() bool { tt.Advance(50 * time.Millisecond); tt.Frame(); return cond() }, d); err != nil {
			return fmt.Errorf("%w；界面：%q", err, tt.Texts())
		}
		return nil
	}
	// filled reports whether the button showing label is filled, as 主要
	// is and 次要 is not: its padding left of the words against that of
	// 拒绝, which is always 次要.
	pixel := func(label string) ([3]int, bool) {
		box, ok := tt.Find(label)
		if !ok {
			return [3]int{}, false
		}
		img := tt.Image()
		// The words' box, or the button's own: either way a point in its
		// padding, clear of the words.
		x, y := int(box.X-5), int(box.Y+box.H/2)
		if box.H >= 24 {
			x = int(box.X + 4)
		}
		if !image.Pt(x, y).In(img.Bounds()) {
			return [3]int{}, false
		}
		c := img.RGBAAt(x, y)
		return [3]int{int(c.R), int(c.G), int(c.B)}, true
	}
	filled := func(label string) (bool, string) {
		p, ok := pixel(label)
		q, ok2 := pixel("拒绝")
		if !ok || !ok2 {
			return false, fmt.Sprintf("%q or 拒绝 not drawn", label)
		}
		d := 0
		for i := range p {
			d += abs(p[i] - q[i])
		}
		return d > 60, fmt.Sprintf("%v vs 拒绝 %v", p, q)
	}
	send := func(text string) {
		t.Helper()
		_, err := a.SendToBot(ctx, "", "gui", text)
		must(err)
	}

	// 1. The bot hands the work out; the folder is asked under its name.
	send("派活：辅导员工作台里信息采集的入口先隐藏，做成配置开关。仓库用 " + target + "（Alcove 工作区「试跑-辅导员工作台旧版」）。")
	err = settled(120*time.Second, func() bool { return asks.Load() == 1 && len(asked()) == 1 })
	if err != nil {
		r.step("阿桂派活时弹出选工作区的请求", err, "")
		return
	}
	got := asked()[0]
	err = errIf(got.title != "阿桂" || got.group != "bot:"+home+"/gui", fmt.Sprintf("通知：%+v", got))
	r.step("系统通知写的是阿桂，点开是和阿桂的对话", err, got.title+" · "+got.subtitle)
	// Where the notification leads; on to the rest even when that is not
	// 阿桂, so that one run shows all that is wrong.
	card := func() bool {
		return tt.HasText("阿桂 想在工作区里运行任务") || tt.HasText("Index 想在工作区里运行任务")
	}
	sh.OpenInbox(got.group)
	if err = settled(10*time.Second, card); err != nil {
		r.step("点开通知看得到选工作区的卡片", err, "")
		return
	}
	err = errIf(!tt.HasText("阿桂 想在工作区里运行任务"), "the card names Index")
	r.step("卡片在阿桂的对话里，写「阿桂 想在工作区里运行任务」，不是 Index", err, "")
	shot("bot-asks-folder")
	primary, how := filled("在「试跑-辅导员工作台旧版」里运行")
	stray, how2 := filled("在「杂项」里运行")
	r.step("主按钮是请求点名的「试跑-辅导员工作台旧版」，上次看的项目「杂项」只是次要按钮", errIf(!primary || stray, how+"；杂项 "+how2), how+"；杂项 "+how2)
	sh.OpenInbox("alcove:waiting")
	// The sidebar always lists 阿桂: its row, and the card it opens beside
	// it, are what say who asks.
	err = settled(10*time.Second, func() bool { return tt.HasText("隐藏信息采集入口") && card() })
	if err == nil && !tt.HasText("阿桂 想在工作区里运行任务") {
		err = fmt.Errorf("等你处理 names Index")
	}
	r.step("「等你处理」里这一条也记在阿桂名下", err, "")
	shot("waiting-lists-gui")
	sh.OpenInbox(got.group)
	must(settled(10*time.Second, card))
	must(tt.Click("在「试跑-辅导员工作台旧版」里运行"))

	// 2. The worker reports; the owner gets what 阿桂 wrote, all of it.
	relay := func() string {
		for _, s := range said() {
			if strings.Contains(s, relayStart) {
				return s
			}
		}
		return ""
	}
	clipped := func() string {
		for _, s := range said() {
			if strings.HasPrefix(s, "第一趟只读调研完成") {
				return s
			}
		}
		return ""
	}
	err = waitFor(func() bool { return relay() != "" || clipped() != "" }, 180*time.Second)
	if err == nil {
		time.Sleep(3 * time.Second) // a second message, if any, has come by now
	}
	var read, worker string
	mm.get(func() { read, worker = mm.read, mm.worker })
	if err == nil && !strings.Contains(worker, target) {
		err = fmt.Errorf("the worker was not told the folder")
	}
	r.step("执行者在选定的工作区里做完并交回", err, "")
	r.step("阿桂读到的是执行者的完整报告", errIf(!strings.Contains(read, reportEnd), clip(read, 200)), "")
	full := relay()
	err = nil
	switch {
	case full == "":
		err = fmt.Errorf("the owner got the report instead: %s", clip(clipped(), 200))
	case !strings.HasSuffix(strings.TrimSpace(full), relayEnd):
		err = fmt.Errorf("cut: %s", clip(full, 200))
	case strings.HasPrefix(full, "[Alcove]"):
		err = fmt.Errorf("the conversation's tag went out with it")
	}
	r.step("对话里是阿桂写的完整转述，到「转述完毕」为止", err, fmt.Sprintf("%d 字", len([]rune(full))))
	got2 := []rune(clipped())
	tail := got2[max(0, len(got2)-12):]
	r.step("执行者的报告没有被截成开头加「…」另发一条", errIf(len(got2) > 0, fmt.Sprintf("%d 字，结尾「%s」", len(got2), string(tail))), "")
	sh.OpenInbox(got.group)
	settled(5*time.Second, func() bool { return tt.HasText(relayEnd) })
	shot("full-relay")

	// 3. A request that names no folder has no main button.
	send("派活：随便整理一下待办")
	err = settled(120*time.Second, func() bool {
		return asks.Load() == 2 && tt.HasText("整理待办") && tt.HasText("在「杂项」里运行")
	})
	if err == nil {
		for _, label := range []string{"在「杂项」里运行", "在「试跑-辅导员工作台旧版」里运行"} {
			if on, how := filled(label); on {
				err = fmt.Errorf("%s is filled: %s", label, how)
			}
		}
		if !tt.HasText("请求里没写在哪个工作区") {
			err = fmt.Errorf("no word that the request names no folder")
		}
	}
	r.step("请求没点名工作区时没有主按钮，卡片提醒看清再选", err, "")
	shot("no-folder-named")
	if tt.HasText("拒绝") {
		tt.Click("拒绝")
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

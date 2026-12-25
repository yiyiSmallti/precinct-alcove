//go:build darwin && e2e

// Bots of a project group hand each other work, with the real daily plugin
// and Index on both sides; only the model is scripted. 策划 holds card A and
// needs a picture first: it hands that part to 美术 (card_create for_card,
// wait), checks what comes back, and only then finishes A.
//
// Ways this can fail, each a row of the report:
//  1. 策划 is not told of its group, or how cards are worked with; card_create
//     has no for_card.
//  2. The new card is not in the group, not checked by 策划, or A does not wait.
//  3. A ends before the picture is done and checked, though its worker said ready.
//  4. 策划 is not asked to check, or its check does not end 美术's card.
//  5. The owner is asked for a folder, though Alcove made the group's own.
//  6. The outcome does not reach A's worker, is passed off as the owner's
//     words, or A does not go on to done.
//
// Needs DOVETAIL_DAILY_TGZ (or DOVETAIL_DIR) with a daily plugin that knows
// groups, ALCOVE_E2E_NODE, ALCOVE_E2E_INDEX_BIN and ALCOVE_RUNTIME_MODULES.
package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/e2e/fakemodel"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/plugins/sidecar"
)

const (
	plannerMark = "口令青梅"
	artistMark  = "口令青竹"
	handedTitle = "画开场图"
	heldTitle   = "写开场策划"
	resultWord  = "派出去的活有结果了"
)

// checkRequest is how the plugin asks the checker, naming the card.
var checkRequest = regexp.MustCompile(`^卡片验收请求[^\n]*\n卡片：(card-[0-9a-f]+)`)

// handoffModel scripts both bots' main Sessions and their workers.
type handoffModel struct {
	mu      sync.Mutex
	prompt  string   // the planner's request, whole, when it got card A
	created []string // what card_create answered
	resumed string   // the request of A's worker once the outcome is in
	odd     []string // calls no rule knew
}

func (m *handoffModel) get(f func()) { m.mu.Lock(); defer m.mu.Unlock(); f() }

func (m *handoffModel) respond(body []byte) (*fakemodel.ToolCall, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw := string(body)
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return nil, "好"
	}
	planner, artist := strings.Contains(raw, plannerMark), strings.Contains(raw, artistMark)
	if strings.Contains(raw, "你是本次任务的执行者") {
		switch {
		case strings.Contains(raw, resultWord):
			m.resumed = raw
			return nil, "策划写完，开场图已放进去。"
		case strings.Contains(raw, handedTitle) && !strings.Contains(raw, heldTitle):
			return nil, "开场图画好了：海边的灯塔。"
		case strings.Contains(raw, heldTitle):
			return nil, "文字部分写完了，在等开场图。"
		}
		return nil, "好"
	}
	// The latest candidate or acceptance request, and what was called for
	// it since.
	var trigger, text, check string
	var results []string
	for _, msg := range req.Messages {
		for _, b := range messageBlocks(msg.Content) {
			switch b.Type {
			case "text":
				if msg.Role == "user" {
					if c, ok := candidateCard(b.Text); ok && c.TriggerID != trigger {
						trigger, text, check, results = c.TriggerID, c.Text, "", nil
					}
					if m := checkRequest.FindStringSubmatch(b.Text); m != nil {
						trigger, text, check, results = "check", b.Text, m[1], nil
					}
				}
			case "tool_result":
				results = append(results, string(b.Content))
			}
		}
	}
	if trigger == "" {
		return nil, "好"
	}
	tool := func(name string, in map[string]any) (*fakemodel.ToolCall, string) {
		return &fakemodel.ToolCall{Name: name, Input: in}, ""
	}
	route := func(d map[string]any) (*fakemodel.ToolCall, string) {
		d["trigger_id"] = trigger
		return tool("orchestrator_route", map[string]any{"decisions": []any{d}})
	}
	accept := func(title, name string) (*fakemodel.ToolCall, string) {
		return route(map[string]any{"kind": "accept", "title": title, "worktree_name": name, "acknowledgement": "收到。"})
	}
	n := len(results)
	switch {
	case check != "" && planner:
		if n == 0 {
			return tool("card_check", map[string]any{"card_id": check, "verdict": "pass", "note": "看过了，灯塔在，可以用"})
		}
	case planner && strings.Contains(text, heldTitle):
		if n == 0 {
			m.prompt = raw
			return tool("card_create", map[string]any{"title": handedTitle, "body": "一张开场图", "assignee": "artist", "for_card": trigger, "wait": true, "done_when": "有一张图"})
		}
		if n == 1 {
			m.created = append(m.created, results[0])
			return accept(heldTitle, "opening-plan")
		}
	case artist && strings.Contains(text, handedTitle):
		if n == 0 {
			return accept(handedTitle, "opening-picture")
		}
	default:
		if n == 0 {
			m.odd = append(m.odd, trigger+": "+clip(text, 200))
			return route(map[string]any{"kind": "ignore", "reason": "不用处理"})
		}
	}
	return nil, "好"
}

func TestBotHandoff(t *testing.T) {
	src := dailyArchive(t)
	ctx := context.Background()
	work := shortTemp(t)
	r := &report{t: t, title: "群里互派：策划把画图派给美术，等它做完、验收，再把自己的活做完", file: "bot-handoff.md"}
	defer func() {
		r.write(fmt.Sprintf("%s/%s · %s\n\ndaily 插件和 Index 是真的，模型是脚本。复现：`go test -tags e2e ./e2e -run '^TestBotHandoff$' -count=1 -v`（要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR，ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。",
			runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339)))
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
	mm := &handoffModel{}
	model.Respond = mm.respond

	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	rec := &recorder{ui: map[string]sidecar.Contribution{}}
	cfg := testHost(t, work)
	cfg.TrustedKeys = []ed25519.PublicKey{pub}
	cfg.ScratchDir = filepath.Join(work, "scratch")
	cfg.SidecarUI = rec
	cfg.Secrets = &memSecrets{m: map[string][]byte{}}
	cfg.MeshListenAddr = "-"
	cfg.BotRetry = time.Second
	var asked []string
	var askedMu sync.Mutex
	wsID := ""
	cfg.ConfirmTask = func(_ context.Context, _ string, req sidecar.TaskRequest) (string, bool) {
		askedMu.Lock()
		defer askedMu.Unlock()
		asked = append(asked, req.Title)
		return wsID, true
	}
	a := testApp(t, work, cfg)
	defer a.Close()
	must(a.Start(ctx))
	a.Sidecars.Services.Log = rec.log
	a.Sidecars.Env = append(a.Sidecars.Env, "ALCOVE_DATA_DIR="+cfg.DataDir)
	cred, err := a.Creds.Add("假模型", "deepseek-official", model.URL, "sk-e2e-handoff", "")
	must(err)
	st, err := a.Settings()
	must(err)
	st.DefaultCredential = cred.ID
	must(a.SaveSettings(st))
	for _, b := range []struct{ id, name, mark string }{{"planner", "策划", plannerMark}, {"artist", "美术", artistMark}} {
		_, err = a.PutBot(bots.Def{ID: b.id, Name: b.name, Version: 1, Source: bots.SourceSelf, Home: a.Identity.ID,
			Tools: []string{"memory_*", "card_*"}, Triggers: []bots.Trigger{{Kind: "chat"}, {Kind: "card"}},
			Hands: bots.Hands{Devices: "home", Workspaces: "ask", Concurrency: 1}}, "你是"+b.name+"。"+b.mark+"。")
		must(err)
	}
	room, err := a.CreateRoom("游戏组", []string{"planner", "artist"}, false)
	must(err)
	_, err = a.SetRoomGoal(room.ID, "做出第一关")
	must(err)
	must(installSigned(ctx, a, priv, src, work))
	must(waitFor(func() bool { st, ok := a.Sidecars.Status(dailyPlugin); return ok && st.State == sidecar.Running }, 30*time.Second))
	must(waitFor(a.Sidecars.HasBotsBrain, 10*time.Second))

	held, err := a.CreateCard(ctx, app.CardInput{Title: heldTitle, Body: "开场一段，要配图", Assignee: "planner", Room: room.ID})
	must(err)
	askedMu.Lock()
	wsID = held.WorkspaceID
	askedMu.Unlock()
	get := func(id string) board.Card { c, _ := a.Board.Get(id); return c }
	handed := func() board.Card {
		all, _ := a.Board.List()
		if i := slices.IndexFunc(all, func(c board.Card) bool { return c.Title == handedTitle }); i >= 0 {
			return all[i]
		}
		return board.Card{}
	}
	dump := func() string {
		b, _ := json.Marshal([]board.Card{get(held.ID), handed()})
		var s string
		mm.get(func() { s = fmt.Sprintf("created %q odd %q", mm.created, mm.odd) })
		askedMu.Lock()
		defer askedMu.Unlock()
		return fmt.Sprintf("%s\n%s asked %q", b, s, asked)
	}
	defer func() {
		if t.Failed() {
			rec.mu.Lock()
			t.Logf("%s\nsidecar log:\n%s", dump(), strings.Join(rec.logs, "\n"))
			rec.mu.Unlock()
		}
	}()

	// A finishing early shows as the order of the two ends.
	var waited, early bool
	err = waitFor(func() bool {
		c, h := get(held.ID), handed()
		waited = waited || h.ID != "" && c.State == board.Waiting && slices.Contains(c.Held, h.ID)
		early = early || c.State == board.Done && h.State != board.Done
		return c.State == board.Done && h.State == board.Done
	}, 2*time.Minute)
	var prompt, resumed string
	var created []string
	mm.get(func() { prompt, resumed, created = mm.prompt, mm.resumed, mm.created })

	var missing []string
	for _, want := range []string{"## Rooms", "游戏组", "做出第一关", "美术 (artist)", "for_card", "## Cards", "Work like a butler"} {
		if !strings.Contains(prompt, want) {
			missing = append(missing, want)
		}
	}
	r.step("策划知道自己在哪个群、目标是什么、能派给谁，也有派活和验收的规矩", errIf(len(missing) > 0, fmt.Sprintf("the prompt lacks %q", missing)), "")
	h := handed()
	r.step("派给美术的卡片在同一个群里，由策划验收；策划自己的卡片停下来等它",
		errIf(h.For != held.ID || h.Room != room.ID || h.Assignee != "artist" || h.Checker != "bot:planner" && h.Checker != "planner" || !waited, dump()), strings.Join(created, " "))
	r.step("策划先写完自己那部分，卡片也没有提前算完成", errIf(early, "A was done before the picture"), "")
	r.step("美术交回后，策划收到验收请求并通过", errIf(len(h.Checks) != 1 || h.Checks[0].Verdict != board.CheckPass || h.State != board.Done, dump()), "")
	askedMu.Lock()
	n := len(asked)
	askedMu.Unlock()
	r.step("项目是 Alcove 给这个群建的，全程没有让主人选文件夹", errIf(n > 0, dump()), "")
	if err == nil {
		switch {
		case resumed == "":
			err = fmt.Errorf("A's worker never read the outcome")
		case !strings.Contains(resumed, "不是主人说的话"):
			err = fmt.Errorf("the outcome does not say it is not the owner's words")
		}
	}
	r.step("结果送回策划的执行者，写明不是主人的话；它接着把自己的卡片做完", err, "")
}

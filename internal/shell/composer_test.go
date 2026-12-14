package shell

// 输入框：一个卡片装下所有控制，随宽度收缩不换行 (queue-composer). The
// composer is one card: the words, and one row under them with every control
// the page needs. As the card narrows the foot gives up detail by levels
// (composerFits) rather than taking a second line, and the level it reads is
// the card's own width, not the window's: a right column open beside it is a
// narrower card.
//
// Failure modes, written before the code:
//   - a control falls to a second line, or the share of the context does, so
//     the card grows a line taller as the window narrows;
//   - a control is squeezed out of the card, over the page or under the
//     button beside it;
//   - the levels read the window, so a card with the right column open
//     beside it is drawn for a room it does not have;
//   - the ＋ menu holds the attachments or the copy of the folder and the
//     control they were is gone;
//   - a bot's model takes more than two clicks, or its panel is not the one
//     a task's chip opens.

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/credentials"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
)

// canPick gives the window the file picker the desktop has: the composer's ＋
// adds files where it can, and a test stands in for the panel.
func canPick(s *Shell) {
	s.PickFiles = func() ([]string, error) { return nil, nil }
}

// TestComposerFootLevels: the foot's levels, by the card's own width.
func TestComposerFootLevels(t *testing.T) {
	for _, c := range []struct {
		w    float32
		want composerFit
	}{
		{720, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 200, chevron: true}},
		{600, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 200, chevron: true}},
		{599, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 140, nameMax: 120, chevron: true}},
		{480, composerFit{executor: true, permission: true, effort: true, percent: true, modelName: 140, nameMax: 120, chevron: true}},
		{479, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 140, nameMax: 96, chevron: true}},
		{380, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 140, nameMax: 96, chevron: true}},
		{379, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 0, nameMax: 68, chevron: true}},
		{280, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 0, nameMax: 68, chevron: true}},
		{279, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 0, nameMax: 56}},
		// The send button, the ＋ and the ring are at every width, and who
		// runs the turn and what it may do keep a word at every width.
		{0, composerFit{executor: true, permission: true, effort: false, percent: false, modelName: 0, nameMax: 56}},
	} {
		if got := composerFitAt(c.w); got != c.want {
			t.Errorf("a card %v wide shows %+v, want %+v", c.w, got, c.want)
		}
	}
}

// composerPage is one of the pages whose box is the card, with what a test
// needs to show it.
type composerPage struct {
	name string
	show func(t *testing.T, s *Shell, tt *ui.Tester) // puts the page on screen
	// side is the workspace whose right column a test may open.
	openSide func(s *Shell)
	// foot are the controls the foot shows on the page, by the name a screen
	// reader gives them; "must" ones are there at every width.
	must []string
}

// composerPages are the pages that draw the composer.
func composerPages() []composerPage {
	botPage := composerPage{
		name: "bot",
		show: func(t *testing.T, s *Shell, tt *ui.Tester) {
			s.mu.Lock()
			s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
			s.loadContacts()
			s.mu.Unlock()
			canPick(s)
			until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
			openBotPage(s, "maker")
		},
		must: []string{"加到这条消息", "模型", "发送"},
	}
	return []composerPage{
		{
			name: "new-task",
			show: func(t *testing.T, s *Shell, tt *ui.Tester) {
				s.mu.Lock()
				s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
				s.mu.Unlock()
				canPick(s)
				openWorkspace(s, "rt1")
			},
			openSide: func(s *Shell) { s.mu.Lock(); s.sideOf(s.view("w1")).folded = false; s.mu.Unlock() },
			// A task nothing has run in has taken no context: the foot has
			// no ring to show (TestComposerContextRingOnlyOnceUsed).
			must: []string{"加到这条消息", "运行时", "权限", "任务模式", "选择工作区", "模型与思考强度", "发送"},
		},
		{
			name: "task",
			show: func(t *testing.T, s *Shell, tt *ui.Tester) {
				s.mu.Lock()
				s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
				s.mu.Unlock()
				canPick(s)
				v := openWorkspace(s, "rt1")
				openPage(s, v, "chat-composer")
				s.mu.Lock()
				v.tasks["chat-composer"].meta.Runtime = alrt.KindIndex
				s.mu.Unlock()
				r := &ev{sid: "chat-composer"}
				r.user(s, "把 data/ 下的报表汇总成季度报告")
				r.say(s, 1, 1, "好的，先看一遍 data/ 里的报表。")
				// The conversation took half of what its model holds: the
				// ring is there, with its share.
				s.mu.Lock()
				_, limit := s.runModel(*s.defaultCred())
				v.tasks["chat-composer"].session.Context = limit / 2
				s.mu.Unlock()
			},
			openSide: func(s *Shell) { s.mu.Lock(); s.sideOf(s.view("w1")).folded = false; s.mu.Unlock() },
			must:     []string{"加到这条消息", "运行时", "权限", "任务模式", "模型与思考强度", "上下文", "发送"},
		},
		botPage,
	}
}

// TestComposerFootIsOneRow: on every page, at every width, with the right
// column open and folded away, the foot is one row: each control's middle is
// on the same line, inside the box, and clear of the one beside it.
func TestComposerFootIsOneRow(t *testing.T) {
	for _, page := range composerPages() {
		for _, size := range []struct {
			name string
			w, h int
		}{
			{"1526", 1526, 900},
			{"1280", 1280, 860},
			{"1024", 1024, 800},
			{"min", 960, 600}, // the window's least: MinWidth of the app's window
		} {
			for _, side := range []bool{false, true} {
				name := fmt.Sprintf("%s/%s/side=%v", page.name, size.name, side)
				t.Run(name, func(t *testing.T) {
					s, tt := newShell(t)
					tt.SetSize(size.w, size.h)
					page.show(t, s, tt)
					tt.Frame()
					if side && page.openSide != nil {
						page.openSide(s)
					}
					tt.Frame()
					tt.Advance(time.Second)
					tt.Frame()

					// Every control the foot must show, and where it is.
					type box struct {
						label string
						r     ui.Rect
					}
					var boxes []box
					for _, label := range page.must {
						r, ok := tt.Find(label)
						if !ok {
							t.Fatalf("%s: the foot has no %q; texts: %v", name, label, tt.Texts())
						}
						if r.W < 8 || r.H < 8 {
							t.Fatalf("%s: %q is drawn %v, too small to be a control", name, label, r)
						}
						boxes = append(boxes, box{label, r})
					}
					// One row: the middles within a control's height.
					first := boxes[0]
					for _, b := range boxes[1:] {
						dy := (b.r.Y + b.r.H/2) - (first.r.Y + first.r.H/2)
						if dy < -2 || dy > 2 {
							t.Fatalf("%s: %q sits %v below %q: the foot is not one row", name, b.label, dy, first.label)
						}
						if dy != 0 {
							t.Fatalf("%s: %q is %v off %q's line", name, b.label, dy, first.label)
						}
					}
					// In the box, and in the window.
					msg, ok := tt.Find("消息")
					if !ok {
						t.Fatalf("%s: no box; texts: %v", name, tt.Texts())
					}
					for _, b := range boxes {
						if b.r.X < msg.X-1 || b.r.X+b.r.W > msg.X+msg.W+1 {
							t.Fatalf("%s: %q at %v is outside the box at %v", name, b.label, b.r, msg)
						}
						if b.r.X+b.r.W > float32(size.w) || b.r.X < 0 {
							t.Fatalf("%s: %q at %v is outside the window", name, b.label, b.r)
						}
					}
					// Even spacing: neighbours stand one gap apart, the
					// same on both sides of the row, and only the free
					// room between the two groups is wider.
					sorted := append([]box(nil), boxes...)
					sort.Slice(sorted, func(i, j int) bool { return sorted[i].r.X < sorted[j].r.X })
					gaps := make([]float32, 0, len(sorted)-1)
					widest := 0
					for i := 1; i < len(sorted); i++ {
						g := sorted[i].r.X - (sorted[i-1].r.X + sorted[i-1].r.W)
						gaps = append(gaps, g)
						if g > gaps[widest] {
							widest = i - 1
						}
					}
					one := float32(4) // the foot's gap: t.Space(1)
					for i, g := range gaps {
						if g < one-1 {
							t.Fatalf("%s: %q and %q are %v apart, the foot's gap is %v", name, sorted[i].label, sorted[i+1].label, g, one)
						}
						if i != widest && g > one+1 {
							t.Fatalf("%s: %q and %q are %v apart, the rest of the row %v: the spacing is uneven", name, sorted[i].label, sorted[i+1].label, g, one)
						}
					}
					// No two overlap: the row has room for each.
					for i := range boxes {
						for j := i + 1; j < len(boxes); j++ {
							a, b := boxes[i], boxes[j]
							if a.label == b.label {
								continue
							}
							if a.r.X < b.r.X+b.r.W-1 && b.r.X < a.r.X+a.r.W-1 {
								t.Fatalf("%s: %q at %v overlaps %q at %v", name, a.label, a.r, b.label, b.r)
							}
						}
					}
				})
			}
		}
	}
}

// TestComposerContextRingOnlyOnceUsed: the ring says how much of the context
// is taken, so a task that has taken none shows no ring at all (an empty
// circle there reads as a stray control); once a turn used some, the ring is
// there with its number, and its word while the card has room for it.
func TestComposerContextRingOnlyOnceUsed(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{
		{"1280", 1280, 860},
		{"960", 960, 640},
	} {
		s, tt := newShell(t)
		tt.SetSize(size.w, size.h)
		s.creds = []credentials.Credential{{ID: "c1", Label: "DeepSeek", Provider: "deepseek-official", Model: "deepseek-v4-pro"}}
		v := openWorkspace(s, "rt1")
		openPage(s, v, "chat-ctx")
		s.mu.Lock()
		v.tasks["chat-ctx"].meta.Runtime = alrt.KindIndex
		s.mu.Unlock()
		tt.Frame()
		if r, ok := tt.Find("上下文"); ok {
			t.Fatalf("%s: a task with no usage shows a ring at %v; texts: %v", size.name, r, tt.Texts())
		}
		// A turn took half the model's window: the ring is back with its
		// share, and its word while the card is wide enough for it.
		s.mu.Lock()
		_, limit := s.runModel(*s.defaultCred())
		v.tasks["chat-ctx"].session.Context = limit / 2
		s.mu.Unlock()
		tt.Frame()
		if _, ok := tt.Find("上下文"); !ok {
			t.Fatalf("%s: a task that used its context shows no ring; texts: %v", size.name, tt.Texts())
		}
		// The share's number is always there beside the ring; the word is
		// the card's width's to say.
		if !tt.HasText("50%") {
			t.Fatalf("%s: the ring has no share; texts: %v", size.name, tt.Texts())
		}
	}
}

// TestComposerScreens writes the pages at the four widths, light and dark,
// with the right column open and folded away, for review.
func TestComposerScreens(t *testing.T) {
	dir := os.Getenv("ALCOVE_COMPOSER_SCREENS")
	if dir == "" {
		t.Skip("set ALCOVE_COMPOSER_SCREENS to a folder")
	}
	os.MkdirAll(dir, 0o755)
	for _, page := range composerPages() {
		for _, size := range []struct {
			name string
			w, h int
		}{
			{"1526", 1526, 940},
			{"1280", 1280, 860},
			{"1024", 1024, 800},
			{"960", 960, 640},
		} {
			for _, side := range []bool{false, true} {
				for _, dark := range []bool{false, true} {
					s, tt := newShell(t)
					tt.SetDark(dark)
					tt.SetScale(2)
					tt.SetSize(size.w, size.h)
					tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
					page.show(t, s, tt)
					tt.Frame()
					if side && page.openSide != nil {
						page.openSide(s)
					}
					tt.Frame()
					tt.Advance(time.Second)
					tt.Frame()
					theme := map[bool]string{false: "light", true: "dark"}[dark]
					panel := map[bool]string{false: "closed", true: "open"}[side]
					name := fmt.Sprintf("composer-%s-%s-%s-%s.png", page.name, size.name, panel, theme)
					f, err := os.Create(filepath.Join(dir, name))
					if err != nil {
						t.Fatal(err)
					}
					if err := png.Encode(f, tt.Image()); err != nil {
						t.Fatal(err)
					}
					f.Close()
				}
			}
		}
	}
}

// TestBotModelChipTwoClicks: a bot's model takes two clicks from its page (the
// chip, then the model), the panel groups the models by service with 跟随默认
// first, and the 模型 row of the bot's settings opens that same panel, where
// 跟随默认 goes back to the default.
func TestBotModelChipTwoClicks(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	// Two services, each with models, in the store the bot's pick is saved in.
	cr1, err := s.App.Creds.Add("DeepSeek", "deepseek-official", "", "sk-test", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	cr2, err := s.App.Creds.Add("OpenAI", "openai", "", "sk-test-2", "gpt-6.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.Creds.SetModels(cr1.ID, []string{"deepseek-v4-pro", "deepseek-v4-flash"}); err != nil {
		t.Fatal(err)
	}
	if err := s.App.Creds.SetModels(cr2.ID, []string{"gpt-6.1", "gpt-6.1-mini"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.App.Creds.List()
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.creds = list
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	openBotPage(s, "maker")
	tt.Frame()
	if !tt.HasText("默认") {
		t.Fatalf("the chip does not say the model is the default's: %v", tt.Texts())
	}

	// Two clicks: the chip under the box, then a model.
	if err := tt.Click("模型"); err != nil {
		t.Fatalf("the bot's box has no model chip: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"跟随默认", "OpenAI", "gpt-6.1-mini", "模型设置…"} {
		if !tt.HasText(want) {
			t.Fatalf("the model panel has no %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("gpt-6.1-mini"); err != nil {
		t.Fatalf("the panel does not offer gpt-6.1-mini: %v", err)
	}
	until(t, tt, s, func() bool {
		p, ok := s.settings.Bots.Models["maker"]
		return ok && p.Credential == cr2.ID && p.Model == "gpt-6.1-mini"
	})

	// The bot's settings have the same words and the same panel.
	s.mu.Lock()
	if ch := s.bots.chats["maker"]; ch != nil {
		ch.modelChip = false
	}
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("模型：gpt-6.1-mini"); err != nil {
		t.Fatalf("the bot's settings have no 模型 row: %v; texts: %v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("跟随默认") {
		t.Fatalf("the 模型 row opens no panel: %v", tt.Texts())
	}
	if err := tt.Click("跟随默认"); err != nil {
		t.Fatalf("the panel has no 跟随默认: %v", err)
	}
	until(t, tt, s, func() bool {
		_, ok := s.settings.Bots.Models["maker"]
		return !ok
	})
}

// TestBotModelPanelResolvesActiveModelAndEffort verifies that a bot's model
// chip and panel resolve the actual active model (both when following default
// and when pinned to a non-default model on a credential) and expose thinking
// effort controls the same way task composers do.
func TestBotModelPanelResolvesActiveModelAndEffort(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	cr, err := s.App.Creds.Add("OpenAI", "openai", "", "sk-test", "model-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.Creds.SetModels(cr.ID, []string{"model-a", "model-b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.App.Creds.SetEfforts(cr.ID, "model-a", []string{"low", "high"}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.App.Creds.SetEfforts(cr.ID, "model-b", []string{"low", "medium", "high"}, false); err != nil {
		t.Fatal(err)
	}
	list, err := s.App.Creds.List()
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.creds = list
	s.settings.SetEffortFor(cr.ID, "model-a", "high")
	s.loadContacts()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.bots.contacts) > 1 && !s.bots.loading })
	openBotPage(s, "maker")
	tt.Frame()

	// Following default: chip shows the model's thinking effort name, and the
	// panel exposes the effort slider rather than claiming effort is unsupported.
	if !tt.HasText("高") {
		t.Fatalf("bot model chip does not show effort level like task composer: %v", tt.Texts())
	}
	if err := tt.Click("模型"); err != nil {
		t.Fatalf("click bot model chip: %v", err)
	}
	tt.Frame()
	if tt.HasText("这个模型不能调思考强度，按服务商默认运行。") {
		t.Fatalf("bot model panel failed to resolve default model efforts: %v", tt.Texts())
	}

	// Pinning to model-b (different from cr.Model "model-a"): botActiveModel
	// resolves model-b and its own efforts.
	if err := tt.Click("model-b"); err != nil {
		t.Fatalf("pick model-b: %v", err)
	}
	until(t, tt, s, func() bool {
		p, ok := s.settings.Bots.Models["maker"]
		return ok && p.Credential == cr.ID && p.Model == "model-b"
	})
	s.mu.Lock()
	ct, _ := s.contact(botPage(s.App.Identity.ID, "maker"))
	ch := s.bots.chats[botPage(s.App.Identity.ID, "maker")]
	picked, activeCred, m, curModel := s.botActiveModel(ct, ch)
	s.mu.Unlock()
	if !picked || activeCred.ID != cr.ID || curModel != "model-b" || m.ID != "model-b" || len(m.Efforts) != 3 {
		t.Fatalf("botActiveModel = (%v, %q, %+v, %q), want model-b with 3 efforts", picked, activeCred.ID, m, curModel)
	}
}

// TestNeedsNewBotPrompt ensures clicking 新 bot does not keep resending
// "我想做一个新的 bot。" while Loom is already waiting or mid-interview.
func TestNeedsNewBotPrompt(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		msgs []bots.Message
		want bool
	}{
		{"empty", nil, true},
		{"just-asked", []bots.Message{{ID: "m-1", From: "me", Text: newBotWords, TS: now.Add(-5 * time.Minute)}}, false},
		{"loom-replied", []bots.Message{
			{ID: "m-1", From: "me", Text: newBotWords, TS: now.Add(-2 * time.Minute)},
			{ID: "b-1", From: "bot", Text: "好呀，第一个问题…", TS: now.Add(-1 * time.Minute)},
		}, false},
		{"after-added", []bots.Message{
			{ID: "m-1", From: "me", Text: newBotWords, TS: now.Add(-5 * time.Minute)},
			{ID: "added-foo-1", From: "bot", Text: "已加为联系人", TS: now.Add(-1 * time.Minute)},
		}, true},
		{"after-declined", []bots.Message{
			{ID: "declined-foo-1", From: "bot", Text: "好，这个先不加。", TS: now.Add(-1 * time.Minute)},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := needsNewBotPrompt(bots.Conversation{Messages: tc.msgs}); got != tc.want {
				t.Fatalf("needsNewBotPrompt(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// TestComposerPlaceholderFitsItsBox: a placeholder too long for the box is
// cut with an ellipsis, never at half a character: in a narrow window the
// running task's box reads 「…马上交给它…」, not 「…点「插」.
func TestComposerPlaceholderFitsItsBox(t *testing.T) {
	const s = "任务进行中，回车把消息排到下一轮；排队里点「插入」马上交给它…"
	// Ten DIPs a rune, as a stand-in for the font.
	measure := func(t string) float32 { return float32(len([]rune(t))) * 10 }
	if got := composerPlaceholder(s, 10000, measure); got != s {
		t.Fatalf("a placeholder with room to spare was cut: %q", got)
	}
	for _, w := range []float32{300, 210, 140, 60} {
		got := composerPlaceholder(s, w, measure)
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("at %v the placeholder does not end with an ellipsis: %q", w, got)
		}
		if measure(got) > w {
			t.Fatalf("at %v the placeholder is %v wide: %q", w, measure(got), got)
		}
		if !strings.HasPrefix(s, strings.TrimSuffix(got, "…")) {
			t.Fatalf("at %v the placeholder is not the front of the whole one: %q", w, got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("at %v the placeholder stops at half a character: %q", w, got)
		}
	}
}

package shell

// The 自动化 page: a form hands a schedule to a bot, the list shows it with
// that bot and the rule in words, 先试跑一次 makes the bot's task now, and a
// run that failed is what the page leads with.
// Failure modes, written before the code:
//   - the automation is saved against no bot, or against one the form did
//     not choose, so the run later goes nowhere;
//   - the rule is shown as raw cron, so the row says nothing about when it
//     runs;
//   - 先试跑一次 saves the form as a side effect, or makes a card of another
//     bot's;
//   - a failed run sits in the list like a good one, so nobody goes to fix
//     it.

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// autoBot registers a bot on this device under the test's name.
func autoBot(t *testing.T, s *Shell, id, name string) {
	t.Helper()
	def := bots.Def{ID: id, Name: name, Source: bots.SourceSelf, Home: s.App.Identity.ID}
	if _, err := s.App.Bots.Put(def, "# "+name+"\n\n按吩咐做事的 bot。\n"); err != nil {
		t.Fatal(err)
	}
}

// automationsNow is the page's list, read under the window's lock.
func automationsNow(s *Shell) []app.Automation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]app.Automation{}, s.autos.list...)
}

// TestAutomationToFailure: a form makes a daily automation for a bot, the
// list shows it with that bot and 每天 09:00, 先试跑一次 makes the bot's card
// now, and once that card fails the page leads with it and why.
func TestAutomationToFailure(t *testing.T) {
	s, tt := newShell(t)
	autoBot(t, s, "loom", "织")
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })

	if err := tt.Click("新建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("新自动化") || !tt.HasText("交给") {
		t.Fatalf("no form; texts: %v", tt.Texts())
	}
	// The bot the run is given to is the form's first choice, and it says
	// which one it is.
	if err := tt.Click("交给 织"); err != nil {
		t.Fatalf("the bot cannot be chosen: %v", err)
	}
	s.mu.Lock()
	f := s.autos.editing
	if f == nil {
		t.Fatal("the form closed on the bot's chip")
	}
	f.prompt = "检查昨天的 PR，CI 失败的列出来。"
	f.at = "09:00"
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.autos.editing == nil && len(s.autos.list) == 1 })

	at := automationsNow(s)[0]
	if at.Bot != "loom" || at.BotName != "织" {
		t.Fatalf("the automation went to %q (%s), not 织", at.Bot, at.BotName)
	}
	if at.Cron != "0 9 * * *" || at.Paused {
		t.Fatalf("the rule is %q (paused %v)", at.Cron, at.Paused)
	}
	tt.Frame()
	for _, want := range []string{"每天 09:00", "织", "启用中", at.Name} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the page; texts: %v", want, tt.Texts())
		}
	}

	// 先试跑一次 makes the bot's card now, and does not save the form again.
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.autos.editing != nil && s.autos.editing.id == at.ID })
	tt.Frame()
	if err := tt.Click("先试跑一次"); err != nil {
		t.Fatal(err)
	}
	var cardID string
	until(t, tt, s, func() bool {
		cards, _ := s.App.Board.List()
		for _, c := range cards {
			if c.Assignee == "loom" && c.Automation == at.ID {
				cardID = c.ID
				return true
			}
		}
		return false
	})
	if len(automationsNow(s)) != 1 {
		t.Fatalf("the trial saved the automation a second time")
	}

	// The run fails: the page leads with it, says why, and offers the way
	// to fix it.
	if _, err := s.App.Board.Update(cardID, func(c *board.Card) error {
		c.State = board.Failed
		c.Note = "bot 用的 GitHub 令牌过期（401）"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Shut the form: the list is what the owner reads on coming back.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.autos.read = time.Time{}
	s.mu.Unlock()
	until(t, tt, s, func() bool {
		if len(s.autos.list) == 0 {
			return false
		}
		at := s.autos.list[0]
		return at.Failed != nil && !at.Failed.OK
	})
	tt.Frame()
	for _, want := range []string{"需要关注", "没跑成", "令牌过期", "去修复"} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the page; texts: %v", want, tt.Texts())
		}
	}
	if f := automationsNow(s)[0]; len(f.Runs) != 1 || f.Runs[0].State != "failed" {
		t.Fatalf("the run does not show as failed: %+v", f.Runs)
	}
}

// switchShade reads the drawn state of the switch labeled label: "on" when its
// track is the theme's accent, "off" when it is the track's gray, "" when it is
// neither, so that a switch bound to the wrong value is caught where the owner
// would see it.
func switchShade(t *testing.T, tt *ui.Tester, s *Shell, label string) string {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no switch is labeled %q", label)
	}
	img := tt.Image()
	at := func(frac float32) ui.Color {
		c := img.RGBAAt(int(r.X+r.W*frac), int(r.Y+r.H/2))
		return ui.RGB(c.R, c.G, c.B)
	}
	// The knob rests at one end: what shows at the other end is the track, in
	// the accent while the switch is on and in the track's gray while it is
	// not.
	l := lookFor(s.settings.Appearance, isDark(s.settings.Appearance, false))
	near := func(a, b ui.Color) bool {
		d := func(x, y uint8) int {
			if x > y {
				return int(x - y)
			}
			return int(y - x)
		}
		return d(a.R, b.R) <= 6 && d(a.G, b.G) <= 6 && d(a.B, b.B) <= 6
	}
	switch {
	case near(at(0.22), l.theme.Accent):
		return "on"
	case near(at(0.78), l.theme.Border.Mix(l.theme.Text, 0.15)):
		return "off"
	}
	return ""
}

// TestAutomationPaused: an automation that runs draws its switch on, one click
// pauses it, the pause is written back to the bot's own trigger, and the row
// then draws off under 已暂停.
func TestAutomationPaused(t *testing.T) {
	s, tt := newShell(t)
	autoBot(t, s, "loom", "织")
	if _, err := s.App.SaveAutomation(app.AutomationInput{Bot: "loom", Name: "每日巡检",
		Prompt: "检查昨天的 PR。", Cron: "0 9 * * *", TZ: time.Local.String()}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.list) == 1 })
	tt.Frame()
	// The one that runs is drawn on, and its label says what a click would do.
	if shade := switchShade(t, tt, s, "暂停 每日巡检"); shade != "on" {
		t.Fatalf("the switch of a running automation reads %q, not on", shade)
	}

	if err := tt.Click("暂停 每日巡检"); err != nil {
		t.Fatalf("the row has no switch: %v", err)
	}
	until(t, tt, s, func() bool {
		return len(s.autos.list) == 1 && s.autos.list[0].Paused
	})
	tt.Frame()
	if tt.HasText("启用中") {
		t.Fatalf("the paused one still reads as 启用中; texts: %v", tt.Texts())
	}
	if !tt.HasText("已暂停") {
		t.Fatalf("no 已暂停 group; texts: %v", tt.Texts())
	}
	// It went back to the bot's own triggers as paused: the pump leaves it.
	trs, err := s.App.ScheduleTriggers("loom")
	if err != nil {
		t.Fatal(err)
	}
	if len(trs) != 1 || !trs[0].Paused {
		t.Fatalf("the trigger is not paused where it is kept: %+v", trs)
	}
	// Under 已暂停 it draws off, and its label says the click would turn it on.
	if err := tt.Click("已暂停"); err != nil {
		t.Fatalf("the paused group cannot be opened: %v", err)
	}
	tt.Frame()
	if shade := switchShade(t, tt, s, "启用 每日巡检"); shade != "off" {
		t.Fatalf("the switch of a paused automation reads %q, not off", shade)
	}
}

// TestAutomationRefusesWhatCannotRun: a rule that would fire more often than
// every 15 minutes is refused in the owner's words, and so is a form without
// a bot or without a task.
func TestAutomationRefusesWhatCannotRun(t *testing.T) {
	s, tt := newShell(t)
	autoBot(t, s, "loom", "织")
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })

	if _, err := s.App.SaveAutomation(app.AutomationInput{Bot: "loom", Prompt: "看看仓库", Cron: "*/5 * * * *"}); err == nil || !strings.Contains(err.Error(), "太密了") {
		t.Fatalf("a five-minute rule was not refused in words: %v", err)
	}
	if _, err := s.App.SaveAutomation(app.AutomationInput{Bot: "", Prompt: "看看仓库", Cron: "0 9 * * *"}); err == nil {
		t.Fatal("an automation was saved against no bot")
	}
	if _, err := s.App.SaveAutomation(app.AutomationInput{Bot: "loom", Prompt: "", Cron: "0 9 * * *"}); err == nil {
		t.Fatal("an automation was saved with nothing to do")
	}
	// The form says so where the owner is looking, rather than only in the
	// window's notice.
	if err := tt.Click("新建"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	until(t, tt, s, func() bool { return s.autos.editing != nil && s.autos.editing.err != "" })
	tt.Frame()
	if !tt.HasText("做什么") {
		t.Fatalf("the form lost its fields; texts: %v", tt.Texts())
	}
}

// TestAutomationForIndex: Index has no bot folder, and the page still hands
// her an automation: hers is kept beside the board, and listed under her name.
func TestAutomationForIndex(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.contacts) > 0 })

	at, err := s.App.SaveAutomation(app.AutomationInput{Bot: bots.IndexID, Name: "早上问一句",
		Prompt: "早上看一眼昨天没做完的事，列出来。", Cron: "0 8 * * *", TZ: time.Local.String()})
	if err != nil {
		t.Fatal(err)
	}
	if at.BotName == "" || at.BotName == bots.IndexID {
		t.Fatalf("Index's automation has no name: %+v", at)
	}
	trs, err := s.App.ScheduleTriggers(bots.IndexID)
	if err != nil || len(trs) != 1 || trs[0].Cron != "0 8 * * *" {
		t.Fatalf("Index's trigger is not kept: %v %+v", err, trs)
	}
	s.mu.Lock()
	s.autos.read = time.Time{}
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.list) == 1 })
	tt.Frame()
	for _, want := range []string{"早上问一句", "每天 08:00", at.BotName} {
		if !tt.HasText(want) {
			t.Fatalf("%q is not on the page; texts: %v", want, tt.Texts())
		}
	}
}

// TestAutomationEntryInSidebar: 自动化 is a row of the sidebar's head,
// beside 待处理 and 任务, and the row opens it.
func TestAutomationEntryInSidebar(t *testing.T) {
	s, tt := newShell(t)
	s.mu.Lock()
	s.page = PageTasks
	s.mu.Unlock()
	tt.Frame()
	if err := tt.Click("自动化"); err != nil {
		t.Fatalf("the 自动化 entry cannot be clicked: %v", err)
	}
	until(t, tt, s, func() bool { return s.page == PageAutomations })
	tt.Frame()
	if !tt.HasText("新建") {
		t.Fatalf("the 自动化 page did not open; texts: %v", tt.Texts())
	}
}

// TestAutomationRowActions: a click on a row opens its form, its switch and
// its buttons do only their own thing, and 立即运行 hands over one run of the
// automation as it is saved.
func TestAutomationRowActions(t *testing.T) {
	s, tt := newShell(t)
	tt.SetSize(1280, 900)
	autoBot(t, s, "loom", "织")
	at, err := s.App.SaveAutomation(app.AutomationInput{Bot: "loom", Name: "每日巡检",
		Prompt: "检查昨天的 PR。", Cron: "0 9 * * *", TZ: time.Local.String(), Options: app.AutomationOptions{GraceMinutes: 30}})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.openAutomationsPage()
	s.mu.Unlock()
	until(t, tt, s, func() bool { return len(s.autos.list) == 1 })
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	editing := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.autos.editing != nil
	}

	click("立即运行 每日巡检")
	until(t, tt, s, func() bool { return s.autos.note != "" && len(s.autos.starting) == 0 })
	if editing() {
		t.Fatal("立即运行 opened the form")
	}
	cards, err := s.App.Board.List()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cards {
		if c.Automation == at.ID && c.Assignee == "loom" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d runs were handed over, not one", n)
	}
	click("历史")
	click("暂停 每日巡检")
	until(t, tt, s, func() bool { return len(s.autos.list) == 1 && s.autos.list[0].Paused })
	if editing() {
		t.Fatal("the switch or 历史 opened the form")
	}
	tt.Frame()
	click("已暂停")
	click("每日巡检")
	if !editing() {
		t.Fatal("a click on the row did not open the form")
	}
	if !tt.HasText("改自动化") {
		t.Fatalf("no form; texts: %v", tt.Texts())
	}
}

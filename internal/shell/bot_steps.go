package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
	"github.com/yiyiSmallti/precinct-alcove/internal/orb"
	alrt "github.com/yiyiSmallti/precinct-alcove/internal/runtime"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// What a bot does between two messages: its brain is an Index runtime on
// this device, whose events reach the window like a task's. The owner's
// conversation holds only messages: the window folds each turn of the
// brain's main session into steps, and draws them with a task's own step
// rows where they happened. The text a turn ends with is its answer, which
// the engine sends as a message once the turn is over: until that message
// is here the window shows the text as it is written.
// The steps are the window's: they are not kept past it.

// botTurnsKept is how many turns of a bot keep their steps.
const botTurnsKept = 12

// botAnswerLinger is how long a turn's closing words wait for the message
// the engine makes of them: those of a turn nobody asked for never become
// one.
const botAnswerLinger = 15 * time.Second

// botMainSession starts the id of the session a brain talks to its owner
// in; its others (housekeeping) are not the conversation's.
const botMainSession = "orchestrator-"

// botTurn is one turn of a bot's brain.
type botTurn struct {
	n         int // the turn's number in this window, for its rows' keys
	runtimeID string
	v         *wsView
	tk        *taskView
	// at is when each entry first showed, by its key: what puts a step
	// before or after a message.
	at map[string]time.Time
	// ended is when the turn ended.
	ended time.Time
	// kids are the subagents' own steps, by the call that started them.
	kids map[string]*taskView
}

// onBotEvent follows a bot's brain (any goroutine).
func (s *Shell) onBotEvent(bot, dir, runtimeID string, e alrt.Event) {
	sid := events.SessionOf(e.Params)
	if strings.HasPrefix(sid, "housekeeping-") {
		return
	}
	s.post(func() { s.applyBotEvent(bot, dir, runtimeID, sid, e) })
}

func (s *Shell) applyBotEvent(bot, dir, runtimeID, sid string, e alrt.Event) {
	turns := s.bots.turns[bot]
	var t *botTurn
	if n := len(turns); n > 0 {
		t = turns[n-1]
	}
	if e.Method == "session.status" && strings.HasPrefix(sid, botMainSession) {
		var st struct {
			Status string `json:"status"`
		}
		json.Unmarshal(e.Params, &st)
		if st.Status == "running" && (t == nil || !t.tk.session.Running() || t.runtimeID != runtimeID) {
			if t != nil && t.tk.session.Running() {
				t.tk.runtimeExited("")
			}
			t = newBotTurn(sid, dir, runtimeID)
			if len(turns) > 0 {
				t.n = turns[len(turns)-1].n + 1
			}
			turns = append(turns, t)
			if len(turns) > botTurnsKept {
				turns = turns[len(turns)-botTurnsKept:]
			}
			if s.bots.turns == nil {
				s.bots.turns = map[string][]*botTurn{}
			}
			s.bots.turns[bot] = turns
		}
	}
	if t == nil || t.runtimeID != runtimeID {
		return
	}
	tk := t.tk
	was := tk.session.Running()
	if !tk.session.Apply(e.Method, e.Params) {
		return
	}
	now := s.nowT()
	for _, en := range tk.session.Entries {
		if _, seen := t.at[en.Key]; !seen {
			t.at[en.Key] = now
		}
		if en.Agent != "" {
			s.trackSteps(t.kid(en), now)
		}
	}
	s.trackSteps(tk, now)
	switch running := tk.session.Running(); {
	case running && !was:
		tk.turnAt = now
	case !running && was:
		tk.turnAt = time.Time{}
		t.ended = now
		// An answer that was no message by then is not the owner's.
		time.AfterFunc(botAnswerLinger+100*time.Millisecond, func() { s.post(func() {}) })
	}
}

func newBotTurn(sid, dir, runtimeID string) *botTurn {
	tk := &taskView{session: events.NewSession(sid), runtimeID: runtimeID, open: map[string]bool{}, botTurn: true}
	tk.meta.ID = sid
	v := &wsView{tasks: map[string]*taskView{sid: tk}}
	v.ws.Dir = dir
	return &botTurn{runtimeID: runtimeID, v: v, tk: tk, at: map[string]time.Time{}, kids: map[string]*taskView{}}
}

// kid is a subagent's steps as a task's view of their own: their keys, and
// what is open among them, are apart from the turn's.
func (t *botTurn) kid(e *events.Entry) *taskView {
	k := t.kids[e.Key]
	if k == nil {
		k = &taskView{session: events.NewSession(e.Agent), open: map[string]bool{}, botTurn: true}
		k.meta.ID = e.Agent
		t.kids[e.Key] = k
	}
	k.session.Entries = e.AgentEntries
	return k
}

// botBrainExited ends the turn a brain was in when its runtime went away.
func (s *Shell) botBrainExited(runtimeID string, err error) {
	why := ""
	if err != nil {
		why = err.Error()
	}
	for _, turns := range s.bots.turns {
		t := turns[len(turns)-1]
		if t.runtimeID != runtimeID || !t.tk.session.Running() {
			continue
		}
		t.tk.runtimeExited(why)
		now := s.nowT()
		for _, en := range t.tk.session.Entries {
			if _, seen := t.at[en.Key]; !seen {
				t.at[en.Key] = now
			}
		}
	}
}

// botTurnsOf are the turns of a contact whose home is this device.
func (s *Shell) botTurnsOf(ct app.Contact) []*botTurn {
	if s.App == nil || ct.Home != s.App.Identity.ID {
		return nil
	}
	return s.bots.turns[ct.ID]
}

func (s *Shell) botTurnRunning(turns []*botTurn) bool {
	return len(turns) > 0 && turns[len(turns)-1].tk.session.Running()
}

// botStepGroup is what a turn did between two messages: slot is how many
// messages came before it.
type botStepGroup struct {
	turn    *botTurn
	slot    int
	entries []*events.Entry
	live    bool // the turn is at it now
	// answer is the turn's answer, while no message has it yet.
	answer *events.Entry
}

// botSaid is one message of a conversation, as steps are laid out by it.
type botSaid struct {
	at   time.Time
	mine bool // the owner's
}

func (g *botStepGroup) key() string { return fmt.Sprintf("steps:%d:%d", g.turn.n, g.slot) }

// botStepGroups lays turns out among the messages said, in order. A turn
// with nothing to show yet stands as a line, and its answer as it is
// written, only while the last message is the owner's, still unanswered.
// drafting is whether the bot is writing a message through its reply tool
// instead, which is drawn under it.
func (s *Shell) botStepGroups(turns []*botTurn, said []botSaid, drafting bool) []botStepGroup {
	waiting := len(said) > 0 && said[len(said)-1].mine
	slotOf := func(at time.Time) int {
		for i := len(said) - 1; i >= 0; i-- {
			sent := said[i].at
			if !said[i].mine && sent.Nanosecond() == 0 {
				// The engine stamps its messages to the second: what was
				// done in that second was done before it.
				sent = sent.Add(time.Second - 1)
			}
			if !sent.After(at) {
				return i + 1
			}
		}
		return 0
	}
	var out []botStepGroup
	for ti, t := range turns {
		running := ti == len(turns)-1 && t.tk.session.Running()
		groups := []botStepGroup{}
		slot := 0
		answer := t.answer()
		for _, e := range t.tk.session.Entries {
			if e == answer || !botStepShown(e) {
				continue
			}
			// The entries are in order: none stands above the one before it.
			slot = max(slot, slotOf(t.at[e.Key]))
			if n := len(groups); n == 0 || groups[n-1].slot != slot {
				groups = append(groups, botStepGroup{turn: t, slot: slot})
			}
			g := &groups[len(groups)-1]
			g.entries = append(g.entries, e)
		}
		if ti < len(turns)-1 || !waiting || !running && s.nowT().Sub(t.ended) >= botAnswerLinger {
			answer = nil
		}
		if running && !drafting || answer != nil {
			n := len(groups)
			if waiting && (n == 0 || groups[n-1].slot != len(said)) {
				groups = append(groups, botStepGroup{turn: t, slot: len(said)})
				n++
			}
			if n > 0 && groups[n-1].slot == len(said) {
				groups[n-1].live, groups[n-1].answer = running, answer
			}
		}
		for _, g := range groups {
			if g.worked() || g.live && waiting || g.answer != nil {
				out = append(out, g)
			}
		}
	}
	// A turn's last steps and the next one's first can share a place; the
	// turns are in order, and a later one never stands above an earlier.
	for i := 1; i < len(out); i++ {
		out[i].slot = max(out[i].slot, out[i-1].slot)
	}
	return out
}

// answer is the text the turn ends with: its last words, with no call
// after them.
func (t *botTurn) answer() *events.Entry {
	es := t.tk.session.Entries
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case events.Assistant:
			return es[i]
		case events.Tool:
			return nil
		}
	}
	return nil
}

// worked reports whether a group holds a call or a failure: after its last
// message a bot still closes its turn, which is nothing to show.
func (g *botStepGroup) worked() bool {
	for _, e := range g.entries {
		if e.Kind == events.Tool || e.Kind == events.Notice {
			return true
		}
	}
	return false
}

// botStepShown picks what of a brain's turn its conversation shows: its
// work, its thinking, what it says between calls and how it failed. The
// calls that send a message or close the turn say nothing the message does
// not.
func botStepShown(e *events.Entry) bool {
	switch e.Kind {
	case events.Reasoning, events.Assistant:
		return strings.TrimSpace(e.Text) != ""
	case events.Notice:
		return e.IsError
	case events.Tool:
		switch engineTool(e.ToolName) {
		case "orchestrator_reply", "orchestrator_route", "orchestrator_ack":
			return false
		}
		return true
	}
	return false
}

// botSteps draws a group: each stretch of calls as a task's, each subagent
// with its own steps under it, in the order they happened.
func (s *Shell) botSteps(c *ui.Context, pal *palette, g *botStepGroup) {
	t := g.turn
	ui.Column(c).Key(g.key()).Gap(4).Children(func() {
		var run []*events.Entry
		flush := func(live bool) {
			if len(run) == 0 {
				return
			}
			s.stepGroup(c, pal, t.v, t.tk, run, live, changes{})
			run = nil
		}
		for _, e := range g.entries {
			switch {
			case e.Kind == events.Assistant:
				flush(false)
				chatText(c, pal, oneLine(e.Text), false).Key(e.Key)
			case e.Kind == events.Notice:
				flush(false)
				s.noticeRow(c, pal, t.v, nil, e, "", nil)
			case e.Agent != "":
				flush(false)
				s.botAgent(c, pal, t, e)
			default:
				run = append(run, e)
			}
		}
		if g.answer != nil && strings.TrimSpace(g.answer.Text) != "" {
			flush(false)
			s.replyMarkdown(pal, t.v, t.tk)
			ui.Column(c).Key("answer").Margin(8, 0, 0, 0).Children(func() {
				markdown.Stream(c, g.answer.Text, t.tk.liveMD)
			})
			return
		}
		if !g.live {
			flush(false)
			return
		}
		n := len(g.entries)
		switch {
		case len(run) > 0:
			flush(true)
		case n == 0 || !g.entries[n-1].Busy():
			s.liveLine(c, pal, t.v, t.tk)
		}
		if n > 0 && g.entries[n-1].Kind == events.Reasoning && g.entries[n-1].Streaming {
			// What it is thinking, as it comes, under the line that says so.
			s.thinkingRow(c, pal, t.tk, g.entries[n-1])
		}
	})
}

// botAgent is a subagent of a bot's: what it was sent to do, how it is
// doing, and its steps, open while it works.
func (s *Shell) botAgent(c *ui.Context, pal *palette, t *botTurn, e *events.Entry) {
	tk, kid := t.tk, t.kid(e)
	key := "agent:" + e.Key
	mk, word := t.v.subagentState(e)
	open, seen := tk.open[key]
	if !seen {
		open = mk == markRun
	}
	title := tx("子代理")
	if d := agentTitle(*e); d != "" {
		title += " · " + d
	}
	ui.Column(c).Key(key).Gap(2).Children(func() {
		row := fadeBlock(ui.Row(c).Height(24).Gap(8).Padding(0, 4).Radius(6).AlignItems(ui.Center).Label(title).Cursor(ui.CursorPointer).Focusable().Transition(fade))
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			switch mk {
			case markRun:
				thinkingOrb(c, pal, orb.Connecting)
			case markDone:
				stepGutter(c, pal, gutterDone)
			case markFail:
				stepGutter(c, pal, gutterFail)
			default:
				stepGutter(c, pal, gutterNone)
			}
			ui.Text(c, title).FontSize(12.5).TextColor(c.Theme().Text.Alpha(0.8)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(title)
			if e.AgentSteps > 0 {
				ui.Text(c, txn("%d 步", e.AgentSteps)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
			if d, ok := s.stepTime(tk, e); ok {
				ui.Text(c, clockWords(d)).FontSize(11.5).FontFeatures("tnum").TextColor(pal.subtle).Shrink(0)
			}
			if mk == markFail || mk == markStop {
				ui.Text(c, tx(word)).FontSize(12).TextColor(pal.subtle).Shrink(0)
			}
			stepChevron(c, pal, open)
			ui.Spacer(c)
		})
		if row.Clicked() {
			tk.open[key] = !open
		}
		if !open {
			return
		}
		ui.Column(c).Key("kid:"+e.Key).Margin(0, 0, 0, slotW/2-1).Padding(0, 0, 0, slotW/2+slotGap).BorderWidth(0, 0, 0, 1).BorderColor(pal.hairline).Gap(4).Children(func() {
			var steps []*events.Entry
			for _, k := range kid.session.Entries {
				if k.Kind == events.Tool || k.Kind == events.Reasoning && strings.TrimSpace(k.Text) != "" {
					steps = append(steps, k)
				}
			}
			switch {
			case mk == markRun && len(steps) > 0:
				s.liveSteps(c, pal, t.v, kid, steps, changes{})
			case mk == markRun:
				s.liveLine(c, pal, t.v, kid)
			case len(steps) > 0:
				s.turnSteps(c, pal, t.v, kid, steps, changes{}, true)
			}
			if res := strings.TrimSpace(e.AgentResult); res != "" && mk != markRun {
				full := "answer:" + e.Key
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx("子代理的回答")).FontSize(11.5).FontWeight(600).TextColor(pal.subtle)
					if len(res) > 600 && smallButton(c, btnGhost, map[bool]string{true: tx("收起全文"), false: tx("展开全文")}[tk.open[full]]).Clicked() {
						tk.open[full] = !tk.open[full]
					}
				})
				if !tk.open[full] {
					res = clip(res, 600)
				}
				well(c, pal).Padding(8, 12).Children(func() { markdown.View(c, res, pal.md) })
			}
		})
	})
}

// inboxSteps are the steps of Index's turns among her conversation's
// entries: her page is her assistant plugin's.
func (s *Shell) inboxSteps(name string, ch *chat, start int) []botStepGroup {
	if !s.inboxHers(name) {
		return nil
	}
	said := make([]botSaid, len(ch.entries)-start)
	for i, e := range ch.entries[start:] {
		if e.out != nil {
			said[i] = botSaid{e.out.ts, true}
		} else {
			said[i].at, _ = time.Parse(time.RFC3339Nano, e.item.TS)
		}
	}
	return s.botStepGroups(ch.visit.turns(s.bots.turns[bots.IndexID]), said, false)
}

// inboxStepping reports whether a live line already says she is at work.
func (s *Shell) inboxStepping(name string) bool {
	return s.inboxHers(name) && s.botTurnRunning(s.bots.turns[bots.IndexID])
}

func (s *Shell) inboxHers(name string) bool {
	return name == dailySource && name == s.assistantPlugin() && s.App != nil && !s.isRemote()
}

// engineTool is a tool's own name: the engine's come prefixed with the
// name of the server that has them (<server>__history_search).
func engineTool(name string) string {
	if i := strings.LastIndex(name, "__"); i >= 0 {
		return name[i+2:]
	}
	return name
}

// botToolWords says a call of the bots' engine the way a person would, ""
// for any other tool.
func botToolWords(e *events.Entry) string {
	with := func(verb string, keys ...string) string {
		if w := oneLine(firstString(e.Args, keys...)); w != "" {
			return verb + "：" + clip(w, 60)
		}
		return verb
	}
	switch engineTool(e.ToolName) {
	case "bot_make":
		switch jsonString(e.Args, "op") {
		case "ask":
			return tx("准备要问你的问题")
		case "tools":
			return tx("查看有哪些现成能力可用")
		case "spec":
			return tx("写 bot 的设定")
		case "open":
			return tx("打开要改的 bot")
		case "generate":
			return tx("生成 bot 并试跑")
		case "status":
			return tx("查看制作进度")
		}
		return tx("造 bot")
	case "orchestrator_reply":
		return tx("写回复")
	case "orchestrator_route", "orchestrator_ack":
		return tx("收尾")
	case "orchestrator_read":
		return tx("查看任务和消息")
	case "orchestrator_ticket_retry": // ui-word: the engine's tool name
		return tx("重试任务")
	case "orchestrator_ask":
		return tx("准备要问你的问题")
	case "history_search":
		return with(tx("翻之前的对话"), "query")
	case "history_read":
		return tx("读之前的对话")
	case "memory_read":
		return with(tx("查记忆"), "query")
	case "memory_write", "profile_note":
		return tx("记下来")
	case "memory_forget":
		return tx("忘掉一条记忆")
	case "card_create":
		return with(tx("建任务卡"), "title")
	case "workspace_list":
		return tx("查看有哪些项目")
	case "workspace_create":
		return with(tx("建项目"), "name")
	case "todo_add", "todo_set":
		return tx("更新待办")
	case "todo_list":
		return tx("查看待办")
	case "schedule_create":
		return tx("设置定时")
	case "schedule_list":
		return tx("查看定时")
	case "schedule_cancel":
		return tx("取消定时")
	case events.SkillTool:
		return with(tx("用技能"), "name")
	}
	return ""
}

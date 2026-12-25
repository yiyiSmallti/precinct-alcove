package shell

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/board"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// botFlow is one piece of work a bot carries out, as its conversation tells
// it: the organisation's approved plan, the device it runs on, each executor
// started, the delivery. To the owner they are one thing, so the
// conversation draws them as one card where the latest of them stands
// (botFlowCard), its steps from the plan to the end, instead of a line per
// event. Only work the board has a card of is drawn so: a line about
// anything else keeps its own look.
type botFlow struct {
	card *app.BoardItem
	plan string // the approved plan, as the organisation's card put it
	// runs and reviews are the executors started for it, the coding and
	// the reviewing ones, as the conversation said them.
	runs, reviews int
	// said is the newest thing the bot told the owner about it in words of
	// its own (cardSay): the delivery, the end.
	said string
	last int // the latest of its messages, where the card stands
}

// runGroup is the code task a daily run belongs to: its owner run and the
// review runs after it (code-07cda4eb-owner, code-07cda4eb-review-3) are
// one piece of work.
var runSuffix = regexp.MustCompile(`-(owner|review)(-\d+)?$`)

func runGroup(run string) string { return runSuffix.ReplaceAllString(run, "") }

// sessionRun is the run a plugin's task session was started as
// (TaskSessionID: task-<plugin hash>-<run>), whichever plugin started it: a
// card's executors are started through its hand, their start notices by
// the daily plugin, with the same run.
var sessionRunRE = regexp.MustCompile(`^task-[0-9a-f]{8}-(.+)$`)

func sessionRun(sid string) string {
	if m := sessionRunRE.FindStringSubmatch(sid); m != nil {
		return m[1]
	}
	return ""
}

// reviewRun reports whether a run reviews the work rather than does it.
func reviewRun(run string) bool {
	return strings.Contains(strings.TrimPrefix(run, runGroup(run)), "review")
}

// botFlows links a bot's messages to the work they are about. of[i] is the
// flow message i belongs to, -1 for a line that stands alone.
func (s *Shell) botFlows(ct app.Contact, msgs []bots.Message) ([]botFlow, []int) {
	of := make([]int, len(msgs))
	for i := range of {
		of[i] = -1
	}
	cards := map[string]*app.BoardItem{}
	byRun := map[string]*app.BoardItem{}
	byGroup := map[string]*app.BoardItem{}
	var projects []*app.BoardItem
	items := s.boardItems()
	for i := range items {
		it := &items[i]
		if it.ReadOnly || isOrchCard(*it) || it.Assignee != ct.ID || it.Home != "" && it.Home != ct.Home {
			continue
		}
		cards[it.ID] = it
		if it.Project != nil {
			projects = append(projects, it)
		}
		for _, e := range cardSessions(it) {
			if run := sessionRun(e.SessionID); run != "" {
				byRun[run] = it
				byGroup[runGroup(run)] = it
			}
		}
	}

	var flows []botFlow
	index := map[string]int{}
	link := func(i int, it *app.BoardItem) *botFlow {
		n, ok := index[it.ID]
		if !ok {
			n = len(flows)
			index[it.ID] = n
			flows = append(flows, botFlow{card: it})
		}
		flows[n].last, of[i] = i, n
		return &flows[n]
	}
	for i, m := range msgs {
		if m.From != "bot" {
			continue
		}
		if run, ok := strings.CutPrefix(m.ID, "task-started-"); ok && run != "" {
			it := byRun[run]
			if it == nil {
				it = byGroup[runGroup(run)]
			}
			if it == nil {
				continue
			}
			f := link(i, it)
			if reviewRun(run) {
				f.reviews++
			} else {
				f.runs++
			}
			continue
		}
		if strings.HasPrefix(m.ID, "org-issue-plan-") {
			var cd card
			if json.Unmarshal(m.Card, &cd) != nil || cd.Body == "" {
				continue
			}
			if it := planCard(projects, cd.Body, m.TS); it != nil {
				link(i, it).plan = cd.Body
			}
			continue
		}
		if m.Kind != "placement" && !strings.HasPrefix(m.ID, "card-") || len(m.Card) == 0 {
			continue
		}
		var ref struct {
			CardID string `json:"cardId"`
		}
		if json.Unmarshal(m.Card, &ref) != nil || cards[ref.CardID] == nil {
			continue
		}
		f := link(i, cards[ref.CardID])
		if strings.HasPrefix(m.ID, "card-") {
			f.said = m.Text
		}
	}
	return flows, of
}

// planCard is the card an organisation's approved plan became: the one of
// the bot's Issue cards the plan names (阿桂接手的 Issue「<title>」), made
// right after it. The same Issue handed out again later is a card of its own.
func planCard(projects []*app.BoardItem, body string, at time.Time) *app.BoardItem {
	var best *app.BoardItem
	for _, it := range projects {
		if it.Title == "" || !strings.Contains(body, "Issue「"+it.Title+"」") {
			continue
		}
		if it.CreatedAt.Before(at.Add(-time.Minute)) || it.CreatedAt.After(at.Add(10*time.Minute)) {
			continue
		}
		if best == nil || it.CreatedAt.Before(best.CreatedAt) {
			best = it
		}
	}
	return best
}

// flowStage is where a piece of work is: the step it is on, and that
// step's mark and word.
type flowStage struct {
	steps []string
	at    int
	m     mark
	word  string
}

// stageOf places a card on its steps. An organisation's Issue goes from
// its approved plan through the coding and its pull request to the
// organisation's review; a card of the owner's own is taken, worked, done.
func stageOf(f *botFlow) flowStage {
	it := f.card
	project := it.Project != nil
	st := flowStage{steps: []string{tx("接手"), tx("执行"), tx("完成")}}
	delivered, review := 2, 2
	if project {
		st.steps = []string{tx("方案通过"), tx("编码"), tx("开 PR"), tx("组织评审"), tx("完成")}
		delivered, review = 2, 3
	}
	st.m, st.word = panelTaskMark(it.State), panelStateWord(it.State)
	switch {
	case it.State == board.Done:
		st.at = len(st.steps)
	case it.Review:
		st.at, st.m, st.word = review, markRun, tx(wordInReview)
	case it.AwaitingHand():
		// Waiting for cards it handed on: still working, nothing for the user.
		st.at, st.m, st.word = 1, markRun, tx(wordHandWait)
	case it.State == board.Failed || it.State == board.Cancelled:
		st.at = 1
		if project && it.Deliverable != nil {
			st.at = review
		}
	case project && it.Deliverable != nil && it.State == board.Waiting && it.Question == "":
		st.at = delivered
	case project && it.Deliverable != nil:
		// Its pull request is open: the work now is a round of the changes
		// asked for in review, or a question in one. Back at 编码 the steps
		// would say no pull request was opened.
		st.at = review
		if it.State == board.Running {
			st.word = tx(wordRework)
		}
	default:
		st.at = 1
	}
	if it.QueueLabel != "" {
		st.word = queueText(it.QueueLabel)
	}
	return st
}

// flowUnderWay is whether the work on a card is going on now, its edge lit
// by a beam: running or planning, not in the queue, not on the
// organisation's review, its device there and not stopping.
func flowUnderWay(it *app.BoardItem, st flowStage) bool {
	return st.m == markRun && !it.Review && it.QueueLabel == "" &&
		(it.Hand == nil || it.Hand.State == board.HandOpen)
}

// flowSteps draws the steps in a row: those behind ticked, the one it is on
// in its state's mark, those ahead hollow, joined by a line that fills as
// the work goes. On a card narrower than flowStepsW (the conversation
// beside a pull request's diff) only the step it is on keeps its name; the
// others say theirs on hover.
func flowSteps(c *ui.Context, pal *palette, st flowStage) {
	t := c.Theme()
	row := ui.Row(c).Key("flow-steps").Gap(8).AlignItems(ui.Center)
	w := row.LayoutBounds().W
	narrow := w > 0 && w < flowStepsW
	row.Children(func() {
		for i, label := range st.steps {
			if i > 0 {
				line := ui.Box(c).Height(1.5).Grow(1).MinWidth(8)
				if i <= st.at {
					line.Background(pal.done)
				} else {
					line.Background(pal.hairline)
				}
			}
			step := ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0)
			if narrow && i != st.at {
				step.Tooltip(label)
			}
			step.Children(func() {
				switch {
				case i < st.at:
					stateMark(c, pal, markDone)
				case i == st.at:
					stateMark(c, pal, st.m)
				default:
					stateMark(c, pal, markRest)
				}
				if narrow && i != st.at {
					return
				}
				txt := ui.Text(c, label).FontSize(12).SingleLine()
				switch {
				case i == st.at:
					txt.FontWeight(600).TextColor(t.Text)
				case i < st.at:
					txt.TextColor(t.TextMuted)
				default:
					txt.TextColor(pal.subtle)
				}
			})
		}
	})
}

// flowStepsW is about the width the steps take with all their names.
const flowStepsW float32 = 380

// flowSession is the task the work's latest executor runs in, when this
// window has it.
func (s *Shell) flowSession(f *botFlow) (*wsView, string) {
	ran := cardSessions(f.card)
	for i := len(ran) - 1; i >= 0; i-- {
		if v := s.views[ran[i].WorkspaceID]; v != nil && v.tasks[ran[i].SessionID] != nil {
			return v, ran[i].SessionID
		}
	}
	return nil, ""
}

// flowCounts are how many times its executors were started, coding and
// reviewing: from the card's sessions, or what the conversation said
// where the card no longer records them.
func flowCounts(f *botFlow) (runs, reviews int) {
	for _, e := range cardSessions(f.card) {
		if reviewRun(sessionRun(e.SessionID)) {
			reviews++
		} else {
			runs++
		}
	}
	return max(runs, f.runs), max(reviews, f.reviews)
}

// botFlowCard is a piece of work's card in the bot's conversation: what it
// is, the step it is on, where it runs, what the bot last said of it, and
// the ways into it (its task, its pull request, its plan, its board row).
func (s *Shell) botFlowCard(c *ui.Context, pal *palette, ct app.Contact, ch *botChat, f *botFlow, key any) {
	t := c.Theme()
	it := f.card
	st := stageOf(f)
	v, sid := s.flowSession(f)
	card := cardBox(c, pal, cardPlain).Key(key).Gap(8).Padding(12, 16)
	if flowUnderWay(it, st) {
		beam(c, pal, card, radXL, pal.running)
	}
	card.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, it.Title).FontWeight(600).MaxLines(2).Ellipsis("…").Grow(1).MinWidth(0)
			statusTag(c, pal, st.m, st.word)
		})
		flowSteps(c, pal, st)

		var facts []string
		if it.Hand != nil {
			where := deviceTitle(it.Hand.DeviceName)
			switch it.Hand.State {
			case board.HandStopping:
				where = tx("停止中 · ") + where
			case board.HandOffline:
				where += tx("（离线）")
			}
			facts = append(facts, where)
		}
		runs, reviews := flowCounts(f)
		if runs > 1 || reviews > 0 {
			n := fmt.Sprintf(tx("编码 %d 次"), runs)
			if reviews > 0 {
				n += fmt.Sprintf(tx(" · 审查 %d 次"), reviews)
			}
			facts = append(facts, n)
		}
		if !it.UpdatedAt.IsZero() {
			facts = append(facts, tx("更新于 ")+when(it.UpdatedAt))
		}
		if len(facts) > 0 {
			ui.Text(c, strings.Join(facts, " · ")).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…")
		}
		if it.State == board.Waiting && !it.Review && it.Question != "" {
			ui.Row(c).Gap(4).AlignItems(ui.Start).Children(func() {
				stateMark(c, pal, markWait)
				ui.Text(c, it.Question).FontSize(12.5).MaxLines(4).Ellipsis("…").Grow(1).MinWidth(0)
			})
		} else if f.said != "" {
			ui.Text(c, f.said).FontSize(12.5).TextColor(t.TextMuted).MaxLines(3).Ellipsis("…")
		}

		s.cardResultsBlock(c, pal, it)

		d := it.Deliverable
		review := it.Review && d != nil && d.URL != ""
		// An organisation Issue's pull request is reviewed right on the
		// card (bot_flow_review.go); another waiting on review leads with
		// the way to it.
		var orgReview *flowReview
		if review && it.Project != nil {
			orgReview = ch.flowReviewOf(it)
		}
		ui.Row(c).Gap(8).Wrap().Padding(2, 0, 0).AlignItems(ui.Center).Children(func() {
			switch {
			case it.State == board.Waiting && !review && s.cardWaits()[it.ID] > 0:
				if smallButton(c, btnPrimary, tx("去处理")).Key("flow-pending").Clicked() {
					s.showWaiting()
					for _, e := range s.inboxEntries() {
						if o := e.owner; o != nil && o.card != nil && o.card.ID == it.ID {
							s.inboxSel = e.key
							break
						}
					}
				}
			case orgReview != nil:
				s.flowReviewButtons(c, ch, it, orgReview)
			case review:
				if smallButton(c, btnPrimary, tx("去评审")).Key("flow-pr").Clicked() {
					c.OpenURL(d.URL)
				}
			}
			if v != nil {
				if smallButton(c, btnSecondary, tx("打开任务")).Key("flow-task").Clicked() {
					s.openTask(v, sid)
				}
			}
			if !review && d != nil && d.URL != "" {
				label := tx("打开交付")
				if d.Kind == "pr" {
					label = tx("查看 PR")
				}
				if smallButton(c, btnSecondary, label).Key("flow-pr").Clicked() {
					c.OpenURL(d.URL)
				}
			}
			if f.plan != "" {
				label := tx("看方案")
				if ch.showing(it.ID, flowDetailPlan) {
					label = tx("收起方案")
				}
				if smallButton(c, btnSecondary, label).Key("flow-plan").Clicked() {
					s.toggleFlowDetail(c, ch, it, flowDetailPlan, planText(f.plan))
				}
			}
			if smallButton(c, btnSecondary, tx("在看板里看")).Key("flow-board").Clicked() {
				s.page, s.taskSel = PageTasks, "b:"+it.ID
				s.clearBoardFilters()
				s.boardSearch = ""
			}
		})
		if orgReview != nil {
			s.flowReviewBody(c, pal, ch, ct, it, orgReview)
		}
	})
}

// planText is the plan an organisation's card carries without its opening
// line, which only names the Issue the card's title already says.
func planText(body string) string {
	if first, rest, ok := strings.Cut(body, "\n\n"); ok && strings.Contains(first, "Issue「") {
		return rest
	}
	return body
}

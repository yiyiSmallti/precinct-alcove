package shell

import (
	"strings"
	"unicode/utf8"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// taskStatus is how a task is going, in the one vocabulary every surface
// uses (the task's header, the task list, the sidebar, 搜索和指令): its
// mark and its word. A task with nothing to say yet has neither.
type taskStatus struct {
	mark mark
	word string
}

// Words of state: one word for each state, the same on the board's group
// heads, rows and filters, in a task's header, in the sidebar (by time, 按状态
// and Index's line), in the overviews and on the cards. A task blocked on the
// user says wordWaits wherever it stands, whatever it waits for (an
// approval, a question, a plan, a step in the terminal): the card under it
// says which.
//
// 待处理 (wordPending) is another thing: everything that needs the user, the
// requests that wait (等你确认) and the runs that failed (出错) together,
// which is why its count can be larger than the tasks that wait. It is
// counted once (waitingWhere, over 待处理's entries) and every surface that
// gives a number for what needs the user reads that count: 看板's badge in the
// sidebar and its switch's dot, the board's 待处理 tab, the new-task page's
// line and a task's overview (its own share). Index's line under her name
// reads her share (indexWaiting), and a bot's row its own: what a bot's card
// or dispatch asks for is that bot's, not Index's. It
// has one colour, the waiting amber, whatever it holds: a failed run needs
// the user as an approval does, so the count neither turns red when one is
// among them nor flips colour as its items come and go. How bad each item
// is, is its own row's mark (出错's ⊗ in red), never the count's.
const (
	// wordRunning is a task at work. A terminal session's program has a word
	// of its own (wordTermRun): a program runs, a task makes progress.
	wordRunning = "进行中"
	// wordInReview is a bot card waiting on the review of its pull request
	// on the organisation's forge: the user (or whoever reviews there) goes
	// there to review, so it says so, but nothing waits in Alcove, so it
	// stays under way and out of 待处理. Its card leads with 去评审.
	wordInReview = "等你评审"
	// wordRework is an organisation Issue's card at work again after its
	// pull request was opened: a round of the changes the review asked for.
	wordRework     = "返工中"
	wordNotStarted = "未开始"
	wordTermRun    = "运行中"
	wordAgents     = "子代理在跑"
	wordFailed     = "出错"
	wordStopped    = "已停止"
	wordDone       = "已完成"
	wordReadOnly   = "只读"
	wordQueued     = "排队中"
	// wordHandWait is a bot's card that waits for the cards it handed on to
	// other members of its group: under way, nothing for the user to do.
	wordHandWait = "等群里的活"
	// wordWaitRuntime is a task whose prompt waits for its runtime to restart
	// on a new spec, when the tasks running on it are done.
	wordWaitRuntime = "等待运行时"
	// wordIdle is a turn that ended having done nothing: the user asked for
	// work and none was done, so the task is stuck, not done.
	wordIdle = "停下了 · 没有动手"
	// wordThinking is a turn at work between its steps, the one phrase its
	// live row says from the moment the message is sent: starting, thinking
	// and getting the next step ready read alike, so the row never changes
	// its words while nothing the user can see has changed.
	wordThinking = "正在思考"
	// wordPlanOK is a plan the user confirmed, where its card stood.
	wordPlanOK = "计划已确认"
	// wordNeedsUpdate is a task whose own executor is gone from this
	// machine (an older Index): nothing failed, it waits to be updated, so
	// its header, row and card say so in the neutral ink, never 出错's red.
	wordNeedsUpdate = "需要更新"
	// wordHibernated is a task put to sleep for idling (hibernate.go):
	// opened or sent a message, it wakes.
	wordHibernated = "已休眠"
)

// wordWaits is a task blocked on the user, the one word for it on every
// surface; a bot's card that waits on the user says it too.
const wordWaits = "等你确认"

// wordPending is what needs the user, counted (待处理 · 3): see 待处理 above.
const wordPending = "待处理"

// taskGroups are the six states a task is in, each said once: its key, its
// word and its mark (and so its color, markColor). This is the one table of
// state: the board's groups and filters, the sidebar's 按状态 heads, the task
// and project overviews and the subagent summaries all read their words
// from it, so no surface can name a state its own way (完成 beside 已完成,
// 未运行 beside 未开始, 等你 beside 等你确认). The order is the board's, most
// urgent first: what waits on the user and what failed lead, then the work
// going on, and what is done comes last.
var taskGroups = []struct {
	key, title string
	m          mark
}{
	{"wait", wordWaits, markWait},
	{"stuck", wordFailed, markFail},
	{"run", wordRunning, markRun},
	{"stopped", wordStopped, markStop},
	{"new", wordNotStarted, markRest},
	{"done", wordDone, markDone},
}

// markWord is the word of the group a mark stands for.
func markWord(m mark) string {
	for _, g := range taskGroups {
		if g.m == m {
			return g.title
		}
	}
	return ""
}

// Indexes into taskGroups.
const (
	groupWait = iota
	groupFail
	groupRun
	groupStop
	groupNew
	groupDone
)

// groupOf is the state a task is in: 已完成 is only for the ones that are
// done. One that stopped, or never started, has a state of its own: it is
// not finished, and its row should not read as if it were. A rest with a
// word (排队中, 等待运行时) has begun and is grouped with the stopped.
func groupOf(m mark, state string) int {
	switch m {
	case markRun:
		return groupRun
	case markWait:
		return groupWait
	case markFail:
		return groupFail
	case markStop:
		return groupStop
	case markRest:
		if state == "" {
			return groupNew
		}
		return groupStop
	}
	return groupDone
}

// turnShape is one turn as the shell sees it end: whether the user asked for
// something in it (a question is not a request), how many tools it called,
// and what it said last.
type turnShape struct {
	Asked bool
	Calls int
	Reply string
}

// shortReply is the most a reply says and still be no answer: a sentence.
const shortReply = 40

// planReply is how long a reply that only repeats a plan gets before it is
// read as an answer.
const planReply = 200

// didNothing reports whether a turn that ended moved nothing: the user asked
// for something, no tool was called at all, and the reply either says no more
// than a sentence or only says what it is about to do. Such a turn is no
// 已完成; the task stops in 「没有动手」 for the user to send it on.
func (t turnShape) didNothing() bool {
	if !t.Asked || t.Calls > 0 {
		return false
	}
	reply := strings.TrimSpace(t.Reply)
	if reply == "" {
		return true
	}
	if strings.HasSuffix(reply, "?") || strings.HasSuffix(reply, "？") {
		return false
	}
	if utf8.RuneCountInString(reply) <= shortReply {
		return true
	}
	return planOnly(reply)
}

// plans are how a reply opens its last sentence when it only says what it is
// about to do (接着干, 我先看一遍, 接下来…).
var plans = []string{"接着", "继续", "我先", "我会", "我将", "接下来", "下一步", "打算", "准备"}

// planOnly reports whether the reply only says what it means to do: short
// enough to hold no report of what was done, its last sentence opening with
// one of the ways of saying it is about to start.
func planOnly(reply string) bool {
	if utf8.RuneCountInString(reply) > planReply {
		return false
	}
	sentences := strings.FieldsFunc(reply, func(r rune) bool {
		return strings.ContainsRune("。！？!?;；\n", r)
	})
	for i := len(sentences) - 1; i >= 0; i-- {
		last := strings.TrimSpace(sentences[i])
		if last == "" {
			continue
		}
		for _, w := range plans {
			if strings.HasPrefix(last, w) {
				return true
			}
		}
		return false
	}
	return true
}

// lastTurn is the turn a session ended with: the one after its last user
// message, as the shell sees it. s.didNothing() is what the status reads.
func lastTurn(sess *events.Session) turnShape {
	var shape turnShape
	for i := len(sess.Entries) - 1; i >= 0; i-- {
		e := sess.Entries[i]
		if e.Kind == events.User {
			// A scheduled check or a verified goal can have a short answer.
			shape.Asked = e.WorkRound == 0 && isRequest(e.Text)
			break
		}
		switch e.Kind {
		case events.Tool:
			shape.Calls++
		case events.Assistant:
			if shape.Reply == "" {
				shape.Reply = e.Text
			}
		}
	}
	return shape
}

// nonRequests are greetings, acknowledgements and pings that ask for a
// conversational reply rather than tool work.
var nonRequests = map[string]bool{
	"你好": true, "您好": true, "哈喽": true, "嗨": true, "在吗": true,
	"早上好": true, "上午好": true, "中午好": true, "下午好": true, "晚上好": true, "晚安": true,
	"谢谢": true, "多谢": true, "感谢": true, "好的": true, "好": true, "行": true,
	"嗯": true, "明白": true, "收到": true, "了解": true, "没问题": true, "测试": true,
	"hi": true, "hello": true, "hey": true, "yo": true, "ping": true, "test": true,
	"ok": true, "okay": true, "thanks": true, "thank you": true, "thx": true, "ty": true,
	"good morning": true, "good afternoon": true, "good evening": true, "gm": true,
}

// isRequest reports whether a user message asks for work rather than asks a
// question or sends a greeting: those are answered by words and need no tool.
func isRequest(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, "？") {
		return false
	}
	plain := strings.ToLower(strings.TrimSpace(strings.TrimRight(text, "!！.。~～,，")))
	return !nonRequests[plain]
}

// idled reports whether the session's last turn did nothing, so that the task
// stops in 「没有动手」 rather than saying 已完成.
func idled(sess *events.Session) bool {
	if sess.Running() {
		return false
	}
	return lastTurn(sess).didNothing()
}

// readOnly is a task whose runtime cannot run here: the legacy runtime is
// gone, so its transcript still reads but nothing new goes in. It is not a
// state of its own: the task keeps the state it ended in, and 只读 is drawn
// beside it where the task is listed.
func (s *Shell) readOnly(tk *taskView) bool {
	return tk.botTurn || tk.meta.RuntimeKind() == "dsh" && s.legacyDSHState() != legacyReady
}

// stoppedByUser reports whether a turn's notice says the user stopped it
// themselves: that task says 你停下了这一轮 with 继续 under it, rather than
// what its executor is missing.
func stoppedByUser(e *events.Entry) bool {
	if e == nil || e.Kind != events.Notice {
		return false
	}
	head, _ := noticeParts(e.Text)
	return head == "你停下了这一轮"
}

// statusOf is a built-in task's status, most pressing first: waiting on
// the user (a plan to confirm among it), then a failure its gone executor
// accounts for (需要更新), failed, running, stopped and done. It is the one reading of a task's state: its row, its header, 看板's
// groups and 待处理, Index's line in the sidebar and the window's alerts all
// take it from here.
func (s *Shell) statusOf(v *wsView, tk *taskView) (taskStatus, bool) {
	sess := tk.session
	short := endedShort(sess)
	as, qs := v.pending(tk)
	switch {
	case len(as)+len(qs) > 0 || v.waiting(tk) || s.planPending(v, tk):
		return taskStatus{markWait, wordWaits}, true
	case (tk.err != "" || short != nil && short.IsError) && s.envOf(tk) == envGone:
		// What stopped it is its executor gone from this machine, as the
		// one card under it says: nothing to fix, an update to make.
		return taskStatus{markRest, wordNeedsUpdate}, true
	case tk.err != "":
		return taskStatus{markFail, wordFailed}, true
	case sess.Running() || tk.starting:
		return taskStatus{markRun, wordRunning}, true
	case sess.AgentsRunning() > 0:
		return taskStatus{markRun, wordAgents}, true
	case !tk.meta.Placement.Hibernated.IsZero():
		return taskStatus{markRest, wordHibernated}, true
	case short != nil && short.IsError:
		return taskStatus{markFail, wordFailed}, true
	case short != nil:
		return taskStatus{markStop, wordStopped}, true
	case s.waitingFor(v, tk):
		return taskStatus{markRest, wordWaitRuntime}, true
	case tk.run != nil:
		return taskStatus{markRun, tk.run.mode}, true
	case tk.workStopped:
		return taskStatus{markStop, wordStopped}, true
	case idled(sess):
		return taskStatus{markFail, wordIdle}, true
	case len(sess.Entries) > 0:
		return taskStatus{markDone, wordDone}, true
	}
	return taskStatus{}, false
}

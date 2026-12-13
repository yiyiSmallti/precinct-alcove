package shell

import (
	"fmt"
	"strings"

	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
)

// Index's moods: how the task is going (ready for one, at work, waiting on
// the user, done, or stuck), the word for each and what is going on now.
// The foot of a conversation shows them beside her ring.
type mood string

const (
	moodIdle    mood = "idle"
	moodWorking mood = "working"
	moodAsking  mood = "asking"
	moodDone    mood = "done"
	moodOops    mood = "oops"
)

// moodNames are the words for each mood, after Index's name.
var moodNames = map[mood]string{
	moodIdle: "待命", moodWorking: "工作中", moodAsking: "等你确认", moodDone: "完成了", moodOops: "出错了",
}

// moodWord is the word for how a task is going: waiting on the user says
// for what, an approval or an answer.
func moodWord(v *wsView, tk *taskView, m mood) string {
	if m == moodAsking && tk != nil {
		return "等你" + v.waitWord(tk)
	}
	return moodNames[m]
}

// moodOf is how a task is going, as its header says; no task is the
// workspace's home.
func (s *Shell) moodOf(v *wsView, tk *taskView) mood {
	if tk == nil {
		return moodIdle
	}
	as, qs := v.pending(tk)
	switch {
	case len(as)+len(qs) > 0:
		return moodAsking
	case tk.err != "":
		return moodOops
	case tk.session.Running() || tk.starting || tk.session.AgentsRunning() > 0:
		return moodWorking
	}
	// A turn that failed is stuck; one that was stopped is just waiting
	// for the next; only one that completed is done.
	if e := endedShort(tk.session); e != nil {
		if e.IsError {
			return moodOops
		}
		return moodIdle
	}
	if len(tk.session.Entries) > 0 {
		return moodDone
	}
	return moodIdle
}

// nowLine says what a task is about, after the mood's word.
func nowLine(v *wsView, tk *taskView, m mood) string {
	if tk == nil {
		return "在「" + v.ws.Name + "」里，说一件要做的事"
	}
	switch m {
	case moodAsking:
		as, _ := v.pending(tk)
		if len(as) > 0 {
			// The step group says how many steps ran already; this says
			// what it waits for, in the words a person uses.
			return "等你批准" + toolVerb(as[0].req.ToolName)
		}
		return "有个问题要你回答"
	case moodWorking:
		// Waiting on the user is not work: it says what it waits for, not
		// that it is still on it.
		if as, qs := v.pending(tk); len(as)+len(qs) > 0 {
			return nowLine(v, tk, moodAsking)
		}
		for i := len(tk.session.Entries) - 1; i >= 0; i-- {
			e := tk.session.Entries[i]
			switch {
			case e.Busy() && e.Agent != "":
				return "子代理在" + strings.TrimPrefix(agentProgress(*e), "正在")
			case e.Busy():
				return strings.TrimSpace("正在" + toolVerb(e.ToolName) + " " + clip(entrySummary(*e), 60))
			case e.Kind == events.Reasoning && e.Streaming:
				return "正在想下一步"
			case e.Kind == events.Assistant && e.Streaming:
				return "正在写回复"
			}
		}
		if tk.starting {
			return "正在启动"
		}
		return "在处理你的要求"
	case moodDone:
		calls := 0
		for _, e := range tk.session.Entries {
			if e.Kind == events.Tool {
				calls++
			}
		}
		paths, _ := changedFiles(tk.session)
		if calls == 0 {
			return "回答完了"
		}
		if len(paths) == 0 {
			return fmt.Sprintf("做了 %d 步", calls)
		}
		return fmt.Sprintf("做了 %d 步，改了 %d 个文件", calls, len(paths))
	case moodOops:
		why := tk.err
		if e := endedShort(tk.session); why == "" && e != nil {
			head, more := noticeParts(e.Text)
			why = more
			if why == "" {
				why = head
			}
		}
		first, _, _ := strings.Cut(strings.TrimSpace(why), "\n")
		return clip(first, 80)
	case moodIdle:
		if e := endedShort(tk.session); e != nil {
			head, _ := noticeParts(e.Text)
			return head
		}
	}
	return ""
}

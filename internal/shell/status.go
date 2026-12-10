package shell

// taskStatus is how a task is going, in the one vocabulary every surface
// uses (the task's header, the task list, the sidebar, 搜索和指令): its
// mark and its word. A task with nothing to say yet has neither.
type taskStatus struct {
	mark mark
	word string
}

// Words of state. Waiting says for what: 等你确认, 等你回答, 等你操作.
const (
	wordRunning  = "运行中"
	wordAgents   = "子代理运行中"
	wordFailed   = "出错"
	wordStopped  = "已停止"
	wordDone     = "已完成"
	wordReadOnly = "只读"
	wordQueued   = "排队中"
)

// Words of a bot's own work, at the end of its row in the sidebar and over
// its page: how many of its cards run, and that one waits on the user.
const (
	wordAtWork = "在跑"
	wordWaits  = "等你"
)

// waiting is the status of a task that waits on the user.
func (v *wsView) waitingStatus(tk *taskView) taskStatus {
	return taskStatus{markWait, "等你" + v.waitWord(tk)}
}

// readOnly is a task whose runtime cannot run here: the legacy runtime is
// gone, so its transcript still reads but nothing new goes in. It is not a
// state of its own: the task keeps the state it ended in, and 只读 is drawn
// beside it where the task is listed.
func (s *Shell) readOnly(tk *taskView) bool {
	return tk.meta.RuntimeKind() == "dsh" && s.legacyDSHState() != legacyReady
}

// statusOf is a built-in task's status, most pressing first: waiting on
// the user, then failed, running, stopped and done.
func (s *Shell) statusOf(v *wsView, tk *taskView) (taskStatus, bool) {
	sess := tk.session
	short := endedShort(sess)
	as, qs := v.pending(tk)
	switch {
	case len(as)+len(qs) > 0 || v.waiting(tk):
		return v.waitingStatus(tk), true
	case tk.err != "":
		return taskStatus{markFail, wordFailed}, true
	case sess.Running() || tk.starting:
		return taskStatus{markRun, wordRunning}, true
	case sess.AgentsRunning() > 0:
		return taskStatus{markRun, wordAgents}, true
	case short != nil && short.IsError:
		return taskStatus{markFail, wordFailed}, true
	case short != nil:
		return taskStatus{markRest, wordStopped}, true
	case len(sess.Entries) > 0:
		return taskStatus{markDone, wordDone}, true
	}
	return taskStatus{}, false
}

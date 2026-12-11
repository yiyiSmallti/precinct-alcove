package shell

import (
	"github.com/egoist/mygo/ui"
)

// A task's menu, where tasks are listed: 任务 page rows carry it (the
// sidebar no longer lists sessions, IA v2). It renames a task in place,
// pins it, marks it read or unread, copies its title, its id or its folder,
// opens it in the terminal or in the Finder, and takes it off the list.

// taskContextMenu populates the right-click menu of a task's row.
func (s *Shell) taskContextMenu(m *ui.Menu, v *wsView, tk *taskView, sel bool) {
	sess := tk.session
	if m.Item("重命名").Chosen() {
		s.renamingWS, s.renamingID = v.ws.ID, tk.meta.ID
		s.renameDraft = taskTitle(tk)
		s.renameFocus = true
	}
	pinLabel := "置顶"
	if tk.meta.Pinned {
		pinLabel = "取消置顶"
	}
	if m.Item(pinLabel).Chosen() {
		s.setTaskPinned(v, tk, !tk.meta.Pinned)
	}
	unreadLabel := "标记为未读"
	if tk.meta.Unread {
		unreadLabel = "标记为已读"
	}
	if m.Item(unreadLabel).Chosen() {
		s.setTaskUnread(v, tk, !tk.meta.Unread)
	}

	m.Separator()
	if !sel && m.Item("打开任务").Chosen() {
		s.openTask(v, tk.meta.ID)
	}
	if !tk.isTerminal() && sess.Running() && !tk.stopping && m.Item("停止任务").Chosen() {
		s.stop(v, tk)
	}
	if tk.meta.Worktree != nil {
		if m.Item("查看改动").Chosen() {
			s.openTaskDiff(v.ws.ID, tk.meta.ID)
		}
		if !tk.isTerminal() {
			busy := sess.Running() || tk.merging
			if m.Item("合并到工作区").Disabled(busy).Chosen() {
				s.mergeTask(v, tk)
			}
		}
	} else if !tk.isTerminal() && s.App != nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
		if m.Item("查看改动").Chosen() {
			s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
		}
	}
	if s.handoverBlocked(v, tk) == "" && m.Item("在终端里打开").Chosen() {
		s.openInTerminal(v, tk)
	}
	dir := taskDir(v, tk)
	if s.Reveal != nil && dir != "" && m.Item("在文件夹中显示").Chosen() {
		go s.Reveal(dir)
	}
	m.Submenu("复制", func(sub *ui.Menu) {
		if sub.Item("复制标题").Chosen() {
			s.copyText(taskTitle(tk))
		}
		if sub.Item("复制会话 ID").Chosen() {
			s.copyText(tk.meta.ID)
		}
		if dir != "" && sub.Item("复制目录路径").Chosen() {
			s.copyText(dir)
		}
	})

	m.Separator()
	removeDisabled := sess.Running()
	if tk.isTerminal() && tk.term != nil {
		removeDisabled = tk.term.term != nil
	}
	if m.Item("从列表移除").Disabled(removeDisabled).Chosen() {
		s.removeTask(v, tk)
	}
	if tk.confirmDiscard {
		if m.Item("丢弃改动并删除").Disabled(sess.Running()).Chosen() {
			tk.confirmDiscard = false
			s.forgetDiscard(v, tk, true)
		}
	}
}

// taskRenameField is a row's title being renamed in place: the field takes
// Enter to keep the name and Esc to leave it as it was.
func (s *Shell) taskRenameField(c *ui.Context, v *wsView, tk *taskView) {
	in := ui.TextInput(c, &s.renameDraft).Height(24).Grow(1).MinWidth(0).Label("重命名任务")
	if s.renameFocus {
		in.AutoFocus()
		s.renameFocus = false
	}
	switch {
	case in.Submitted():
		s.renameTask(v, tk, s.renameDraft)
		s.renamingWS, s.renamingID = "", ""
	case in.Shortcut(0, ui.KeyEscape):
		s.renamingWS, s.renamingID = "", ""
	}
}

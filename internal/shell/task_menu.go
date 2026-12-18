package shell

import (
	"github.com/egoist/mygo/ui"
)

// Keep the editor on the row that opened the menu. The same task may be
// visible twice, or its sidebar group may be folded.
func (s *Shell) taskContextMenu(m *ui.Menu, v *wsView, tk *taskView, fromBoard bool) {
	if chosen := s.pickedWith(v, tk); chosen != nil {
		s.taskBatchMenu(m, chosen)
		return
	}
	sess := tk.session
	s.spaceTaskMenu(m, v, tk)
	if m.Item(tx("重命名")).Chosen() {
		s.renamingWS, s.renamingID = v.ws.ID, tk.meta.ID
		s.renameOnBoard = fromBoard
		s.renameDraft = taskTitle(tk)
		s.renameFocus = true
	}
	pinLabel := tx("置顶")
	if tk.meta.Pinned {
		pinLabel = tx("取消置顶")
	}
	if m.Item(pinLabel).Chosen() {
		s.setTaskPinned(v, tk, !tk.meta.Pinned)
	}
	unreadLabel := tx("标记为未读")
	if tk.meta.Unread {
		unreadLabel = tx("标记为已读")
	}
	if m.Item(unreadLabel).Chosen() {
		s.setTaskUnread(v, tk, !tk.meta.Unread)
	}
	s.keepAwakeItem(m, v, tk)

	m.Separator()
	if (s.page != pageWS+v.ws.ID || v.current != tk.meta.ID) && m.Item(tx("打开任务")).Chosen() {
		s.openTask(v, tk.meta.ID)
	}
	if tk.copyCancel != nil && !tk.stopping && m.Item(tx("停止初始化")).Chosen() {
		if tk.isTerminal() {
			s.terminalStop(tk)
		} else {
			s.stop(v, tk)
		}
	}
	if !tk.isTerminal() && sess.Running() && !tk.stopping && m.Item(tx("停止任务")).Chosen() {
		s.stop(v, tk)
	}
	if tk.meta.Worktree != nil {
		if m.Item(tx("查看改动")).Chosen() {
			s.openTaskDiff(v.ws.ID, tk.meta.ID)
		}
		if !tk.isTerminal() {
			busy := sess.Running() || tk.merging
			if m.Item(tx("合并到工作区")).Disabled(busy).Chosen() {
				s.mergeTask(v, tk)
			}
		}
	} else if !tk.isTerminal() && s.App != nil && s.App.LayerStatus(v.ws.ID, tk.meta.ID).Layer != nil {
		if m.Item(tx("查看改动")).Chosen() {
			s.openLayerDiff(v.ws.ID, tk.meta.ID, taskTitle(tk))
		}
	}
	if s.handoverBlocked(v, tk) == "" && m.Item(tx("在终端里打开")).Chosen() {
		s.openInTerminal(v, tk)
	}
	dir := taskDir(v, tk)
	if s.Reveal != nil && dir != "" && m.Item(tx("在文件夹中显示")).Chosen() {
		go s.Reveal(dir)
	}
	m.Submenu(tx("复制"), func(sub *ui.Menu) {
		if sub.Item(tx("复制标题")).Chosen() {
			s.copyText(taskTitle(tk))
		}
		if sub.Item(tx("复制任务 ID")).Chosen() {
			s.copyText(tk.meta.ID)
		}
		if dir != "" && sub.Item(tx("复制目录路径")).Chosen() {
			s.copyText(dir)
		}
	})

	m.Separator()
	removeDisabled := sess.Running()
	if tk.isTerminal() && tk.term != nil {
		removeDisabled = tk.term.alive() || tk.term.launching
	}
	if m.Item(tx("从列表移除")).Disabled(removeDisabled).Chosen() {
		s.askRemoveTask(v, tk)
	}
	if tk.confirmDiscard {
		if m.Item(tx("丢弃改动并删除")).Disabled(sess.Running()).Chosen() {
			tk.confirmDiscard = false
			s.forgetDiscard(v, tk, true)
		}
	}
}

// taskRenameField is a row's title being renamed in place: the field takes
// Enter to keep the name and Esc to leave it as it was.
func (s *Shell) taskRenameField(c *ui.Context, v *wsView, tk *taskView) {
	in := ui.TextInput(c, &s.renameDraft).Height(24).Grow(1).MinWidth(0).Label(tx("重命名任务"))
	if s.renameFocus {
		in.Focus().SetTextSelection(0, len([]rune(s.renameDraft)))
		s.renameFocus = false
		return
	}
	switch {
	case in.Submitted():
		s.renameTask(v, tk, s.renameDraft)
		s.renamingWS, s.renamingID = "", ""
	case in.Shortcut(0, ui.KeyEscape), !in.Focused():
		s.renamingWS, s.renamingID = "", ""
	}
}

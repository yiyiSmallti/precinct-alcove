package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/bots"
)

// A coding CLI on this computer (SourceLocalAgent) is an executor, not a bot
// contact in the sidebar: its conversations are the terminal sessions in the
// default folder (App.ScratchDir), found with the tasks. 新对话 on one opens
// an empty conversation here; what it is asked there it does in the default
// folder, with no folder to choose first; 新任务 is where it is given another
// one.

// localAgentView is a local agent's new conversation: who it is, and a box
// whose first message starts it.
func (s *Shell) localAgentView(c *ui.Context, pal *palette, ct app.Contact) {
	remoteBlocked := !s.canControlDesktop()
	disabled := false
	if !s.isRemote() && s.agents.report != nil {
		if st, ok := s.agents.report.Find(ct.ID); ok {
			disabled = st.Pref.Disabled
		}
	}
	pageHeader(c, pal, head{mark: func() { s.avatarMenu(c, pal, ct) }, title: ct.Name, status: func() {
		if remoteBlocked {
			status(c, pal, markRest, tx("无法启动"))
		} else {
			status(c, pal, markDone, tx("本机 CLI"))
		}
	}})
	v := s.view(s.scratchID)
	ui.Column(c).Key("local-agent-chat").Grow(1).MinHeight(0).Padding(0, 32, 20).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinHeight(0).Width(pal.chatW()).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			s.botFace(c, ct, 72)
			openingTitle(c, ct.Name)
			if v != nil {
				openingBody(c, fmt.Sprintf(tx("直接说要做什么，它在 %s 里干活。"), shortDir(v.ws.Dir))).TextAlign(ui.Center)
			}
		})
		ui.Column(c).Width(pal.chatW()).MaxWidthPercent(100).Shrink(0).Gap(8).Children(func() {
			switch {
			case remoteBlocked:
				errorNote(c, tx("打开终端需要完全控制权限和有效连接"))
			case disabled:
				errorNote(c, tx("此 Agent 已停用，可在「设置 › Agent › 启动设置」重新启用。"))
			case v == nil && !s.preparing:
				errorNote(c, tx("默认文件夹还没准备好，可在设置里重新选一个。"))
			case s.bots.localErr != "":
				errorNote(c, s.bots.localErr)
			}
			s.localAgentComposer(c, pal, ct, v, disabled || remoteBlocked || v == nil)
		})
	})
}

// localAgentComposer is the box of a local agent's new conversation, with
// the model it starts with.
func (s *Shell) localAgentComposer(c *ui.Context, pal *palette, ct app.Contact, v *wsView, disabled bool) {
	page := botPage(ct.Home, ct.ID)
	ch := s.botChatState(page)
	input := &ch.input
	composerCard(c, pal, composerSpec{
		editor: s.chatEditor(nil, nil, &ch.editor, func() []chatLine { return nil }),
		input:  input, draft: "bot:" + ct.Home + "/" + ct.ID, placeholder: fmt.Sprintf(tx("发给 %s…"), ct.Name), lines: 1,
		disabled: disabled, files: s.draftFiles(input),
		send: func(text string) { s.startLocalAgentChat(ct, v, input, text) },
		lead: func(fit composerFit) {
			b := composerSquare(c, pal, icPlus, tx("加到这条消息"))
			b.PopoverMenuButton(func(mn *ui.Menu) {
				if s.canAttach() && mn.Item(tx("添加附件…")).Chosen() {
					s.pickAttachments(input)
				}
				visualMenu(mn, input)
			})
			s.pendingAttachments(c, pal, input)
			if v != nil {
				s.cliChip(c, pal, v, localAgentProgram(ct), fit)
			}
		},
	})
}

// startLocalAgentChat starts ct in the default folder with its first message
// and shows the conversation.
func (s *Shell) startLocalAgentChat(ct app.Contact, v *wsView, input *string, text string) {
	fail := func(why string) {
		setDraft(input, text)
		s.bots.localErr = why
	}
	if v == nil || !s.canControlDesktop() {
		fail(tx(remoteTerminalErr))
		return
	}
	s.bots.localErr = ""
	program := localAgentProgram(ct)
	// The start reads its options and files as a new task's: from the
	// workspace's draft, which is the user's own again right after.
	start := func(text string) {
		kept := v.draftRuntime
		v.draftRuntime = draftTerminal + program
		defer func() { v.draftRuntime = kept }()
		if !s.sendFirstACPFiles(v, input, text) {
			full, err := s.withAttachments(input, text)
			if err != nil {
				fail(tx(err.Error()))
				return
			}
			s.newTerminal(v, program, false, full)
		}
	}
	if s.isRemote() && len(composerAttach[input]) > 0 {
		s.remoteAttachments(v, nil, input, text, start)
		return
	}
	start(text)
}

// localAgentProgram is the catalog agent ct is the CLI of.
func localAgentProgram(ct app.Contact) string { return ct.ID }

// openLocalAgentChat shows the latest conversation with ct in the default
// folder, and reports whether there is one.
func (s *Shell) openLocalAgentChat(ct app.Contact) bool {
	v := s.view(s.scratchID)
	if v == nil {
		return false
	}
	tk := latestAgentChat(v, localAgentProgram(ct))
	if tk == nil {
		return false
	}
	s.openTask(v, tk.meta.ID)
	return true
}

// newLocalAgentChat shows ct's empty conversation.
func (s *Shell) newLocalAgentChat(ct app.Contact) {
	s.page = botPage(ct.Home, ct.ID)
	s.bots.localErr = ""
	focusInput = &s.botChatState(s.page).input
}

// newAgentChatButton is the way from a conversation with a local agent to a
// new one, in its title bar.
func (s *Shell) newAgentChatButton(c *ui.Context, v *wsView, tk *taskView) {
	ct, ok := s.localAgentOf(v, tk)
	if ok && smallButton(c, btnGhost, tx("新对话")).Tooltip(fmt.Sprintf(tx("和 %s 开始新对话"), ct.Name)).Clicked() {
		s.newLocalAgentChat(ct)
	}
}

// latestAgentChat is the conversation with program last touched in v, but
// for those another agent took over.
func latestAgentChat(v *wsView, program string) *taskView {
	var latest *taskView
	for _, tk := range v.tasks {
		if !tk.isTerminal() || tk.meta.Terminal == nil || tk.meta.Terminal.Program != program || tk.meta.HandedTo != "" {
			continue
		}
		if latest == nil || tk.meta.UpdatedAt.After(latest.meta.UpdatedAt) {
			latest = tk
		}
	}
	return latest
}

// localAgentOf is the local agent whose conversation tk is: a session of its
// CLI in the default folder.
func (s *Shell) localAgentOf(v *wsView, tk *taskView) (app.Contact, bool) {
	if tk == nil || !tk.isTerminal() || tk.meta.Terminal == nil || s.scratchID == "" || v.ws.ID != s.scratchID {
		return app.Contact{}, false
	}
	for _, ct := range s.bots.contacts {
		if ct.Source == bots.SourceLocalAgent && localAgentProgram(ct) == tk.meta.Terminal.Program {
			return ct, true
		}
	}
	return app.Contact{}, false
}

// localAgentInFront reports whether the page shown is a conversation with ct.
func (s *Shell) localAgentInFront(ct app.Contact) bool {
	if ct.Source != bots.SourceLocalAgent || !strings.HasPrefix(s.page, pageWS) {
		return false
	}
	v := s.views[strings.TrimPrefix(s.page, pageWS)]
	if v == nil {
		return false
	}
	of, ok := s.localAgentOf(v, v.tasks[v.current])
	return ok && of.ID == ct.ID && of.Home == ct.Home
}

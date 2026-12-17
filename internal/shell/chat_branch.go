package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yiyiSmallti/precinct-alcove/internal/agents"
	"github.com/yiyiSmallti/precinct-alcove/internal/app"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/chatcheckpoint"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/tasks"
	"github.com/yiyiSmallti/precinct-alcove/internal/core/workspace"
	"github.com/yiyiSmallti/precinct-alcove/internal/mesh"
	"github.com/yiyiSmallti/precinct-alcove/internal/runtime/events"
	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type chatAction struct {
	plan                                      *app.ChatBranch
	files                                     *chatcheckpoint.Restore
	row                                       *events.Entry
	edit, available, restore, loading, saving bool
	preview                                   int
	text, question, command, failure          string
	// attached are the files the message carried, back on the composer (or
	// with the resent message); why is why there is no snapshot.
	attached []string
	why      string
	// remote is a task of the device the window shows: that device does
	// the cut (remote.task.chat). peer is the answer owed to another
	// device that asked this one to do it (RemoteChat).
	remote bool
	peer   chan chatPeerReply
}

type chatPeerReply struct {
	resp mesh.TaskChatResponse
	err  error
}

// chatSupported is whether t's conversation can be rewound and forked:
// any executor's (Index cuts its own log, the others fork their session or
// start one anew, chat_agent.go), here or on the device the window shows,
// which does it (chatRemote).
func (s *Shell) chatSupported(v *wsView, t *taskView) bool {
	return s.App != nil && (!s.isRemote() || s.chatRemote()) && v != nil && v.ws.OwnerName() == workspace.Personal && t != nil &&
		!s.space.cleaning[spaceRef(v, t)] && !t.isTerminal() && !t.botTurn && !t.legacy && t.meta.Source == "" && t.meta.RuntimeKind() != tasks.RuntimeTerminal && strings.HasPrefix(t.meta.ID, "chat-") &&
		t.meta.HandedTo == "" && t.meta.HandedFrom == "" && t.meta.HeldBy == "" && t.meta.RepoSession == ""
}

// chatRemote is whether the device the window shows takes rewinds and
// forks from it: only with full control of it.
func (s *Shell) chatRemote() bool {
	return s.isRemote() && s.remote.activeRole == mesh.RoleFull && clientAlive(s.remote.activeClient)
}

// chatLocalIndex is whether t is an Index task of this device: /side and
// /btw ask a question beside it.
func (s *Shell) chatLocalIndex(v *wsView, t *taskView) bool {
	return !s.isRemote() && s.chatSupported(v, t) && t.meta.RuntimeKind() == "index"
}

func (s *Shell) chatReady(v *wsView, t *taskView) bool {
	return s.chatSupported(v, t) && !t.starting && !t.stopping && !t.session.Running() && t.session.AgentsRunning() == 0 &&
		!t.undoing && !t.merging && t.run == nil && len(t.queued) == 0 && len(t.steering) == 0 && t.pendingImmediate == "" && !v.waiting(t) && !s.waitingFor(v, t)
}

func (s *Shell) viewsWith(v *wsView) []*wsView {
	views := make([]*wsView, 0, len(s.views)+1)
	if v != nil {
		views = append(views, v)
	}
	for _, vv := range s.views {
		if vv != v {
			views = append(views, vv)
		}
	}
	return views
}

func (s *Shell) chatWorkspaceBusy(v *wsView, t *taskView) bool {
	dir := taskDir(v, t)
	for _, vv := range s.viewsWith(v) {
		for _, other := range vv.tasks {
			if other == t {
				continue
			}
			busy := other.starting || other.session.Running() || other.session.AgentsRunning() > 0 || other.undoing || other.merging || other.branch != nil && other.branch.saving
			if busy && app.DirsOverlap(taskDir(vv, other), dir) {
				return true
			}
		}
	}
	return false
}

func (s *Shell) chatRestoring(v *wsView, t *taskView) bool {
	dir := ""
	if v != nil {
		dir = taskDir(v, t)
	}
	if s.App != nil && dir != "" && s.App.RestoringFiles(dir) {
		return true
	}
	for _, vv := range s.viewsWith(v) {
		for _, other := range vv.tasks {
			b := other.branch
			if b == nil || !b.saving || b.plan == nil || !b.plan.Rewind {
				continue
			}
			if other == t || b.restore && v != nil && app.DirsOverlap(taskDir(vv, other), dir) {
				return true
			}
		}
	}
	return false
}

func (s *Shell) chatCheckpoint(dir string, meta tasks.Task) string {
	if meta.Worktree != nil {
		dir = meta.Worktree.Dir()
	}
	id := "alcove-" + newID()
	s.App.CaptureChatFiles(dir, id)
	return id // without a snapshot too: it finds the reason
}

// holdForRewind keeps a message sent while its folder is being put back.
func (s *Shell) holdForRewind(v *wsView, t *taskView, text, mode string, queued bool) {
	s.notice = tx("正在回退，请稍后再发送")
	if text == "" { // a scheduled round
		return
	}
	if t != nil && mode == "steer" {
		t.dropSteering(text)
	}
	switch {
	case t == nil:
		setDraft(&v.draft, joinDraft(v.draft, text))
	case queued:
		t.prependQueued(text)
	default:
		setDraft(&t.input, joinDraft(t.input, text))
	}
}

// joinDraft puts text after what is already typed.
func joinDraft(draft, text string) string {
	if strings.TrimSpace(draft) == "" {
		return text
	}
	return draft + "\n\n" + text
}

// forkedNote leads back from a fork to the task it began in.
func (s *Shell) forkedNote(c *ui.Context, pal *palette, v *wsView, t *taskView) {
	from := v.tasks[t.meta.ForkedFrom]
	if t.meta.ForkedFrom == "" || from == nil {
		s.rebuiltNote(c, pal, t)
		return
	}
	ui.Row(c).Key("forked").AlignItems(ui.Center).Gap(4).Children(func() {
		note := tx("从「") + taskTitle(from) + tx("」分叉，不影响那边的对话")
		if t.meta.Rebuilt {
			note = tx("从「") + taskTitle(from) + tx("」分叉。执行者不支持分叉会话，这是新会话，之前的对话随第一条消息带上")
		}
		ui.Text(c, note).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(note).MinWidth(0).Grow(1)
		if smallButton(c, btnGhost, tx("回到原任务")).Clicked() {
			s.openTask(v, from.meta.ID)
		}
	})
}

func (s *Shell) chatUserActions(c *ui.Context, v *wsView, t *taskView, i int) {
	if t.branch != nil || !s.chatReady(v, t) || t.session.Entries[i].WorkRound != 0 {
		return
	}
	ui.Row(c).Gap(4).Children(func() {
		ui.Spacer(c)
		if smallButton(c, btnGhost, tx("回到这里")).Clicked() {
			s.startChatAction(v, t, i, &chatAction{})
		}
		if smallButton(c, btnGhost, tx("编辑并重发")).Clicked() {
			s.startChatAction(v, t, i, &chatAction{edit: true})
		}
	})
}

// A running reply is not a fork point. Earlier turns remain available even
// during streaming, including for /btw and /side.
func chatReply(t *taskView, start, end int) int {
	if end == len(t.session.Entries) && t.session.Running() {
		return -1
	}
	for i := end - 1; i >= start; i-- {
		row := t.session.Entries[i]
		if row.Kind == events.User {
			break
		}
		if row.Kind == events.Assistant && !row.Streaming && strings.TrimSpace(row.Text) != "" {
			return i
		}
	}
	return -1
}

func (s *Shell) chatReplyActions(c *ui.Context, v *wsView, t *taskView, start, end int) {
	if !s.chatSupported(v, t) || t.branch != nil {
		return
	}
	if i := chatReply(t, start, end); i >= 0 {
		ui.Row(c).Key("branch:" + t.session.Entries[i].Key).Children(func() {
			if smallButton(c, btnGhost, tx("从这条回复分叉")).Tooltip(tx("在同一目录中新建任务，保留到这条回复为止的上下文")).Clicked() {
				s.startChatAction(v, t, i, &chatAction{})
			}
		})
	}
}

func (s *Shell) chatCommands(v *wsView, t *taskView, list []termsess.Command) []termsess.Command {
	if !s.chatLocalIndex(v, t) {
		return list
	}
	list = slices.DeleteFunc(list, func(cmd termsess.Command) bool { return cmd.Name == "side" || cmd.Name == "btw" })
	return append(list, termsess.Command{Name: "side", Description: tx("从最近完成的回复另开任务提问")}, termsess.Command{Name: "btw", Description: tx("旁支提问，不加入主对话")})
}

func (s *Shell) sideQuestion(v *wsView, t *taskView, text string) bool {
	words := strings.Fields(text)
	if !s.chatLocalIndex(v, t) || len(words) == 0 || (!strings.EqualFold(words[0], "/side") && !strings.EqualFold(words[0], "/btw")) {
		return false
	}
	if t.branch == nil {
		for end := len(t.session.Entries); end > 0; {
			if i := chatReply(t, 0, end); i >= 0 {
				s.startChatAction(v, t, i, &chatAction{command: text, question: strings.TrimSpace(strings.TrimSpace(text)[len(words[0]):])})
				return true
			}
			for end > 0 {
				end--
				if t.session.Entries[end].Kind == events.User {
					break
				}
			}
		}
	}
	setDraft(&t.input, joinDraft(t.input, text))
	s.notice = tx("请等一条回复完成后再开旁支")
	return true
}

func (s *Shell) startChatAction(v *wsView, t *taskView, i int, b *chatAction) {
	if t.branch != nil || !s.chatSupported(v, t) {
		return
	}
	b.row = t.session.Entries[i]
	if b.row.Kind == events.User {
		if !s.chatReady(v, t) {
			return
		}
		if reason := s.layerPending(v, t, true); reason != "" {
			s.notice = reason
			return
		}
		b.text, b.attached = splitAttachments(agents.StripRebuild(b.row.Text))
	}
	if s.isRemote() {
		b.remote, t.branch = true, b
		b.why = tx("别的设备上的任务只回退对话，文件保持原样。")
		if b.row.Kind != events.User {
			s.publishChat(v, t, b)
		}
		return
	}
	b.loading = true
	t.branch = b
	ws, meta, snap := v.ws.ID, t.meta, t.session.Snapshot()
	// The snapshot leaves out rows still being written.
	for _, e := range t.session.Entries[:i] {
		if e.Streaming {
			i--
		}
	}
	store := s.App.ChatFiles(taskDir(v, t))
	go func() {
		plan, err := s.App.PlanChat(ws, meta, snap, i)
		available, why := false, ""
		if err == nil && plan.Rewind {
			if available = store.Available(plan.MessageID); !available {
				why = store.Why(plan.MessageID)
			}
		}
		s.post(func() {
			if t.branch != b {
				return
			}
			b.loading = false
			if err != nil || !s.chatSupported(v, t) || v.tasks[meta.ID] != t {
				t.branch = nil
				if b.command != "" {
					setDraft(&t.input, joinDraft(t.input, b.command))
				}
				if err == nil {
					err = errors.New(tx("任务已变化，请重新打开"))
				}
				if b.peer != nil {
					b.peer <- chatPeerReply{err: err}
					return
				}
				s.notice = tx(err.Error())
				return
			}
			b.plan, b.available, b.why = plan, available, why
			switch {
			case !plan.Rewind || b.peer != nil:
				// Another device's rewind leaves the files as they are.
				b.available = false
				s.publishChat(v, t, b)
			case available && s.chatWorkspaceBusy(v, t):
				b.available, b.why = false, tx("同一目录还有任务在运行，停下它之后才能还原文件。")
			case available:
				// On, as the files usually go with the conversation; what
				// it would change is listed before it can be confirmed.
				b.restore = true
				s.previewChatFiles(v, t, b)
			}
		})
	}()
}

func (s *Shell) previewChatFiles(v *wsView, t *taskView, b *chatAction) {
	b.loading = true
	store := s.App.ChatFiles(taskDir(v, t))
	id := b.plan.MessageID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		files, err := store.Prepare(ctx, id)
		s.post(func() {
			if t.branch != b {
				return
			}
			b.loading = false
			if err != nil {
				b.failure = tx("不能还原文件：") + tx(err.Error())
				b.restore = false
				return
			}
			b.files = files
		})
	}()
}

func (s *Shell) chatActionCard(c *ui.Context, pal *palette, v *wsView, t *taskView) bool {
	b := t.branch
	if b == nil {
		return false
	}
	if b.row.Kind != events.User {
		ui.Text(c, tx("正在创建分叉任务…")).FontSize(13).TextColor(pal.subtle)
		return false
	}
	cardBox(c, pal, cardPlain).Key("chat-rewind").Children(func() {
		ui.Column(c).Padding(12).Gap(8).Children(func() {
			confirm := tx("确认回退")
			switch {
			case b.edit:
				confirm = tx("确认并重发")
			case b.restore:
				confirm = tx("回退对话和文件")
			}
			ui.Text(c, tx("将删除这条消息和之后的全部对话")).FontSize(14).FontWeight(600)
			if b.edit {
				areaField(c, pal, &b.text, btnM, !b.saving).Label(tx("编辑消息")).Lines(2, 6).AutoFocus()
			} else {
				ui.Text(c, tx("原文将放回输入框，保留已有草稿。")).FontSize(13)
				ui.Text(c, singleLinePreview(b.text)).FontSize(13).TextColor(pal.subtle).SingleLine().Ellipsis("…")
			}
			if n := len(b.attached); n > 0 {
				ui.Text(c, fmt.Sprintf(tx("连同原来的 %d 个附件。"), n)).FontSize(12).TextColor(pal.subtle)
			}
			if b.available {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if toggle(c, &b.restore).Label(tx("同时还原文件")).Disabled(b.loading || b.saving).Changed() {
						b.failure = ""
						b.files = nil
						b.preview = 0
						if b.restore {
							s.previewChatFiles(v, t, b)
						}
					}
					ui.Text(c, tx("同时还原文件到发送前（保留暂存区）")).FontSize(13)
				})
			} else if !b.loading {
				why := b.why
				if why == "" {
					why = tx("这条消息没有文件快照。")
				}
				ui.Text(c, tx("只回退对话，保留当前文件：")+tx(why)).FontSize(12).TextColor(pal.subtle)
			}
			if b.files != nil && b.files.Changed() == 0 {
				ui.Text(c, tx("文件和发送前一致，没有要还原的。")).FontSize(13)
			} else if b.files != nil {
				ui.Text(c, fmt.Sprintf(tx("将还原 %d 个文件，删除 %d 个新增文件，可能包含其他任务或手动修改。操作前会备份。"), b.files.Changed()-b.files.Deleted, b.files.Deleted)).FontSize(13)
				if b.files.SkippedLarge {
					ui.Text(c, tx("超过 50 MB 的文件不会还原")).FontSize(12).TextColor(pal.subtle)
				}
				if b.files.Changed() > 0 {
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						last := b.files.Changed() - 1
						if smallUsableButton(c, btnGhost, tx("上一个"), b.preview > 0).Clicked() {
							b.preview = max(b.preview-1, 0)
						}
						if smallUsableButton(c, btnGhost, tx("下一个"), b.preview < last).Clicked() {
							b.preview = min(b.preview+1, last)
						}
						name, remove := b.files.Change(b.preview)
						verb := tx("还原")
						if remove {
							verb = tx("删除")
						}
						ui.Text(c, fmt.Sprintf("%d/%d · %s %s", b.preview+1, last+1, verb, name)).FontSize(12).TextColor(pal.subtle).SingleLine().Ellipsis("…").Tooltip(name).MinWidth(0).Grow(1)
					})
				}
			}
			if b.failure != "" {
				ui.Text(c, b.failure).FontSize(13).Selectable()
			}
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				if b.loading || b.saving {
					ui.Text(c, tx("正在处理…")).FontSize(12).TextColor(pal.subtle)
				}
				ui.Spacer(c)
				if smallUsableButton(c, btnGhost, tx("取消"), !b.saving).Clicked() {
					t.branch = nil
				}
				ok := !b.saving && !b.loading && (b.plan != nil || b.remote) && (!b.restore || b.files != nil) && (!b.edit || strings.TrimSpace(b.text) != "")
				if smallUsableButton(c, btnDanger, confirm, ok).Clicked() && ok {
					s.publishChat(v, t, b)
				}
			})
		})
	})
	return true
}

func (s *Shell) publishChat(v *wsView, t *taskView, b *chatAction) {
	if b.saving || !s.chatSupported(v, t) {
		if b.peer != nil {
			t.branch = nil
			b.peer <- chatPeerReply{err: errors.New(tx("任务已变化，请重新打开"))}
		}
		return
	}
	if b.remote {
		s.publishRemoteChat(v, t, b)
		return
	}
	rewind := b.plan.Rewind
	if rewind && (!s.chatReady(v, t) || !slices.Contains(t.session.Entries, b.row) || s.layerPending(v, t, true) != "") {
		b.failure = tx("任务状态已变化，请等任务结束后重新选择消息。")
		if b.peer != nil {
			t.branch = nil
			b.peer <- chatPeerReply{err: errors.New(b.failure)}
		}
		return
	}
	if b.restore && s.chatWorkspaceBusy(v, t) {
		b.failure = tx("同一目录还有任务在运行，请稍后再还原文件。")
		return
	}
	b.saving = true
	old := t.meta.ID
	meta := t.meta
	meta.Title = taskTitle(t)
	next := app.ChatNext(meta, rewind, "chat-"+newID()[:16], tx("分叉 · "))
	if !rewind && b.command != "" {
		next.Title = tx("旁支 · ") + taskTitle(t)
	}
	ws := v.ws.ID
	var keys []string
	if rewind {
		key := ws + "\x00" + old
		keys = []string{draftKey(ws, old), key, key + "\x00meta", key + "\x00placement", key + "\x00title"}
	}
	gen := s.saves.next()
	var endRestore func()
	if b.files != nil {
		endRestore = s.App.BeginFileRestore(taskDir(v, t))
	}
	s.saves.pending.Add(1)
	go func() {
		defer s.saves.pending.Done()
		if endRestore != nil {
			defer endRestore()
		}
		err := s.saves.remove(keys, gen, func() error { return s.App.PublishChat(b.plan, next, b.files) })
		if endRestore != nil {
			endRestore()
		}
		s.post(func() {
			s.withLocalState(func() {
				if b.peer != nil {
					if err == nil {
						b.peer <- chatPeerReply{resp: mesh.TaskChatResponse{SessionID: b.plan.Next.ID, Rewind: rewind, Rebuilt: b.plan.Next.Rebuilt}}
					} else {
						t.branch = nil
						b.peer <- chatPeerReply{err: err}
						return
					}
				}
				if err != nil {
					b.saving = false
					if rewind {
						b.failure = tx(err.Error())
						return
					}
					t.branch = nil
					s.notice = tx(err.Error())
					if b.command != "" {
						setDraft(&t.input, joinDraft(t.input, b.command))
					}
					return
				}
				t.branch = nil
				next := b.plan.Next
				focused := v.current == old && b.peer == nil
				// What is open beside the conversation goes on with it.
				var side sideState
				if rewind {
					side, t.side = t.side, side
					s.removeTaskView(v, t)
					for _, o := range v.tasks {
						if o.meta.ForkedFrom == old {
							o.meta.ForkedFrom = next.ID
						}
					}
					for i := range s.index[ws] {
						if s.index[ws][i].ForkedFrom == old {
							s.index[ws][i].ForkedFrom = next.ID
						}
					}
				}
				s.index[ws] = append(s.index[ws], next)
				n := s.addTask(v, next)
				if rewind {
					n.side = side
					s.replaceTask(v, old, next.ID)
				}
				if focused {
					if s.isRemote() || s.page != pageWS+ws {
						v.current = next.ID
					} else {
						s.openTask(v, next.ID)
					}
				}
				if rewind {
					s.staleFiles(v.ws.Dir)
					if b.files != nil && b.files.Backup != "" {
						s.notice = tx("文件已还原，还原前的文件备份在 ") + b.files.Backup
					} else if next.Rebuilt {
						s.notice = tx("执行者不支持回退会话，已开新会话，之前的对话随下一条消息带上")
					}
					files := composerAttach[&t.input]
					delete(composerAttach, &t.input)
					n.input = t.input
					if b.peer != nil {
						// Asked for by another device: its user goes on there.
					} else if !b.edit {
						files = append(files, b.attached...)
						setDraft(&n.input, joinDraft(n.input, b.text))
					}
					if len(files) > 0 {
						composerAttach[&n.input] = files
					}
					if b.edit {
						text := strings.TrimSpace(b.text)
						if len(b.attached) > 0 {
							text += "\n\n" + attachHead + "\n- " + strings.Join(b.attached, "\n- ")
						}
						s.sendLocalWithMode(v, n, text, "", true, nil)
					}
				} else if b.question != "" {
					s.sendLocalWithMode(v, n, b.question, "", true, nil)
				}
			})
		})
	}()
}
